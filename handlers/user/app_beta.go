package user

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/pocketbase/pocketbase/core"

	"github.com/ericbaek/musecat-backend-core/service/appbeta"
	"github.com/ericbaek/musecat-backend-core/service/xp"
)

func appBetaLevel(app core.App, userID string) (int, int, error) {
	state, err := xp.LoadUserLevelState(app, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, nil
	}
	return state.Level, state.Exp, err
}

func appBetaState(app core.App, userID string) (map[string]any, error) {
	level, exp, err := appBetaLevel(app, userID)
	if err != nil {
		return nil, err
	}
	rec, err := appbeta.FindInterest(app, userID)
	if err != nil {
		return nil, err
	}
	alert, err := appbeta.HasLevelAlert(app, userID)
	if err != nil {
		return nil, err
	}
	remaining := xp.LevelBaseExp(appbeta.RequiredLevel) - exp
	if remaining < 0 {
		remaining = 0
	}
	return map[string]any{
		"requiredLevel": appbeta.RequiredLevel,
		"level":         level,
		"exp":           exp,
		"expToRequired": remaining,
		"eligible":      level >= appbeta.RequiredLevel,
		"interest":      appbeta.InterestView(rec),
		// A user_level row created already at the level never fires the hook, so
		// a leftover alert is hidden once the user qualifies.
		"levelAlert": alert && level < appbeta.RequiredLevel,
	}, nil
}

func writeAppBetaState(re *core.RequestEvent, status int) error {
	state, err := appBetaState(re.App, re.Auth.Id)
	if err != nil {
		return re.JSON(http.StatusInternalServerError, map[string]any{"error": "failed to load app beta state"})
	}
	re.Response.Header().Set("Cache-Control", "private, no-store")
	return re.JSON(status, state)
}

// GetAppBeta returns the caller's eligibility and current registration.
func GetAppBeta(re *core.RequestEvent) error {
	return writeAppBetaState(re, http.StatusOK)
}

// SaveAppBetaInterest creates or replaces the caller's registration after
// re-checking the level on the server.
func SaveAppBetaInterest(re *core.RequestEvent) error {
	var body struct {
		Platform    string `json:"platform"`
		DeviceModel string `json:"deviceModel"`
		OSVersion   string `json:"osVersion"`
	}
	if !strings.HasPrefix(strings.ToLower(re.Request.Header.Get("Content-Type")), "application/json") || json.NewDecoder(re.Request.Body).Decode(&body) != nil {
		return re.JSON(http.StatusBadRequest, map[string]any{"error": "invalid JSON body"})
	}
	platform := strings.TrimSpace(body.Platform)
	device := appbeta.NormalizeText(body.DeviceModel)
	osVersion := appbeta.NormalizeText(body.OSVersion)
	if !slices.Contains(appbeta.Platforms, platform) {
		return re.JSON(http.StatusBadRequest, map[string]any{"error": "platform must be ios or android"})
	}
	if device == "" || utf8.RuneCountInString(device) > appbeta.MaxDeviceModel {
		return re.JSON(http.StatusBadRequest, map[string]any{"error": "deviceModel is required (at most 80 characters)"})
	}
	if utf8.RuneCountInString(osVersion) > appbeta.MaxOSVersion {
		return re.JSON(http.StatusBadRequest, map[string]any{"error": "osVersion must be at most 40 characters"})
	}

	err := re.App.RunInTransaction(func(tx core.App) error {
		level, _, err := appBetaLevel(tx, re.Auth.Id)
		if err != nil {
			return err
		}
		if level < appbeta.RequiredLevel {
			return errAppBetaLevel
		}
		rec, err := appbeta.FindInterest(tx, re.Auth.Id)
		if err != nil {
			return err
		}
		if rec == nil {
			col, err := tx.FindCollectionByNameOrId(appbeta.Interests)
			if err != nil {
				return err
			}
			rec = core.NewRecord(col)
			rec.Set("user", re.Auth.Id)
		}
		rec.Set("platform", platform)
		rec.Set("device_model", device)
		rec.Set("os_version", osVersion)
		rec.Set("level_snapshot", level)
		return tx.Save(rec)
	})
	if errors.Is(err, errAppBetaLevel) {
		return re.JSON(http.StatusForbidden, map[string]any{"error": "level_required", "requiredLevel": appbeta.RequiredLevel})
	}
	if err != nil {
		return re.JSON(http.StatusInternalServerError, map[string]any{"error": "failed to save app beta interest"})
	}
	return writeAppBetaState(re, http.StatusOK)
}

var errAppBetaLevel = errors.New("app beta level required")

// DeleteAppBetaInterest withdraws the caller's registration. Repeating it is harmless.
func DeleteAppBetaInterest(re *core.RequestEvent) error {
	rec, err := appbeta.FindInterest(re.App, re.Auth.Id)
	if err == nil && rec != nil {
		err = re.App.Delete(rec)
	}
	if err != nil {
		return re.JSON(http.StatusInternalServerError, map[string]any{"error": "failed to delete app beta interest"})
	}
	return writeAppBetaState(re, http.StatusOK)
}

// SaveAppBetaLevelAlert asks for a one-time notice when the caller reaches the
// required level. Users who already qualify register directly instead.
func SaveAppBetaLevelAlert(re *core.RequestEvent) error {
	err := re.App.RunInTransaction(func(tx core.App) error {
		level, _, err := appBetaLevel(tx, re.Auth.Id)
		if err != nil {
			return err
		}
		if level >= appbeta.RequiredLevel {
			return errAppBetaEligible
		}
		exists, err := appbeta.HasLevelAlert(tx, re.Auth.Id)
		if err != nil || exists {
			return err
		}
		col, err := tx.FindCollectionByNameOrId(appbeta.LevelAlerts)
		if err != nil {
			return err
		}
		rec := core.NewRecord(col)
		rec.Set("user", re.Auth.Id)
		return tx.Save(rec)
	})
	if errors.Is(err, errAppBetaEligible) {
		return re.JSON(http.StatusConflict, map[string]any{"error": "already_eligible"})
	}
	if err != nil {
		return re.JSON(http.StatusInternalServerError, map[string]any{"error": "failed to save level alert"})
	}
	return writeAppBetaState(re, http.StatusOK)
}

var errAppBetaEligible = errors.New("app beta already eligible")
