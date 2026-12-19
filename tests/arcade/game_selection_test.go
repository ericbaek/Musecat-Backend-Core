package arcade_test

import (
	"fmt"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/pocketbase/pocketbase/core"
)

func setCatalogField(t *testing.T, app core.App, collection, id, field string, value any) {
	t.Helper()
	row, err := app.FindRecordById(collection, id)
	if err != nil {
		t.Fatal(err)
	}
	row.Set(field, value)
	if err := app.Save(row); err != nil {
		t.Fatal(err)
	}
}

func campaignSelectionBody(from, to, cabinet string) map[string]any {
	now := time.Now().UTC()
	return map[string]any{
		"from_version": from, "to_version": to, "cabinet_scope": "include", "cabinets": []string{cabinet},
		"country_scope": "all", "countries": []string{}, "reward_exp": 5, "status": "active",
		"start_at": now.Add(-time.Hour).Format(time.RFC3339), "end_at": now.Add(time.Hour).Format(time.RFC3339),
	}
}

func TestGameSelectionRejectsUnavailableCatalogAcrossWriters(t *testing.T) {
	for _, kind := range []string{"version alias", "archived version", "archived series", "archived cabinet", "archived link", "foreign cabinet"} {
		t.Run(kind, func(t *testing.T) {
			app := newArcadeTestApp(t)
			token, actor := createAuthUserWithGrants(t, app, "moderator")
			headers := map[string]string{"Authorization": "Bearer " + token}
			arcade, _ := seedPublicArcade(t, app, actor.Id, arcadeSeed{Name: "Games", Address: "A", Location: location{Lat: 37.5, Lon: 127}})
			series := seedGameSeries(t, app, 3, "Series")
			from := seedGameSeriesVersionWithSeries(t, app, series, "2024-01-01", "Old")
			to := seedGameSeriesVersionWithSeries(t, app, series, "2025-01-01", "New")
			cabinet := seedCatalogCabinet(t, app, series, "Gold")
			seedCatalogCompatibility(t, app, from, cabinet)
			link := seedCatalogCompatibility(t, app, to, cabinet)
			initial := postGameDelta(t, app, headers, gameDeltaRequest(t, arcade, "", []map[string]any{testGameObject(from, "", "1F", 500, cabinet)}, nil, nil))
			state := gameStateID(t, initial)
			entry := gameEntryForVersion(t, gameItems(t, initial), from)
			setup := campaignSelectionBody(from, to, cabinet)
			created := nativeBulkRequest(t, app, "POST", "/campaign", token, setup, 201).(map[string]any)
			campaignID := created["campaign"].(map[string]any)["id"].(string)
			switch kind {
			case "version alias":
				setCatalogField(t, app, "game_series_version", to, "alias_of", from)
			case "archived version":
				setCatalogField(t, app, "game_series_version", to, "archived", true)
			case "archived series":
				setCatalogField(t, app, "game_series", series, "archived", true)
			case "archived cabinet":
				setCatalogField(t, app, "game_cabinet", cabinet, "archived", true)
			case "archived link":
				setCatalogField(t, app, "game_series_version_cabinet", link, "archived", true)
			case "foreign cabinet":
				setCatalogField(t, app, "game_cabinet", cabinet, "series", seedGameSeries(t, app, 5, "Other"))
			}
			before := nativeBulkState(t, app)
			for _, body := range []string{
				gameDeltaRequest(t, arcade, state, []map[string]any{testGameObject(to, "", "2F", 500, cabinet)}, nil, nil),
				gameDeltaRequest(t, arcade, state, nil, []map[string]any{testGameObject(to, entry, "2F", 500, cabinet)}, nil),
			} {
				res := executeJSONRequest(t, app, http.MethodPut, "/arcade/game", body, headers)
				res.Body.Close()
				if res.StatusCode != http.StatusBadRequest {
					t.Fatalf("game selection returned HTTP %d", res.StatusCode)
				}
			}
			nativeBulkRequest(t, app, "POST", "/arcade/game/bulk_version", token, map[string]any{
				"game_ids": []string{entry}, "current_game_version_series": from, "new_game_version_series": to,
			}, 400)
			nativeBulkRequest(t, app, "POST", "/campaign", token, setup, 400)
			setup["id"], setup["from_version"], setup["to_version"] = campaignID, to, from
			nativeBulkRequest(t, app, "PUT", "/campaign", token, setup, 400)
			nativeBulkRequest(t, app, "POST", "/campaign/check", token, map[string]any{
				"campaign": campaignID, "arcade": arcade, "game_id": entry, "result": "updated", "bypass_location": true,
			}, 409)
			if !reflect.DeepEqual(before, nativeBulkState(t, app)) {
				t.Fatal("unavailable selection changed history or XP")
			}
			if count, err := app.CountRecords("arcade_campaign"); err != nil || count != 1 {
				t.Fatalf("campaigns=%d, err=%v", count, err)
			}
			if count, err := app.CountRecords("arcade_campaign_check"); err != nil || count != 0 {
				t.Fatalf("reports=%d, err=%v", count, err)
			}
			detail := nativeBulkRequest(t, app, "GET", "/campaign?id="+campaignID, token, nil, 200).(map[string]any)
			if len(detail["items"].([]any)) != 0 {
				t.Fatal("campaign still offers a pending target that cannot be selected")
			}
			catalog := nativeBulkRequest(t, app, "GET", "/game/catalog?locale=en-US", token, nil, 200).(map[string]any)
			for _, raw := range catalog["versions"].([]any) {
				v := raw.(map[string]any)
				if v["id"] != to {
					continue
				}
				if kind == "version alias" || kind == "archived version" || kind == "archived series" || len(v["cabinets"].([]any)) > 0 {
					t.Fatalf("unavailable selection appeared in the public catalog for %s", kind)
				}
			}
		})
	}
}

func TestCompatibilityWritersRejectHistoricalVersionAliases(t *testing.T) {
	app := newArcadeTestApp(t)
	token, _ := createAuthUserWithGrants(t, app, "admin")
	series := seedGameSeries(t, app, 1, "Series")
	alias := seedGameSeriesVersionWithSeries(t, app, series, "2024-01-01", "Source")
	canonical := seedGameSeriesVersionWithSeries(t, app, series, "2025-01-01", "Canonical")
	cabinet := seedCatalogCabinet(t, app, series, "Gold")
	other := seedCatalogCabinet(t, app, series, "Silver")
	link := seedCatalogCompatibility(t, app, alias, cabinet)
	setCatalogField(t, app, "game_series_version_cabinet", link, "archived", true)
	setCatalogField(t, app, "game_series_version", alias, "alias_of", canonical)
	nativeBulkRequest(t, app, "POST", "/moderation/game/catalog", token, map[string]any{
		"entity": "compatibility", "operation_id": catalogOperation(), "reason": "Create compatibility",
		"values": map[string]any{"version": alias, "cabinet": other},
	}, 409)
	nativeBulkRequest(t, app, "POST", "/moderation/game/catalog/restore", token, map[string]any{
		"entity": "compatibility", "operation_id": catalogOperation(), "reason": "Restore compatibility", "id": link, "expected_revision": 1,
	}, 409)
	nativeBulkRequest(t, app, "POST", "/moderation/game/catalog/compatibilities", token, map[string]any{
		"operation_id": catalogOperation(), "reason": "Replace compatibilities", "version_id": alias,
		"cabinet_ids": []string{other}, "expected_compatibilities": []any{},
	}, 409)
	assertCatalogChangeCount(t, app, 0)
	assertCatalogCompatibilityDoesNotExist(t, app, alias, other)
	assertCatalogCompatibilityState(t, app, alias, cabinet, true)
}

func TestGameSelectionPreservesHistoricalPairAndRollback(t *testing.T) {
	app := newArcadeTestApp(t)
	token, actor := createAuthUserWithGrants(t, app, "admin")
	headers := map[string]string{"Authorization": "Bearer " + token}
	arcade, _ := seedPublicArcade(t, app, actor.Id, arcadeSeed{Name: "History", Address: "A", Location: location{Lat: 37.5, Lon: 127}})
	series := seedGameSeries(t, app, 1, "Series")
	version := seedGameSeriesVersionWithSeries(t, app, series, "2024-01-01", "Old")
	canonical := seedGameSeriesVersionWithSeries(t, app, series, "2025-01-01", "New")
	cabinet := seedCatalogCabinet(t, app, series, "Gold")
	link := seedCatalogCompatibility(t, app, version, cabinet)
	seedCatalogCompatibility(t, app, canonical, cabinet)
	initial := postGameDelta(t, app, headers, gameDeltaRequest(t, arcade, "", []map[string]any{testGameObject(version, "", "1F", 500, cabinet)}, nil, nil))
	state := gameStateID(t, initial)
	entry := gameEntryForVersion(t, gameItems(t, initial), version)
	setCatalogField(t, app, "game_series_version", version, "alias_of", canonical)
	setCatalogField(t, app, "game_series_version_cabinet", link, "archived", true)
	edit := postGameDelta(t, app, headers, gameDeltaRequest(t, arcade, state, nil, []map[string]any{testGameObject(version, entry, "2F", 500, cabinet)}, nil))
	if gameEntryForVersion(t, gameItems(t, edit), version) != entry || xpDiff(t, edit) != 0 {
		t.Fatal("non-catalog edit changed identity or granted duplicate XP")
	}
	nativeBulkRequest(t, app, "POST", "/arcade/game/bulk_version", token, map[string]any{
		"game_ids": []string{entry}, "current_game_version_series": version, "new_game_version_series": canonical,
	}, 200)
	rollback := executeJSONRequest(t, app, http.MethodPost, "/arcade/rollback", fmt.Sprintf(`{"arcade":%q,"part":"game","value":%q}`, arcade, state), headers)
	defer rollback.Body.Close()
	if rollback.StatusCode != http.StatusOK {
		t.Fatalf("rollback HTTP %d", rollback.StatusCode)
	}
	root, err := app.FindRecordById("arcade", arcade)
	if err != nil || root.GetString("game_v2") != state {
		t.Fatalf("original batch not restored: %v", err)
	}
	if count, err := app.CountRecords("user_level_log"); err != nil || count != 1 {
		t.Fatalf("XP ledger count=%d, err=%v", count, err)
	}
}
