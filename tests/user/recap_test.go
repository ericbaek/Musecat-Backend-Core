package user_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"

	"github.com/ericbaek/musecat-backend-core/service/awards"
	"github.com/ericbaek/musecat-backend-core/service/recap"
)

func newRecapTestApp(t *testing.T) *tests.TestApp {
	t.Setenv("MUSECAT_RECAP_PREVIEW", "1")
	recap.ResetForTest()
	app := newUserFetchTestApp(t)
	if err := recap.EnsureSchema(app); err != nil {
		t.Fatal(err)
	}
	recap.RegisterHooks(app)
	app.OnServe().BindFunc(func(se *core.ServeEvent) error {
		authUser := se.Router.Group("/user").Bind(apis.RequireAuth("user"))
		authUser.GET("/recap", recap.GetMine)
		authUser.PUT("/recap/share", recap.SaveMyShare)
		authUser.DELETE("/recap/share", recap.DeleteMyShare)
		se.Router.GET("/recap/share/{id}", recap.GetShared)
		return se.Next()
	})
	return app
}

func insertLedger(t *testing.T, app *tests.TestApp, userID, kind string, diff, previous int, created string) {
	t.Helper()
	_, err := app.DB().Insert("user_level_log", dbx.Params{
		"id": core.GenerateDefaultRandomId(), "user": userID, "kind": kind, "diff_exp": diff,
		"previous_exp": previous, "new_exp": previous + diff, "created": created, "updated": created,
	}).Execute()
	if err != nil {
		t.Fatal(err)
	}
}

func decodeBody[T any](t *testing.T, res *http.Response) T {
	t.Helper()
	var out T
	raw, _ := io.ReadAll(res.Body)
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return out
}

func TestRecapAggregatesTheYearAndShareHidesPrivateDetails(t *testing.T) {
	app := newRecapTestApp(t)
	token, u := createAuthUser(t, app, true)
	headers := map[string]string{"Authorization": "Bearer " + token}

	// Attendance: three days in a row, one more later, and one in the prior year.
	for _, d := range []string{"2026-07-01", "2026-07-02", "2026-07-03", "2026-08-10"} {
		insertLedger(t, app, u.Id, "xp:attendance:service:"+d, 2, 0, d+" 03:00:00.000Z")
	}
	insertLedger(t, app, u.Id, "xp:attendance:service:2025-12-30", 2, 0, "2025-12-30 03:00:00.000Z")

	a := seedVisitArcade(t, app, "Asia/Seoul")
	a.Set("city", "KR-11/서울특별시")
	if err := app.Save(a); err != nil {
		t.Fatal(err)
	}
	visits, _ := app.FindCollectionByNameOrId("arcade_visit")
	for _, v := range []struct{ day, at string }{{"2026-07-20", "2026-07-20 05:00:00.000Z"}, {"2026-07-21", "2026-07-21 05:00:00.000Z"}} {
		r := core.NewRecord(visits)
		r.Set("user", u.Id)
		r.Set("arcade", a.Id)
		r.Set("visit_day", v.day)
		r.Set("visited_at", v.at)
		if err := app.Save(r); err != nil {
			t.Fatal(err)
		}
	}

	res := doUserRequest(t, app, http.MethodGet, "/user/recap?year=2026", headers, "")
	if res.StatusCode != 200 {
		t.Fatalf("recap status %d", res.StatusCode)
	}
	r := decodeBody[recap.Recap](t, res)
	if r.Attendance.Days != 4 || r.Attendance.LongestStreak != 3 || r.Attendance.Dates[0] != "2026-07-01" {
		t.Fatalf("attendance: %+v", r.Attendance)
	}
	if r.Visits.Count != 2 || r.Visits.Arcades != 1 || r.Visits.Top == nil || r.Visits.Top.Count != 2 || r.Visits.First == nil || r.Visits.First.Day != "2026-07-20" {
		t.Fatalf("visits: %+v", r.Visits)
	}
	if len(r.Visits.CityList) != 1 || r.Visits.CityList[0].Names["ko"] != "서울" {
		t.Fatalf("cities: %+v", r.Visits.CityList)
	}
	if r.Share != nil {
		t.Fatalf("no share link until the owner makes one")
	}

	// Places are dropped while the passport is not public.
	res = doUserRequest(t, app, http.MethodPut, "/user/recap/share", headers, `{"year":2026,"with_place":true}`)
	share := decodeBody[recap.Share](t, res)
	if res.StatusCode != 200 || share.ID == "" || share.WithPlace {
		t.Fatalf("share: %d %+v", res.StatusCode, share)
	}
	card := decodeBody[recap.Card](t, doUserRequest(t, app, http.MethodGet, "/recap/share/"+share.ID, nil, ""))
	if card.WithPlace || len(card.Cities) != 0 || card.Attendance.Days != 4 {
		t.Fatalf("private card leaked places: %+v", card)
	}
	if s := card.Story; s == nil || s.Attendance.Days != 4 || s.Visits.Count == 0 ||
		len(s.Visits.CityList) != 0 || len(s.Visits.Route) != 0 || s.Visits.First != nil || s.Visits.Top != nil {
		t.Fatalf("private story leaked places: %+v", card.Story)
	}

	info, err := app.FindRecordById("user_info", u.Id)
	if err != nil {
		t.Fatal(err)
	}
	info.Set("visit_visibility", "public")
	if err := app.Save(info); err != nil {
		t.Fatal(err)
	}
	res = doUserRequest(t, app, http.MethodPut, "/user/recap/share", headers, `{"year":2026,"with_place":true}`)
	if again := decodeBody[recap.Share](t, res); again.ID != share.ID || !again.WithPlace {
		t.Fatalf("share update: %+v", again)
	}
	res = doUserRequest(t, app, http.MethodGet, "/recap/share/"+share.ID, nil, "")
	if cc := res.Header.Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("share cache-control %q", cc)
	}
	raw, _ := io.ReadAll(res.Body)
	if err := json.Unmarshal(raw, &card); err != nil {
		t.Fatal(err)
	}
	if !card.WithPlace || len(card.Cities) != 1 || card.Cities[0].Lat == 0 {
		t.Fatalf("public card: %+v", card)
	}
	if s := card.Story; s == nil || len(s.Visits.CityList) != 1 {
		t.Fatalf("public story missing cities: %+v", card.Story)
	}
	// Even with places, a link shows cities only: no arcade, its location,
	// a visit date or the route.
	for _, secret := range []string{a.Id, a.GetString("name"), "2026-07-20", "2026-07-21", `"top_arcade"`, `"arcade"`} {
		if secret != "" && strings.Contains(string(raw), secret) {
			t.Fatalf("share link leaked %q: %s", secret, raw)
		}
	}
	if s := card.Story; s.Visits.Top != nil || s.Visits.First != nil || s.Visits.Busiest != nil || len(s.Visits.Route) != 0 {
		t.Fatalf("public story carries arcades: %+v", s.Visits)
	}
	// Only what the shared story shows: no username, ranks, XP by domain,
	// views, own photos, community, service totals or share state.
	if s := card.Story; s.Username != "" || s.Level != (recap.Level{}) || len(s.Domains) != 0 || len(s.DataSince) != 0 ||
		s.Contributions.Views != 0 || len(s.Contributions.OwnPhotos) != 0 || s.Community != (recap.Community{}) ||
		s.Service != (recap.Service{}) || s.Share != nil || s.PassportVisibility != "" {
		t.Fatalf("public story carries owner-only data: %+v", s)
	}

	// A later private passport hides places again without touching the link.
	info.Set("visit_visibility", "private")
	if err := app.Save(info); err != nil {
		t.Fatal(err)
	}
	card = decodeBody[recap.Card](t, doUserRequest(t, app, http.MethodGet, "/recap/share/"+share.ID, nil, ""))
	if card.WithPlace || len(card.Cities) != 0 {
		t.Fatalf("places outlived the public passport: %+v", card)
	}
	// Going public again does not bring places back without a fresh choice.
	info.Set("visit_visibility", "public")
	if err := app.Save(info); err != nil {
		t.Fatal(err)
	}
	card = decodeBody[recap.Card](t, doUserRequest(t, app, http.MethodGet, "/recap/share/"+share.ID, nil, ""))
	if card.WithPlace || len(card.Cities) != 0 {
		t.Fatalf("places came back without consent: %+v", card)
	}
	if mine := decodeBody[recap.Recap](t, doUserRequest(t, app, http.MethodGet, "/user/recap?year=2026", headers, "")); mine.Share == nil || mine.Share.WithPlace {
		t.Fatalf("owner share state: %+v", mine.Share)
	}

	if res := doUserRequest(t, app, http.MethodDelete, "/user/recap/share?year=2026", headers, ""); res.StatusCode != 204 {
		t.Fatalf("delete status %d", res.StatusCode)
	}
	if res := doUserRequest(t, app, http.MethodGet, "/recap/share/"+share.ID, nil, ""); res.StatusCode != 404 {
		t.Fatalf("deleted link status %d", res.StatusCode)
	}
	if res := doUserRequest(t, app, http.MethodGet, "/user/recap?year=2025", headers, ""); res.StatusCode != 404 {
		t.Fatalf("unknown year status %d", res.StatusCode)
	}
	if res := doUserRequest(t, app, http.MethodGet, "/user/recap?year=2026", nil, ""); res.StatusCode != 401 {
		t.Fatalf("anonymous status %d", res.StatusCode)
	}
	if strings.Contains(card.Nickname, "@") {
		t.Fatalf("card must not carry an email")
	}
}

func TestRecapShareHidesHiddenFeatsAndDisappearsWithTheAccount(t *testing.T) {
	app := newRecapTestApp(t)
	if err := awards.EnsureSchema(app); err != nil {
		t.Fatal(err)
	}
	token, u := createAuthUser(t, app, true)
	headers := map[string]string{"Authorization": "Bearer " + token}
	awardsCol, err := app.FindCollectionByNameOrId(awards.CollectionUserAward)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"feat_xmas", "feat_border"} {
		r := core.NewRecord(awardsCol)
		r.Set("user", u.Id)
		r.Set("award", key)
		r.Set("tier", 1)
		r.Set("earned_at", "2026-07-02 03:00:00.000Z")
		if err := app.Save(r); err != nil {
			t.Fatal(err)
		}
	}
	r := decodeBody[recap.Recap](t, doUserRequest(t, app, http.MethodGet, "/user/recap?year=2026", headers, ""))
	hidden := 0
	for _, b := range r.Badges {
		if b.Hidden {
			hidden++
		}
	}
	if len(r.Badges) != 2 || hidden != 1 {
		t.Fatalf("owner badges: %+v", r.Badges)
	}
	share := decodeBody[recap.Share](t, doUserRequest(t, app, http.MethodPut, "/user/recap/share", headers, `{"year":2026}`))
	res := doUserRequest(t, app, http.MethodGet, "/recap/share/"+share.ID, nil, "")
	raw, _ := io.ReadAll(res.Body)
	if strings.Contains(string(raw), "xmas") || !strings.Contains(string(raw), "feat_border") {
		t.Fatalf("share card badges: %s", raw)
	}
	var shared recap.Card
	if err := json.Unmarshal(raw, &shared); err != nil || shared.Story == nil {
		t.Fatalf("share card story: %v %s", err, raw)
	}
	storyHidden := 0
	for _, b := range shared.Story.Badges {
		if b.Hidden {
			storyHidden++
			if b.Award != "" || b.Badge != nil {
				t.Fatalf("hidden badge leaked in story: %+v", b)
			}
		}
	}
	if storyHidden != 1 || shared.Story.Share != nil || shared.Story.Contributions.Views != 0 {
		t.Fatalf("share story not stripped: %+v", shared.Story)
	}

	// A ban takes the card down; so does withdrawal.
	banCol, err := app.FindCollectionByNameOrId("user_ban")
	if err != nil {
		t.Fatal(err)
	}
	ban := core.NewRecord(banCol)
	ban.Id = u.Id
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(u.Email()))))
	ban.Set("hashed_email", hex.EncodeToString(sum[:]))
	ban.Set("reason", "Synthetic moderation")
	ban.Set("until", time.Now().Add(time.Hour))
	if err := app.Save(ban); err != nil {
		t.Fatal(err)
	}
	recap.ResetForTest()
	if res := doUserRequest(t, app, http.MethodGet, "/recap/share/"+share.ID, nil, ""); res.StatusCode != 404 {
		t.Fatalf("banned card status %d", res.StatusCode)
	}
	if err := app.Delete(ban); err != nil {
		t.Fatal(err)
	}
	u.Set("withdrawn", true)
	if err := app.Save(u); err != nil {
		t.Fatal(err)
	}
	recap.ResetForTest()
	if res := doUserRequest(t, app, http.MethodGet, "/recap/share/"+share.ID, nil, ""); res.StatusCode != 404 {
		t.Fatalf("withdrawn card status %d", res.StatusCode)
	}
}

func TestRecapOpensAndClosesOnSchedule(t *testing.T) {
	app := newRecapTestApp(t)
	token, _ := createAuthUser(t, app, true)
	headers := map[string]string{"Authorization": "Bearer " + token}
	res := doUserRequest(t, app, http.MethodPut, "/user/recap/share", headers, `{"year":2026}`)
	share := decodeBody[recap.Share](t, res)
	if res.StatusCode != 200 {
		t.Fatalf("share status %d", res.StatusCode)
	}

	t.Setenv("MUSECAT_RECAP_PREVIEW", "")
	t.Cleanup(func() { recap.Now = time.Now })
	kst := time.FixedZone("KST", 9*60*60)
	at := func(day string) {
		d, _ := time.ParseInLocation("2006-01-02", day, kst)
		recap.Now = func() time.Time { return d }
		recap.ResetForTest()
	}
	status := func(method, path string, h map[string]string, body string) int {
		return doUserRequest(t, app, method, path, h, body).StatusCode
	}
	at("2026-12-21")
	if status(http.MethodGet, "/user/recap?year=2026", headers, "") != 404 || status(http.MethodGet, "/recap/share/"+share.ID, nil, "") != 404 {
		t.Fatal("recap readable before it opens")
	}
	at("2026-12-22")
	if status(http.MethodGet, "/user/recap?year=2026", headers, "") != 200 || status(http.MethodGet, "/recap/share/"+share.ID, nil, "") != 200 {
		t.Fatal("recap closed on its opening day")
	}
	at("2027-02-01")
	if status(http.MethodGet, "/user/recap?year=2026", headers, "") != 404 || status(http.MethodPut, "/user/recap/share", headers, `{"year":2026}`) != 404 {
		t.Fatal("owner recap still open after January")
	}
	if status(http.MethodGet, "/recap/share/"+share.ID, nil, "") != 200 {
		t.Fatal("share links should stay viewable after the recap closes")
	}
	if status(http.MethodDelete, "/user/recap/share?year=2026", headers, "") != 204 {
		t.Fatal("owners can always take a link down")
	}
}
