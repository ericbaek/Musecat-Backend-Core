package awards_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"
	"github.com/pocketbase/pocketbase/tools/types"

	"github.com/ericbaek/musecat-backend-core/service/awards"
	"github.com/ericbaek/musecat-backend-core/service/xp"
	"github.com/ericbaek/musecat-backend-core/testutil"
	"github.com/ericbaek/musecat-backend-core/testutil/accessfixture"
)

var kst = time.FixedZone("KST", 9*60*60)

func TestSeasonBoundariesAndLaunch(t *testing.T) {
	last := time.Date(2026, 12, 31, 23, 59, 59, 0, kst)
	first := time.Date(2027, 1, 1, 0, 0, 0, 0, kst)
	if got := awards.SeasonAt(last).ID; got != "2026-s2" {
		t.Fatalf("last second of 2026 = %s", got)
	}
	s1 := awards.SeasonAt(first)
	if s1.ID != "2027-s1" || !s1.End.Equal(time.Date(2027, 7, 1, 0, 0, 0, 0, kst)) {
		t.Fatalf("2027 S1 = %+v", s1)
	}
	if got := awards.SupporterPerksUntil(s1); !got.Equal(time.Date(2028, 1, 1, 0, 0, 0, 0, kst)) {
		t.Fatalf("S1 perks end %v, want end of S2", got)
	}
	if awards.Launched(last) || !awards.Launched(first) {
		t.Fatal("launch must flip exactly at 2027-01-01 00:00 KST")
	}
	if !awards.Open() {
		t.Fatal("the collection is open without waiting for the first season")
	}
	t.Setenv(awards.DisableEnv, "off")
	if awards.Launched(first) || awards.Open() {
		t.Fatal("kill switch must turn the system off")
	}
	if s, ok := awards.ParseSeason("2027-s2"); !ok || s.Half != 2 {
		t.Fatal("parse season")
	}
}

func TestClassifyKind(t *testing.T) {
	cases := map[string]awards.Domain{
		"xp:arcade-edit:basic:a1":          awards.DomainArchive,
		"xp:arcade-edit:hour:a1":           awards.DomainArchive,
		"xp:arcade-edit:game:a1:2027":      awards.DomainCatalog,
		"xp:arcade-edit:photo:a1":          awards.DomainPhoto,
		"xp:arcade-public:a1":              awards.DomainPioneer,
		"xp:arcade-photo:a1:atom":          awards.DomainPhoto,
		"xp:arcade-photo-submission:a1":    awards.DomainPhoto,
		"xp:flag:f1":                       awards.DomainMaintenance,
		"xp:flag-reaction-delete:r1":       awards.DomainMaintenance,
		"xp:arcade-visit:v1":               awards.DomainExplorer,
		"xp:community:post:e1":             awards.DomainCommunity,
		"xp:community-revoke:reaction:1":   awards.DomainCommunity,
		"xp:attendance:service:2027-01-01": "",
		"xp:campaign:c1":                   "",
		"xp:admin":                         "",
	}
	for kind, want := range cases {
		if got := awards.ClassifyKind(kind); got != want {
			t.Errorf("%s = %q, want %q", kind, got, want)
		}
	}
}

func TestTiersAndSupporterRule(t *testing.T) {
	c := awards.CriteriaV1
	explorer := c.Domains[5]
	if explorer.Domain != awards.DomainExplorer {
		t.Fatal("criteria order changed")
	}
	if got := explorer.TierFor(1000, 2); got != awards.TierNone {
		t.Fatalf("revisits alone must not reach bronze, got %d", got)
	}
	if got := explorer.TierFor(300, 24); got != awards.TierSilver {
		t.Fatalf("gold needs 25 distinct arcades, got %d", got)
	}
	gold := func(d awards.Domain) []awards.DomainProgress {
		return []awards.DomainProgress{{Domain: d, Tier: awards.TierGold}}
	}
	for _, d := range []awards.Domain{awards.DomainCommunity, awards.DomainExplorer, awards.DomainMaintenance} {
		if awards.QualifiesSupporter(c, gold(d)) {
			t.Fatalf("%s gold alone must not make a supporter", d)
		}
	}
	if !awards.QualifiesSupporter(c, gold(awards.DomainPhoto)) {
		t.Fatal("photo gold alone makes a supporter")
	}
	two := []awards.DomainProgress{{Domain: awards.DomainCommunity, Tier: awards.TierSilver}, {Domain: awards.DomainArchive, Tier: awards.TierSilver}}
	if !awards.QualifiesSupporter(c, two) || awards.QualifiesSupporter(c, two[:1]) {
		t.Fatal("two silvers rule")
	}
}

func newUser(t *testing.T, app *tests.TestApp, tags []string, ageDays int) *core.Record {
	t.Helper()
	col, err := app.FindCollectionByNameOrId("user")
	if err != nil {
		t.Fatal(err)
	}
	rec := core.NewRecord(col)
	n := time.Now().UnixNano()
	rec.SetEmail(fmt.Sprintf("award_%d@example.com", n))
	rec.Set("username", fmt.Sprintf("award_%d", n))
	rec.SetPassword("secret123")
	if err := app.Save(rec); err != nil {
		t.Fatal(err)
	}
	accessfixture.Grant(t, app, rec, tags...)
	created := time.Now().AddDate(0, 0, -ageDays).UTC().Format("2006-01-02 15:04:05.000Z")
	if _, err := app.DB().NewQuery("UPDATE user SET created = {:c} WHERE id = {:id}").Bind(dbx.Params{"c": created, "id": rec.Id}).Execute(); err != nil {
		t.Fatal(err)
	}
	rec, err = app.FindRecordById("user", rec.Id)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func grant(t *testing.T, app *tests.TestApp, userID, kind string, exp int) {
	t.Helper()
	if err := app.RunInTransaction(func(tx core.App) error {
		_, _, err := xp.AwardExpTx(tx, userID, kind, exp, 0)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func award(t *testing.T, app *tests.TestApp, userID, key, season string) *core.Record {
	t.Helper()
	var id string
	if err := app.DB().NewQuery("SELECT id FROM user_award WHERE user = {:u} AND award = {:a} AND season = {:s}").
		Bind(dbx.Params{"u": userID, "a": key, "s": season}).Row(&id); err != nil {
		return nil
	}
	rec, err := app.FindRecordById(awards.CollectionUserAward, id)
	if err != nil {
		return nil
	}
	return rec
}

func TestLedgerHookIssuesSeasonAwardsAndPerks(t *testing.T) {
	app := testutil.NewTestApp(t)
	t.Setenv(awards.PreviewEnv, "1")
	awards.RegisterHooks(app)
	season := awards.SeasonAt(time.Now()).ID

	user := newUser(t, app, nil, 30)
	if awards.HasSupporterPerks(app, user, time.Now()) {
		t.Fatal("new user has perks")
	}
	for i := 0; i < 6; i++ {
		grant(t, app, user.Id, fmt.Sprintf("xp:arcade-public:pub%d", i), 5)
	}
	if rec := award(t, app, user.Id, "season_pioneer", season); rec == nil || rec.GetInt("tier") != 2 || rec.GetBool("quiet") {
		t.Fatal("pioneer silver not issued by the ledger hook")
	}
	if award(t, app, user.Id, awards.AwardSeasonSupporter, season) != nil {
		t.Fatal("one silver must not make a supporter")
	}
	for i := 0; i < 23; i++ {
		grant(t, app, user.Id, fmt.Sprintf("xp:arcade-edit:basic:arc%d", i), 2)
	}
	sup := award(t, app, user.Id, awards.AwardSeasonSupporter, season)
	if sup == nil {
		t.Fatal("two silvers must issue the season supporter award")
	}
	perks := awards.Perks(app, user, time.Now())
	s, _ := awards.ParseSeason(season)
	if !perks.Active || perks.Until == nil || !perks.Until.Equal(awards.SupporterPerksUntil(s)) {
		t.Fatalf("perks = %+v", perks)
	}

	// Revocation ends perks and evaluation never re-issues the award.
	sup.Set("revoked_at", time.Now())
	if err := app.Save(sup); err != nil {
		t.Fatal(err)
	}
	if awards.HasSupporterPerks(app, user, time.Now()) {
		t.Fatal("revoked award still grants perks")
	}
	grant(t, app, user.Id, "xp:arcade-public:pub-extra", 5)
	if again := award(t, app, user.Id, awards.AwardSeasonSupporter, season); again == nil || again.GetDateTime("revoked_at").IsZero() {
		t.Fatal("revoked award was re-issued")
	}
}

func TestLifetimeMilestoneUpgradesInPlace(t *testing.T) {
	app := testutil.NewTestApp(t)
	t.Setenv(awards.PreviewEnv, "1")
	awards.RegisterHooks(app)
	user := newUser(t, app, nil, 30)
	for i := 0; i < 12; i++ {
		grant(t, app, user.Id, fmt.Sprintf("xp:arcade-public:m%d", i), 5)
	}
	rec := award(t, app, user.Id, "milestone_pioneer", "")
	if rec == nil || rec.GetInt("tier") != 1 {
		t.Fatal("10 published arcades reach the first pioneer milestone")
	}
	if _, err := awards.Evaluate(app, user.Id, time.Now(), true); err != nil {
		t.Fatal("re-evaluating a lifetime award must update, not duplicate:", err)
	}
	if n, err := app.CountRecords(awards.CollectionUserAward, dbx.HashExp{"user": user.Id, "award": "milestone_pioneer"}); err != nil || n != 1 {
		t.Fatal("milestone rows", n, err)
	}
}

func TestNewAccountsWaitForSupporter(t *testing.T) {
	app := testutil.NewTestApp(t)
	t.Setenv(awards.PreviewEnv, "1")
	user := newUser(t, app, nil, 3)
	for i := 0; i < 15; i++ {
		grant(t, app, user.Id, fmt.Sprintf("xp:arcade-public:new%d", i), 5)
	}
	changes, err := awards.Evaluate(app, user.Id, time.Now(), false)
	if err != nil {
		t.Fatal(err)
	}
	season := awards.SeasonAt(time.Now()).ID
	if award(t, app, user.Id, "season_pioneer", season) == nil || award(t, app, user.Id, awards.AwardSeasonSupporter, season) != nil {
		t.Fatalf("young account: domain award yes, supporter no; changes %+v", changes)
	}
}

func TestPerksBeforeAndAfterLaunch(t *testing.T) {
	app := testutil.NewTestApp(t)
	founder := newUser(t, app, []string{"founding_supporter"}, 400)
	before := time.Date(2026, 12, 31, 12, 0, 0, 0, kst)
	if !awards.HasSupporterPerks(app, founder, before) {
		t.Fatal("founding badge grants perks before launch")
	}
	if !awards.HasSupporterPerks(app, founder, time.Date(2027, 6, 30, 23, 0, 0, 0, kst)) {
		t.Fatal("founding perks continue through 2027 S1")
	}
	if awards.HasSupporterPerks(app, founder, time.Date(2027, 7, 1, 0, 0, 0, 0, kst)) {
		t.Fatal("founding perks end with 2027 S1")
	}
	if err := awards.EnsureFoundingAwardTx(app, founder.Id, awards.SourceAuto); err != nil {
		t.Fatal(err)
	}
	if award(t, app, founder.Id, awards.AwardFoundingSupporter, "") == nil || accessfixture.ActiveRows(t, app, founder, "user_award") != 1 {
		t.Fatal("expected one permanent founding badge")
	}
}

func TestVeteranIsInviteOnly(t *testing.T) {
	app := testutil.NewTestApp(t)
	t.Setenv(awards.PreviewEnv, "1")
	awards.RegisterHooks(app)

	user := newUser(t, app, []string{"founding_supporter"}, 400)
	staff := newUser(t, app, nil, 400)
	for i := 0; i < 40; i++ {
		grant(t, app, user.Id, fmt.Sprintf("xp:arcade-public:vet%d", i), 5000)
	}
	if award(t, app, user.Id, awards.AwardVeteranSupporter, "") != nil {
		t.Fatal("veteran must never be issued automatically")
	}

	rec, err := awards.GrantVeteran(app, user.Id, staff.Id, "long-time contributor")
	if err != nil {
		t.Fatal(err)
	}
	if rec.GetString("source") != awards.SourceManual {
		t.Fatalf("source = %q", rec.GetString("source"))
	}
	if perks := awards.Perks(app, user, time.Now()); !perks.Active || perks.Until != nil {
		t.Fatalf("veteran perks = %+v", perks)
	}
	if _, err := awards.GrantVeteran(app, user.Id, staff.Id, "again"); !errors.Is(err, awards.ErrAlreadyVeteran) {
		t.Fatalf("second grant err = %v", err)
	}

	rec.Set("revoked_at", time.Now())
	if err := app.Save(rec); err != nil {
		t.Fatal(err)
	}
	if _, err := awards.GrantVeteran(app, user.Id, staff.Id, "re-invited"); err != nil {
		t.Fatalf("re-grant after revoke: %v", err)
	}
	if _, err := awards.GrantVeteran(app, "missing", staff.Id, "x"); !errors.Is(err, awards.ErrUserNotFound) {
		t.Fatalf("missing user err = %v", err)
	}
}

func nameBadges(t *testing.T, app *tests.TestApp, userID string) []awards.NameBadge {
	t.Helper()
	user, err := app.FindRecordById("user", userID)
	if err != nil {
		t.Fatal(err)
	}
	var out []awards.NameBadge
	if err := user.UnmarshalJSONField(awards.FieldNameBadges, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func badgeKinds(list []awards.NameBadge) []string {
	out := make([]string, len(list))
	for i, b := range list {
		out[i] = b.Kind
		if b.Metal != "" {
			out[i] += ":" + b.Domain + ":" + b.Metal
		}
	}
	return out
}

func TestNameBadges(t *testing.T) {
	app := testutil.NewTestApp(t)
	t.Setenv(awards.PreviewEnv, "1")
	awards.RegisterHooks(app)
	now := time.Now()

	// Automatic: founding sprout until a season trophy with live perks.
	fan := newUser(t, app, []string{"founding_supporter"}, 400)
	if err := awards.RefreshNameBadges(app, fan.Id, now); err != nil {
		t.Fatal(err)
	}
	if got := badgeKinds(nameBadges(t, app, fan.Id)); fmt.Sprint(got) != "[founding_supporter]" {
		t.Fatalf("auto founding = %v", got)
	}
	for i := 0; i < 40; i++ {
		grant(t, app, fan.Id, fmt.Sprintf("xp:arcade-edit:nb%d", i), 5)
	}
	if award(t, app, fan.Id, awards.AwardSeasonSupporter, awards.SeasonAt(now).ID) == nil {
		t.Fatal("trophy not issued")
	}
	got := badgeKinds(nameBadges(t, app, fan.Id))
	if len(got) != 1 || got[0] != "season_supporter:archive:gold" {
		t.Fatalf("auto trophy = %v", got)
	}
	// Founding, the archive gold medal, the season trophy and the first edit.
	if n := awards.BadgeCount(app, fan.Id, now); n != 4 {
		t.Fatalf("BadgeCount = %d, want 4", n)
	}

	// Medals stay wearable independently of supporter perks.
	user, _ := app.FindRecordById("user", fan.Id)
	state, err := awards.LoadNameBadgeState(app, user, now)
	if err != nil || !state.Auto {
		t.Fatalf("state = %+v, %v", state, err)
	}
	medal := award(t, app, fan.Id, "season_archive", awards.SeasonAt(now).ID).Id
	var trophy, founding, feat string
	for _, b := range state.Candidates {
		switch b.Kind {
		case awards.BadgeSeasonSup:
			trophy = b.ID
		case awards.BadgeFeat:
			feat = b.ID
		case awards.BadgeFounding:
			founding = b.ID
		}
	}
	if err := awards.SaveNamePicks(app, user, []string{medal, feat}, now); err != nil {
		t.Fatalf("medal and feat: %v", err)
	}
	if got := nameBadges(t, app, fan.Id); len(got) != 2 || got[1].ID != feat {
		t.Fatalf("manual feat missing: %+v", got)
	}
	if err := awards.SaveNamePicks(app, user, nil, now); err != nil {
		t.Fatal(err)
	}
	if got := nameBadges(t, app, fan.Id); len(got) != 1 || got[0].ID != trophy {
		t.Fatalf("auto reset selected a manual badge: %+v", got)
	}
	if err := awards.SaveNamePicks(app, user, []string{trophy, founding}, now); !errors.Is(err, awards.ErrTooManyNameBadges) {
		t.Fatalf("two supporters: %v", err)
	}
	if err := awards.SaveNamePicks(app, user, []string{medal, founding}, now); err != nil {
		t.Fatal(err)
	}
	if got := badgeKinds(nameBadges(t, app, fan.Id)); fmt.Sprint(got) != "[season:archive:gold founding_supporter]" {
		t.Fatalf("picked = %v", got)
	}
	if err := awards.SaveNamePicks(app, user, []string{"someone-elses"}, now); !errors.Is(err, awards.ErrUnknownNameBadge) {
		t.Fatalf("foreign pick err = %v", err)
	}
	if err := awards.SaveNamePicks(app, user, []string{medal, founding, medal, founding}, now); !errors.Is(err, awards.ErrTooManyNameBadges) {
		t.Fatalf("too many err = %v", err)
	}
	if err := awards.SaveNamePicks(app, user, []string{}, now); err != nil {
		t.Fatal(err)
	}
	if got := nameBadges(t, app, fan.Id); len(got) != 0 {
		t.Fatalf("empty picks = %v", got)
	}

	// Staff is pinned first and leaves two picks.
	team := newUser(t, app, []string{"admin", "founding_supporter"}, 400)
	team, _ = app.FindRecordById("user", team.Id)
	if _, err := app.DB().NewQuery("INSERT INTO arcade (id) VALUES ('badgearcade0001')").Execute(); err != nil {
		t.Fatal(err)
	}
	accessfixture.Own(t, app, team, "badgearcade0001")
	got = badgeKinds(nameBadges(t, app, team.Id))
	if fmt.Sprint(got) != "[staff founding_supporter arcade_owner]" {
		t.Fatalf("staff auto = %v", got)
	}
	team, _ = app.FindRecordById("user", team.Id)
	if err := awards.SaveNamePicks(app, team, []string{"role:staff"}, now); !errors.Is(err, awards.ErrUnknownNameBadge) {
		t.Fatalf("pinned pick err = %v", err)
	}
}

// Name badges open before the first season; only the kill switch hides them.
func TestNameBadgesBeforeFirstSeason(t *testing.T) {
	app := testutil.NewTestApp(t)
	awards.Now = func() time.Time { return awards.LaunchAt.Add(-time.Hour) }
	t.Cleanup(func() { awards.Now = time.Now })
	user := newUser(t, app, []string{"moderator"}, 400)
	if err := awards.RefreshNameBadges(app, user.Id, awards.Now()); err != nil {
		t.Fatal(err)
	}
	if got := badgeKinds(nameBadges(t, app, user.Id)); fmt.Sprint(got) != "[staff]" {
		t.Fatalf("before the first season = %v", got)
	}
	t.Setenv(awards.DisableEnv, "off")
	if err := awards.RefreshNameBadges(app, user.Id, awards.Now()); err != nil {
		t.Fatal(err)
	}
	if got := nameBadges(t, app, user.Id); len(got) != 0 {
		t.Fatalf("while disabled = %v", got)
	}
}

// The first start after deploy fills the collection from past records once,
// a few weeks before the first season; seasons themselves wait.
func TestOpenPass(t *testing.T) {
	app := testutil.NewTestApp(t)
	awards.RegisterHooks(app)
	awards.Now = func() time.Time { return awards.LaunchAt.Add(-14 * 24 * time.Hour) }
	t.Cleanup(func() { awards.Now = time.Now })

	fan := newUser(t, app, []string{"founding_supporter"}, 400)
	openJob := func() func() {
		for _, j := range app.Cron().Jobs() {
			if j.Id() == awards.OpenCronJobID {
				return j.Run
			}
		}
		return nil
	}
	awards.RegisterReconcileCron(app)
	run := openJob()
	if run == nil {
		t.Fatal("open pass not registered on the first start")
	}
	// The XP hook issues a lifetime award in the first minute: the pass
	// must still run.
	other := newUser(t, app, nil, 400)
	if _, err := app.DB().NewQuery("INSERT INTO " + awards.CollectionUserAward +
		" (id, user, award, season, tier, created) VALUES ('openpasshook001', {:u}, 'feat_night_owl', '', 1, {:c})").
		Bind(dbx.Params{"u": other.Id, "c": types.NowDateTime().Add(time.Second).String()}).Execute(); err != nil {
		t.Fatal(err)
	}
	run()
	if openJob() != nil {
		t.Fatal("open pass still registered after it ran")
	}
	if got := badgeKinds(nameBadges(t, app, fan.Id)); fmt.Sprint(got) != "[founding_supporter]" {
		t.Fatalf("badges after the open pass = %v", got)
	}
	// Activity before the first season earns no season medal.
	grant(t, app, fan.Id, "arcade_visit_new", 5000)
	if !awards.HasSupporterPerks(app, fan, awards.Now()) {
		t.Fatal("founding perks hold until the first season")
	}
	for _, rec := range listAwardsOf(t, app, fan.Id) {
		if strings.HasPrefix(rec, "season_") {
			t.Fatalf("season award %s issued before the first season", rec)
		}
	}

	// A filled collection does not run the pass again on later starts.
	if _, err := app.DB().NewQuery("INSERT INTO " + awards.CollectionUserAward +
		" (id, user, award, season, tier) VALUES ('openpassfeat001', {:u}, 'feat_first_step', '', 1)").
		Bind(dbx.Params{"u": fan.Id}).Execute(); err != nil {
		t.Fatal(err)
	}
	if !awards.FilledBefore(app, types.NowDateTime().Add(time.Hour)) {
		t.Fatal("a feat award fills the collection")
	}
	late := newUser(t, app, nil, 400)
	if _, err := app.DB().NewQuery("INSERT INTO staff_role (id,user,role) VALUES ('lateassign00001',{:id},'designer')").Bind(dbx.Params{"id": late.Id}).Execute(); err != nil {
		t.Fatal(err)
	}
	awards.RegisterReconcileCron(app)
	openJob()()
	if len(nameBadges(t, app, late.Id)) != 0 {
		t.Fatal("open pass ran again on a filled collection")
	}
}

func listAwardsOf(t *testing.T, app *tests.TestApp, userID string) []string {
	t.Helper()
	var keys []string
	if err := app.DB().NewQuery("SELECT award FROM " + awards.CollectionUserAward + " WHERE user = {:u}").
		Bind(dbx.Params{"u": userID}).Column(&keys); err != nil {
		t.Fatal(err)
	}
	return keys
}

func TestCountryNameBadges(t *testing.T) {
	app := testutil.NewTestApp(t)
	t.Setenv(awards.PreviewEnv, "1")
	awards.RegisterHooks(app)
	countries := []string{"KR", "JP"}
	awards.Configure(awards.Options{Countries: func(core.App, *core.Record) []string { return countries }})
	t.Cleanup(func() { awards.Configure(awards.Options{}) })
	now := time.Now()

	fan := newUser(t, app, []string{"founding_supporter"}, 400)
	if err := awards.RefreshNameBadges(app, fan.Id, now); err != nil {
		t.Fatal(err)
	}
	// Automatic: the primary country, then the supporter badge.
	got := nameBadges(t, app, fan.Id)
	if fmt.Sprint(badgeKinds(got)) != "[country founding_supporter]" || got[0].Country != "KR" || got[0].ID != "country:KR" {
		t.Fatalf("auto = %+v", got)
	}

	// Picks mix countries and badges in any order.
	user, _ := app.FindRecordById("user", fan.Id)
	state, err := awards.LoadNameBadgeState(app, user, now)
	if err != nil {
		t.Fatal(err)
	}
	var founding string
	for _, b := range state.Candidates {
		if b.Kind == awards.BadgeFounding {
			founding = b.ID
		}
	}
	if err := awards.SaveNamePicks(app, user, []string{founding, "country:JP", "country:KR"}, now); err != nil {
		t.Fatal(err)
	}
	got = nameBadges(t, app, fan.Id)
	if len(got) != 3 || got[0].Kind != awards.BadgeFounding || got[1].Country != "JP" || got[2].Country != "KR" {
		t.Fatalf("picked = %+v", got)
	}

	// A country no longer shown drops out; one never claimed is refused.
	countries = []string{"KR"}
	if err := awards.RefreshNameBadges(app, fan.Id, now); err != nil {
		t.Fatal(err)
	}
	if got := nameBadges(t, app, fan.Id); len(got) != 2 || got[1].Country != "KR" {
		t.Fatalf("after removing JP = %+v", got)
	}
	user, _ = app.FindRecordById("user", fan.Id)
	if err := awards.SaveNamePicks(app, user, []string{"country:US"}, now); err != awards.ErrUnknownNameBadge {
		t.Fatalf("unclaimed country err = %v", err)
	}
	if n := awards.BadgeCount(app, fan.Id, now); n != 1 {
		t.Fatalf("BadgeCount counts countries: %d", n)
	}
}

func TestFeats(t *testing.T) {
	app := testutil.NewTestApp(t)
	user := newUser(t, app, nil, 400)
	other := newUser(t, app, nil, 400)
	exec := func(q string, p dbx.Params) {
		t.Helper()
		if _, err := app.DB().NewQuery(q).Bind(p).Execute(); err != nil {
			t.Fatal(err)
		}
	}
	arcade := func(id, country, tz string, closed bool) {
		exec("INSERT INTO arcade (id, country, timezone, closed) VALUES ({:id}, {:c}, {:tz}, {:closed})",
			dbx.Params{"id": id, "c": country, "tz": tz, "closed": closed})
	}
	n := 0
	visit := func(u, a, at string) {
		n++
		exec("INSERT INTO arcade_visit (id, user, arcade, visit_day, visited_at) VALUES ({:id}, {:u}, {:a}, {:d}, {:at})",
			dbx.Params{"id": fmt.Sprintf("featvisit%06d", n), "u": u, "a": a, "d": at[:10], "at": at})
	}
	arcade("featarcadeseoul", "KR", "Asia/Seoul", false)
	arcade("featarcadebusan", "KR", "Asia/Seoul", false)
	arcade("featarcadetokyo", "JP", "Asia/Tokyo", false)
	arcade("featarcadeshut1", "KR", "", true)

	// 11:00 KST, before anyone else: a first step, not a night owl.
	visit(user.Id, "featarcadeseoul", "2026-03-01 02:00:00.000Z")
	visit(other.Id, "featarcadeseoul", "2026-03-02 02:00:00.000Z")
	for _, f := range []string{"night_owl", "border", "triple", "countdown", "last_witness", "regular"} {
		if _, err := awards.Evaluate(app, user.Id, awards.LaunchAt, false); err != nil {
			t.Fatal(err)
		}
		if award(t, app, user.Id, "feat_"+f, "") != nil {
			t.Fatalf("feat_%s issued too early", f)
		}
	}
	if award(t, app, user.Id, "feat_first_step", "") == nil {
		t.Fatal("first verified visitor earns first_step")
	}

	visit(user.Id, "featarcadebusan", "2026-03-05 17:30:00.000Z") // 02:30 KST
	visit(user.Id, "featarcadetokyo", "2026-03-06 03:00:00.000Z")
	visit(user.Id, "featarcadeseoul", "2026-03-06 05:00:00.000Z")
	visit(user.Id, "featarcadebusan", "2026-03-06 07:00:00.000Z")
	visit(user.Id, "featarcadeshut1", "2026-04-01 05:00:00.000Z")
	visit(other.Id, "featarcadeshut1", "2026-04-20 05:00:00.000Z")
	visit(user.Id, "featarcadeseoul", "2026-12-31 14:30:00.000Z") // 23:30 KST
	changes, err := awards.Evaluate(app, user.Id, awards.LaunchAt, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"night_owl", "border", "triple", "countdown", "last_witness"} {
		if award(t, app, user.Id, "feat_"+f, "") == nil {
			t.Fatalf("feat_%s not issued; changes %v", f, changes)
		}
	}
	if award(t, app, user.Id, "feat_regular", "") != nil {
		t.Fatal("regular needs 20 days at one arcade")
	}
	if award(t, app, other.Id, "feat_first_step", "") != nil {
		t.Fatal("second visitor is not a first step")
	}
	// first_step is hidden and tiered: its earned badge must not tell the steps.
	earned, err := awards.EarnedBetween(app, user.Id, time.Time{}, time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, v := range earned {
		b := v.Badge
		if b.Kind == awards.BadgeFeat && b.Domain == "first_step" {
			found = true
			if b.Step != 1 || b.Metal != "bronze" {
				t.Fatalf("earned hidden feat badge must name its step: %+v", b)
			}
		}
	}
	if !found {
		t.Fatal("missing first step")
	}
	// Only hidden feats someone holds are discovered.
	got := strings.Join(awards.DiscoveredFeats(app), ",")
	if got != "feat_countdown,feat_first_step,feat_last_witness" {
		t.Fatalf("discovered = %q", got)
	}
}

// A ledger row from the last second of a season still earns that season's
// awards when it is evaluated in the first days of the next one.
func TestClosingSeasonGrace(t *testing.T) {
	app := testutil.NewTestApp(t)
	kst := time.FixedZone("KST", 9*60*60)
	lastSecond := time.Date(2027, time.June, 30, 23, 59, 59, 0, kst)
	closing := awards.SeasonAt(lastSecond)
	late := func(userID string) {
		for i := 0; i < 6; i++ {
			grant(t, app, userID, fmt.Sprintf("xp:arcade-public:grace-%s-%d", userID, i), 5)
		}
		if _, err := app.DB().NewQuery("UPDATE user_level_log SET created = {:c} WHERE user = {:u}").
			Bind(dbx.Params{"c": lastSecond.UTC().Format("2006-01-02 15:04:05.000Z"), "u": userID}).Execute(); err != nil {
			t.Fatal(err)
		}
	}

	inGrace := newUser(t, app, nil, 400)
	late(inGrace.Id)
	if _, err := awards.Evaluate(app, inGrace.Id, closing.End.Add(36*time.Hour), true); err != nil {
		t.Fatal(err)
	}
	if rec := award(t, app, inGrace.Id, "season_pioneer", closing.ID); rec == nil || rec.GetInt("tier") != 2 {
		t.Fatal("closing season medal not issued during the grace days")
	}

	tooLate := newUser(t, app, nil, 400)
	late(tooLate.Id)
	if _, err := awards.Evaluate(app, tooLate.Id, closing.End.Add(awards.SeasonGrace+time.Hour), true); err != nil {
		t.Fatal(err)
	}
	if award(t, app, tooLate.Id, "season_pioneer", closing.ID) != nil {
		t.Fatal("a season closed past the grace days must stay closed")
	}
}

func TestTieredAndCalendarFeats(t *testing.T) {
	app := testutil.NewTestApp(t)
	user := newUser(t, app, nil, 400)
	exec := func(q string, p dbx.Params) {
		t.Helper()
		if _, err := app.DB().NewQuery(q).Bind(p).Execute(); err != nil {
			t.Fatal(err)
		}
	}
	arcade := func(id, country, lat, lon string) {
		exec("INSERT INTO arcade_basic (id, arcade, location) VALUES ({:b}, {:id}, {:loc})",
			dbx.Params{"b": "b" + id[1:], "id": id, "loc": `{"lat":` + lat + `,"lon":` + lon + `}`})
		exec("INSERT INTO arcade (id, country, timezone, basic, public) VALUES ({:id}, {:c}, 'Asia/Seoul', {:b}, 1)",
			dbx.Params{"id": id, "c": country, "b": "b" + id[1:]})
	}
	n := 0
	visit := func(a, at string) {
		n++
		exec("INSERT INTO arcade_visit (id, user, arcade, visit_day, visited_at) VALUES ({:id}, {:u}, {:a}, {:d}, {:at})",
			dbx.Params{"id": fmt.Sprintf("tiervisit%06d", n), "u": user.Id, "a": a, "d": at[:10], "at": at})
	}
	arcade("aseoul000000001", "KR", "37.5", "127.0")
	arcade("atokyo000000001", "JP", "35.7", "139.7")
	arcade("ataipei00000001", "TW", "25.0", "121.5")

	// Home in Seoul; a Friday the 13th (KST) in Tokyo, 1,150 km away.
	visit("aseoul000000001", "2026-03-02 03:00:00.000Z")
	visit("aseoul000000001", "2026-03-03 03:00:00.000Z")
	visit("atokyo000000001", "2026-03-13 03:00:00.000Z")
	if _, err := awards.Evaluate(app, user.Id, awards.LaunchAt, false); err != nil {
		t.Fatal(err)
	}
	tier := func(f string) int {
		t.Helper()
		if rec := award(t, app, user.Id, "feat_"+f, ""); rec != nil {
			return rec.GetInt("tier")
		}
		return 0
	}
	if tier("border") != 1 || tier("friday13") != 1 || tier("expedition") != 3 {
		t.Fatalf("border %d friday13 %d expedition %d", tier("border"), tier("friday13"), tier("expedition"))
	}
	if tier("xmas") != 0 {
		t.Fatal("no Christmas visit yet")
	}

	// A third country raises the same badge to silver; Christmas Eve in Taipei.
	visit("ataipei00000001", "2026-12-24 03:00:00.000Z")
	if _, err := awards.Evaluate(app, user.Id, awards.LaunchAt, false); err != nil {
		t.Fatal(err)
	}
	if tier("border") != 2 || tier("xmas") != 1 {
		t.Fatalf("border %d xmas %d", tier("border"), tier("xmas"))
	}
	earned, err := awards.EarnedBetween(app, user.Id, time.Time{}, time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, v := range earned {
		b := v.Badge
		if b.Kind == awards.BadgeFeat && b.Domain == "border" {
			found = b.Metal == "silver" && b.Step == 3
		}
	}
	if !found {
		t.Fatalf("border badge should be silver at 3 countries: %+v", earned)
	}

	raw, err := json.Marshal(awards.Feats)
	if err != nil {
		t.Fatal(err)
	}
	var list []map[string]any
	_ = json.Unmarshal(raw, &list)
	for _, f := range list {
		if f["hidden"] == true && f["steps"] != nil {
			t.Fatalf("hidden feat %v leaks its steps", f["key"])
		}
		if f["key"] == "feat_border" && fmt.Sprint(f["steps"]) != "[2 3 5]" {
			t.Fatalf("border steps = %v", f["steps"])
		}
	}
}

// The first pass leaves what past records earned unseen, for the level page's
// "new badges" sheet; the daily pass stays quiet.
func TestFirstReconcileIsNotQuiet(t *testing.T) {
	app := testutil.NewTestApp(t)
	early := newUser(t, app, nil, 30)
	later := newUser(t, app, nil, 30)
	now := awards.LaunchAt.Add(-14 * 24 * time.Hour)
	for i := 0; i < 12; i++ {
		grant(t, app, early.Id, fmt.Sprintf("xp:arcade-public:e%d", i), 5)
	}
	if _, err := awards.ReconcileAll(app, now, false); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 12; i++ {
		grant(t, app, later.Id, fmt.Sprintf("xp:arcade-public:l%d", i), 5)
	}
	if _, err := awards.ReconcileAll(app, now, true); err != nil {
		t.Fatal(err)
	}
	if rec := award(t, app, early.Id, "milestone_pioneer", ""); rec == nil || !rec.GetDateTime("seen_at").IsZero() || rec.GetBool("quiet") {
		t.Fatal("first pass award must wait unseen")
	}
	if rec := award(t, app, later.Id, "milestone_pioneer", ""); rec == nil || rec.GetDateTime("seen_at").IsZero() {
		t.Fatal("daily pass award must be marked seen")
	}
}

func TestDeveloperBadgeIsStaffGranted(t *testing.T) {
	app := testutil.NewTestApp(t)
	t.Setenv(awards.PreviewEnv, "1")
	awards.RegisterHooks(app)
	dev := newUser(t, app, nil, 400)
	staff := newUser(t, app, nil, 400)

	rec, err := awards.GrantManual(app, dev.GetString("username"), awards.AwardDeveloper, staff.Id, "Musecat API partner")
	if err != nil {
		t.Fatal(err)
	}
	if rec.GetDateTime("seen_at").IsZero() {
		t.Fatal("developer badge must not wait for an unlock stage")
	}
	if got := badgeKinds(nameBadges(t, app, dev.Id)); !slices.Contains(got, awards.BadgeDeveloper) {
		t.Fatalf("badges = %v, want developer", got)
	}
	if got := badgeKinds(nameBadges(t, app, dev.Id)); slices.Contains(got, awards.BadgeStaff) {
		t.Fatalf("developer badge must not make a team member: %v", got)
	}
	if perks := awards.Perks(app, dev, time.Now()); perks.Active {
		t.Fatalf("developer badge must grant no supporter perks: %+v", perks)
	}
	if _, err := awards.GrantManual(app, dev.Id, awards.AwardDeveloper, staff.Id, "again"); !errors.Is(err, awards.ErrAlreadyGranted) {
		t.Fatalf("second grant err = %v", err)
	}

	rec.Set("revoked_at", time.Now())
	if err := app.Save(rec); err != nil {
		t.Fatal(err)
	}
	if got := badgeKinds(nameBadges(t, app, dev.Id)); slices.Contains(got, awards.BadgeDeveloper) {
		t.Fatalf("revoked developer badge still shown: %v", got)
	}
	if _, err := awards.GrantManual(app, dev.Id, awards.AwardSeasonSupporter, staff.Id, "x"); !errors.Is(err, awards.ErrNotGrantable) {
		t.Fatalf("season supporter grant err = %v", err)
	}
}

func TestFirstStepFeats(t *testing.T) {
	app := testutil.NewTestApp(t)
	newcomer := newUser(t, app, nil, 2)
	veteran := newUser(t, app, nil, 400)
	evaluate := func(userID string) {
		t.Helper()
		if _, err := awards.Evaluate(app, userID, awards.LaunchAt, false); err != nil {
			t.Fatal(err)
		}
	}
	firsts := []string{"first_record", "first_pioneer", "first_report", "first_mission", "first_post", "first_week"}
	evaluate(newcomer.Id)
	for _, f := range firsts {
		if award(t, app, newcomer.Id, "feat_"+f, "") != nil {
			t.Fatalf("feat_%s issued with no activity", f)
		}
	}

	// A reaction to someone else's report is not a report of one's own.
	grant(t, app, newcomer.Id, "xp:flag-reaction:flagothers001", 1)
	grant(t, app, newcomer.Id, "xp:community:reaction:like001", 1)
	evaluate(newcomer.Id)
	if award(t, app, newcomer.Id, "feat_first_report", "") != nil || award(t, app, newcomer.Id, "feat_first_post", "") != nil {
		t.Fatal("reactions must not count as a first report or post")
	}

	grant(t, app, newcomer.Id, "xp:arcade-edit:game:firstarcade01:batch1", 2)
	grant(t, app, newcomer.Id, "xp:arcade-public:firstarcade02", 5)
	evaluate(newcomer.Id)
	if award(t, app, newcomer.Id, "feat_first_record", "") == nil || award(t, app, newcomer.Id, "feat_first_pioneer", "") == nil {
		t.Fatal("first edit and first public arcade earn their badges")
	}
	if award(t, app, newcomer.Id, "feat_first_week", "") != nil {
		t.Fatal("first_week needs three different first steps")
	}
	grant(t, app, newcomer.Id, "xp:flag:firstflag001", 3)
	grant(t, app, newcomer.Id, "xp:campaign:firstcampaign:check001", 2)
	grant(t, app, newcomer.Id, "xp:community:post:post001", 2)
	evaluate(newcomer.Id)
	for _, f := range firsts {
		if award(t, app, newcomer.Id, "feat_"+f, "") == nil {
			t.Fatalf("feat_%s not issued", f)
		}
	}

	// The same three steps long after signing up are not a first week.
	grant(t, app, veteran.Id, "xp:arcade-edit:basic:firstarcade01:batch2", 2)
	grant(t, app, veteran.Id, "xp:flag:firstflag002", 3)
	grant(t, app, veteran.Id, "xp:community:post:post002", 2)
	evaluate(veteran.Id)
	if award(t, app, veteran.Id, "feat_first_record", "") == nil {
		t.Fatal("a first edit counts at any time")
	}
	if award(t, app, veteran.Id, "feat_first_week", "") != nil {
		t.Fatal("first_week only counts the first seven days")
	}
}

func TestPosterFeat(t *testing.T) {
	app := testutil.NewTestApp(t)
	user := newUser(t, app, nil, 2)
	for _, a := range []struct {
		id             string
		public, closed bool
	}{{"posterarcade01", true, false}, {"posterhidden01", false, false}, {"posterclosed01", true, true}} {
		if _, err := app.DB().NewQuery("INSERT INTO arcade (id, public, closed) VALUES ({:id}, {:p}, {:c})").
			Bind(dbx.Params{"id": a.id, "p": a.public, "c": a.closed}).Execute(); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"posterhidden01", "posterclosed01", "missing"} {
		if _, err := awards.ClaimPoster(app, user.Id, id, awards.LaunchAt); err == nil {
			t.Fatalf("claim from %s must fail", id)
		}
	}
	if award(t, app, user.Id, awards.FeatPoster, "") != nil {
		t.Fatal("poster feat issued without a public arcade")
	}
	if issued, err := awards.ClaimPoster(app, user.Id, "posterarcade01", awards.LaunchAt); err != nil || !issued {
		t.Fatalf("first claim: issued=%v err=%v", issued, err)
	}
	if issued, err := awards.ClaimPoster(app, user.Id, "posterarcade01", awards.LaunchAt); err != nil || issued {
		t.Fatalf("second claim must be a no-op: issued=%v err=%v", issued, err)
	}
	if _, err := awards.Evaluate(app, user.Id, awards.LaunchAt, false); err != nil {
		t.Fatal(err)
	}
	if rec := award(t, app, user.Id, awards.FeatPoster, ""); rec == nil || rec.GetInt("tier") != 1 {
		t.Fatal("poster feat must survive evaluation")
	}
}

func TestBreakdownSeriesFeats(t *testing.T) {
	app := testutil.NewTestApp(t)
	reporter := newUser(t, app, nil, 400)
	reactor := newUser(t, app, nil, 400)
	bystander := newUser(t, app, nil, 400)
	exec := func(q string, p dbx.Params) {
		t.Helper()
		if _, err := app.DB().NewQuery(q).Bind(p).Execute(); err != nil {
			t.Fatal(err)
		}
	}
	for id, en := range map[string]string{"seriessdvx0001": "Sound Voltex Valkyrie", "seriesmaimai01": "maimai DX", "seriestaiko001": "Taiko no Tatsujin"} {
		exec("INSERT INTO game_series (id, en) VALUES ({:id}, {:en})", dbx.Params{"id": id, "en": en})
		exec("INSERT INTO arcade_game_id (id, arcade, series) VALUES ({:id}, 'flagarcade0001', {:s})", dbx.Params{"id": "g" + id[:14], "s": id})
	}
	flag := func(id, user, series string) {
		exec("INSERT INTO arcade_flag (id, arcade, createdBy, game_id) VALUES ({:id}, 'flagarcade0001', {:u}, {:g})",
			dbx.Params{"id": id, "u": user, "g": "g" + series[:14]})
	}
	flag("flagsdvx000001", reporter.Id, "seriessdvx0001")
	flag("flagtaiko00001", bystander.Id, "seriestaiko001")
	flag("flagmaimai0001", bystander.Id, "seriesmaimai01")
	exec("INSERT INTO arcade_flag_reaction (id, flag, createdBy, reaction) VALUES ('reactmaimai001', 'flagmaimai0001', {:u}, 'issue_persist')",
		dbx.Params{"u": reactor.Id})

	for _, u := range []string{reporter.Id, reactor.Id, bystander.Id} {
		if _, err := awards.Evaluate(app, u, awards.LaunchAt, false); err != nil {
			t.Fatal(err)
		}
	}
	has := func(user, feat string) bool { return award(t, app, user, "feat_"+feat, "") != nil }
	if !has(reporter.Id, "sdvx_knob") || has(reporter.Id, "maimai_washer") {
		t.Fatal("a SOUND VOLTEX report earns only the knob")
	}
	if !has(reactor.Id, "maimai_washer") || has(reactor.Id, "sdvx_knob") {
		t.Fatal("a reaction to a maimai report earns only the washer")
	}
	if !has(bystander.Id, "maimai_washer") || !has(bystander.Id, "taiko_drum") || has(bystander.Id, "sdvx_knob") {
		t.Fatal("each series earns only its own badge")
	}
	if has(reporter.Id, "taiko_drum") || has(reactor.Id, "taiko_drum") {
		t.Fatal("taiko_drum needs a Taiko no Tatsujin report")
	}

	// Calling a report wrong is not a breakdown of one's own.
	doubter := newUser(t, app, nil, 400)
	exec("INSERT INTO arcade_flag_reaction (id, flag, createdBy, reaction) VALUES ('reactsdvxwrong', 'flagsdvx000001', {:u}, 'wrong')",
		dbx.Params{"u": doubter.Id})
	if _, err := awards.Evaluate(app, doubter.Id, awards.LaunchAt, false); err != nil {
		t.Fatal(err)
	}
	if has(doubter.Id, "sdvx_knob") {
		t.Fatal("a 'wrong' reaction must not earn the knob")
	}

	// Every supported series earns its own badge from one report.
	for i, c := range []struct{ en, feat string }{{"PUMP IT UP PHOENIX", "piu_panel"}, {"EZ2DJ", "ez2_turntable"}, {"CHUNITHM NEW", "chunithm_air"}, {"beatmania IIDX Lightning", "iidx_keys"}} {
		user := newUser(t, app, nil, 400)
		series := fmt.Sprintf("seriesextra%03d", i)
		exec("INSERT INTO game_series (id, en) VALUES ({:id}, {:en})", dbx.Params{"id": series, "en": c.en})
		exec("INSERT INTO arcade_game_id (id, arcade, series) VALUES ({:id}, 'flagarcade0001', {:s})", dbx.Params{"id": "g" + series[:14], "s": series})
		flag(fmt.Sprintf("flagextra00%03d", i), user.Id, series)
		if _, err := awards.Evaluate(app, user.Id, awards.LaunchAt, false); err != nil {
			t.Fatal(err)
		}
		if !has(user.Id, c.feat) || has(user.Id, "sdvx_knob") {
			t.Fatalf("a %s report earns only %s", c.en, c.feat)
		}
	}
}

func TestYeppiSpiritCheckIn(t *testing.T) {
	app := testutil.NewTestApp(t)
	user := newUser(t, app, nil, 30)
	check := func(want bool) {
		t.Helper()
		if _, err := awards.Evaluate(app, user.Id, awards.LaunchAt, false); err != nil {
			t.Fatal(err)
		}
		if got := award(t, app, user.Id, "feat_yeppi_spirit", "") != nil; got != want {
			t.Fatalf("yeppi spirit earned = %v, want %v", got, want)
		}
	}
	grant(t, app, user.Id, xp.CheckInKind("2026-12-17"), 1)
	grant(t, app, user.Id, xp.CheckInKind("2026-12-19"), 1)
	check(false)
	grant(t, app, user.Id, xp.CheckInKind("2026-12-18"), 1)
	check(true)
	grant(t, app, user.Id, xp.CheckInKind("2027-12-18"), 1)
	check(true)
}

func TestFeatsAreManualOnly(t *testing.T) {
	items := []awards.NameBadge{{ID: "regular", Kind: awards.BadgeFeat, Domain: "regular"}, {ID: "hidden", Kind: awards.BadgeFeat, Domain: "first_step"}}
	if got := awards.ResolveNameBadges(items, nil, false, awards.Now()); len(got) != 0 {
		t.Fatalf("auto filled empty slots with feats: %+v", got)
	}
	if got := awards.ResolveNameBadges(items, []string{"hidden", "regular"}, true, awards.Now()); len(got) != 2 || got[0].ID != "hidden" || got[1].ID != "regular" {
		t.Fatalf("manual picks: %+v", got)
	}
}

func TestSupporterBenefitsRespectSeasonWindowAndEarlierExpiry(t *testing.T) {
	app := testutil.NewTestApp(t)
	user := newUser(t, app, nil, 400)
	col, err := app.FindCollectionByNameOrId(awards.CollectionUserAward)
	if err != nil {
		t.Fatal(err)
	}
	season := awards.SeasonAt(awards.LaunchAt).Next()
	end := awards.SupporterPerksUntil(season)
	row := core.NewRecord(col)
	row.Set("user", user.Id)
	row.Set("award", awards.AwardSeasonSupporter)
	row.Set("earned_at", season.Start)
	row.Set("season", season.ID)
	row.Set("perks_until", end.AddDate(1, 0, 0))
	if err := app.Save(row); err != nil {
		t.Fatal(err)
	}
	check := func(now, wantEnd time.Time) {
		t.Helper()
		got, err := awards.LoadPerks(app, []string{user.Id}, now)
		if err != nil {
			t.Fatal(err)
		}
		p := got[user.Id]
		if wantEnd.IsZero() {
			if p.Active || p.Until != nil || len(p.Sources) != 0 {
				t.Fatalf("unexpected benefit at %v: %+v", now, p)
			}
		} else if !p.Active || p.Until == nil || !p.Until.Equal(wantEnd) {
			t.Fatalf("benefit at %v: %+v, want end %v", now, p, wantEnd)
		}
	}
	check(season.Start.Add(-time.Second), time.Time{})
	check(season.Start, end)
	check(end.Add(-time.Millisecond), end)
	check(end, time.Time{})
	row.Set("perks_until", season.End)
	if err := app.Save(row); err != nil {
		t.Fatal(err)
	}
	check(season.Start, season.End)
	check(season.End, time.Time{})
	row.Set("season", season.ID+"-invalid")
	if err := app.Save(row); err != nil {
		t.Fatal(err)
	}
	check(season.Start, time.Time{})
}
