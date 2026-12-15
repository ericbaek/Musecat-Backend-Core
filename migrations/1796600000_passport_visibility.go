package migrations

import (
	m "github.com/pocketbase/pocketbase/migrations"

	"github.com/ericbaek/musecat-backend-core/handlers/user"
)

// Retires "summary" passport visibility (see user.MigrateVisitVisibilityToPending).
func init() {
	m.Register(user.MigrateVisitVisibilityToPending, user.RevertVisitVisibilityMigration)
}
