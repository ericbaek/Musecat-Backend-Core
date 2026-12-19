package user

import (
	"net/http"

	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/hook"

	"github.com/ericbaek/musecat-backend-core/service/access/roles"
)

// RequireActiveUser blocks requests from withdrawn or banned users.
func RequireActiveUser() *hook.Handler[*core.RequestEvent] {
	return &hook.Handler[*core.RequestEvent]{
		Id: "requireActiveUser",
		Func: func(re *core.RequestEvent) error {
			if re.Auth == nil {
				return re.UnauthorizedError("The request requires valid record authorization token.", nil)
			}

			banRec, code, err := checkAccountRestrictionWithBan(re.App, re.Auth, userBanNow())
			if err != nil {
				return re.JSON(http.StatusBadGateway, map[string]any{
					"error":   "failed to verify account restriction",
					"details": err.Error(),
				})
			}
			if code == AccountBannedCode {
				return re.JSON(http.StatusForbidden, buildBanAuthResponse(banRec))
			}
			if code != "" {
				return re.JSON(http.StatusForbidden, map[string]any{
					"error": "account withdrawn",
					"code":  code,
				})
			}

			return re.Next()
		},
	}
}

func HasActiveStaffAccess(app core.App, auth *core.Record) (bool, error) {
	a, err := roles.Load(app, auth)
	if err != nil || !a.Staff() {
		return false, err
	}
	_, code, err := checkAccountRestrictionWithBan(app, auth, userBanNow())
	return err == nil && code == "", err
}

// CheckActiveUser is the transaction-safe account restriction check used after external I/O.
func CheckActiveUser(app core.App, auth *core.Record) error {
	if auth == nil {
		return apis.NewUnauthorizedError("Authentication required.", nil)
	}
	_, code, err := checkAccountRestrictionWithBan(app, auth, userBanNow())
	if err != nil {
		return err
	}
	if code != "" {
		return apis.NewForbiddenError("Account is restricted.", map[string]any{"code": code})
	}
	return nil
}
