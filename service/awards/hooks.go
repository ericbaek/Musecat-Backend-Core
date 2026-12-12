package awards

import (
	"database/sql"
	"errors"
	"log/slog"
	"slices"
	"sync/atomic"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/hook"
	"github.com/pocketbase/pocketbase/tools/types"

	"github.com/ericbaek/musecat-backend-core/service/xp"
)

const (
	ReconcileCronJobID = "__seasonAwardsReconcile__"
	// 00:10 KST daily, and therefore ten minutes after the first season starts.
	ReconcileCronExprUTC = "10 15 * * *"

	// OpenCronJobID runs the first reconcile soon after the collection is
	// deployed, so existing records show as badges without waiting for 00:10.
	OpenCronJobID = "__seasonAwardsOpen__"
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
			if !Open() {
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

// RegisterReconcileCron runs ReconcileAll daily, and once a minute after
// start if no lifetime award exists yet: the pass that fills the collection
// from past records the first time it is deployed.
func RegisterReconcileCron(app core.App) {
	if rehearsalOffset != "" {
		app.Logger().Warn("season awards clock shifted for rehearsal", slog.String("offset", rehearsalOffset), slog.Time("now", Now()))
	}
	if err := app.Cron().Add(ReconcileCronJobID, ReconcileCronExprUTC, func() {
		reconcileAndRefresh(app, Now(), true)
	}); err != nil {
		app.Logger().Error("register season award reconcile cron failed", slog.String("error", err.Error()))
	}
	if !Open() {
		return
	}
	// The database is not ready while hooks are registered: check on the
	// first tick instead. Rows the XP hook issues after this start do not
	// count, or one grant in the first minute would skip the whole pass.
	boot := types.NowDateTime()
	var done atomic.Bool
	if err := app.Cron().Add(OpenCronJobID, "* * * * *", func() {
		if !done.CompareAndSwap(false, true) {
			return
		}
		app.Cron().Remove(OpenCronJobID)
		if !Open() || FilledBefore(app, boot) {
			return
		}
		app.Logger().Info("season awards open pass started")
		// Not quiet: the level page shows these as one "new badges" sheet.
		reconcileAndRefresh(app, Now(), false)
	}); err != nil {
		app.Logger().Error("register season award open cron failed", slog.String("error", err.Error()))
	}
}

// FilledBefore reports whether any lifetime award (milestone or feat) was
// created before t, that is whether an earlier start already reconciled the
// collection. An error counts as filled: the daily run still covers it.
func FilledBefore(app core.App, t types.DateTime) bool {
	keys := []any{}
	for _, m := range Milestones {
		keys = append(keys, m.Key)
	}
	for _, f := range Feats {
		keys = append(keys, f.Key)
	}
	var id string
	err := app.DB().Select("id").From(CollectionUserAward).
		Where(dbx.In("award", keys...)).
		AndWhere(dbx.NewExp("created < {:t}", dbx.Params{"t": t.String()})).
		Limit(1).Row(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return false
	}
	if err != nil {
		slog.Warn("awards: filled check", "error", err)
	}
	return true
}

func reconcileAndRefresh(app core.App, now time.Time, quiet bool) {
	// Tags granted after the migration (founding supporters, roles) still
	// become records; Backfill skips what already exists.
	if err := Backfill(app); err != nil {
		app.Logger().Error("season award backfill failed", slog.String("error", err.Error()))
	}
	issued, err := ReconcileAll(app, now, quiet)
	if err != nil {
		app.Logger().Error("season award reconcile failed", slog.String("error", err.Error()))
		return
	}
	app.Logger().Info("season award reconcile finished", slog.Int("changes", issued))
	// Default badges depend on time (perks end, the first season).
	if n, err := RefreshAllNameBadges(app, now); err != nil {
		app.Logger().Error("name badge refresh failed", slog.Int("users", n), slog.String("error", err.Error()))
	}
}
