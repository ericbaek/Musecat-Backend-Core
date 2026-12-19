package read

import (
	"net/url"

	"github.com/pocketbase/pocketbase/core"

	arcadeinternal "github.com/ericbaek/musecat-backend-core/handlers/arcade/internal"
)

func FileURL(id string) string {
	return "/arcade/photo/file?id=" + url.QueryEscape(id)
}

func CanReadAtom(app core.App, auth, arcade, atom *core.Record) bool {
	return arcade != nil && atom != nil && atom.GetString("arcade") == arcade.Id &&
		((arcade.GetBool("public") && atom.GetBool("public")) || CanAccessAtoms(app, auth, arcade))
}

func CanAccessAtoms(app core.App, auth, arcade *core.Record) bool {
	return arcadeinternal.CanWriteArcade(app, auth, arcade)
}
