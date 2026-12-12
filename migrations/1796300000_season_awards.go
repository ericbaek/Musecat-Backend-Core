package migrations

import (
	"github.com/pocketbase/pocketbase/core"
	m "github.com/pocketbase/pocketbase/migrations"

	"github.com/ericbaek/musecat-backend-core/service/awards"
)

// Adds user_award, staff_role and arcade_member, then copies the legacy user
// tags into them. Tags are left in place for the transition.
func init() {
	m.Register(func(app core.App) error {
		if err := awards.EnsureSchema(app); err != nil {
			return err
		}
		return awards.Backfill(app)
	}, func(core.App) error { return nil })
}
