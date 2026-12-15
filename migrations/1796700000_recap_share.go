package migrations

import (
	"github.com/pocketbase/pocketbase/core"
	m "github.com/pocketbase/pocketbase/migrations"

	"github.com/ericbaek/musecat-backend-core/service/recap"
)

func init() { m.Register(recap.EnsureSchema, func(core.App) error { return nil }) }
