package flag

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/filesystem"

	arcadeanalytics "github.com/ericbaek/musecat-backend-core/handlers/arcade/analytics"
	arcadeinternal "github.com/ericbaek/musecat-backend-core/handlers/arcade/internal"
	"github.com/ericbaek/musecat-backend-core/service/arcadereport"
	"github.com/ericbaek/musecat-backend-core/service/usernotification"
	"github.com/ericbaek/musecat-backend-core/service/xp"
)

var validDisruptions = map[string]struct{}{
	"unplayable": {},
	"major":      {},
	"bearable":   {},
	"minor":      {},
}

const maxFlagPhotosPerRequest = 3
const maxFlagPhotoBytes = 15_000_000

// MaxFlagBodyBytes includes multipart overhead for three full-size photos.
const MaxFlagBodyBytes = maxFlagPhotosPerRequest*maxFlagPhotoBytes + (1 << 20)

type CreateArcadeFlagBody struct {
	Arcade     string             `json:"arcade"`
	GameID     string             `json:"game_id"`
	Disruption string             `json:"disruption"`
	Message    string             `json:"message"`
	Photos     []*filesystem.File `json:"-"`
}

func parseCreateArcadeFlagBody(re *core.RequestEvent) (CreateArcadeFlagBody, error) {
	contentType := strings.ToLower(strings.TrimSpace(re.Request.Header.Get("Content-Type")))
	if strings.HasPrefix(contentType, "multipart/form-data") {
		if err := re.Request.ParseMultipartForm(32 << 20); err != nil {
			return CreateArcadeFlagBody{}, err
		}

		body := CreateArcadeFlagBody{
			Arcade:     re.Request.FormValue("arcade"),
			GameID:     re.Request.FormValue("game_id"),
			Disruption: re.Request.FormValue("disruption"),
			Message:    re.Request.FormValue("message"),
		}

		files, err := re.FindUploadedFiles("photos")
		if err != nil {
			if errors.Is(err, http.ErrMissingFile) {
				return body, nil
			}
			return CreateArcadeFlagBody{}, err
		}

		body.Photos = files
		return body, nil
	}

	var body CreateArcadeFlagBody
	err := json.NewDecoder(re.Request.Body).Decode(&body)
	return body, err
}

func validateCreateArcadeFlagBody(body *CreateArcadeFlagBody) error {
	body.Arcade = strings.TrimSpace(body.Arcade)
	body.GameID = strings.TrimSpace(body.GameID)
	body.Disruption = strings.TrimSpace(body.Disruption)
	body.Message = strings.TrimSpace(body.Message)

	if body.Arcade == "" {
		return fmt.Errorf("arcade is required")
	}
	if body.GameID == "" {
		return fmt.Errorf("game_id is required")
	}
	if body.Disruption == "" {
		return fmt.Errorf("disruption is required")
	}
	if _, ok := validDisruptions[body.Disruption]; !ok {
		return fmt.Errorf("disruption must be one of unplayable, major, bearable, minor")
	}
	if body.Message == "" {
		return fmt.Errorf("message is required")
	}
	return arcadeinternal.ValidateImageUploads(body.Photos, maxFlagPhotosPerRequest, maxFlagPhotoBytes)
}

func CreateArcadeFlag(re *core.RequestEvent) error {
	body, err := parseCreateArcadeFlagBody(re)
	if err != nil {
		if errors.Is(err, apis.ErrRequestEntityTooLarge) {
			return apis.ErrRequestEntityTooLarge
		}
		errorMessage := "invalid JSON body"
		contentType := strings.ToLower(strings.TrimSpace(re.Request.Header.Get("Content-Type")))
		if strings.HasPrefix(contentType, "multipart/form-data") {
			errorMessage = "invalid multipart body"
		}
		return re.JSON(http.StatusBadRequest, map[string]any{
			"error":   errorMessage,
			"details": err.Error(),
		})
	}
	if err := validateCreateArcadeFlagBody(&body); err != nil {
		if errors.Is(err, apis.ErrRequestEntityTooLarge) {
			return apis.ErrRequestEntityTooLarge
		}
		return re.JSON(http.StatusBadRequest, map[string]any{
			"error":   "validation failed",
			"details": err.Error(),
		})
	}

	var newFlagID string
	var expandedGameValue map[string]any
	var xpFeedback xp.ExpFeedback

	if err := re.App.RunInTransaction(func(txApp core.App) error {
		arcadeRec, err := txApp.FindRecordById(arcadeinternal.CollectionArcade, body.Arcade)
		if err != nil {
			return fmt.Errorf("arcade not found: %w", err)
		}
		if arcadereport.Read(arcadeRec).Mode == "external" {
			return arcadereport.ErrExternal
		}
		if !arcadeinternal.CanWriteArcade(txApp, re.Auth, arcadeRec) {
			return arcadeinternal.ErrArcadeWriteForbidden
		}

		entryRec, err := txApp.FindRecordById(arcadeinternal.CollectionArcadeGameEntry, body.GameID)
		if err != nil {
			return fmt.Errorf("game entry not found: %w", err)
		}
		if entryRec.GetString("arcade") != body.Arcade {
			return fmt.Errorf("game_id does not belong to arcade")
		}
		stateID := arcadeRec.GetString("game_v2")
		active, err := txApp.FindRecordsByFilter(arcadeinternal.CollectionArcadeGameRevision, "batch={:batch} && entry={:entry}", "", 1, 0, dbx.Params{"batch": stateID, "entry": body.GameID})
		if err != nil || len(active) == 0 {
			return fmt.Errorf("game_id is not active in the current game state")
		}
		baseExp, err := xp.LoadCurrentExp(txApp, re.Auth.Id)
		if err != nil {
			return fmt.Errorf("failed to load current exp: %w", err)
		}
		currentExp := baseExp

		flagColl, err := txApp.FindCollectionByNameOrId(arcadeinternal.CollectionArcadeFlag)
		if err != nil {
			return fmt.Errorf("failed to find arcade_flag: %w", err)
		}

		flagRec := core.NewRecord(flagColl)
		flagRec.Set("arcade", body.Arcade)
		flagRec.Set("game_id", body.GameID)
		flagRec.Set("disruption", body.Disruption)
		flagRec.Set("message", body.Message)
		flagRec.Set("solved", false)
		flagRec.Set("resolution_vote_state", arcadeinternal.FlagResolutionStateIdle)
		flagRec.Set("resolution_vote_mode", arcadeinternal.FlagResolutionModeStandard)
		flagRec.Set("createdBy", re.Auth.Id)
		if len(body.Photos) > 0 {
			flagRec.Set("photos", body.Photos)
		}
		if err := txApp.Save(flagRec); err != nil {
			return fmt.Errorf("failed to create arcade_flag: %w", err)
		}
		if err := usernotification.ReportCreatedTx(txApp, flagRec, arcadeRec); err != nil {
			return err
		}
		newFlagID = flagRec.Id
		if err := arcadeanalytics.RecordFaultReportTx(txApp, body.Arcade, newFlagID); err != nil {
			return fmt.Errorf("failed to record fault report analytics: %w", err)
		}

		if arcadeRec.GetBool("public") {
			nextExp, _, err := xp.AwardExpTx(txApp, re.Auth.Id, xp.FlagKind(newFlagID), 5, baseExp)
			if err != nil {
				return err
			}
			currentExp = nextExp
		}

		if gameValue, ok := arcadeinternal.BuildExpandedGameValue(txApp, arcadeRec.GetString("game_v2")); ok {
			expandedGameValue = gameValue
		} else {
			expandedGameValue = map[string]any{
				"id":    arcadeRec.GetString("game_v2"),
				"items": []map[string]any{},
			}
		}

		xpFeedback = xp.BuildExpFeedback(baseExp, currentExp)
		return nil
	}); err != nil {
		if errors.Is(err, arcadereport.ErrExternal) {
			return re.JSON(http.StatusConflict, map[string]any{"error": err.Error(), "code": "REPORT_EXTERNAL"})
		}
		if errors.Is(err, arcadeinternal.ErrArcadeWriteForbidden) {
			return re.JSON(http.StatusForbidden, map[string]any{"error": err.Error()})
		}
		return re.JSON(http.StatusBadGateway, map[string]any{
			"error":   "transaction failed",
			"details": err.Error(),
		})
	}

	return re.JSON(http.StatusOK, map[string]any{
		"arcade":      body.Arcade,
		"game_id":     body.GameID,
		"flag":        newFlagID,
		"game":        expandedGameValue,
		"xp_feedback": xpFeedback,
	})
}
