package migrations

import (
	"errors"

	"github.com/pocketbase/pocketbase/core"
	m "github.com/pocketbase/pocketbase/migrations"

	"github.com/ericbaek/musecat-backend-core/connections"
)

func init() {
	m.Register(connections.EnsureSchema, func(core.App) error {
		return errors.New("Profile connections is forward-only")
	})
}
