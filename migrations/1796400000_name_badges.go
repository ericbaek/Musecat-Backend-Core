package migrations

import (
	"github.com/pocketbase/pocketbase/core"
	m "github.com/pocketbase/pocketbase/migrations"

	"github.com/ericbaek/musecat-backend-core/service/awards"
)

// Adds user.name_badges and user.name_badge_picks and fills the badges. Before
// launch they stay empty; the daily reconcile fills them once it opens.
func init() {
	m.Register(func(app core.App) error {
		if err := awards.EnsureSchema(app); err != nil {
			return err
		}
		_, err := awards.RefreshAllNameBadges(app, awards.Now())
		return err
	}, func(core.App) error { return nil })
}
