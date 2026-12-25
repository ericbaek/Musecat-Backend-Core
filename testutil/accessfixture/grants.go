// Package accessfixture seeds real staff, membership and award records for tests.
// It deliberately does not import the Core bootstrap migrations.
package accessfixture

import (
	"testing"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"

	"github.com/ericbaek/musecat-backend-core/service/access"
	"github.com/ericbaek/musecat-backend-core/service/access/roles"
	"github.com/ericbaek/musecat-backend-core/service/awards"
)

// FoundingPeriod keeps legacy application tests deterministic past launch.
func FoundingPeriod(tb testing.TB) {
	tb.Helper()
	original := awards.Now
	tb.Cleanup(func() { awards.Now = original })
	awards.Now = func() time.Time { return awards.LaunchAt.Add(-24 * time.Hour) }
	tb.Setenv(awards.PreviewEnv, "")
	tb.Setenv(awards.DisableEnv, "")
}

// Grant creates real assignments. Ownership always needs a specific arcade.
func Grant(tb testing.TB, app core.App, user *core.Record, grants ...string) {
	tb.Helper()
	for _, grant := range grants {
		switch grant {
		case roles.Admin, roles.Moderator, roles.Designer:
			col, err := app.FindCollectionByNameOrId(roles.StaffRole)
			if err != nil {
				tb.Fatal(err)
			}
			r := core.NewRecord(col)
			r.Set("user", user.Id)
			r.Set("role", grant)
			if err := app.Save(r); err != nil {
				tb.Fatal(err)
			}
		case awards.AwardSeasonSupporter:
			tb.Setenv(awards.PreviewEnv, "1")
			season := awards.SeasonAt(awards.Now())
			col, err := app.FindCollectionByNameOrId(awards.CollectionUserAward)
			if err != nil {
				tb.Fatal(err)
			}
			r := core.NewRecord(col)
			r.Set("user", user.Id)
			r.Set("award", grant)
			r.Set("source", awards.SourceAuto)
			r.Set("season", season.ID)
			r.Set("perks_until", awards.SupporterPerksUntil(season))
			r.Set("earned_at", awards.Now())
			if err := app.Save(r); err != nil {
				tb.Fatal(err)
			}
		case awards.AwardFoundingSupporter:
			if err := awards.EnsureFoundingAwardTx(app, user.Id, awards.SourceAuto); err != nil {
				tb.Fatal(err)
			}
		default:
			tb.Fatalf("unknown grant %q", grant)
		}
	}
}

func Membership(tb testing.TB, app core.App, user *core.Record, arcadeID, role string) {
	tb.Helper()
	col, err := app.FindCollectionByNameOrId(roles.ArcadeMember)
	if err != nil {
		tb.Fatal(err)
	}
	m := core.NewRecord(col)
	m.Set("user", user.Id)
	m.Set("arcade", arcadeID)
	m.Set("role", role)
	if err := app.Save(m); err != nil {
		tb.Fatal(err)
	}
}

func Own(tb testing.TB, app core.App, user *core.Record, arcadeIDs ...string) {
	tb.Helper()
	for _, id := range arcadeIDs {
		if err := roles.AddOwnerTx(app, user.Id, id, ""); err != nil {
			tb.Fatal(err)
		}
	}
}

func RevokeMemberships(tb testing.TB, app core.App, user *core.Record) {
	tb.Helper()
	revoke(tb, app, user, roles.ArcadeMember)
}

func RevokeGrants(tb testing.TB, app core.App, user *core.Record) {
	tb.Helper()
	if err := roles.RevokeAllTx(app, user.Id, time.Now()); err != nil {
		tb.Fatal(err)
	}
	revoke(tb, app, user, awards.CollectionUserAward)
}
func revoke(tb testing.TB, app core.App, user *core.Record, collection string) {
	tb.Helper()
	records, err := app.FindRecordsByFilter(collection, "user={:u} && revoked_at=''", "", 0, 0, dbx.Params{"u": user.Id})
	if err != nil {
		tb.Fatal(err)
	}
	for _, rec := range records {
		rec.Set("revoked_at", time.Now())
		if err := app.Save(rec); err != nil {
			tb.Fatal(err)
		}
	}
}

func Access(tb testing.TB, app core.App, user *core.Record) access.Principal {
	tb.Helper()
	p, err := access.Load(app, user)
	if err != nil {
		tb.Fatal(err)
	}
	return p
}

// ActiveRows also sees assignments on withdrawn accounts hidden by policy.
func ActiveRows(tb testing.TB, app core.App, user *core.Record, collection string) int {
	tb.Helper()
	count, err := app.CountRecords(collection, dbx.NewExp("user={:u} AND (revoked_at='' OR revoked_at IS NULL)", dbx.Params{"u": user.Id}))
	if err != nil {
		tb.Fatal(err)
	}
	return int(count)
}
