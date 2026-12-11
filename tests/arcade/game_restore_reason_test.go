package arcade_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/tests"
)

func TestUpdateArcadeGameDelta_RestoreIDKeepsUnverifiedIdentityAndReason(t *testing.T) {
	app := newArcadeTestApp(t)
	token, user := createAuthUser(t, app)
	arcadeID, _ := seedArcade(t, app, user.Id, arcadeSeed{Name: "Restore Arcade", Address: "Restore Street", Location: location{Lat: 37.5, Lon: 127}})
	version := seedGameSeriesVersion(t, app)
	headers := map[string]string{"Authorization": "Bearer " + token}

	initial := postGameDelta(t, app, headers, gameDeltaRequest(t, arcadeID, "", []map[string]any{testGameObject(version, "", "1F", 500, "")}, nil, nil))
	entryID := gameEntryForVersion(t, gameItems(t, initial), version)

	removeBody := map[string]any{
		"arcade": arcadeID, "base_state_id": gameStateID(t, initial),
		"add": []any{}, "modify": []any{}, "remove": []string{entryID},
		"remove_reasons": map[string]string{entryID: "gone"},
	}
	removed := postGameDelta(t, app, headers, string(mustJSON(t, removeBody)))
	removedState := gameStateID(t, removed)
	if item := gameChangelogItem(t, app, arcadeID, removedState, entryID); item["reason"] != "gone" || item["change_type"] != "deleted" {
		t.Fatalf("expected deleted item with reason gone, got %#v", item)
	}

	restore := testGameObject(version, "", "1F", 500, "")
	restore["restore_id"] = entryID
	restored := postGameDelta(t, app, headers, gameDeltaRequest(t, arcadeID, removedState, []map[string]any{restore}, nil, nil))
	if got := gameEntryForVersion(t, gameItems(t, restored), version); got != entryID {
		t.Fatalf("restore_id must keep identity %q even without a cabinet, got %q", entryID, got)
	}
	if item := gameChangelogItem(t, app, arcadeID, gameStateID(t, restored), entryID); item["restored"] != true || item["change_type"] != "added" {
		t.Fatalf("expected added item marked restored, got %#v", item)
	}
}

func TestUpdateArcadeGameDelta_RejectsInvalidRestoreAndReasons(t *testing.T) {
	app := newArcadeTestApp(t)
	token, user := createAuthUser(t, app)
	arcadeID, _ := seedArcade(t, app, user.Id, arcadeSeed{Name: "Restore Guard", Address: "Guard Street", Location: location{Lat: 37.5, Lon: 127}})
	otherArcade, _ := seedArcade(t, app, user.Id, arcadeSeed{Name: "Other Arcade", Address: "Other Street", Location: location{Lat: 37.6, Lon: 127}})
	version := seedGameSeriesVersion(t, app)
	otherSeriesVersion := seedGameSeriesVersionWithSeries(t, app, seedGameSeries(t, app, 9101, "Other Series"), "", "Other v1")
	headers := map[string]string{"Authorization": "Bearer " + token}

	initial := postGameDelta(t, app, headers, gameDeltaRequest(t, arcadeID, "", []map[string]any{testGameObject(version, "", "1F", 500, "")}, nil, nil))
	state := gameStateID(t, initial)
	activeID := gameEntryForVersion(t, gameItems(t, initial), version)
	other := postGameDelta(t, app, headers, gameDeltaRequest(t, otherArcade, "", []map[string]any{testGameObject(version, "", "1F", 500, "")}, nil, nil))
	otherID := gameEntryForVersion(t, gameItems(t, other), version)

	withRestore := func(game, id string) map[string]any {
		g := testGameObject(game, "", "2F", 500, "")
		g["restore_id"] = id
		return g
	}
	cases := map[string]string{
		"active":             gameDeltaRequest(t, arcadeID, state, []map[string]any{withRestore(version, activeID)}, nil, nil),
		"other arcade":       gameDeltaRequest(t, arcadeID, state, []map[string]any{withRestore(version, otherID)}, nil, nil),
		"other series":       gameDeltaRequest(t, arcadeID, state, []map[string]any{withRestore(otherSeriesVersion, activeID)}, nil, nil),
		"missing":            gameDeltaRequest(t, arcadeID, state, []map[string]any{withRestore(version, "missing_entry")}, nil, nil),
		"unknown reason":     string(mustJSON(t, map[string]any{"arcade": arcadeID, "base_state_id": state, "add": []any{}, "modify": []any{}, "remove": []string{activeID}, "remove_reasons": map[string]string{activeID: "boring"}})),
		"reason not removed": string(mustJSON(t, map[string]any{"arcade": arcadeID, "base_state_id": state, "add": []any{}, "modify": []any{}, "remove": []string{activeID}, "remove_reasons": map[string]string{"elsewhere": "gone"}})),
		"restore in modify":  gameDeltaRequest(t, arcadeID, state, nil, []map[string]any{withRestore(version, activeID)}, nil),
	}
	for name, body := range cases {
		res := executeJSONRequest(t, app, http.MethodPut, "/arcade/game", body, headers)
		if res.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: expected 400, got %d: %#v", name, res.StatusCode, decodeJSONMap(t, res))
		}
	}
}

func gameChangelogItem(t testing.TB, app *tests.TestApp, arcadeID, stateID, entryID string) map[string]any {
	t.Helper()
	change, err := app.FindFirstRecordByFilter("arcade_changelog", "arcade={:arcade} && changed='game' && to={:state}", dbx.Params{"arcade": arcadeID, "state": stateID})
	if err != nil {
		t.Fatalf("game changelog for %s: %v", stateID, err)
	}
	encoded, err := json.Marshal(change.Get("log"))
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(encoded, &payload); err != nil {
		t.Fatal(err)
	}
	for _, item := range payload.Items {
		if item["entry_id"] == entryID {
			return item
		}
	}
	t.Fatalf("changelog %s has no item for %s: %#v", stateID, entryID, payload.Items)
	return nil
}
