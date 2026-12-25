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

func TestUpdateArcadeGameDelta_ExplicitRestorePrecedesAutomaticReuse(t *testing.T) {
	for _, explicitFirst := range []bool{false, true} {
		name := "automatic-first"
		if explicitFirst {
			name = "restore-first"
		}
		t.Run(name, func(t *testing.T) {
			app := newArcadeTestApp(t)
			token, user := createAuthUser(t, app)
			venue, _ := seedArcade(t, app, user.Id, arcadeSeed{Name: "Undo", Address: "Undo Street", Location: location{Lat: 37.5, Lon: 127}})
			headers := map[string]string{"Authorization": "Bearer " + token}
			series := seedGameSeries(t, app, 9051, "Undo Series")
			v1 := seedGameSeriesVersionWithSeries(t, app, series, "", "Undo v1")
			v2 := seedGameSeriesVersionWithSeries(t, app, series, "", "Undo v2")
			cabinet := seedGameCabinet(t, app, "Undo DX")
			linkVersionCabinet(t, app, v1, cabinet)
			ordinary := testGameObject(v1, "", "1F", 500, cabinet)
			initial := postGameDelta(t, app, headers, gameDeltaRequest(t, venue, "", []map[string]any{ordinary}, nil, nil))
			id := gameEntryForVersion(t, gameItems(t, initial), v1)
			restore := testGameObject(v2, "", "2F", 500, "")
			restore["restore_id"] = id

			reject := func(state string, add []map[string]any, remove []string) {
				t.Helper()
				r := executeJSONRequest(t, app, http.MethodPut, "/arcade/game", gameDeltaRequest(t, venue, state, add, nil, remove), headers)
				if r.StatusCode != http.StatusBadRequest {
					t.Fatalf("invalid restoration returned %d", r.StatusCode)
				}
				got, err := app.FindRecordById("arcade", venue)
				if err != nil || got.GetString("game_v2") != state {
					t.Fatal("rejected restore changed the current state")
				}
			}
			reject(gameStateID(t, initial), []map[string]any{restore}, []string{id})
			removed := postGameDelta(t, app, headers, gameDeltaRequest(t, venue, gameStateID(t, initial), nil, nil, []string{id}))
			state := gameStateID(t, removed)
			reject(state, []map[string]any{restore, restore}, nil)
			for _, bad := range []any{nil, "", "  "} {
				test := testGameObject(v2, "", "2F", 500, "")
				test["restore_id"] = bad
				reject(state, []map[string]any{test}, nil)
			}
			add := []map[string]any{ordinary, restore}
			if explicitFirst {
				add[0], add[1] = add[1], add[0]
			}
			res := postGameDelta(t, app, headers, gameDeltaRequest(t, venue, state, add, nil, nil))
			items := gameItems(t, res)
			other := gameEntryForVersion(t, items, v1)
			if other == id || gameEntryForVersion(t, items, v2) != id {
				t.Fatal("automatic cabinet matching claimed the reserved restore ID")
			}
			if gameChangelogItem(t, app, venue, gameStateID(t, res), id)["restored"] != true {
				t.Fatal("explicit restore was not recorded")
			}
			if _, ok := gameChangelogItem(t, app, venue, gameStateID(t, res), other)["restored"]; ok {
				t.Fatal("automatic add must not include a restore annotation")
			}
		})
	}
}
