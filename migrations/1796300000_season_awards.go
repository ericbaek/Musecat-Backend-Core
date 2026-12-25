package migrations

import (
	"github.com/pocketbase/pocketbase/core"
	m "github.com/pocketbase/pocketbase/migrations"

	"github.com/ericbaek/musecat-backend-core/service/awards"
)

// Existing-data conversion is owned by Full. Core bootstraps empty collections.
func init() {
	m.Register(awards.EnsureSchema, func(core.App) error { return nil })
}
