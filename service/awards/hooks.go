package awards

import (
	"log/slog"
	"slices"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/hook"

	"github.com/ericbaek/musecat-backend-core/service/xp"
)

const (
	ReconcileCronJobID = "__seasonAwardsReconcile__"
	// 00:10 KST daily, and therefore ten minutes after launch on 2027-01-01.
	ReconcileCronExprUTC = "10 15 * * *"
)

// RegisterHooks evaluates a user's awards inside the same transaction as each
// new ledger row. Evaluation errors are logged, never returned: an award must
// not block the XP grant, and the daily reconcile repairs anything missed.
func RegisterHooks(app core.App) {
	app.OnRecordCreate(xp.CollectionUserLevelLog).Bind(&hook.Handler[*core.RecordEvent]{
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

// RegisterReconcileCron runs ReconcileAll daily.
func RegisterReconcileCron(app core.App) {
	if err := app.Cron().Add(ReconcileCronJobID, ReconcileCronExprUTC, func() {
		issued, err := ReconcileAll(app, Now())
		if err != nil {
			app.Logger().Error("season award reconcile failed", slog.String("error", err.Error()))
			return
		}
		app.Logger().Info("season award reconcile finished", slog.Int("changes", issued))
		// Default badges depend on time (perks end), and launch turns them on.
		if n, err := RefreshAllNameBadges(app, Now()); err != nil {
			app.Logger().Error("name badge refresh failed", slog.Int("users", n), slog.String("error", err.Error()))
		}
	}); err != nil {
		app.Logger().Error("register season award reconcile cron failed", slog.String("error", err.Error()))
	}
}
