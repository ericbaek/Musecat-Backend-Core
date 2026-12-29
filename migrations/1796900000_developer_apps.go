package migrations

import (
	"fmt"

	"github.com/pocketbase/pocketbase/core"
	m "github.com/pocketbase/pocketbase/migrations"

	"github.com/ericbaek/musecat-backend-core/developerapp"
)

func init() {
	m.Register(developerapp.EnsureSchema, func(core.App) error {
		return fmt.Errorf("developer app registration is forward-only")
	})
}
