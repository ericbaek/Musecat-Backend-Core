package awards_test

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ericbaek/musecat-backend-core/service/awards"
	"github.com/ericbaek/musecat-backend-core/testutil"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/router"
)

func TestSeasonNicknameExpiry(t *testing.T) {
	app := testutil.NewTestApp(t)
	now := awards.LaunchAt
	old := awards.Now
	awards.Now = func() time.Time { return now }
	t.Cleanup(func() { awards.Now = old })
	user := newUser(t, app, nil, 400)
	col, err := app.FindCollectionByNameOrId(awards.CollectionUserAward)
	if err != nil {
		t.Fatal(err)
	}
	issue := func(kind, season string, end time.Time) string {
		rec := core.NewRecord(col)
		rec.Set("user", user.Id)
		rec.Set("award", kind)
		rec.Set("season", season)
		rec.Set("perks_until", end)
		rec.Set("earned_at", now)
		rec.Set("tier", 1)
		if err := app.Save(rec); err != nil {
			t.Fatal(err)
		}
		return rec.Id
	}
	end := time.Date(2028, 1, 1, 0, 0, 0, 0, kst)
	trophy := issue(awards.AwardSeasonSupporter, "2027-s1", end)
	founding := issue(awards.AwardFoundingSupporter, "", awards.FoundingPerksEnd)
	post := func(id string, want int) {
		t.Helper()
		response := httptest.NewRecorder()
		event := &core.RequestEvent{App: app, Auth: user, Event: router.Event{Request: httptest.NewRequest("POST", "/awards/name-badges", strings.NewReader(fmt.Sprintf(`{"picks":["%s"]}`, id))), Response: response}}
		if err := awards.SaveNameBadges(event); err != nil || response.Code != want {
			t.Fatalf("save %s at %v: %d %v %s", id, now, response.Code, err, response.Body.String())
		}
	}
	post(trophy, 200)
	now = end.Add(-time.Second)
	post(trophy, 200)
	if len(awards.StoredNameBadges(user)) != 1 {
		t.Fatal("lost active trophy")
	}
	now = end
	if len(awards.StoredNameBadges(user)) != 0 {
		t.Fatal("cached trophy still visible")
	}
	state, err := awards.LoadNameBadgeState(app, user, now)
	if err != nil || len(state.Picks) != 0 || len(state.Current) != 0 || state.Auto || len(state.Candidates) != 1 || state.Candidates[0].ID != founding {
		t.Fatalf("expired state %+v %v", state, err)
	}
	post(trophy, 400)
	post(founding, 200)
	if err := awards.SaveNamePicks(app, user, nil, now); err != nil {
		t.Fatal(err)
	}
	if got := awards.StoredNameBadges(user); len(got) != 1 || got[0].ID != founding {
		t.Fatalf("auto %+v", got)
	}
	if awards.BadgeCount(app, user.Id, now) != 2 {
		t.Fatal("lost collection entry")
	}
}

func TestCachedSecondHalfTrophyExpiresAfterNextJune(t *testing.T) {
	old := awards.Now
	t.Cleanup(func() { awards.Now = old })
	end := time.Date(2028, 7, 1, 0, 0, 0, 0, kst)
	now := end.Add(-time.Second)
	awards.Now = func() time.Time { return now }
	const raw = `[{"id":"t","kind":"season_supporter","season":"2027-s2"}]`
	if len(awards.ParseStoredNameBadges(raw)) != 1 {
		t.Fatal("expired early")
	}
	now = end
	if len(awards.ParseStoredNameBadges(raw)) != 0 {
		t.Fatal("expired trophy visible")
	}
}

func TestLegacyNicknameCollectionAndDuplicateSupporters(t *testing.T) {
	const raw = `[{"id":"f","kind":"feat"},{"id":"a","kind":"founding_supporter"},{"id":"v","kind":"veteran_supporter"},{"id":"c","kind":"country","country":"KR"}]`
	got := awards.ParseStoredNameBadges(raw)
	if len(got) != 3 || got[0].ID != "f" || got[1].ID != "a" || got[2].ID != "c" {
		t.Fatalf("legacy display %+v", got)
	}
}

func TestPermanentNicknameMedals(t *testing.T) {
	got := awards.ParseStoredNameBadges(`[{"id":"m","kind":"milestone"},{"id":"s","kind":"season","season":"2020-s1"},{"id":"f","kind":"feat"}]`)
	if len(got) != 3 || got[0].ID != "m" || got[1].ID != "s" || got[2].ID != "f" {
		t.Fatalf("cached medals %+v", got)
	}
	if err := awards.ValidatePicks(got, []string{"s", "m", "f"}); err != nil {
		t.Fatal(err)
	}
	if len(awards.ResolveNameBadges(got, []string{"s", "m", "f"}, true, awards.Now())) != 3 {
		t.Fatal("medals expired")
	}
}
