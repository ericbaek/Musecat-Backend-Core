package arcadeinternal

import (
	"errors"

	"github.com/pocketbase/pocketbase/core"

	"github.com/ericbaek/musecat-backend-core/service/access"
)

var ErrArcadeWriteForbidden = errors.New("arcade editing is not permitted")

var ErrArcadeRevisionConflict = errors.New("arcade information changed; reload before updating")

// CanWriteArcade allows authenticated users to edit public arcades and limits
// private drafts to their creator or a strict reviewer. Routes check active status.
func CanWriteArcade(app core.App, auth, arcade *core.Record) bool {
	if auth == nil || arcade == nil {
		return false
	}
	if arcade.GetBool("public") || arcade.GetString("createdBy") == auth.Id {
		return true
	}
	return access.IsStaff(app, auth)
}
