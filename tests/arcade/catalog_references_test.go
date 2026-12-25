package arcade_test

import (
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/pocketbase/pocketbase/tests"

	"github.com/ericbaek/musecat-backend-core/testutil"
)

func catalogBlockers(t *testing.T, app *tests.TestApp, token, entity, id string) map[string]int {
	t.Helper()
	path := "/moderation/game/catalog?locale=en-US&entity=" + entity + "&id=" + id
	result := nativeBulkRequest(t, app, "GET", path, token, nil, 200).(map[string]any)
	blockers := map[string]int{}
	for _, raw := range result["blocking_references"].([]any) {
		item := raw.(map[string]any)
		blockers[item["kind"].(string)] = int(item["count"].(float64))
	}
	return blockers
}

func TestCatalogReferencesUseCurrentBatchesRegardlessOfVisibility(t *testing.T) {
	app := newArcadeTestApp(t)
	token, actor := createAuthUserWithGrants(t, app, "admin")
	series := seedGameSeries(t, app, 7, "Series")
	version := seedGameSeriesVersionWithSeries(t, app, series, "", "Release")
	cabinet := seedCatalogCabinet(t, app, series, "Gold")
	link := seedCatalogCompatibility(t, app, version, cabinet)
	for i := range 3 {
		arcade, _ := seedArcade(t, app, actor.Id, arcadeSeed{Name: fmt.Sprintf("Arcade %d", i), Address: "A", Location: location{Lat: 37.5, Lon: 127}})
		entry := newGameSchemaEntry(t, app, arcade, series)
		// Previous batches must never count, even when they reference this link.
		for range 12 {
			old := newGameSchemaBatch(t, app, arcade)
			if err := app.Save(newGameSchemaRevision(app, old, entry, version, cabinet, 5)); err != nil {
				t.Fatal(err)
			}
		}
		current := seedArcadeGameMolecule(t, app, arcade)
		if i != 2 {
			if err := app.Save(newGameSchemaRevision(app, current, entry, version, cabinet, 3)); err != nil {
				t.Fatal(err)
			}
		}
		setArcadeVisibility(t, app, arcade, i != 0, i == 1)
	}
	for entity, id := range map[string]string{"compatibility": link, "version": version, "series": series, "cabinet": cabinet} {
		got := catalogBlockers(t, app, token, entity, id)
		if got["current_arcade_installations"] != 2 {
			t.Fatalf("%s should count only a private and a closed installation, got %v", entity, got)
		}
		switch entity {
		case "series":
			if got["active_versions"] != 1 || got["active_cabinets"] != 1 {
				t.Errorf("missing active series children in %v", got)
			}
		case "cabinet", "version":
			if got["active_compatibilities"] != 1 {
				t.Errorf("missing %s compatibility in %v", entity, got)
			}
		}
	}
	nativeBulkRequest(t, app, "DELETE", "/moderation/game/catalog", token, map[string]any{
		"entity": "compatibility", "id": link, "expected_revision": 1,
		"operation_id": catalogOperation(), "reason": "Archive current compatibility",
	}, 409)
	assertCatalogChangeCount(t, app, 0)
}

func TestCatalogCampaignReferencesFollowSeriesCabinetAndVersionScope(t *testing.T) {
	app := newArcadeTestApp(t)
	token, _ := createAuthUserWithGrants(t, app, "admin")
	series := seedGameSeries(t, app, 1, "Campaign series")
	foreign := seedGameSeries(t, app, 2, "Other series")
	from := seedGameSeriesVersionWithSeries(t, app, series, "2024-01-01", "Old")
	to := seedGameSeriesVersionWithSeries(t, app, series, "2025-01-01", "Release")
	other := seedGameSeriesVersionWithSeries(t, app, series, "2026-01-01", "Other version")
	gold := seedCatalogCabinet(t, app, series, "Gold")
	silver := seedCatalogCabinet(t, app, series, "Silver")
	unrelated := seedCatalogCabinet(t, app, foreign, "Unrelated")
	first := seedCatalogCompatibility(t, app, from, gold)
	seedCatalogCompatibility(t, app, to, gold)
	second := seedCatalogCompatibility(t, app, to, silver)
	third := seedCatalogCompatibility(t, app, other, gold)
	body := campaignSelectionBody(from, to, gold)
	nativeBulkRequest(t, app, "POST", "/campaign", token, body, 201)
	body["cabinet_scope"], body["cabinets"] = "all", []string{}
	nativeBulkRequest(t, app, "POST", "/campaign", token, body, 201)
	body["status"] = "ended"
	nativeBulkRequest(t, app, "POST", "/campaign", token, body, 201)
	body["status"] = "draft"
	nativeBulkRequest(t, app, "POST", "/campaign", token, body, 201)
	for _, tc := range []struct {
		entity, id string
		count      int
	}{
		{"series", series, 3}, {"series", foreign, 0},
		{"version", to, 3}, {"version", other, 0},
		{"cabinet", gold, 3}, {"cabinet", silver, 2}, {"cabinet", unrelated, 0},
		{"compatibility", first, 3}, {"compatibility", second, 2}, {"compatibility", third, 0},
	} {
		if got := catalogBlockers(t, app, token, tc.entity, tc.id)["active_campaigns"]; got != tc.count {
			t.Errorf("%s %s campaign count=%d, want %d", tc.entity, tc.id, got, tc.count)
		}
	}
	nativeBulkRequest(t, app, "DELETE", "/moderation/game/catalog", token, map[string]any{
		"entity": "cabinet", "id": unrelated, "expected_revision": 1,
		"operation_id": catalogOperation(), "reason": "Archive unrelated cabinet",
	}, 200)
}

func TestCatalogCompatibilityReconciliationBatchesReferenceQueries(t *testing.T) {
	app := newArcadeTestApp(t)
	token, actor := createAuthUserWithGrants(t, app, "moderator")
	series := seedGameSeries(t, app, 8, "Series")
	version := seedGameSeriesVersionWithSeries(t, app, series, "", "Release")
	arcade, _ := seedArcade(t, app, actor.Id, arcadeSeed{Name: "Arcade", Address: "A", Location: location{Lat: 37.5, Lon: 127}})
	current := seedArcadeGameMolecule(t, app, arcade)
	var expected []map[string]any
	var keep []string
	for i := range 8 {
		cabinet := seedCatalogCabinet(t, app, series, fmt.Sprintf("Cabinet %d", i))
		link := seedCatalogCompatibility(t, app, version, cabinet)
		expected = append(expected, map[string]any{"id": link, "cabinet": cabinet, "revision": 1})
		entry := newGameSchemaEntry(t, app, arcade, series)
		batch := newGameSchemaBatch(t, app, arcade)
		if i < 2 {
			keep = append(keep, cabinet)
			batch = current
		}
		if err := app.Save(newGameSchemaRevision(app, batch, entry, version, cabinet, 1)); err != nil {
			t.Fatal(err)
		}
	}
	before := nativeBulkState(t, app)
	body := catalogCompatibilityBody(catalogOperation(), version, keep, expected)
	queries := testutil.CaptureQueries(t, app, func() {
		res := executeJSONRequest(t, app, http.MethodPost, "/moderation/game/catalog/compatibilities", string(body), map[string]string{"Authorization": "Bearer " + token})
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("replacing historical links returned %d", res.StatusCode)
		}
	})
	historyReads, campaignReads := 0, 0
	for _, query := range queries {
		if strings.Contains(query+" ", "arcade_game_history ") {
			historyReads++
		}
		if strings.Contains(query, "arcade_campaign ") {
			campaignReads++
		}
	}
	if historyReads != 1 || campaignReads != 1 {
		t.Errorf("six link removals used %d history and %d campaign reads, want one each", historyReads, campaignReads)
	}
	assertCatalogChangeCount(t, app, 6)
	if !reflect.DeepEqual(before, nativeBulkState(t, app)) {
		t.Fatal("catalog reconciliation changed installation history or XP")
	}
}
