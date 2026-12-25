package arcade_test

import (
	"fmt"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pocketbase/pocketbase/core"

	"github.com/ericbaek/musecat-backend-core/service/readpolicy"
	"github.com/ericbaek/musecat-backend-core/testutil"
)

func TestNearbyRanksBeforeExpandingOnlySelectedGameBatches(t *testing.T) {
	app := newArcadeTestApp(t)
	token, user := createAuthUser(t, app)
	series := seedGameSeries(t, app, 1, "Main")
	version := seedNearbyGameSeriesVersion(t, app, series, "Release")
	gold := seedCatalogCabinet(t, app, series, "Gold")
	silver := seedCatalogCabinet(t, app, series, "Silver")
	var arcades, states []string
	for i := range 17 {
		id, _ := seedPublicArcade(t, app, user.Id, arcadeSeed{
			Name: fmt.Sprintf("Arcade %d", i), Country: "KR", Address: "Road",
			Location: location{Lat: 37.5, Lon: 127 + float64(i)*0.001},
		})
		batch := seedNearbyGameMolecule(t, app, id)
		arcades = append(arcades, id)
		states = append(states, batch)
		matching := seedNearbyGameAtomWithCabinet(t, app, batch, version, gold)
		ignored := seedNearbyGameAtomWithCabinet(t, app, batch, version, silver)
		switch i {
		case 15:
			setNearbyAtomQuantity(t, app, ignored, 100)
		case 16:
			setNearbyAtomQuantity(t, app, matching, 2)
		}
		createFlagWithReactions(t, app, id, user.Id, time.Now().UTC().Add(-time.Hour), []reactionSeed{
			{reaction: "issue_persist", createdAt: time.Now().UTC()},
		})
	}
	path := "/arcades/nearby?lat=37.5&lon=127&game_series=" + series + "&game_cabinet=" + gold
	// Warm only the shared candidate snapshot. The quantity boost must
	// apply to the gold cabinet, even across the original page boundary.
	summary := decodeNearbyItemsWithToken(t, app, path, token)
	if len(summary) != 15 || summary[0]["id"] != arcades[0] || summary[14]["id"] != arcades[14] {
		t.Fatal("unexpanded nearby order changed")
	}
	var charged []string
	readpolicy.Register(app, func(_ *core.RequestEvent, ids []string) error {
		charged = append(charged, ids...)
		return nil
	})
	for _, tc := range []struct {
		page string
		want []int
	}{
		{"1", []int{16, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13}},
		{"2", []int{14, 15}},
		{"3", nil},
		{strconv.Itoa(math.MaxInt), nil},
	} {
		charged = nil
		var result map[string]any
		queries := testutil.CaptureQueries(t, app, func() {
			result = nativeBulkRequest(t, app, "GET", path+"&expand=true&page="+tc.page, token, nil, 200).(map[string]any)
		})
		items := mapSliceFromAny(t, result["items"])
		if len(items) != len(tc.want) || result["total"] != float64(17) || result["last_page"] != float64(2) {
			t.Fatalf("page %s, got %d rows with total=%v last_page=%v", tc.page, len(items), result["total"], result["last_page"])
		}
		country := result["country_totals"].(map[string]any)["KR"].(map[string]any)
		if country["total"] != float64(17) || country["nearest_arcade"].(map[string]any)["id"] != arcades[0] {
			t.Fatal("country total or actual nearest arcade changed with ranking")
		}
		var wantIDs []string
		for i, index := range tc.want {
			wantIDs = append(wantIDs, arcades[index])
			game := items[i]["game"].(map[string]any)
			rows := gameItems(t, items[i])
			if items[i]["id"] != arcades[index] || game["id"] != states[index] || len(rows) != 1 || rows[0]["cabinet"].(map[string]any)["id"] != gold {
				t.Fatalf("wrong rank, batch, or cabinet on page %s item %d", tc.page, i)
			}
			orphans := mapSliceFromAny(t, game["orphanFlags"])
			if len(orphans) != 1 || orphans[0]["arcade"] != arcades[index] || len(mapSliceFromAny(t, orphans[0]["reactions"])) != 1 {
				t.Fatalf("misassigned orphan or reactions on page %s item %d", tc.page, i)
			}
		}
		if !slices.Equal(charged, wantIDs) {
			t.Errorf("page %s charged %v, want %v", tc.page, charged, wantIDs)
		}
		assertNearbyReads(t, tc.page, queries, states, tc.want)
	}
}

func assertNearbyReads(t *testing.T, page string, queries, states []string, selected []int) {
	t.Helper()
	wantReads := 0
	if len(selected) > 0 {
		wantReads = 1
	}
	tables := []string{
		"arcade_game_history_batch", "arcade_game_history", "game_series_version",
		"game_series", "game_cabinet", "arcade_flag", "arcade_flag_reaction",
	}
	for _, table := range tables {
		count := 0
		for _, query := range queries {
			if strings.Contains(query+" ", "FROM "+table+" ") {
				count++
			}
		}
		if count != wantReads {
			t.Errorf("page %s read %s %d times, want %d", page, table, count, wantReads)
		}
	}
	for _, query := range queries {
		if !strings.Contains(query, "FROM arcade_game_history_batch ") {
			continue
		}
		for i, state := range states {
			if strings.Contains(query, state) != slices.Contains(selected, i) {
				t.Errorf("page %s queried wrong batch set at state %d", page, i)
			}
		}
	}
}

func TestNearbyFlagsShareDetailViewerStateAndHideExternalReports(t *testing.T) {
	app := newArcadeTestApp(t)
	token, user := createAuthUser(t, app)
	otherToken, _ := createAuthUser(t, app)
	version := seedGameSeriesVersion(t, app)
	venue := func(name string) (string, string) {
		id, _ := seedPublicArcade(t, app, user.Id, arcadeSeed{Name: name, Address: "Road", Location: location{Lat: 37.5, Lon: 127}})
		return id, seedArcadeGameAtom(t, app, seedArcadeGameMolecule(t, app, id), version, "1F")
	}
	internal, entry := venue("Internal")
	external, hidden := venue("External")
	now := time.Now().UTC()
	set := func(table, id string, changes map[string]any) {
		record, err := app.FindRecordById(table, id)
		if err != nil {
			t.Fatal(err)
		}
		for name, value := range changes {
			record.Set(name, value)
		}
		if err := app.Save(record); err != nil {
			t.Fatal(err)
		}
	}
	set("arcade", external, map[string]any{"report_settings": map[string]any{"mode": "external"}})
	flag := createFlagWithReactions(t, app, internal, user.Id, now.Add(-5*time.Minute), []reactionSeed{
		{reaction: "issue_persist", createdAt: now.Add(-time.Minute)},
	})
	set("arcade_flag", flag, map[string]any{"game_id": entry, "resolution_vote_state": "active", "resolution_vote_round": "round-1"})
	set("arcade_flag_reaction", addReaction(t, app, flag, user.Id, "fixed"), map[string]any{"resolution_context": "vote", "vote_round": "round-1", "level_snapshot": 8})
	set("arcade_flag", createFlagWithReactions(t, app, internal, user.Id, now, nil), map[string]any{"game_id": entry, "solved": true})
	set("arcade_flag", createFlagWithReactions(t, app, external, user.Id, now, nil), map[string]any{"game_id": hidden})
	createFlagWithReactions(t, app, external, user.Id, now, nil)
	for _, viewer := range []string{token, otherToken} {
		detail := nativeBulkRequest(t, app, "GET", "/arcade?id="+internal+"&expand=game", viewer, nil, 200).(map[string]any)
		nearby := decodeNearbyItemsWithToken(t, app, "/arcades/nearby?lat=37.5&lon=127&expand=true", viewer)
		if len(nearby) != 2 {
			t.Fatalf("expected 2 nearby venues, got %d", len(nearby))
		}
		for _, item := range nearby {
			flags := mapSliceFromAny(t, gameItems(t, item)[0]["flags"])
			if item["id"] == external {
				if len(flags) != 0 || item["game"].(map[string]any)["orphanFlags"] != nil {
					t.Fatal("external reports exposed")
				}
				continue
			}
			if len(flags) != 1 || flags[0]["id"] != flag || !reflect.DeepEqual(item["game"], detail["game"]) {
				t.Fatal("nearby flag metadata differs from detail")
			}
			resolution := flags[0]["resolution"].(map[string]any)
			if resolution["score"] != float64(8) || len(mapSliceFromAny(t, flags[0]["reportHistory"])) != 2 {
				t.Fatal("incorrect vote total or report history")
			}
			if viewer == token {
				if resolution["myVote"] != "fixed" || resolution["myReport"].(map[string]any)["action"] != "delete" || flags[0]["canWithdraw"] != true {
					t.Fatal("missing viewer vote, report, or withdrawal state")
				}
			} else if resolution["myVote"] != nil || resolution["myReport"] != nil || flags[0]["canWithdraw"] != false {
				t.Fatal("leaked another user's flag state")
			}
		}
	}
}
