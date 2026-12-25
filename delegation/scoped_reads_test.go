package delegation_test

import (
	"strings"
	"testing"

	"github.com/pocketbase/pocketbase/core"

	"github.com/ericbaek/musecat-backend-core/delegation"
	"github.com/ericbaek/musecat-backend-core/handlers/user"
	"github.com/ericbaek/musecat-backend-core/testutil"
)

func TestDelegationReadsOnlyTheRequestedScope(t *testing.T) {
	f := newFixture(t)
	record := func(name string, fields map[string]any) string {
		t.Helper()
		col, err := f.app.FindCollectionByNameOrId(name)
		if err != nil {
			t.Fatal(err)
		}
		row := core.NewRecord(col)
		for key, value := range fields {
			row.Set(key, value)
		}
		if err := f.app.SaveNoValidate(row); err != nil {
			t.Fatal(err)
		}
		return row.Id
	}
	first := record("game_series", map[string]any{"en": "First"})
	second := record("game_series", map[string]any{"en": "Second"})
	record("user_info", map[string]any{"id": f.user.Id, "nickname": "Scoped", "series": []string{second, first}, "series_public": false, "country_mode": "manual", "countries": []string{"KR"}, "visit_visibility": "private", "favorite_visibility": "private"})
	for i, n := range []int{2, 1, 1, 1, 4} {
		basic := record("arcade_basic", map[string]any{"name": []string{"A", "B", "C", "D", "Hidden"}[i]})
		venue := record("arcade", map[string]any{"public": i != 4, "closed": i == 3, "country": []string{"JP", "KR", "KR", "", "KR"}[i], "basic": basic, "photo": "notneeded000001"})
		for day := 0; day < n; day++ {
			date := []string{"2026-10-01", "2026-10-02", "2026-10-03", "2026-10-04"}[day]
			record("arcade_visit", map[string]any{"arcade": venue, "user": f.user.Id, "visit_day": date, "visited_at": date + " 09:00:00.000Z"})
		}
		record("arcade_favorite", map[string]any{"arcade": venue, "user": f.user.Id, "sort_order": i})
	}
	want, err := user.LoadVisitStats(f.app, f.user.Id, true)
	if err != nil || want.TotalVisits != 5 || want.DistinctArcades != 4 {
		t.Fatal("invalid fixture", err, want.TotalVisits, want.DistinctArcades)
	}
	token := f.exchange(f.authorize("favorites:read", "visits:read", "games:read"), verifier, 200)["access_token"].(string)
	const games = "from game_series "
	const favorites = "from arcade_favorite "
	const visits = "from arcade_visit "
	for suffix, table := range map[string]string{"games": games, "favorites": favorites, "visits": visits} {
		var data map[string]any
		counts := testutil.CountQueries(t, f.app, func() {
			data = f.access(token, "/developer/v1/me/"+suffix, 200)
		}, games, favorites, visits, "from arcade_photo ", "from user_award ", "from staff_role ", "from arcade_member ", "from user_level ")
		if counts[table] != 1 || len(counts) != 1 {
			t.Fatalf("%s read incorrect tables: %v", suffix, counts)
		}
		if data["sub"] == nil || data["capabilities"] != nil || data["owns"] != nil || data["id"] != nil {
			t.Fatal("unexpected claims", suffix)
		}
		switch suffix {
		case "games":
			items := data["items"].([]any)
			if len(items) != 2 || items[0].(map[string]any)["id"] != second || items[1].(map[string]any)["id"] != first {
				t.Fatal("games lost stored order", items)
			}
		case "favorites":
			items := data["items"].([]any)
			if len(items) != 4 || items[0].(map[string]any)["name"] != "A" || items[3].(map[string]any)["closed"] != true {
				t.Fatal("favorite visibility or order changed", items)
			}
		case "visits":
			arcades := data["arcades"].([]any)
			countries := data["countries"].([]any)
			if data["total_visits"] != float64(want.TotalVisits) || data["distinct_arcades"] != float64(want.DistinctArcades) || len(arcades) != len(want.Arcades) || len(countries) != len(want.Countries) {
				t.Fatal("wrong visit totals")
			}
			for i, row := range want.Arcades {
				v := arcades[i].(map[string]any)
				if v["id"] != row.Arcade || v["last_visit_day"] != row.LastVisitDay || v["visit_count"] != float64(row.VisitCount) || v["photo_url"] != nil || v["visit_days"] != nil {
					t.Fatal("visit projection mismatch", i, v)
				}
			}
			for i, row := range want.Countries {
				c := countries[i].(map[string]any)
				if c["country"] != row.Country || c["arcade_count"] != float64(row.ArcadeCount) || c["visit_count"] != float64(row.VisitCount) {
					t.Fatal("country projection mismatch", i, c)
				}
			}
		}
	}
	preview := f.begin("chuniinfo", callback, strings.Join([]string{"games:read", "favorites:read"}, " "))
	counts := testutil.CountQueries(t, f.app, func() {
		p := f.read(preview, f.token, 200)["preview"].(map[string]any)
		if p["visits"] != nil || p["games"].(map[string]any)["private"] != true || p["favorites"].(map[string]any)["private"] != true {
			t.Fatal("incorrect consent preview")
		}
	}, games, favorites, visits, "from user_info ")
	if counts[games] != 1 || counts[favorites] != 1 || counts[visits] != 0 || counts["from user_info "] != 1 {
		t.Fatal("unrequested or repeated preview reads", counts)
	}
	setupOIDC(t, f)
	code := signinCode(t, f, []string{delegation.OpenID, delegation.Profile})
	oidc, err := f.m.Exchange(f.app, "signin", delegation.TokenInput{GrantType: "authorization_code", Code: code, RedirectURI: callback, Verifier: verifier})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/developer/v1/me", "/oauth/userinfo"} {
		counts := testutil.CountQueries(t, f.app, func() {
			p := f.access(oidc.AccessToken, path, 200)
			if p["nickname"] != "Scoped" || p["musecat_country"] != "KR" || p["musecat_level"] == nil || p["email"] != nil || p["capabilities"] != nil {
				t.Fatal("profile claims", p)
			}
		}, games, favorites, visits, "from user_info ", "from user_award ", "from staff_role ", "from arcade_member ")
		if counts["from user_info "] != 1 || len(counts) != 1 {
			t.Fatalf("%s read incorrect tables: %v", path, counts)
		}
	}
}
