package arcadeinternal

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/ericbaek/musecat-backend-core/service/arcadereport"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

func exportGameSeriesVersion(rec *core.Record) map[string]any {
	if rec == nil {
		return nil
	}
	return map[string]any{
		"id":            rec.Id,
		"series":        rec.Get("series"),
		"released_on":   rec.Get("released_on"),
		"en":            rec.GetString("en"),
		"kr":            rec.GetString("kr"),
		"jp":            rec.GetString("jp"),
		"price_default": rec.Get("price_default"),
	}
}

func exportGameSeries(rec *core.Record) map[string]any {
	if rec == nil {
		return nil
	}
	return map[string]any{
		"id":           rec.Id,
		"seriesNumber": rec.Get("seriesNumber"),
		"en":           rec.GetString("en"),
		"kr":           rec.GetString("kr"),
		"jp":           rec.GetString("jp"),
		"en_short":     rec.GetString("en_short"),
		"kr_short":     rec.GetString("kr_short"),
		"jp_short":     rec.GetString("jp_short"),
		"manufacturer": rec.Get("manufacturer"),
	}
}

func exportGameCabinet(rec *core.Record) map[string]any {
	if rec == nil {
		return nil
	}
	return map[string]any{
		"id": rec.Id,
		"en": rec.GetString("en"),
		"kr": rec.GetString("kr"),
		"jp": rec.GetString("jp"),
	}
}

// BuildGameSeriesBundle returns a map with { version, series } for a game_series_version id.
func BuildGameSeriesBundle(app core.App, versionID string) (map[string]any, error) {
	if strings.TrimSpace(versionID) == "" {
		return nil, fmt.Errorf("empty versionId")
	}
	versionRec, err := app.FindRecordById(CollectionGameSeriesVersion, versionID)
	if err != nil {
		return nil, err
	}
	seriesID, _ := AsString(versionRec.Get("series"))
	var seriesRec *core.Record
	if seriesID != "" {
		if rec, err := app.FindRecordById(CollectionGameSeries, seriesID); err == nil {
			seriesRec = rec
		}
	}
	return map[string]any{
		"version": exportGameSeriesVersion(versionRec),
		"series":  exportGameSeries(seriesRec),
	}, nil
}

// BuildExpandedGameValue expands an immutable game-state batch. Item ids are
// durable arcade_game_id ids; state data always comes from this batch.
func BuildExpandedGameValue(app core.App, stateID string) (map[string]any, bool) {
	return buildExpandedGameValue(app, stateID, "")
}

// BuildExpandedGameValueForUser includes the authenticated user's current
// resolution vote in each expanded flag while preserving the same public
// aggregate shape for anonymous callers.
func BuildExpandedGameValueForUser(app core.App, stateID, userID string) (map[string]any, bool) {
	return buildExpandedGameValue(app, stateID, userID)
}

func buildExpandedGameValue(app core.App, stateID, userID string) (map[string]any, bool) {
	if strings.TrimSpace(stateID) == "" {
		return nil, false
	}

	batch, err := app.FindRecordById(CollectionArcadeGameRevisionBatch, stateID)
	if err != nil {
		return nil, false
	}

	revisions, _ := app.FindRecordsByFilter(CollectionArcadeGameRevision, "batch={:id}", "", 0, 0, dbx.Params{"id": batch.Id})
	items := make([]map[string]any, 0, len(revisions))
	activeEntries := map[string]struct{}{}

	for _, revision := range revisions {
		entryID := strings.TrimSpace(revision.GetString("entry"))
		if entryID == "" {
			continue
		}
		activeEntries[entryID] = struct{}{}
		price := revision.Get("price")
		tags := DecodeGameTagPayload(revision.Get("tag"))

		gameID := revision.GetString("version")
		var versionObj any
		var seriesObj any
		if gameID != "" {
			if bundle, err := BuildGameSeriesBundle(app, gameID); err == nil {
				versionObj = bundle["version"]
				seriesObj = bundle["series"]
			}
		}
		cabinetID := strings.TrimSpace(revision.GetString("cabinet"))
		var cabinetObj any
		if cabinetID != "" {
			cabinetRec, err := app.FindRecordById(CollectionGameCabinet, cabinetID)
			if err == nil {
				cabinetObj = exportGameCabinet(cabinetRec)
			} else {
				cabinetObj = map[string]any{
					"id": cabinetID,
					"en": "",
					"kr": "",
					"jp": "",
				}
			}
		}

		item := map[string]any{
			"version":    versionObj,
			"series":     seriesObj,
			"cabinet":    cabinetObj,
			"location":   revision.GetString("location"),
			"quantity":   revision.GetInt("quantity"),
			"price":      price,
			"tag":        tags,
			"id":         entryID,
			"updated":    revision.GetString("last_modified_at"),
			"updated_by": revision.GetString("last_modified_by"),
		}
		flagRecs, _ := app.FindRecordsByFilter(CollectionArcadeFlag, "game_id={:entry} && solved=false", "created", 0, 0, dbx.Params{"entry": entryID})
		flags := make([]map[string]any, 0, len(flagRecs))
		for _, flagRec := range flagRecs {
			flagObj, ok := expandFlag(app, flagRec.Id, flagRec, userID)
			if !ok {
				continue
			}
			flags = append(flags, flagObj)
		}
		item["flags"] = flags
		items = append(items, item)
	}

	sortExpandedGameItems(items)

	gameObj := map[string]any{
		"id":       batch.Id,
		"state_id": batch.Id,
		"items":    items,
	}

	arcadeFlags, _ := app.FindRecordsByFilter(
		CollectionArcadeFlag,
		"arcade={:id} && solved=false",
		"created",
		0,
		0,
		dbx.Params{"id": batch.GetString("arcade")},
	)
	orphanFlags := make([]map[string]any, 0)
	for _, flagRec := range arcadeFlags {
		if flagRec.GetBool("solved") {
			continue
		}
		entryID := strings.TrimSpace(flagRec.GetString("game_id"))
		if entryID != "" {
			if _, active := activeEntries[entryID]; active {
				continue
			}
		}
		// Unassigned legacy flags and flags attached to removed entries are
		// intentionally surfaced as orphans; neither is auto-resolved.
		flagObj, ok := expandFlag(app, flagRec.Id, flagRec, userID)
		if !ok {
			continue
		}
		orphanFlags = append(orphanFlags, flagObj)
	}
	if len(orphanFlags) > 0 {
		gameObj["orphanFlags"] = orphanFlags
	}

	return gameObj, true
}

func GameAtomUpdatedValue(atom *core.Record) string {
	if atom == nil {
		return ""
	}

	updated := strings.TrimSpace(atom.GetString("updated"))
	if updated != "" {
		return updated
	}

	return strings.TrimSpace(atom.GetString("created"))
}

func ResolveGameMoleculeIDForFlag(app core.App, arcadeID, flagID string) string {
	if arcadeID != "" {
		if arcadeRec, err := app.FindRecordById(CollectionArcade, arcadeID); err == nil {
			if gameID := strings.TrimSpace(arcadeRec.GetString("game_v2")); gameID != "" {
				return gameID
			}
		}
	}

	return ""
}

func BuildExpandedGameValueForArcadeFlag(app core.App, arcadeID, flagID string) (map[string]any, bool) {
	gameID := ResolveGameMoleculeIDForFlag(app, arcadeID, flagID)
	if gameID == "" {
		return map[string]any{
			"id":    "",
			"items": []map[string]any{},
		}, false
	}

	if gameValue, ok := BuildExpandedGameValue(app, gameID); ok {
		return gameValue, true
	}

	return map[string]any{
		"id":    gameID,
		"items": []map[string]any{},
	}, false
}

func expandFlag(app core.App, flagID string, flagRec *core.Record, userID string) (map[string]any, bool) {
	if flagID == "" {
		return nil, false
	}
	if flagRec == nil {
		var err error
		flagRec, err = app.FindRecordById(CollectionArcadeFlag, flagID)
		if err != nil {
			return map[string]any{"id": flagID}, true
		}
	}
	arcade, err := app.FindRecordById(CollectionArcade, flagRec.GetString("arcade"))
	if err != nil || arcadereport.Read(arcade).Mode == "external" {
		return nil, false
	}
	if flagRec.GetBool("solved") {
		return nil, false
	}
	reactionRecs, _ := app.FindRecordsByFilter(
		CollectionArcadeFlagReaction,
		"flag={:id}",
		"created",
		0,
		0,
		dbx.Params{"id": flagRec.Id},
	)
	reactions := make([]map[string]any, 0, len(reactionRecs))
	for _, rr := range reactionRecs {
		reactions = append(reactions, map[string]any{
			"id":                rr.Id,
			"reaction":          rr.GetString("reaction"),
			"createdBy":         rr.GetString("createdBy"),
			"created":           rr.Get("created"),
			"updated":           rr.Get("updated"),
			"resolutionContext": rr.GetString("resolution_context"),
			"voteRound":         rr.GetString("vote_round"),
			"levelSnapshot":     rr.GetInt("level_snapshot"),
		})
	}
	resolution, _ := BuildFlagResolutionValueForUser(app, flagRec, userID)
	reportHistory, _ := BuildFlagReportHistoryValue(app, flagRec)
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
		"canWithdraw":   CanWithdrawFlag(flagRec, userID, time.Now().UTC()),
	}, true
}

func sortExpandedGameItems(items []map[string]any) {
	sort.SliceStable(items, func(i, j int) bool {
		return GameItemLess(items[i], items[j])
	})
}

// GameItemLess orders rows by series, newest release, and durable entry ID.
func GameItemLess(left, right map[string]any) bool {
	leftSeriesNumber, leftHasSeriesNumber := gameItemSeriesNumber(left)
	rightSeriesNumber, rightHasSeriesNumber := gameItemSeriesNumber(right)

	if leftHasSeriesNumber != rightHasSeriesNumber {
		return leftHasSeriesNumber
	}
	if leftHasSeriesNumber && leftSeriesNumber != rightSeriesNumber {
		return leftSeriesNumber < rightSeriesNumber
	}

	leftReleasedOn, leftHasReleasedOn := gameItemReleasedOn(left)
	rightReleasedOn, rightHasReleasedOn := gameItemReleasedOn(right)

	if leftHasReleasedOn != rightHasReleasedOn {
		return leftHasReleasedOn
	}
	if leftHasReleasedOn && leftReleasedOn != rightReleasedOn {
		return leftReleasedOn > rightReleasedOn
	}

	return strings.TrimSpace(gameItemID(left)) < strings.TrimSpace(gameItemID(right))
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
