package arcade_test

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"
	pbtypes "github.com/pocketbase/pocketbase/tools/types"

	"github.com/ericbaek/musecat-backend-core/testutil"
)

func TestUpdateArcadeGameDelta_ModifyKeepsOtherActiveGames(t *testing.T) {
	app := newArcadeTestApp(t)
	token, user := createAuthUser(t, app)
	arcadeID, _ := seedArcade(t, app, user.Id, arcadeSeed{Name: "Delta Arcade", Address: "Delta Street", Location: location{Lat: 37.5, Lon: 127}})
	versionA := seedGameSeriesVersion(t, app)
	versionB := seedGameSeriesVersion(t, app)
	headers := map[string]string{"Authorization": "Bearer " + token}

	initial := postGameDelta(t, app, headers, gameDeltaRequest(t, arcadeID, "", []map[string]any{
		testGameObject(versionA, "", "1F", 500, ""),
		testGameObject(versionB, "", "2F", 600, ""),
	}, nil, nil))
	stateID := gameStateID(t, initial)
	items := gameItems(t, initial)
	if len(items) != 2 {
		t.Fatalf("expected two active games after add, got %d", len(items))
	}
	entryA := gameEntryForVersion(t, items, versionA)
	entryB := gameEntryForVersion(t, items, versionB)

	modified := testGameObject(versionA, entryA, "3F", 900, "")
	updated := postGameDelta(t, app, headers, gameDeltaRequest(t, arcadeID, stateID, nil, []map[string]any{modified}, nil))
	updatedItems := gameItems(t, updated)
	if len(updatedItems) != 2 {
		t.Fatalf("single modify deleted another active game: %#v", updatedItems)
	}
	if got := gameEntryForVersion(t, updatedItems, versionB); got != entryB {
		t.Fatalf("expected untouched entry %q to remain active, got %q", entryB, got)
	}
	if got := gameEntryForVersion(t, updatedItems, versionA); got != entryA {
		t.Fatalf("expected modified entry identity %q, got %q", entryA, got)
	}
	if got := updated["count"]; got != float64(2) {
		t.Fatalf("expected active count 2, got %#v", got)
	}

	conflict := executeJSONRequest(t, app, http.MethodPut, "/arcade/game", gameDeltaRequest(t, arcadeID, stateID, nil, []map[string]any{testGameObject(versionA, entryA, "4F", 900, "")}, nil), headers)
	if conflict.StatusCode != http.StatusConflict {
		conflict.Body.Close()
		t.Fatalf("expected stale base_state_id to return 409, got %d", conflict.StatusCode)
	}
	conflict.Body.Close()
}

func TestUpdateArcadeGameDelta_ModifyWithNumericPriceTitle(t *testing.T) {
	app := newArcadeTestApp(t)
	token, user := createAuthUser(t, app)
	arcadeID, _ := seedArcade(t, app, user.Id, arcadeSeed{Name: "Legacy Price Arcade", Address: "Legacy Street", Location: location{Lat: 37.5, Lon: 127}})
	versionA := seedGameSeriesVersion(t, app)
	versionB := seedGameSeriesVersion(t, app)
	headers := map[string]string{"Authorization": "Bearer " + token}
	initial := postGameDelta(t, app, headers, gameDeltaRequest(t, arcadeID, "", []map[string]any{
		testGameObject(versionA, "", "1F", 500, ""),
		testGameObject(versionB, "", "2F", 500, ""),
	}, nil, nil))
	stateID := gameStateID(t, initial)
	entryA := gameEntryForVersion(t, gameItems(t, initial), versionA)
	entryB := gameEntryForVersion(t, gameItems(t, initial), versionB)
	// Simulate a pre-existing legacy revision, not a new API request.
	legacyPrice := `{"currency":"KRW","type":"credit","list":[{"title":2,"value":500}],"accept":["Cash"]}`
	if _, err := app.DB().NewQuery("UPDATE arcade_game_history SET price={:price} WHERE batch={:batch} AND entry={:entry}").Bind(dbx.Params{"price": legacyPrice, "batch": stateID, "entry": entryB}).Execute(); err != nil {
		t.Fatal(err)
	}
	updated := postGameDelta(t, app, headers, gameDeltaRequest(t, arcadeID, stateID, nil, []map[string]any{
		testGameObject(versionA, entryA, "3F", 500, ""),
	}, nil))
	if len(gameItems(t, updated)) != 2 {
		t.Fatal("unmodified game must remain active")
	}
	for _, state := range []struct {
		id    string
		title any
	}{{stateID, float64(2)}, {gameStateID(t, updated), float64(2)}} {
		revision, err := app.FindFirstRecordByFilter("arcade_game_history", "batch={:batch} && entry={:entry}", dbx.Params{"batch": state.id, "entry": entryB})
		if err != nil {
			t.Fatal(err)
		}
		encoded, err := json.Marshal(revision.Get("price"))
		if err != nil {
			t.Fatal(err)
		}
		var price map[string]any
		if err := json.Unmarshal(encoded, &price); err != nil {
			t.Fatal(err)
		}
		row := price["list"].([]any)[0].(map[string]any)
		if row["title"] != state.title || row["value"] != float64(500) {
			t.Fatalf("unexpected price in state %s: %#v", state.id, price)
		}
	}
	changes := loadChangelogRecords(t, app, arcadeID, "game")
	log := decodeLogObject(t, changes[0].Get("log"))
	for _, raw := range log["items"].([]any) {
		item := raw.(map[string]any)
		if item["entry_id"] == entryB && item["change_type"] != "unchanged" {
			t.Fatalf("preserved numeric title must not count as an edit: %#v", item)
		}
	}
	valid := testGameObject(versionB, entryB, "2F", 500, "")
	valid["price"] = map[string]any{"currency": "KRW", "type": "credit", "list": []map[string]any{{"title": 2, "value": 500}}, "accept": []string{"Cash"}}
	accepted := postGameDelta(t, app, headers, gameDeltaRequest(t, arcadeID, gameStateID(t, updated), nil, []map[string]any{valid}, nil))
	invalid := testGameObject(versionB, entryB, "2F", 500, "")
	invalid["price"] = map[string]any{"currency": "KRW", "type": "credit", "list": []map[string]any{{"title": true, "value": 500}}, "accept": []string{"Cash"}}
	response := executeJSONRequest(t, app, http.MethodPut, "/arcade/game", gameDeltaRequest(t, arcadeID, gameStateID(t, accepted), nil, []map[string]any{invalid}, nil), headers)
	defer response.Body.Close()
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("boolean title requests must remain invalid, got %d", response.StatusCode)
	}
}

func TestUpdateArcadeGameDelta_DoesNotValidateUntouchedFieldsOrCatalogLinks(t *testing.T) {
	app := newArcadeTestApp(t)
	token, user := createAuthUser(t, app)
	arcadeID, _ := seedArcade(t, app, user.Id, arcadeSeed{Name: "Preserved Arcade", Address: "Preserved Street", Location: location{Lat: 37.5, Lon: 127}})
	versionA := seedGameSeriesVersion(t, app)
	seriesB := seedGameSeries(t, app, 987, "Preserved Series")
	versionB := seedGameSeriesVersionWithSeries(t, app, seriesB, "", "Preserved Version")
	cabinet := seedCatalogCabinet(t, app, seriesB, "Preserved Cabinet")
	linkVersionCabinet(t, app, versionB, cabinet)
	headers := map[string]string{"Authorization": "Bearer " + token}
	initial := postGameDelta(t, app, headers, gameDeltaRequest(t, arcadeID, "", []map[string]any{
		testGameObject(versionA, "", "1F", 500, ""),
		testGameObject(versionB, "", "2F", 500, cabinet),
	}, nil, nil))
	stateID := gameStateID(t, initial)
	entryA := gameEntryForVersion(t, gameItems(t, initial), versionA)
	entryB := gameEntryForVersion(t, gameItems(t, initial), versionB)
	// Existing data and a catalog link may no longer meet current edit validation.
	price := `{"currency":"KRW","type":"legacy","list":[{"title":true,"value":500}],"accept":["Cash"]}`
	if _, err := app.DB().NewQuery("UPDATE arcade_game_history SET price={:price} WHERE batch={:batch} AND entry={:entry}").Bind(dbx.Params{"price": price, "batch": stateID, "entry": entryB}).Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB().NewQuery("DELETE FROM game_series_version_cabinet WHERE version={:version} AND cabinet={:cabinet}").Bind(dbx.Params{"version": versionB, "cabinet": cabinet}).Execute(); err != nil {
		t.Fatal(err)
	}
	updated := postGameDelta(t, app, headers, gameDeltaRequest(t, arcadeID, stateID, nil, []map[string]any{
		testGameObject(versionA, entryA, "3F", 500, ""),
	}, nil))
	revision, err := app.FindFirstRecordByFilter("arcade_game_history", "batch={:batch} && entry={:entry}", dbx.Params{"batch": gameStateID(t, updated), "entry": entryB})
	if err != nil {
		t.Fatal(err)
	}
	var actual map[string]any
	encoded, err := json.Marshal(revision.Get("price"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(encoded, &actual); err != nil {
		t.Fatal(err)
	}
	if actual["type"] != "legacy" || actual["list"].([]any)[0].(map[string]any)["title"] != true {
		t.Fatalf("untouched price was changed: %#v", actual)
	}
	// The same unsupported cabinet must be rejected when that game is submitted.
	response := executeJSONRequest(t, app, http.MethodPut, "/arcade/game", gameDeltaRequest(t, arcadeID, gameStateID(t, updated), nil, []map[string]any{testGameObject(versionB, entryB, "2F", 500, cabinet)}, nil), headers)
	defer response.Body.Close()
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("submitted unsupported cabinet must return 400, got %d", response.StatusCode)
	}
}

func TestUpdateArcadeGameDelta_MixesAddModifyRemove(t *testing.T) {
	app := newArcadeTestApp(t)
	token, user := createAuthUser(t, app)
	arcadeID, _ := seedArcade(t, app, user.Id, arcadeSeed{Name: "Mixed Delta Arcade", Address: "Mixed Street", Location: location{Lat: 37.5, Lon: 127}})
	versionA := seedGameSeriesVersion(t, app)
	versionB := seedGameSeriesVersion(t, app)
	versionC := seedGameSeriesVersion(t, app)
	versionD := seedGameSeriesVersion(t, app)
	headers := map[string]string{"Authorization": "Bearer " + token}

	initial := postGameDelta(t, app, headers, gameDeltaRequest(t, arcadeID, "", []map[string]any{
		testGameObject(versionA, "", "1F", 500, ""),
		testGameObject(versionB, "", "2F", 600, ""),
		testGameObject(versionC, "", "3F", 700, ""),
	}, nil, nil))
	stateID := gameStateID(t, initial)
	items := gameItems(t, initial)
	entryA := gameEntryForVersion(t, items, versionA)
	entryB := gameEntryForVersion(t, items, versionB)
	entryC := gameEntryForVersion(t, items, versionC)

	setArcadeVisibility(t, app, arcadeID, true, false)
	var updated map[string]any
	queries := testutil.CaptureQueries(t, app, func() {
		updated = postGameDelta(t, app, headers, gameDeltaRequest(t, arcadeID, stateID,
			[]map[string]any{testGameObject(versionD, "", "4F", 800, "")},
			[]map[string]any{testGameObject(versionA, entryA, "A-Floor", 550, "")},
			[]string{entryB},
		))
	})
	var priorReads, logReads, savedReads int
	for _, q := range queries {
		if strings.Contains(q, "FROM arcade_game_history ") && strings.Contains(q, stateID) {
			priorReads++
		}
		// The foreign-key validator may check count(*). The response does
		// not need a second SELECT of the batch or its just-saved entries.
		if (strings.Contains(q, "FROM arcade_game_history ") || strings.Contains(q, "FROM arcade_game_history_batch ")) && !strings.Contains(q, "count(*)") && strings.Contains(q, gameStateID(t, updated)) {
			savedReads++
		}
		if strings.Contains(q, "FROM arcade_changelog ") && strings.Contains(q, gameStateID(t, updated)) {
			logReads++
		}
	}
	if savedReads != 0 {
		t.Errorf("re-read the batch just saved %d times", savedReads)
	}
	if priorReads != 1 || logReads != 0 {
		t.Errorf("prior batch reads=%d, changelog rereads=%d, want 1 and 0", priorReads, logReads)
	}
	if got := xpDiff(t, updated); got != 6 {
		t.Fatalf("add/modify/remove should grant 6 XP, got %d", got)
	}
	updatedItems := gameItems(t, updated)
	grant, err := app.FindFirstRecordByFilter("user_level_log", "user={:user}", dbx.Params{"user": user.Id})
	if err != nil {
		t.Fatal(err)
	}
	kind := grant.GetString("kind")
	if !strings.Contains(kind, entryA) || !strings.Contains(kind, entryB) || !strings.Contains(kind, gameEntryForVersion(t, updatedItems, versionD)) || strings.Contains(kind, entryC) {
		t.Fatal("XP did not use exactly the three changed entry ids")
	}
	if len(updatedItems) != 3 {
		t.Fatalf("expected three active games after mixed delta, got %d", len(updatedItems))
	}
	if gameEntryExists(updatedItems, entryB) {
		t.Fatalf("removed entry %q remained active", entryB)
	}
	if !gameEntryExists(updatedItems, entryA) || !gameEntryExists(updatedItems, entryC) {
		t.Fatalf("modify/remove must preserve expected entries: %#v", updatedItems)
	}

	changes := loadChangelogRecords(t, app, arcadeID, "game")
	if len(changes) != 2 {
		t.Fatalf("expected initial and mixed game changelog rows, got %d", len(changes))
	}
	log := decodeLogObject(t, changes[0].Get("log"))
	itemsLog, ok := log["items"].([]any)
	if !ok || len(itemsLog) != 4 {
		t.Fatalf("expected four mixed changelog items, got %#v", log["items"])
	}
	seen := map[string]bool{}
	for _, raw := range itemsLog {
		item := raw.(map[string]any)
		seen[item["change_type"].(string)] = true
	}
	for _, kind := range []string{"added", "updated", "unchanged", "deleted"} {
		if !seen[kind] {
			t.Fatalf("expected changelog kind %q in %#v", kind, itemsLog)
		}
	}
}

func TestUpdateArcadeGameDelta_RollsBackIfResponseCannotBeLoaded(t *testing.T) {
	app := newArcadeTestApp(t)
	token, actor := createAuthUser(t, app)
	id, _ := seedPublicArcade(t, app, actor.Id, arcadeSeed{Name: "Receipt", Address: "A", Location: location{Lat: 37.5, Lon: 127}})
	version := seedGameSeriesVersion(t, app)
	headers := map[string]string{"Authorization": "Bearer " + token}
	body := gameDeltaRequest(t, id, "", []map[string]any{testGameObject(version, "", "1F", 500, "")}, nil, nil)
	// Make a read used only by expansion fail after the mutation and XP.
	if _, err := app.DB().NewQuery("ALTER TABLE arcade_flag RENAME TO unavailable_flags").Execute(); err != nil {
		t.Fatal(err)
	}
	before := nativeBulkState(t, app)
	res := executeJSONRequest(t, app, http.MethodPut, "/arcade/game", body, headers)
	defer res.Body.Close()
	if res.StatusCode != http.StatusBadGateway {
		t.Fatalf("unavailable expansion returned %d", res.StatusCode)
	}
	if !reflect.DeepEqual(before, nativeBulkState(t, app)) {
		t.Fatal("failed response left a game mutation, changelog or XP")
	}
	if _, err := app.DB().NewQuery("ALTER TABLE unavailable_flags RENAME TO arcade_flag").Execute(); err != nil {
		t.Fatal(err)
	}
	saved := postGameDelta(t, app, headers, body)
	if len(gameItems(t, saved)) != 1 || xpDiff(t, saved) != 2 {
		t.Fatal("retry did not commit exactly one entry and award")
	}
}

func TestUpdateArcadeGameDelta_ReusesIdentityAndFlags(t *testing.T) {
	app := newArcadeTestApp(t)
	token, user := createAuthUser(t, app)
	arcadeID, _ := seedArcade(t, app, user.Id, arcadeSeed{Name: "Identity Arcade", Address: "Identity Street", Location: location{Lat: 37.5, Lon: 127}})
	seriesID := seedGameSeries(t, app, 9001, "Identity Series")
	versionA := seedGameSeriesVersionWithSeries(t, app, seriesID, "", "Identity v1")
	versionB := seedGameSeriesVersionWithSeries(t, app, seriesID, "", "Identity v2")
	cabinetA := seedGameCabinet(t, app, "DX")
	cabinetB := seedGameCabinet(t, app, "SD")
	linkVersionCabinet(t, app, versionA, cabinetA)
	linkVersionCabinet(t, app, versionA, cabinetB)
	linkVersionCabinet(t, app, versionB, cabinetA)
	linkVersionCabinet(t, app, versionB, cabinetB)
	headers := map[string]string{"Authorization": "Bearer " + token}

	initial := postGameDelta(t, app, headers, gameDeltaRequest(t, arcadeID, "", []map[string]any{testGameObject(versionA, "", "1F", 500, cabinetA)}, nil, nil))
	stateID := gameStateID(t, initial)
	entryID := gameEntryForVersion(t, gameItems(t, initial), versionA)

	removed := postGameDelta(t, app, headers, gameDeltaRequest(t, arcadeID, stateID, nil, nil, []string{entryID}))
	stateID = gameStateID(t, removed)

	flagColl, err := app.FindCollectionByNameOrId("arcade_flag")
	if err != nil {
		t.Fatal(err)
	}
	flag := core.NewRecord(flagColl)
	flag.Set("arcade", arcadeID)
	flag.Set("disruption", "major")
	flag.Set("solved", false)
	flag.Set("message", "durable identity")
	flag.Set("game_id", entryID)
	flag.Set("createdBy", user.Id)
	if err := app.Save(flag); err != nil {
		t.Fatal(err)
	}

	readded := postGameDelta(t, app, headers, gameDeltaRequest(t, arcadeID, stateID, []map[string]any{testGameObject(versionB, "", "2F", 600, cabinetA)}, nil, nil))
	readdedItem := gameItemForVersion(t, gameItems(t, readded), versionB)
	if got := readdedItem["id"]; got != entryID {
		t.Fatalf("expected deleted entry identity %q to be reused, got %#v", entryID, got)
	}
	flags, ok := readdedItem["flags"].([]any)
	if !ok || len(flags) != 1 || flags[0].(map[string]any)["id"] != flag.Id {
		t.Fatalf("expected flag %q to follow reused identity, got %#v", flag.Id, readdedItem["flags"])
	}

	stateID = gameStateID(t, readded)
	removed = postGameDelta(t, app, headers, gameDeltaRequest(t, arcadeID, stateID, nil, nil, []string{entryID}))
	readdedDifferentCabinet := postGameDelta(t, app, headers, gameDeltaRequest(t, arcadeID, gameStateID(t, removed), []map[string]any{testGameObject(versionA, "", "3F", 700, cabinetB)}, nil, nil))
	if got := gameEntryForVersion(t, gameItems(t, readdedDifferentCabinet), versionA); got == entryID {
		t.Fatalf("different cabinet must create a new identity, reused %q", got)
	}
}

func TestUpdateArcadeGameDelta_DoesNotReuseUnverifiedCabinet(t *testing.T) {
	app := newArcadeTestApp(t)
	token, user := createAuthUser(t, app)
	arcadeID, _ := seedArcade(t, app, user.Id, arcadeSeed{Name: "Unverified Arcade", Address: "Unverified Street", Location: location{Lat: 37.5, Lon: 127}})
	version := seedGameSeriesVersion(t, app)
	headers := map[string]string{"Authorization": "Bearer " + token}

	initial := postGameDelta(t, app, headers, gameDeltaRequest(t, arcadeID, "", []map[string]any{testGameObject(version, "", "1F", 500, "")}, nil, nil))
	entryID := gameEntryForVersion(t, gameItems(t, initial), version)
	removed := postGameDelta(t, app, headers, gameDeltaRequest(t, arcadeID, gameStateID(t, initial), nil, nil, []string{entryID}))
	readded := postGameDelta(t, app, headers, gameDeltaRequest(t, arcadeID, gameStateID(t, removed), []map[string]any{testGameObject(version, "", "2F", 600, "")}, nil, nil))
	if got := gameEntryForVersion(t, gameItems(t, readded), version); got == entryID {
		t.Fatalf("unverified cabinet must not reuse identity %q", got)
	}
}

func TestUpdateArcadeGameDelta_SelectsMostRecentInactiveHistory(t *testing.T) {
	app := newArcadeTestApp(t)
	token, user := createAuthUser(t, app)
	arcadeID, _ := seedArcade(t, app, user.Id, arcadeSeed{Name: "Candidate Arcade", Address: "Candidate Street", Location: location{Lat: 37.5, Lon: 127}})
	seriesID := seedGameSeries(t, app, 9002, "Candidate Series")
	version := seedGameSeriesVersionWithSeries(t, app, seriesID, "", "Candidate Version")
	cabinet := seedGameCabinet(t, app, "DX Candidate")
	linkVersionCabinet(t, app, version, cabinet)
	older := seedInactiveGameCandidate(t, app, arcadeID, seriesID, version, cabinet, time.Now().UTC().Add(-2*time.Hour))
	newer := seedInactiveGameCandidate(t, app, arcadeID, seriesID, version, cabinet, time.Now().UTC().Add(-time.Hour))
	headers := map[string]string{"Authorization": "Bearer " + token}

	result := postGameDelta(t, app, headers, gameDeltaRequest(t, arcadeID, "", []map[string]any{testGameObject(version, "", "1F", 500, cabinet)}, nil, nil))
	if got := gameEntryForVersion(t, gameItems(t, result), version); got != newer {
		t.Fatalf("expected most recent inactive candidate %q, got %q (older %q)", newer, got, older)
	}
}

func TestUpdateArcadeGameDelta_AwardsCumulativeDistinctEntryXP(t *testing.T) {
	app := newArcadeTestApp(t)
	token, user := createAuthUser(t, app)
	arcadeID, _ := seedArcade(t, app, user.Id, arcadeSeed{Name: "XP Arcade", Address: "XP Street", Location: location{Lat: 37.5, Lon: 127}})
	versionA := seedGameSeriesVersion(t, app)
	versionB := seedGameSeriesVersion(t, app)
	versionC := seedGameSeriesVersion(t, app)
	headers := map[string]string{"Authorization": "Bearer " + token}

	initial := postGameDelta(t, app, headers, gameDeltaRequest(t, arcadeID, "", []map[string]any{
		testGameObject(versionA, "", "1F", 500, ""),
		testGameObject(versionB, "", "2F", 600, ""),
	}, nil, nil))
	if got := xpDiff(t, initial); got != 0 {
		t.Fatalf("private arcade must not award game XP, got %d", got)
	}
	setArcadeVisibility(t, app, arcadeID, true, false)
	items := gameItems(t, initial)
	entryA := gameEntryForVersion(t, items, versionA)
	entryB := gameEntryForVersion(t, items, versionB)
	stateID := gameStateID(t, initial)

	first := postGameDelta(t, app, headers, gameDeltaRequest(t, arcadeID, stateID, nil, []map[string]any{
		testGameObject(versionA, entryA, "3F", 550, ""),
		testGameObject(versionB, entryB, "4F", 650, ""),
	}, nil))
	if got := xpDiff(t, first); got != 4 {
		t.Fatalf("two changed entries should award 4 XP, got %d", got)
	}

	second := postGameDelta(t, app, headers, gameDeltaRequest(t, arcadeID, gameStateID(t, first), []map[string]any{
		testGameObject(versionC, "", "5F", 700, ""),
	}, nil, nil))
	if got := xpDiff(t, second); got != 2 {
		t.Fatalf("one new entry after two prior entries should award the incremental 2 XP, got %d", got)
	}

	third := postGameDelta(t, app, headers, gameDeltaRequest(t, arcadeID, gameStateID(t, second), nil, []map[string]any{testGameObject(versionA, entryA, "6F", 700, "")}, nil))
	if got := xpDiff(t, third); got != 0 {
		t.Fatalf("revisiting an entry already counted in the window should award 0 XP, got %d", got)
	}

	allLogs, err := app.FindRecordsByFilter("user_level_log", "user={:user}", "", 0, 0, dbx.Params{"user": user.Id})
	if err != nil {
		t.Fatal(err)
	}
	if len(allLogs) != 2 {
		t.Fatalf("expected two cumulative game XP logs, got %d", len(allLogs))
	}
	for _, log := range allLogs {
		if _, err := app.NonconcurrentDB().NewQuery("UPDATE user_level_log SET created={:created} WHERE id={:id}").Bind(dbx.Params{
			"created": time.Now().UTC().Add(-8 * 24 * time.Hour).Format(pbtypes.DefaultDateLayout),
			"id":      log.Id,
		}).Execute(); err != nil {
			t.Fatal(err)
		}
	}

	fourth := postGameDelta(t, app, headers, gameDeltaRequest(t, arcadeID, gameStateID(t, third), nil, []map[string]any{testGameObject(versionB, entryB, "7F", 750, "")}, nil))
	if got := xpDiff(t, fourth); got != 2 {
		t.Fatalf("an entry should be eligible again after the seven-day window, got %d", got)
	}
}

func testGameObject(version, entry, location string, value int, cabinet string) map[string]any {
	game := map[string]any{
		"game":     version,
		"location": location,
		"quantity": 1,
		"price": map[string]any{
			"currency": "KRW",
			"type":     "custom",
			"list":     []map[string]any{{"value": value}},
			"accept":   []string{},
		},
		"tag": []map[string]any{{"category": "기타", "note": "test"}},
	}
	if entry != "" {
		game["id"] = entry
	}
	if cabinet != "" {
		game["cabinet"] = cabinet
	}
	return game
}

func gameDeltaRequest(t testing.TB, arcadeID, stateID string, add, modify []map[string]any, remove []string) string {
	t.Helper()
	payload := map[string]any{
		"arcade":        arcadeID,
		"base_state_id": stateID,
		"add":           addOrEmpty(add),
		"modify":        addOrEmpty(modify),
		"remove":        removeOrEmpty(remove),
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("failed to encode delta: %v", err)
	}
	return string(encoded)
}

func addOrEmpty(value []map[string]any) []map[string]any {
	if value == nil {
		return []map[string]any{}
	}
	return value
}

func removeOrEmpty(value []string) []string {
	if value == nil {
		return []string{}
	}
	return value
}

func postGameDelta(t testing.TB, app *tests.TestApp, headers map[string]string, body string) map[string]any {
	t.Helper()
	res := executeJSONRequest(t, app, http.MethodPut, "/arcade/game", body, headers)
	if res.StatusCode != http.StatusOK {
		payload := decodeJSONMap(t, res)
		t.Fatalf("expected game delta status 200, got %d: %#v", res.StatusCode, payload)
	}
	return decodeJSONMap(t, res)
}

func gameStateID(t testing.TB, payload map[string]any) string {
	t.Helper()
	game, ok := payload["game"].(map[string]any)
	if !ok {
		t.Fatalf("expected game object, got %#v", payload["game"])
	}
	id, ok := game["id"].(string)
	if !ok || id == "" {
		t.Fatalf("expected game state id, got %#v", game["id"])
	}
	return id
}

func gameItems(t testing.TB, payload map[string]any) []map[string]any {
	t.Helper()
	game, ok := payload["game"].(map[string]any)
	if !ok {
		t.Fatalf("expected game object, got %#v", payload["game"])
	}
	return mapSliceFromAny(t, game["items"])
}

func gameEntryForVersion(t testing.TB, items []map[string]any, version string) string {
	t.Helper()
	return gameItemForVersion(t, items, version)["id"].(string)
}

func gameItemForVersion(t testing.TB, items []map[string]any, version string) map[string]any {
	t.Helper()
	for _, item := range items {
		versionObj, _ := item["version"].(map[string]any)
		if versionObj["id"] == version {
			return item
		}
	}
	t.Fatalf("version %q not found in items %#v", version, items)
	return nil
}

func gameEntryExists(items []map[string]any, entryID string) bool {
	for _, item := range items {
		if item["id"] == entryID {
			return true
		}
	}
	return false
}

func xpDiff(t testing.TB, payload map[string]any) int {
	t.Helper()
	feedback, ok := payload["xp_feedback"].(map[string]any)
	if !ok {
		t.Fatalf("expected xp_feedback, got %#v", payload["xp_feedback"])
	}
	return int(feedback["diff_exp"].(float64))
}

func seedInactiveGameCandidate(t testing.TB, app *tests.TestApp, arcadeID, seriesID, versionID, cabinetID string, created time.Time) string {
	t.Helper()
	entryColl, err := app.FindCollectionByNameOrId("arcade_game_id")
	if err != nil {
		t.Fatal(err)
	}
	entry := core.NewRecord(entryColl)
	entry.Set("arcade", arcadeID)
	entry.Set("series", seriesID)
	if err := app.Save(entry); err != nil {
		t.Fatal(err)
	}

	batchColl, err := app.FindCollectionByNameOrId("arcade_game_history_batch")
	if err != nil {
		t.Fatal(err)
	}
	batch := core.NewRecord(batchColl)
	batch.Set("arcade", arcadeID)
	batch.Set("reason", "candidate fixture")
	if err := app.Save(batch); err != nil {
		t.Fatal(err)
	}

	revisionColl, err := app.FindCollectionByNameOrId("arcade_game_history")
	if err != nil {
		t.Fatal(err)
	}
	revision := core.NewRecord(revisionColl)
	revision.Set("batch", batch.Id)
	revision.Set("entry", entry.Id)
	revision.Set("version", versionID)
	revision.Set("cabinet", cabinetID)
	revision.Set("location", "fixture")
	revision.Set("quantity", 1)
	revision.Set("price", map[string]any{"currency": "KRW", "type": "custom", "list": []map[string]any{{"value": 500}}, "accept": []string{}})
	revision.Set("tag", []map[string]any{{"category": "기타", "note": "fixture"}})
	if err := app.Save(revision); err != nil {
		t.Fatal(err)
	}
	if _, err := app.NonconcurrentDB().NewQuery("UPDATE arcade_game_history SET created={:created} WHERE id={:id}").Bind(dbx.Params{
		"created": created.UTC().Format(pbtypes.DefaultDateLayout),
		"id":      revision.Id,
	}).Execute(); err != nil {
		t.Fatal(err)
	}
	return entry.Id
}

func TestUpdateArcadeGameDelta_OmittedPricePreservesStoredValue(t *testing.T) {
	for _, raw := range []string{"null", `{"currency":"KRW","type":"custom","list":[{"value":500}],"accept":[]}`, `{"currency":"KRW","type":"legacy","list":[{"title":true,"value":500}]}`} {
		t.Run(raw, func(t *testing.T) {
			app := newArcadeTestApp(t)
			token, user := createAuthUser(t, app)
			arcadeID, _ := seedArcade(t, app, user.Id, arcadeSeed{Name: "Preserve price", Address: "Street", Location: location{Lat: 37.5, Lon: 127}})
			version := seedGameSeriesVersion(t, app)
			headers := map[string]string{"Authorization": "Bearer " + token}
			initial := postGameDelta(t, app, headers, gameDeltaRequest(t, arcadeID, "", []map[string]any{testGameObject(version, "", "", 500, "")}, nil, nil))
			state := gameStateID(t, initial)
			entry := gameEntryForVersion(t, gameItems(t, initial), version)
			if _, err := app.DB().NewQuery("UPDATE arcade_game_history SET price={:price} WHERE batch={:batch} AND entry={:entry}").Bind(dbx.Params{"price": raw, "batch": state, "entry": entry}).Execute(); err != nil {
				t.Fatal(err)
			}
			modified := testGameObject(version, entry, "1F", 999, "")
			delete(modified, "price")
			updated := postGameDelta(t, app, headers, gameDeltaRequest(t, arcadeID, state, nil, []map[string]any{modified}, nil))
			for _, batch := range []string{state, gameStateID(t, updated)} {
				revision, err := app.FindFirstRecordByFilter("arcade_game_history", "batch={:batch} && entry={:entry}", dbx.Params{"batch": batch, "entry": entry})
				if err != nil {
					t.Fatal(err)
				}
				got, err := json.Marshal(revision.Get("price"))
				if err != nil {
					t.Fatal(err)
				}
				var expected any
				var actual any
				if err := json.Unmarshal([]byte(raw), &expected); err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(got, &actual); err != nil {
					t.Fatal(err)
				}
				expectedJSON, _ := json.Marshal(expected)
				actualJSON, _ := json.Marshal(actual)
				if string(expectedJSON) != string(actualJSON) {
					t.Fatalf("price changed: %s -> %s", expectedJSON, actualJSON)
				}
				if batch != state && revision.GetString("location") != "1F" {
					t.Fatal("location was not updated")
				}
			}
			// Explicit null is not an instruction to erase a price.
			modified["price"] = nil
			res := executeJSONRequest(t, app, http.MethodPut, "/arcade/game", gameDeltaRequest(t, arcadeID, gameStateID(t, updated), nil, []map[string]any{modified}, nil), headers)
			defer res.Body.Close()
			if res.StatusCode != http.StatusBadRequest {
				t.Fatalf("null price accepted: %d", res.StatusCode)
			}
			added := testGameObject(version, "", "1F", 500, "")
			delete(added, "price")
			res2 := executeJSONRequest(t, app, http.MethodPut, "/arcade/game", gameDeltaRequest(t, arcadeID, gameStateID(t, updated), []map[string]any{added}, nil, nil), headers)
			defer res2.Body.Close()
			if res2.StatusCode != http.StatusBadRequest {
				t.Fatalf("add without price accepted: %d", res2.StatusCode)
			}
		})
	}
}
