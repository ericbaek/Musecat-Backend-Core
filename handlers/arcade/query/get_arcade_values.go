package query

import (
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"

	arcadeanalytics "github.com/ericbaek/musecat-backend-core/handlers/arcade/analytics"
	arcadgtk "github.com/ericbaek/musecat-backend-core/handlers/arcade/gtk"
	arcadehour "github.com/ericbaek/musecat-backend-core/handlers/arcade/hour"
	arcadeinternal "github.com/ericbaek/musecat-backend-core/handlers/arcade/internal"
	arcadesns "github.com/ericbaek/musecat-backend-core/handlers/arcade/sns"
	userhandler "github.com/ericbaek/musecat-backend-core/handlers/user"
	"github.com/ericbaek/musecat-backend-core/service/access"
	"github.com/ericbaek/musecat-backend-core/service/access/roles"
	"github.com/ericbaek/musecat-backend-core/service/arcadereport"
	"github.com/ericbaek/musecat-backend-core/service/readpolicy"
	"github.com/ericbaek/musecat-backend-core/service/supportfeedback"
)

// GetArcadeValues handles GET /arcade?id=... (or ?arcade=...)
// - Default: returns relation ids basic/hour/sns/gtk/game/photo
// - With expand=all: returns full objects for each relation in a frontend-friendly shape.
func GetArcadeValues(re *core.RequestEvent) error {
	return getArcadeValues(re, false, false)
}

// GetDelegatedArcadeValues serves GET /developer/v1/arcade to OAuth clients.
// It is the anonymous public detail minus member account ids (creator, official
// accounts) and admin-only fields, and partner-supplied analytics hints are ignored.
func GetDelegatedArcadeValues(re *core.RequestEvent) error {
	re.Auth = nil
	return getArcadeValues(re, false, true)
}

// GetArcadeDraft handles an authenticated private-draft read. Only the creator
// and strict reviewers may read non-public records; public records remain
// available through GET /arcade.
func GetArcadeDraft(re *core.RequestEvent) error {
	return getArcadeValues(re, true, false)
}

func getArcadeValues(re *core.RequestEvent, allowDraft, delegated bool) error {
	q := re.Request.URL.Query()
	id := q.Get("id")

	if id == "" {
		id = q.Get("arcade")
	}
	if id == "" {
		return re.JSON(http.StatusBadRequest, map[string]any{
			"error": "missing required query param 'id' or 'arcade'",
		})
	}

	rec, err := re.App.FindRecordById(arcadeinternal.CollectionArcade, id)
	if err != nil {
		return re.JSON(http.StatusNotFound, map[string]any{
			"error": "arcade not found",
		})
	}
	viewer := re.Auth
	if allowDraft {
		re.Response.Header().Set("Cache-Control", "private, no-store")
	} else {
		viewer, err = access.OptionalViewer(re)
		if err != nil {
			return err
		}
	}
	isCreator := viewer != nil && rec.GetString("createdBy") == viewer.Id
	principal, err := access.Load(re.App, viewer)
	if err != nil {
		return re.InternalServerError("Failed to load arcade access", err)
	}
	isReviewer := principal.Staff()
	if allowDraft {
		// Draft reads are deliberately a separate capability. Public records are
		// served only by GET /arcade so this route cannot become an alternate
		// authenticated directory of every arcade.
		if rec.GetBool("public") || (!isCreator && !isReviewer) {
			return re.JSON(http.StatusNotFound, map[string]any{
				"error": "arcade not found",
			})
		}
	} else if !rec.GetBool("public") {
		return re.JSON(http.StatusNotFound, map[string]any{
			"error": "arcade not found",
		})
	}
	// expand can be: "none" (default), "all", or a comma list like "basic,hour"
	expandParam := strings.TrimSpace(strings.ToLower(q.Get("expand")))

	// determine which sections to expand
	want := map[string]bool{}
	if expandParam == "all" {
		want["basic"], want["hour"], want["sns"], want["gtk"], want["game"], want["photo"] = true, true, true, true, true, true
	} else {
		for _, part := range strings.Split(expandParam, ",") {
			p := strings.TrimSpace(part)
			if p != "" {
				want[p] = true
			}
		}
	}

	if !allowDraft {
		if want["game"] {
			if err := readpolicy.Check(re, rec.Id); err != nil {
				return err
			}
		}
		// Analytics is deliberately best effort and never changes the public
		// detail response if event persistence is temporarily unavailable.
		if delegated {
			_ = arcadeanalytics.RecordPageView(re.App, rec.Id, "", nil)
		} else {
			_ = arcadeanalytics.RecordPageView(re.App, rec.Id, q.Get("source"), q["game_series"])
		}
	}

	var officialAccounts []*core.Record
	if !delegated {
		officialAccounts, err = roles.Responders(re.App, rec.Id, false, 0)
	}
	if err != nil {
		return re.InternalServerError("Failed to load official arcade accounts", err)
	}
	officialAccountIDs := make([]string, 0, len(officialAccounts))
	for _, account := range officialAccounts {
		officialAccountIDs = append(officialAccountIDs, account.Id)
	}

	// Always include relation ids and selected arcade admin metadata.
	basicId, _ := arcadeinternal.AsString(rec.Get("basic"))
	hourId, _ := arcadeinternal.AsString(rec.Get("hour"))
	snsId, _ := arcadeinternal.AsString(rec.Get("sns"))
	gtkId, _ := arcadeinternal.AsString(rec.Get("gtk"))
	gameId, _ := arcadeinternal.AsString(rec.Get("game_v2"))
	photoId, _ := arcadeinternal.AsString(rec.Get("photo"))
	canPost := principal.CanPostNotice(rec.Id, len(officialAccountIDs) > 0)
	admin := map[string]any{
		"officialAccountIds": officialAccountIDs,
		"reportSettings":     arcadereport.Read(rec),
		"inquirySettings":    supportfeedback.InquirySettings(rec),
		"canManageReports":   principal.CanManage(rec.Id),
		"canModerate":        isReviewer,
		"isDraftCreator":     isCreator && !rec.GetBool("public"),
		"canWriteNotice":     canPost,
		"canManageStatus":    principal.CanManageStatus(rec, canPost),
		"id":                 rec.Id,
		"public":             rec.GetBool("public"),
		"closed":             rec.GetBool("closed"),
		"country":            rec.GetString("country"),
		"timezone":           rec.GetString("timezone"),
		"createdBy":          rec.GetString("createdBy"),
		"created":            rec.Get("created"),
		"updated":            rec.Get("updated"),
	}
	if delegated {
		admin = map[string]any{
			"id":       rec.Id,
			"public":   true,
			"closed":   rec.GetBool("closed"),
			"country":  rec.GetString("country"),
			"timezone": rec.GetString("timezone"),
			"created":  rec.Get("created"),
			"updated":  rec.Get("updated"),
		}
	}

	// id-only base response
	out := map[string]any{
		"admin": admin,
		"basic": basicId,
		"hour":  hourId,
		"sns":   snsId,
		"gtk":   gtkId,
		"game":  gameId,
		"photo": photoId,
	}

	if expandParam == "" || expandParam == "none" {
		return re.JSON(http.StatusOK, out)
	}

	if want["basic"] && basicId != "" {
		if basicRec, err := re.App.FindRecordById(arcadeinternal.CollectionArcadeBasic, basicId); err == nil {
			// normalize location
			lat, lon, _ := arcadeinternal.ReadLocation(basicRec.Get("location"))
			out["basic"] = map[string]any{
				"id":          basicRec.Id,
				"name":        basicRec.GetString("name"),
				"address":     basicRec.GetString("address"),
				"direction":   basicRec.GetString("direction"),
				"nickname":    basicRec.GetStringSlice("nickname"),
				"subway_line": basicRec.GetStringSlice("subway_line"),
				"city_id":     basicRec.GetString("city_id"),
				"location":    map[string]any{"lat": lat, "lon": lon},
			}
		}
	}

	if want["hour"] && hourId != "" {
		if hourRec, err := re.App.FindRecordById(arcadeinternal.CollectionArcadeHour, hourId); err == nil {
			hourValue := arcadehour.BuildArcadeHourExpandedValue(hourRec)
			if viewer == nil {
				hourValue = arcadehour.RedactGuestHour(hourValue, rec.GetString("timezone"))
			}
			out["hour"] = hourValue
		}
	}

	if want["sns"] && snsId != "" {
		if snsRec, err := re.App.FindRecordById(arcadeinternal.CollectionArcadeSNS, snsId); err == nil {
			atoms, _ := re.App.FindRecordsByFilter(arcadeinternal.CollectionArcadeSNSAtoms, "molecule={:id}", "", 0, 0, dbx.Params{"id": snsRec.Id})
			items := make([]arcadesns.ExpandedSNSItem, 0, len(atoms))
			for _, a := range atoms {
				snsType := a.GetString("type")
				item := arcadesns.ExpandedSNSItem{
					Type: snsType,
					Link: arcadeinternal.ResolveSNSLinkForOutput(snsType, a.GetString("link"), a.GetString("phone")),
				}
				if name := a.GetString("name"); name != "" {
					item.Name = name
				}
				items = append(items, item)
			}
			out["sns"] = arcadesns.BuildExpandedSNSValue(snsRec.Id, items)
		}
	}

	if want["gtk"] && gtkId != "" {
		if gtkRec, err := re.App.FindRecordById(arcadeinternal.CollectionArcadeGTK, gtkId); err == nil {
			atoms, _ := re.App.FindRecordsByFilter(arcadeinternal.CollectionArcadeGTKAtoms, "molecule={:id}", "", 0, 0, dbx.Params{"id": gtkRec.Id})
			items := make([]arcadgtk.ExpandedGTKItem, 0, len(atoms))
			for _, a := range atoms {
				item := arcadgtk.ExpandedGTKItem{
					Type: a.GetString("type"),
					Bool: a.GetBool("bool"),
					Meta: a.Get("meta"),
				}
				if note := a.GetString("note"); note != "" {
					item.Note = note
				}
				items = append(items, item)
			}
			out["gtk"] = arcadgtk.BuildExpandedGTKValue(gtkRec.Id, items)
		}
	}

	if want["game"] && gameId != "" {
		userID := ""
		if viewer != nil {
			userID = viewer.Id
		}
		if gameObj, ok := arcadeinternal.BuildExpandedGameValueForUser(re.App, gameId, userID); ok {
			if viewer == nil {
				gameObj = arcadeinternal.RedactGuestGame(gameObj)
			}
			out["game"] = gameObj
		}
	}

	if want["photo"] && photoId != "" {
		if photoRec, err := re.App.FindRecordById(arcadeinternal.CollectionArcadePhoto, photoId); err == nil {
			atomIDs := photoRec.GetStringSlice("photos")
			items := make([]map[string]any, 0, len(atomIDs))
			for _, atomID := range atomIDs {
				if atomID == "" {
					continue
				}
				atom, err := re.App.FindRecordById(arcadeinternal.CollectionArcadePhotoAtoms, atomID)
				if err != nil {
					if rec.GetBool("public") {
						continue
					}
					items = append(items, map[string]any{
						"id":        atomID,
						"photo":     "",
						"public":    false,
						"created":   nil,
						"createdBy": map[string]any{"nickname": userhandler.WithdrawnDisplayName(), "username": userhandler.WithdrawnDisplayName()},
					})
					continue
				}
				if rec.GetBool("public") && !atom.GetBool("public") {
					continue
				}
				createdByID := atom.GetString("createdBy")
				items = append(items, map[string]any{
					"id":          atom.Id,
					"photo":       atom.GetString("photo"),
					"file_url":    "/arcade/photo/file?id=" + url.QueryEscape(atom.Id),
					"public":      atom.GetBool("public"),
					"created":     atom.Get("created"),
					"captured_at": atom.Get("captured_at"),
					"createdBy":   buildPhotoCreatedBy(re.App, createdByID),
				})
			}
			out["photo"] = map[string]any{
				"id":    photoRec.Id,
				"items": items,
			}
		}
	}

	return re.JSON(http.StatusOK, out)
}

func buildPhotoCreatedBy(app core.App, userID string) map[string]any {
	out := map[string]any{
		"nickname": userhandler.WithdrawnDisplayName(),
		"username": userhandler.WithdrawnDisplayName(),
	}
	if userID == "" {
		return out
	}

	profile, err := userhandler.FetchMergedProfile(app, userID)
	if err != nil {
		return out
	}
	out["nickname"] = profile.Nickname
	out["username"] = profile.Username
	return out
}

func expandFlag(app core.App, flagID string, flagRec *core.Record) (map[string]any, bool) {
	if flagID == "" {
		return nil, false
	}

	if flagRec == nil {
		var err error
		flagRec, err = app.FindRecordById(arcadeinternal.CollectionArcadeFlag, flagID)
		if err != nil {
			return map[string]any{"id": flagID}, true
		}
	}
	if flagRec.GetBool("solved") {
		return nil, false
	}

	reactionRecs, _ := app.FindRecordsByFilter(
		arcadeinternal.CollectionArcadeFlagReaction,
		"flag={:id}",
		"created",
		0,
		0,
		dbx.Params{"id": flagRec.Id},
	)
	reactions := make([]map[string]any, 0, len(reactionRecs))
	for _, rr := range reactionRecs {
		createdByID := rr.GetString("createdBy")
		reactions = append(reactions, map[string]any{
			"id":                rr.Id,
			"reaction":          rr.GetString("reaction"),
			"createdBy":         createdByID,
			"created":           rr.Get("created"),
			"updated":           rr.Get("updated"),
			"resolutionContext": rr.GetString("resolution_context"),
			"voteRound":         rr.GetString("vote_round"),
			"levelSnapshot":     rr.GetInt("level_snapshot"),
		})
	}
	resolution, _ := arcadeinternal.BuildFlagResolutionValue(app, flagRec)
	reportHistory, _ := arcadeinternal.BuildFlagReportHistoryValue(app, flagRec)

	createdByID := flagRec.GetString("createdBy")
	return map[string]any{
		"id":            flagRec.Id,
		"arcade":        flagRec.GetString("arcade"),
		"disruption":    flagRec.GetString("disruption"),
		"solved":        flagRec.GetBool("solved"),
		"message":       flagRec.GetString("message"),
		"photos":        flagRec.GetStringSlice("photos"),
		"createdBy":     createdByID,
		"created":       flagRec.Get("created"),
		"updated":       flagRec.Get("updated"),
		"reactions":     reactions,
		"resolution":    resolution,
		"reportHistory": reportHistory,
	}, true
}

func sortExpandedGameItems(items []map[string]any) {
	sort.SliceStable(items, func(i, j int) bool {
		leftSeriesNumber, leftHasSeriesNumber := gameItemSeriesNumber(items[i])
		rightSeriesNumber, rightHasSeriesNumber := gameItemSeriesNumber(items[j])

		if leftHasSeriesNumber != rightHasSeriesNumber {
			return leftHasSeriesNumber
		}
		if leftHasSeriesNumber && leftSeriesNumber != rightSeriesNumber {
			return leftSeriesNumber < rightSeriesNumber
		}

		leftReleasedOn, leftHasReleasedOn := gameItemReleasedOn(items[i])
		rightReleasedOn, rightHasReleasedOn := gameItemReleasedOn(items[j])

		if leftHasReleasedOn != rightHasReleasedOn {
			return leftHasReleasedOn
		}
		if leftHasReleasedOn && leftReleasedOn != rightReleasedOn {
			return leftReleasedOn > rightReleasedOn
		}

		return strings.TrimSpace(gameItemID(items[i])) < strings.TrimSpace(gameItemID(items[j]))
	})
}

func gameItemSeriesNumber(item map[string]any) (int64, bool) {
	series, ok := item["series"].(map[string]any)
	if !ok || series == nil {
		return 0, false
	}

	switch value := series["seriesNumber"].(type) {
	case int:
		return int64(value), true
	case int8:
		return int64(value), true
	case int16:
		return int64(value), true
	case int32:
		return int64(value), true
	case int64:
		return value, true
	case float32:
		return int64(value), true
	case float64:
		return int64(value), true
	default:
		return 0, false
	}
}

func gameItemReleasedOn(item map[string]any) (string, bool) {
	version, ok := item["version"].(map[string]any)
	if !ok || version == nil {
		return "", false
	}

	rawReleasedOn, ok := version["released_on"]
	if !ok || rawReleasedOn == nil {
		return "", false
	}

	releasedOn := strings.TrimSpace(fmt.Sprint(rawReleasedOn))
	if releasedOn == "" || releasedOn == "<nil>" {
		return "", false
	}

	return releasedOn, true
}

func gameItemID(item map[string]any) string {
	id, _ := item["id"].(string)
	return id
}
