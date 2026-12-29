package migrations

import (
	"errors"

	"github.com/pocketbase/pocketbase/core"
	m "github.com/pocketbase/pocketbase/migrations"

	"github.com/ericbaek/musecat-backend-core/explorer"
)

func init() {
	m.Register(explorer.EnsureSchema, func(core.App) error {
		return errors.New("Explorer selection is forward-only")
	})
}
