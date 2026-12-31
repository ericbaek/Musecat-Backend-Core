package arcadeinternal

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"

	"github.com/ericbaek/musecat-backend-core/service/arcadereport"
)

func exportGameSeriesVersion(rec *core.Record) map[string]any {
	if rec == nil {
		return nil
	}
	return map[string]any{
		"id":          rec.Id,
		"series":      rec.Get("series"),
		"released_on": rec.Get("released_on"),
		"en":          rec.GetString("en"),
		"kr":          rec.GetString("kr"),
		"jp":          rec.GetString("jp"), "cn": rec.GetString("cn"), "tw": rec.GetString("tw"), "vi": rec.GetString("vi"), "idn": rec.GetString("idn"),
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
		"jp":           rec.GetString("jp"), "cn": rec.GetString("cn"), "tw": rec.GetString("tw"), "vi": rec.GetString("vi"), "idn": rec.GetString("idn"),
		"en_short": rec.GetString("en_short"),
		"kr_short": rec.GetString("kr_short"),
		"cn_short": rec.GetString("cn_short"), "tw_short": rec.GetString("tw_short"), "vi_short": rec.GetString("vi_short"), "idn_short": rec.GetString("idn_short"), "jp_short": rec.GetString("jp_short"),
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
	return BuildExpandedGameValueForUser(app, stateID, "")
}

func BuildExpandedGameValueForUser(app core.App, stateID, userID string) (map[string]any, bool) {
	games, err := BuildExpandedGameValuesForUser(app, []string{stateID}, userID)
	if err != nil {
		return nil, false
	}
	game, ok := games[stateID]
	return game, ok
}

// BuildExpandedGameValuesForUser loads only requested immutable batches. All
// catalog and report reads are shared across a page, never across viewers.
func BuildExpandedGameValuesForUser(app core.App, stateIDs []string, userID string) (map[string]map[string]any, error) {
	batches, err := FindRecordsByValues(app, CollectionArcadeGameRevisionBatch, "id", stateIDs)
	if err != nil {
		return nil, err
	}
	revisions, err := FindRecordsByValues(app, CollectionArcadeGameRevision, "batch", recordValues(batches, "id"))
	if err != nil {
		return nil, err
	}
	return expandGameBatches(app, batches, revisions, userID)
}

// ExpandSavedGame uses the new records already in the mutation transaction.
// Loading the rest of the response here lets a failed projection roll back
// with its history and XP. A successful empty list means a real removal.
func ExpandSavedGame(app core.App, batch *core.Record, revisions []*core.Record, userID string) (map[string]any, error) {
	games, err := expandGameBatches(app, []*core.Record{batch}, revisions, userID)
	if err != nil {
		return nil, err
	}
	return games[batch.Id], nil
}

func expandGameBatches(app core.App, batches, revisions []*core.Record, userID string) (map[string]map[string]any, error) {
	versions, err := FindRecordsByValues(app, CollectionGameSeriesVersion, "id", recordValues(revisions, "version"))
	if err != nil {
		return nil, err
	}
	series, err := FindRecordsByValues(app, CollectionGameSeries, "id", recordValues(versions, "series"))
	if err != nil {
		return nil, err
	}
	cabinets, err := FindRecordsByValues(app, CollectionGameCabinet, "id", recordValues(revisions, "cabinet"))
	if err != nil {
		return nil, err
	}
	flags, reactions, err := loadGameFlags(app, recordValues(batches, "arcade"))
	if err != nil {
		return nil, err
	}
	catalog := expansionCatalog{versions: recordsByID(versions), series: recordsByID(series), cabinets: recordsByID(cabinets)}
	byBatch := groupRecords(revisions, "batch")
	games := make(map[string]map[string]any, len(batches))
	for _, batch := range batches {
		games[batch.Id] = catalog.expand(batch.Id, byBatch[batch.Id], flags[batch.GetString("arcade")], reactions, userID)
	}
	return games, nil
}

type expansionCatalog struct {
	versions, series, cabinets map[string]*core.Record
}

func (c expansionCatalog) expand(batchID string, revisions, flags []*core.Record, reactions map[string][]*core.Record, userID string) map[string]any {
	items := make([]map[string]any, 0, len(revisions))
	byEntry := make(map[string]map[string]any, len(revisions))
	for _, revision := range revisions {
		entryID := strings.TrimSpace(revision.GetString("entry"))
		if entryID == "" {
			continue
		}
		version := c.versions[revision.GetString("version")]
		var series *core.Record
		if version != nil {
			series = c.series[version.GetString("series")]
		}
		cabinetID := strings.TrimSpace(revision.GetString("cabinet"))
		cabinet := exportGameCabinet(c.cabinets[cabinetID])
		if cabinetID != "" && cabinet == nil {
			cabinet = map[string]any{"id": cabinetID, "en": "", "kr": "", "jp": ""}
		}
		item := map[string]any{
			"version":    exportGameSeriesVersion(version),
			"series":     exportGameSeries(series),
			"cabinet":    cabinet,
			"location":   revision.GetString("location"),
			"quantity":   revision.GetInt("quantity"),
			"price":      revision.Get("price"),
			"tag":        DecodeGameTagPayload(revision.Get("tag")),
			"id":         entryID,
			"updated":    revision.GetString("last_modified_at"),
			"updated_by": revision.GetString("last_modified_by"),
			"flags":      []map[string]any{},
		}
		byEntry[entryID] = item
		items = append(items, item)
	}
	sortExpandedGameItems(items)
	game := map[string]any{"id": batchID, "state_id": batchID, "items": items}
	var orphans []map[string]any
	for _, flag := range flags {
		value := expandFlag(flag, reactions[flag.Id], userID)
		if item := byEntry[flag.GetString("game_id")]; item != nil {
			item["flags"] = append(item["flags"].([]map[string]any), value)
		} else {
			// Legacy unassigned flags and reports on removed entries stay
			// visible without being auto-resolved or attached to another game.
			orphans = append(orphans, value)
		}
	}
	if len(orphans) > 0 {
		game["orphanFlags"] = orphans
	}
	return game
}

func loadGameFlags(app core.App, arcadeIDs []string) (map[string][]*core.Record, map[string][]*core.Record, error) {
	flags, err := FindRecordsByValues(app, CollectionArcadeFlag, "arcade", arcadeIDs, dbx.HashExp{"solved": false})
	if err != nil || len(flags) == 0 {
		return nil, nil, err
	}
	arcades, err := FindRecordsByValues(app, CollectionArcade, "id", recordValues(flags, "arcade"))
	if err != nil {
		return nil, nil, err
	}
	internal := map[string]bool{}
	for _, arcade := range arcades {
		internal[arcade.Id] = arcadereport.Read(arcade).Mode != "external"
	}
	visible := flags[:0]
	for _, flag := range flags {
		if internal[flag.GetString("arcade")] {
			visible = append(visible, flag)
		}
	}
	reactions, err := FindRecordsByValues(app, CollectionArcadeFlagReaction, "flag", recordValues(visible, "id"))
	if err != nil {
		return nil, nil, err
	}
	byArcade := groupRecords(visible, "arcade")
	byFlag := groupRecords(reactions, "flag")
	for _, groups := range []map[string][]*core.Record{byArcade, byFlag} {
		for _, records := range groups {
			sort.SliceStable(records, func(i, j int) bool {
				return records[i].GetDateTime("created").Time().Before(records[j].GetDateTime("created").Time())
			})
		}
	}
	return byArcade, byFlag, nil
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

func expandFlag(flagRec *core.Record, reactionRecs []*core.Record, userID string) map[string]any {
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
		"resolution":    flagResolutionValue(flagRec, reactionRecs, userID),
		"reportHistory": flagReportHistory(flagRec, reactionRecs),
		"canWithdraw":   CanWithdrawFlag(flagRec, userID, time.Now().UTC()),
	}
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
