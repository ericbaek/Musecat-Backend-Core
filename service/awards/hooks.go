package awards

import (
	"log/slog"
	"slices"
	"sync/atomic"
	"time"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/hook"

	"github.com/ericbaek/musecat-backend-core/service/xp"
)

const (
	ReconcileCronJobID = "__seasonAwardsReconcile__"
	// 00:10 KST daily, and therefore ten minutes after launch on 2027-01-01.
	ReconcileCronExprUTC = "10 15 * * *"

	LaunchCronJobID = "__seasonAwardsLaunch__"
	// LaunchWindow is how long after LaunchAt a starting server still runs the
	// launch pass, so a restart around midnight does not miss it.
	LaunchWindow = time.Hour
)

// RegisterHooks evaluates a user's awards once each new ledger row is
// committed, outside the grant's transaction, so the evaluation's reads never
// hold SQLite's writer and a failed award never rolls back XP. Errors are
// logged, never returned; the daily reconcile repairs anything missed.
func RegisterHooks(app core.App) {
	app.OnRecordAfterCreateSuccess(xp.CollectionUserLevelLog).Bind(&hook.Handler[*core.RecordEvent]{
		Id: "seasonAwardsEvaluate",
		Func: func(e *core.RecordEvent) error {
			if err := e.Next(); err != nil {
				return err
			}
			now := Now()
			if !Launched(now) {
				return nil
			}
			userID := e.Record.GetString("user")
			if _, err := Evaluate(e.App, userID, now, false); err != nil {
				e.App.Logger().Error("season award evaluation failed", slog.String("user", userID), slog.String("error", err.Error()))
			}
			return nil
		},
	})

	// Name badges follow every change to what a user owns.
	refresh := func(e *core.RecordEvent) error {
		if err := e.Next(); err != nil {
			return err
		}
		userID := e.Record.GetString("user")
		if err := RefreshNameBadges(e.App, userID, Now()); err != nil {
			e.App.Logger().Error("name badge refresh failed", slog.String("user", userID), slog.String("error", err.Error()))
		}
		return nil
	}
	// Handler ids are global per hook, so one handler serves all three tags.
	owned := []string{CollectionUserAward, CollectionStaffRole, CollectionArcadeMember}
	app.OnRecordAfterCreateSuccess(owned...).Bind(&hook.Handler[*core.RecordEvent]{Id: "nameBadgesCreate", Func: refresh})
	app.OnRecordAfterUpdateSuccess(owned...).Bind(&hook.Handler[*core.RecordEvent]{Id: "nameBadgesUpdate", Func: refresh})
	app.OnRecordAfterDeleteSuccess(owned...).Bind(&hook.Handler[*core.RecordEvent]{Id: "nameBadgesDelete", Func: refresh})
	// Country edits (user_info shares the user's id) change country badges.
	app.OnRecordAfterUpdateSuccess("user_info").Bind(&hook.Handler[*core.RecordEvent]{
		Id: "nameBadgesCountries",
		Func: func(e *core.RecordEvent) error {
			if err := e.Next(); err != nil {
				return err
			}
			orig := e.Record.Original()
			changed := false
			for _, f := range []string{"countries", "country_mode", "auto_primary_country"} {
				if rawJSON(orig, f) != rawJSON(e.Record, f) {
					changed = true
				}
			}
			if changed {
				if err := RefreshNameBadges(e.App, e.Record.Id, Now()); err != nil {
					e.App.Logger().Error("name badge refresh failed", slog.String("user", e.Record.Id), slog.String("error", err.Error()))
				}
			}
			return nil
		},
	})
	// Legacy tag edits change roles during the transition; recompute in place.
	app.OnRecordUpdate("user").Bind(&hook.Handler[*core.RecordEvent]{
		Id: "nameBadgesTags",
		Func: func(e *core.RecordEvent) error {
			orig := e.Record.Original()
			if !slices.Equal(LegacyTags(orig), LegacyTags(e.Record)) || orig.GetBool("withdrawn") != e.Record.GetBool("withdrawn") {
				if err := refreshRecord(e.App, e.Record, Now(), false); err != nil {
					e.App.Logger().Error("name badge refresh failed", slog.String("user", e.Record.Id), slog.String("error", err.Error()))
				}
			}
			return e.Next()
		},
	})
}

// RegisterReconcileCron runs ReconcileAll daily, and the launch pass at
// LaunchAt so badges switch on at midnight rather than at the 00:10 run.
func RegisterReconcileCron(app core.App) {
	if rehearsalOffset != "" {
		app.Logger().Warn("season awards clock shifted for rehearsal", slog.String("offset", rehearsalOffset), slog.Time("now", Now()))
	}
	if err := app.Cron().Add(ReconcileCronJobID, ReconcileCronExprUTC, func() {
		reconcileAndRefresh(app, Now())
	}); err != nil {
		app.Logger().Error("register season award reconcile cron failed", slog.String("error", err.Error()))
	}
	if !InLaunchWindow(Now()) && Launched(Now()) {
		return // launched long ago: the daily run covers it
	}
	var done atomic.Bool
	if err := app.Cron().Add(LaunchCronJobID, "* * * * *", func() {
		now := Now()
		if done.Load() || !InLaunchWindow(now) {
			if now.Sub(LaunchAt) >= LaunchWindow {
				app.Cron().Remove(LaunchCronJobID)
			}
			return
		}
		done.Store(true)
		app.Logger().Info("season awards launch pass started")
		reconcileAndRefresh(app, now)
		app.Cron().Remove(LaunchCronJobID)
	}); err != nil {
		app.Logger().Error("register season award launch cron failed", slog.String("error", err.Error()))
	}
}

// InLaunchWindow reports whether t is within LaunchWindow after LaunchAt and
// the system is on.
func InLaunchWindow(t time.Time) bool {
	d := t.Sub(LaunchAt)
	return d >= 0 && d < LaunchWindow && Launched(t)
}

func reconcileAndRefresh(app core.App, now time.Time) {
	// Tags granted after the migration (founding supporters, roles) still
	// become records; Backfill skips what already exists.
	if err := Backfill(app); err != nil {
		app.Logger().Error("season award backfill failed", slog.String("error", err.Error()))
	}
	issued, err := ReconcileAll(app, now)
	if err != nil {
		app.Logger().Error("season award reconcile failed", slog.String("error", err.Error()))
		return
	}
	app.Logger().Info("season award reconcile finished", slog.Int("changes", issued))
	// Default badges depend on time (perks end), and launch turns them on.
	if n, err := RefreshAllNameBadges(app, now); err != nil {
		app.Logger().Error("name badge refresh failed", slog.Int("users", n), slog.String("error", err.Error()))
	}
}
