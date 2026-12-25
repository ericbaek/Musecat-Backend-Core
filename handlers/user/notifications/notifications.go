package notifications

import (
	"errors"
	"net/http"
	"strings"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/router"

	"github.com/ericbaek/musecat-backend-core/handlers/arcade/reporting"
	"github.com/ericbaek/musecat-backend-core/service/usernotification"
)

const inboxPageSize = 20

func List(re *core.RequestEvent) error {
	re.Response.Header().Set("Cache-Control", "private, no-store")
	query := re.Request.URL.Query()
	locale := query.Get("locale")
	rows, unread, next, err := listInbox(re.App, re.Auth, query.Get("before"), locale)
	if err != nil {
		var apiErr *router.ApiError
		if errors.As(err, &apiErr) {
			return err
		}
		return re.InternalServerError("Could not load the inbox.", err)
	}
	items, err := usernotification.ItemsLocalized(re.App, rows, locale)
	if err != nil {
		return re.InternalServerError("Could not load notification details.", err)
	}
	return re.JSON(http.StatusOK, map[string]any{"items": items, "unread": unread, "next": next})
}

func listInbox(app core.App, user *core.Record, before string, locales ...string) ([]*core.Record, int, string, error) {
	locale := "ko"
	if len(locales) > 0 {
		locale = locales[0]
	}
	filter, err := usernotification.InboxFilter(app, user, locale)
	if err != nil {
		return nil, 0, "", err
	}
	var unread int
	err = app.DB().Select("COUNT(*)").From(usernotification.Inbox).Where(filter).AndWhere(dbx.HashExp{"read": false}).Row(&unread)
	if err != nil {
		return nil, 0, "", err
	}

	query := app.RecordQuery(usernotification.Inbox).AndWhere(filter)
	if before != "" {
		cursors, err := app.FindRecordsByFilter(usernotification.Inbox, "user={:user} && id={:id}", "", 1, 0, dbx.Params{"user": user.Id, "id": before})
		if err != nil {
			return nil, 0, "", err
		}
		if len(cursors) == 0 {
			return nil, unread, "", nil
		}
		cursor := cursors[0]
		query.AndWhere(dbx.NewExp(`user_notification.created<{:created} OR
			(user_notification.created={:created} AND user_notification.id<{:id})`,
			dbx.Params{"created": cursor.GetString("created"), "id": cursor.Id}))
	}
	// Source visibility and group selection apply before both the cursor and limit.
	var rows []*core.Record
	err = query.OrderBy("user_notification.created DESC", "user_notification.id DESC").Limit(inboxPageSize + 1).All(&rows)
	if err != nil {
		return nil, 0, "", err
	}
	if len(rows) > inboxPageSize {
		return rows[:inboxPageSize], unread, rows[inboxPageSize-1].Id, nil
	}
	return rows, unread, "", nil
}

func Read(re *core.RequestEvent) error {
	var body struct {
		ID  string `json:"id"`
		All bool   `json:"all"`
	}
	if err := re.BindBody(&body); err != nil || (!body.All && body.ID == "") {
		return re.BadRequestError("notification id is required", nil)
	}
	err := re.App.RunInTransaction(func(tx core.App) error {
		return usernotification.MarkReadTx(tx, re.Auth.Id, body.ID, body.All)
	})
	if err != nil {
		return re.InternalServerError("Could not update the inbox.", err)
	}
	return re.JSON(http.StatusOK, map[string]bool{"ok": true})
}
func DeviceStatus(re *core.RequestEvent) error {
	var body struct {
		Endpoint string `json:"endpoint"`
	}
	if err := re.BindBody(&body); err != nil || len(body.Endpoint) > 2048 || !reporting.PushEndpointAllowed(body.Endpoint) {
		return re.BadRequestError("invalid endpoint", nil)
	}
	rows, err := re.App.FindRecordsByFilter(usernotification.Devices, "user={:user} && endpoint={:endpoint}", "", 1, 0, dbx.Params{"user": re.Auth.Id, "endpoint": body.Endpoint})
	if err != nil {
		return err
	}
	re.Response.Header().Set("Cache-Control", "private, no-store")
	return re.JSON(http.StatusOK, map[string]bool{"enabled": len(rows) > 0})
}
func SaveDevice(re *core.RequestEvent) error {
	var body struct {
		Subscription reporting.PushSubscription `json:"subscription"`
		Locale       string                     `json:"locale"`
	}
	if err := re.BindBody(&body); err != nil || !reporting.ValidPushSubscription(body.Subscription) {
		return re.BadRequestError("invalid subscription", nil)
	}
	if body.Locale != "ja" && body.Locale != "en" {
		body.Locale = "ko"
	}
	err := re.App.RunInTransaction(func(tx core.App) error {
		_, err := usernotification.UpsertDeviceTx(tx, re.Auth.Id, body.Subscription.Endpoint, body.Subscription, body.Locale)
		return err
	})
	if err != nil {
		return err
	}
	return re.JSON(http.StatusOK, map[string]bool{"enabled": true})
}
func DeleteDevice(re *core.RequestEvent) error {
	var body struct {
		Endpoint string `json:"endpoint"`
	}
	if err := re.BindBody(&body); err != nil || strings.TrimSpace(body.Endpoint) == "" || len(body.Endpoint) > 2048 {
		return re.BadRequestError("invalid endpoint", nil)
	}
	err := re.App.RunInTransaction(func(tx core.App) error { return usernotification.RemoveDeviceTx(tx, re.Auth.Id, body.Endpoint) })
	if err != nil {
		return err
	}
	return re.JSON(http.StatusOK, map[string]bool{"enabled": false})
}

// SyncDeviceLocale never registers or transfers an endpoint; it updates this account's existing device only.
func SyncDeviceLocale(re *core.RequestEvent) error {
	var body struct {
		Endpoint string `json:"endpoint"`
		Locale   string `json:"locale"`
	}
	if err := re.BindBody(&body); err != nil || len(body.Endpoint) > 2048 || !reporting.PushEndpointAllowed(body.Endpoint) || (body.Locale != "ko" && body.Locale != "en" && body.Locale != "ja") {
		return re.BadRequestError("invalid device locale", nil)
	}
	enabled := false
	err := re.App.RunInTransaction(func(tx core.App) error {
		records, err := tx.FindRecordsByFilter(usernotification.Devices, "user={:user} && endpoint={:endpoint}", "", 1, 0, dbx.Params{"user": re.Auth.Id, "endpoint": body.Endpoint})
		if err != nil {
			return err
		}
		if len(records) == 0 {
			return nil
		}
		enabled = true
		if records[0].GetString("locale") == body.Locale {
			return nil
		}
		records[0].Set("locale", body.Locale)
		return tx.Save(records[0])
	})
	if err != nil {
		return err
	}
	return re.JSON(200, map[string]bool{"enabled": enabled})
}
