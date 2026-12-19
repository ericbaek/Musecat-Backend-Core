package user_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pocketbase/pocketbase/core"

	userhandler "github.com/ericbaek/musecat-backend-core/handlers/user"
	"github.com/ericbaek/musecat-backend-core/testutil/accessfixture"
)

func TestPassportPeriodsCitiesAndVisibility(t *testing.T) {
	app := newUserFetchTestApp(t)
	token, u := createAuthUser(t, app, true)
	a := seedVisitArcade(t, app, "Asia/Seoul")
	b := seedVisitArcade(t, app, "Asia/Seoul")
	// Cities are the stored arcade area resolved against the embedded catalog.
	a.Set("city", "KR-11/서울특별시")
	if err := app.Save(a); err != nil {
		t.Fatal(err)
	}
	// An unknown key (catalog refresh before backfill) counts as unclassified.
	b.Set("city", "KR-11/missing")
	if err := app.Save(b); err != nil {
		t.Fatal(err)
	}
	visits, _ := app.FindCollectionByNameOrId("arcade_visit")
	for _, v := range []struct{ arcade, day, at string }{{a.Id, "2025-12-31", "2025-12-31 10:00:00.000Z"}, {a.Id, "2026-01-01", "2025-12-31 16:00:00.000Z"}, {b.Id, "2026-01-01", "2025-12-31 17:00:00.000Z"}, {b.Id, "2026-02-01", "2026-02-01 10:00:00.000Z"}} {
		r := core.NewRecord(visits)
		r.Set("user", u.Id)
		r.Set("arcade", v.arcade)
		r.Set("visit_day", v.day)
		r.Set("visited_at", v.at)
		if err := app.Save(r); err != nil {
			t.Fatal(err)
		}
	}
	p, err := userhandler.LoadPassport(app, u.Id, "2026")
	if err != nil {
		t.Fatal(err)
	}
	if p.TotalVisits != 3 || p.NewArcades != 1 || p.DistinctCities != 1 || p.DistinctArcades != 2 || p.VisitDays != 2 || p.MaxArcadesInDay != 2 || p.UnclassifiedArcades != 1 || len(p.Months) != 12 {
		t.Fatalf("unexpected passport: %+v", p)
	}
	if seoul := p.Cities[0]; seoul.ID != "KR-11/서울특별시" || seoul.Name != "Seoul" || seoul.Names["ko"] != "서울" || seoul.Admin1 != "KR-11" || seoul.Estimated || seoul.Location == nil {
		t.Fatalf("city: %+v", seoul)
	}
	if p.Months[0].NewArcades != 1 || p.Months[0].Visits != 2 {
		t.Fatalf("months: %+v", p.Months)
	}
	headers := map[string]string{"Authorization": "Bearer " + token}
	res := doUserRequest(t, app, http.MethodGet, "/user/passport/stamps?year=2026&per_page=1&sort=visits", headers, "")
	var page struct {
		Total    int                         `json:"total"`
		LastPage int                         `json:"last_page"`
		Items    []userhandler.PassportStamp `json:"items"`
	}
	if res.StatusCode != 200 {
		t.Fatalf("status %d", res.StatusCode)
	}
	json.NewDecoder(res.Body).Decode(&page)
	if page.Total != 2 || page.LastPage != 2 || len(page.Items) != 1 || page.Items[0].Arcade != b.Id {
		t.Fatalf("pagination: %+v", page)
	}
	location, ok := page.Items[0].Location.(map[string]any)
	if !ok || location["lat"] != 37.5665 || location["lon"] != 126.9780 {
		t.Fatalf("stamp must provide public coordinates without detail reads: %#v", page.Items[0].Location)
	}
	for _, url := range []string{"/user/passport?year=oops", "/user/passport/stamps?sort=bad", "/user/passport/stamps?page=-1", "/user/passport/stamps?per_page=101"} {
		r := doUserRequest(t, app, http.MethodGet, url, headers, "")
		if r.StatusCode != 400 {
			t.Errorf("%s: %d", url, r.StatusCode)
		}
	}
	for _, url := range []string{"/user/passport", "/user/passport/stamps"} {
		r := doUserRequest(t, app, http.MethodGet, url, nil, "")
		if r.StatusCode != 401 {
			t.Errorf("unauth %s: %d", url, r.StatusCode)
		}
	}
	summary, err := userhandler.LoadVisitStats(app, u.Id, false)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(summary)
	for _, s := range []string{"first_visit_day", "visit_days", "visited_at", "accuracy_meters", "gained_exp"} {
		if strings.Contains(string(raw), s) {
			t.Errorf("summary leaked %s", s)
		}
	}
	a.Set("closed", true)
	if err := app.Save(a); err != nil {
		t.Fatal(err)
	}
	p, err = userhandler.LoadPassport(app, u.Id, "all")
	if err != nil || p.DistinctArcades != 2 {
		t.Fatalf("closed: %+v %v", p, err)
	}
	a.Set("public", false)
	if err := app.Save(a); err != nil {
		t.Fatal(err)
	}
	p, err = userhandler.LoadPassport(app, u.Id, "all")
	if err != nil || p.DistinctArcades != 1 || p.DistinctCities != 0 || p.UnclassifiedArcades != 1 {
		t.Fatalf("private: %+v %v", p, err)
	}
}

func TestPublicPassportShowsDatesAndPendingOrPrivateIsNotFound(t *testing.T) {
	app := newUserFetchTestApp(t)
	token, u := createAuthUser(t, app, true)
	a := seedVisitArcade(t, app, "Asia/Seoul")
	c, _ := app.FindCollectionByNameOrId("arcade_visit")
	v := core.NewRecord(c)
	v.Set("user", u.Id)
	v.Set("arcade", a.Id)
	v.Set("visit_day", "2026-01-02")
	v.Set("visited_at", "2026-01-02 10:00:00.000Z")
	if err := app.Save(v); err != nil {
		t.Fatal(err)
	}
	info, _ := app.FindRecordById("user_info", u.Id)
	if v := info.GetString("visit_visibility"); v != "" && v != "pending" {
		t.Fatalf("new members wait for an answer, got %q", v)
	}
	for _, path := range []string{"/user/passport?user=", "/user/passport/stamps?user="} {
		res := doUserRequest(t, app, http.MethodGet, path+u.Id, nil, "")
		if res.StatusCode != 404 {
			t.Fatalf("pending passport must stay hidden, got %d", res.StatusCode)
		}
	}
	res := doUserRequest(t, app, http.MethodGet, "/user/passport/stamps?user="+u.Id, map[string]string{"Authorization": "Bearer " + token}, "")
	var owner map[string]any
	json.NewDecoder(res.Body).Decode(&owner)
	raw, _ := json.Marshal(owner)
	if !strings.Contains(string(raw), "first_visit_day") {
		t.Fatal("owner dates removed")
	}
	res = doUserRequest(t, app, http.MethodGet, "/user/passport?user="+u.Id, map[string]string{"Authorization": "Bearer " + token}, "")
	owner = map[string]any{}
	json.NewDecoder(res.Body).Decode(&owner)
	raw, _ = json.Marshal(owner["visit_sequence"])
	if string(raw) != `[{"arcade":"`+a.Id+`","day":"2026-01-02"}]` {
		t.Fatalf("visit sequence = %s", raw)
	}
	res = doUserRequest(t, app, http.MethodPut, "/user/visit-visibility", map[string]string{"Authorization": "Bearer " + token}, `{"visit_visibility":"public","notice_version":1}`)
	if res.StatusCode != 200 {
		t.Fatalf("choose public status %d", res.StatusCode)
	}
	info, _ = app.FindRecordById("user_info", u.Id)
	if info.GetString("visit_visibility") != "public" || info.GetDateTime("visit_visibility_confirmed_at").IsZero() || info.GetInt("visit_visibility_notice") != 1 {
		t.Fatalf("answer not recorded: %q %v %d", info.GetString("visit_visibility"), info.GetDateTime("visit_visibility_confirmed_at"), info.GetInt("visit_visibility_notice"))
	}
	res = doUserRequest(t, app, http.MethodPut, "/user/visit-visibility", map[string]string{"Authorization": "Bearer " + token}, `{"visit_visibility":"public","notice_version":99}`)
	if res.StatusCode != 409 {
		t.Fatalf("stale notice must be refused, got %d", res.StatusCode)
	}
	for _, path := range []string{"/user/passport?user=", "/user/passport/stamps?user="} {
		res := doUserRequest(t, app, http.MethodGet, path+u.Id, nil, "")
		var full map[string]any
		json.NewDecoder(res.Body).Decode(&full)
		raw, _ := json.Marshal(full)
		if res.StatusCode != 200 || !strings.Contains(string(raw), `"visit_dates":["2026-01-02"]`) {
			t.Fatalf("full dates missing: %d %s", res.StatusCode, raw)
		}
		for _, key := range []string{"visited_at", "accuracy_meters", "latitude", "longitude"} {
			if strings.Contains(string(raw), key) {
				t.Fatalf("full leaked %s", key)
			}
		}
	}
	info.Set("visit_visibility", "private")
	if err := app.Save(info); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/user/passport?user=", "/user/passport/stamps?user="} {
		res := doUserRequest(t, app, http.MethodGet, path+u.Id, nil, "")
		if res.StatusCode != 404 {
			t.Fatalf("private status %d", res.StatusCode)
		}
	}

	// Moderator can view private passport
	staffToken, staffUser := createAuthUser(t, app, true)
	accessfixture.Grant(t, app, staffUser, "moderator")
	staffHeaders := map[string]string{"Authorization": "Bearer " + staffToken}
	for _, path := range []string{"/user/passport?user=", "/user/passport/stamps?user="} {
		res := doUserRequest(t, app, http.MethodGet, path+u.Id, staffHeaders, "")
		if res.StatusCode != 200 {
			t.Fatalf("expected staff to access private passport, got %d", res.StatusCode)
		}
	}
}

func TestPrivatePassportDoesNotAllowRestrictedStaff(t *testing.T) {
	app := newUserFetchTestApp(t)
	_, owner := createAuthUser(t, app, true)
	info, err := app.FindRecordById("user_info", owner.Id)
	if err != nil {
		t.Fatal(err)
	}
	info.Set("visit_visibility", "private")
	if err := app.Save(info); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"moderator", "banned", "withdrawn", "season_supporter"} {
		t.Run(kind, func(t *testing.T) {
			_, staff := createAuthUser(t, app, true)
			tags := []string{"moderator"}
			if kind == "season_supporter" {
				tags = []string{"season_supporter"}
			}
			accessfixture.Grant(t, app, staff, tags...)
			if kind == "withdrawn" {
				staff.Set("withdrawn", true)
			}
			if err := app.Save(staff); err != nil {
				t.Fatal(err)
			}
			token, err := staff.NewAuthToken()
			if err != nil {
				t.Fatal(err)
			}
			if kind == "banned" {
				seedUserBanForUserTest(t, app, staff.Id, hashNormalizedEmailForUserTest(staff.Email()), "restricted", time.Time{})
			}
			expected := http.StatusNotFound
			if kind == "moderator" {
				expected = http.StatusOK
			}
			for _, path := range []string{"/user/passport?user=", "/user/passport/stamps?user="} {
				res := doUserRequest(t, app, http.MethodGet, path+owner.Id, map[string]string{"Authorization": "Bearer " + token}, "")
				defer res.Body.Close()
				if res.StatusCode != expected {
					t.Fatalf("%s: got %d want %d", path, res.StatusCode, expected)
				}
			}
		})
	}
}
