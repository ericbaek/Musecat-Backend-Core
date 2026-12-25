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

			denial, err := CheckActiveUserWithResponse(re.App, re.Auth)
			if denial != nil {
				return re.JSON(http.StatusForbidden, denial)
			}
			if err != nil {
				return re.JSON(http.StatusBadGateway, map[string]any{
					"error":   "failed to verify account restriction",
					"details": err.Error(),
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
	_, err := CheckActiveUserWithResponse(app, auth)
	return err
}

// CheckActiveUserWithResponse also returns the sign-in response for a policy
// denial. Storage failures have no denial body. This lets a credential exchange
// enforce the HTTP guard inside a transaction without writing a response there.
func CheckActiveUserWithResponse(app core.App, auth *core.Record) (map[string]any, error) {
	if auth == nil {
		return nil, apis.NewUnauthorizedError("Authentication required.", nil)
	}
	ban, code, err := checkAccountRestrictionWithBan(app, auth, userBanNow())
	if err != nil || code == "" {
		return nil, err
	}
	restricted := apis.NewForbiddenError("Account is restricted.", map[string]any{"code": code})
	if code == AccountBannedCode {
		return buildBanAuthResponse(ban), restricted
	}
	return map[string]any{"error": "account withdrawn", "code": code}, restricted
}
