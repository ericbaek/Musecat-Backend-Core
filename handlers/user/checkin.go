package user

import (
	"net/http"
	"strings"

	"github.com/ericbaek/musecat-backend-core/service/xp"
	"github.com/pocketbase/pocketbase/core"
)

func CheckIn(re *core.RequestEvent) error {
	if re.Auth == nil || strings.TrimSpace(re.Auth.Id) == "" {
		return re.JSON(http.StatusUnauthorized, map[string]any{
			"error": "authentication required",
		})
	}

	var result xp.CheckInResult
	if err := re.App.RunInTransaction(func(app core.App) error {
		var err error
		result, err = xp.CheckInTx(app, re.Auth.Id, attendanceNow())
		return err
	}); err != nil {
		return re.JSON(http.StatusBadGateway, map[string]string{"error": "check-in failed"})
	}
	return re.JSON(http.StatusOK, result)
}
