package migrations

import (
	"github.com/pocketbase/pocketbase/core"
	m "github.com/pocketbase/pocketbase/migrations"

	"github.com/ericbaek/musecat-backend-core/service/appbeta"
)

func init() { m.Register(appbeta.EnsureSchema, func(core.App) error { return nil }) }
