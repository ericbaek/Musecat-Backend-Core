package access

import (
	"net/http"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/hook"
)

// OptionalViewer is for public routes whose response varies with the caller.
// Restricted accounts get the same public data as an anonymous request.
func OptionalViewer(re *core.RequestEvent) (*core.Record, error) {
	if re.Auth != nil {
		re.Response.Header().Set("Cache-Control", "private, no-store")
	}
	viewer, err := ActiveViewer(re.App, re.Auth)
	if err != nil {
		return nil, re.InternalServerError("Failed to verify account", err)
	}
	return viewer, nil
}

// Bind after authentication and the active-account guard.
func RequireStaff() *hook.Handler[*core.RequestEvent] {
	return guard("requireStaff", "admin or moderator access required", IsStaff)
}

func RequireGameTools() *hook.Handler[*core.RequestEvent] {
	return guard("requireGameTools", "supporter level 30 or staff access required", func(app core.App, user *core.Record) bool {
		p, err := Load(app, user)
		return err == nil && p.CanUseGameTools()
	})
}

func guard(id, message string, allowed func(core.App, *core.Record) bool) *hook.Handler[*core.RequestEvent] {
	return &hook.Handler[*core.RequestEvent]{Id: id, Func: func(re *core.RequestEvent) error {
		if re.Auth == nil {
			return re.UnauthorizedError("The request requires valid record authorization token.", nil)
		}
		if !allowed(re.App, re.Auth) {
			return re.JSON(http.StatusForbidden, map[string]any{"error": message})
		}
		return re.Next()
	}}
}
