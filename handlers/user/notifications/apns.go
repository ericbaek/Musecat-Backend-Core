package notifications

import (
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/ericbaek/musecat-backend-core/handlers/arcade/reporting"
	"github.com/ericbaek/musecat-backend-core/nativeauth"
	"github.com/ericbaek/musecat-backend-core/service/usernotification"
	"github.com/google/uuid"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/router"
)

// NativeAPNSConfig advertises the APNs namespace the executable can deliver to.
// The zero value keeps APNs unavailable. Core never loads keys or sends pushes.
type NativeAPNSConfig struct {
	Topic       string
	Environment string
}

func (c NativeAPNSConfig) Available() bool {
	return usernotification.ValidAPNSNamespace(c.Topic, c.Environment)
}

// RegisterNativeAPNSRoutes requires the native-session guarded group. Without a
// configured provider only the capability read exists and reports unavailable;
// registration and report-preference routes stay unregistered (404).
// clients is the native allowlist that also bounds the registration's session.
func RegisterNativeAPNSRoutes(secured *router.RouterGroup[*core.RequestEvent], config NativeAPNSConfig, clients []nativeauth.Client) {
	if secured == nil {
		return
	}
	if !config.Available() {
		secured.GET("/user/notifications/apns", func(e *core.RequestEvent) error {
			return e.JSON(http.StatusOK, map[string]bool{"available": false})
		})
		return
	}
	group := secured.Group("/user/notifications/apns").Bind(apis.BodyLimit(4096))
	group.GET("", func(e *core.RequestEvent) error {
		return e.JSON(http.StatusOK, map[string]any{"available": true, "environment": config.Environment, "topic": config.Topic})
	})
	group.PUT("", func(e *core.RequestEvent) error { return saveNativeAPNSDevice(e, config, clients) })
	group.DELETE("", deleteNativeAPNSDevice)
	secured.POST("/arcade/apns-subscription/status", reporting.NativeAPNSSubscriptionStatus).Bind(apis.BodyLimit(4096))
	secured.PUT("/arcade/apns-subscription", reporting.UpdateNativeAPNSSubscription).Bind(apis.BodyLimit(4096))
	secured.DELETE("/arcade/apns-subscription", reporting.UpdateNativeAPNSSubscription).Bind(apis.BodyLimit(4096))
}

func saveNativeAPNSDevice(e *core.RequestEvent, config NativeAPNSConfig, clients []nativeauth.Client) error {
	var body struct {
		Token  string `json:"token"`
		Locale string `json:"locale"`
	}
	if err := e.BindBody(&body); err != nil {
		return e.BadRequestError("invalid APNs registration", nil)
	}
	token, valid := usernotification.NormalizeAPNSToken(body.Token)
	if !valid || (body.Locale != "ko" && body.Locale != "en" && body.Locale != "ja") {
		return e.BadRequestError("invalid APNs registration", nil)
	}
	session, _ := e.Get(nativeauth.SessionContextKey).(string)
	if session == "" {
		return e.UnauthorizedError("native session required", nil)
	}
	subscription := usernotification.APNSDevice{Provider: "apns", Token: token, Topic: config.Topic, Environment: config.Environment, Session: session, Registration: uuid.NewString(), RegisteredAt: time.Now().UTC().UnixMilli()}
	var deviceID string
	err := e.App.RunInTransaction(func(tx core.App) error {
		current, err := (nativeauth.Service{Clients: clients}).SessionUser(tx, session)
		if errors.Is(err, nativeauth.ErrInvalid) || (err == nil && current.Id != e.Auth.Id) {
			return e.UnauthorizedError("native session required", nil)
		}
		if err != nil {
			return err
		}
		device, err := usernotification.UpsertAPNSDeviceTx(tx, e.Auth.Id, subscription, body.Locale)
		if err == nil {
			deviceID = device.Id
		}
		return err
	})
	if err != nil {
		return err
	}
	return e.JSON(http.StatusOK, map[string]any{"enabled": true, "device": deviceID})
}

// deleteNativeAPNSDevice is idempotent and never reveals another account's device.
func deleteNativeAPNSDevice(e *core.RequestEvent) error {
	var body struct {
		Device string `json:"device"`
	}
	if err := e.BindBody(&body); err != nil || body.Device == "" || len(body.Device) > 15 {
		return e.BadRequestError("device is required", nil)
	}
	err := e.App.RunInTransaction(func(tx core.App) error {
		device, err := tx.FindRecordById(usernotification.Devices, body.Device)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if device.GetString("user") != e.Auth.Id || !usernotification.IsAPNSDevice(device) {
			return nil
		}
		return tx.Delete(device)
	})
	if err != nil {
		return err
	}
	return e.JSON(http.StatusOK, map[string]bool{"enabled": false})
}
