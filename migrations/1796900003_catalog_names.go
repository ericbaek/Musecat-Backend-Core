package migrations

import (
	"errors"

	"github.com/pocketbase/pocketbase/core"
	m "github.com/pocketbase/pocketbase/migrations"

	"github.com/ericbaek/musecat-backend-core/service/catalognames"
)

func init() {
	m.Register(catalognames.EnsureSchema, func(core.App) error {
		return errors.New("Catalog names is forward-only")
	})
}
