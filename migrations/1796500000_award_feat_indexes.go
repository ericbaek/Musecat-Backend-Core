package migrations

import (
	m "github.com/pocketbase/pocketbase/migrations"

	"github.com/ericbaek/musecat-backend-core/service/awards"
)

// Indexes for the fun-badge (feat) checks (see awards.EnsureFeatIndexes).
func init() {
	m.Register(awards.EnsureFeatIndexes, awards.DropFeatIndexes)
}
