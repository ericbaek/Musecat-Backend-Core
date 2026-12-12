package awards

import (
	"log/slog"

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
	}); err != nil {
		app.Logger().Error("register season award reconcile cron failed", slog.String("error", err.Error()))
	}
}
