// Package appbeta records interest in the native app beta before recruitment
// opens. It stores only the platform and device a user intends to test with;
// store invitation emails are collected later, when recruitment actually starts.
package appbeta

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/hook"

	"github.com/ericbaek/musecat-backend-core/service/usernotification"
	"github.com/ericbaek/musecat-backend-core/service/xp"
)

const (
	Interests   = "app_beta_interest"
	LevelAlerts = "app_beta_level_alert"

	// RequiredLevel gates interest registration. The server re-checks it on every write.
	RequiredLevel = 15

	MaxDeviceModel = 80
	MaxOSVersion   = 40
)

var Platforms = []string{"ios", "android"}

// EnsureSchema is shared schema validation, never a production migration runner.
func EnsureSchema(app core.App) error {
	return app.RunInTransaction(func(tx core.App) error {
		user, err := tx.FindCollectionByNameOrId("user")
		if err != nil {
			return err
		}
		interests, err := ensureCollection(tx, Interests, []core.Field{
			&core.RelationField{Name: "user", CollectionId: user.Id, Required: true, MaxSelect: 1, CascadeDelete: true},
			&core.SelectField{Name: "platform", Values: Platforms, Required: true, MaxSelect: 1},
			&core.TextField{Name: "device_model", Required: true, Max: MaxDeviceModel},
			&core.TextField{Name: "os_version", Max: MaxOSVersion},
			&core.NumberField{Name: "level_snapshot", OnlyInt: true},
			&core.AutodateField{Name: "created", OnCreate: true},
			&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true},
		})
		if err != nil {
			return err
		}
		interests.AddIndex("idx_app_beta_interest_user", true, "user", "")
		if err := tx.Save(interests); err != nil {
			return err
		}
		alerts, err := ensureCollection(tx, LevelAlerts, []core.Field{
			&core.RelationField{Name: "user", CollectionId: user.Id, Required: true, MaxSelect: 1, CascadeDelete: true},
			&core.AutodateField{Name: "created", OnCreate: true},
		})
		if err != nil {
			return err
		}
		alerts.AddIndex("idx_app_beta_level_alert_user", true, "user", "")
		return tx.Save(alerts)
	})
}

func ensureCollection(app core.App, name string, fields []core.Field) (*core.Collection, error) {
	col, err := app.FindCollectionByNameOrId(name)
	if errors.Is(err, sql.ErrNoRows) {
		col = core.NewBaseCollection(name)
	} else if err != nil {
		return nil, err
	}
	if !col.IsBase() || col.System || col.ListRule != nil || col.ViewRule != nil || col.CreateRule != nil || col.UpdateRule != nil || col.DeleteRule != nil {
		return nil, fmt.Errorf("incompatible or unlocked %s collection", name)
	}
	for _, field := range fields {
		old := col.Fields.GetByName(field.GetName())
		if old == nil {
			col.Fields.Add(field)
			continue
		}
		if old.Type() != field.Type() {
			return nil, fmt.Errorf("incompatible %s.%s", name, field.GetName())
		}
	}
	return col, nil
}

// RegisterHooks sends the one-time "you can register now" notice when an
// opted-in user's experience crosses RequiredLevel. It runs inside the XP
// transaction, so the inbox row and device deliveries commit with the XP change.
func RegisterHooks(app core.App) {
	app.OnRecordUpdate(xp.CollectionUserLevel).Bind(&hook.Handler[*core.RecordEvent]{
		Id: "appBetaLevelReached",
		Func: func(e *core.RecordEvent) error {
			before := xp.LevelFromExp(e.Record.Original().GetInt("exp"))
			after := xp.LevelFromExp(e.Record.GetInt("exp"))
			if err := e.Next(); err != nil {
				return err
			}
			if before >= RequiredLevel || after < RequiredLevel {
				return nil
			}
			return notifyLevelReachedTx(e.App, e.Record.Id)
		},
	})
}

func notifyLevelReachedTx(app core.App, userID string) error {
	if _, err := app.FindCollectionByNameOrId(LevelAlerts); err != nil {
		// Databases that have not run the app beta migration have no alerts to send.
		return nil
	}
	alert, err := app.FindFirstRecordByData(LevelAlerts, "user", userID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		return err
	}
	if err := usernotification.EnsureAppBetaLevelNoticeTx(app, userID); err != nil {
		return err
	}
	return app.Delete(alert)
}

// Interest is the API view of a stored registration.
type Interest struct {
	Platform    string `json:"platform"`
	DeviceModel string `json:"deviceModel"`
	OSVersion   string `json:"osVersion"`
	Created     string `json:"created"`
	Updated     string `json:"updated"`
}

func FindInterest(app core.App, userID string) (*core.Record, error) {
	rec, err := app.FindFirstRecordByData(Interests, "user", userID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return rec, err
}

func InterestView(rec *core.Record) *Interest {
	if rec == nil {
		return nil
	}
	return &Interest{
		Platform:    rec.GetString("platform"),
		DeviceModel: rec.GetString("device_model"),
		OSVersion:   rec.GetString("os_version"),
		Created:     rec.GetString("created"),
		Updated:     rec.GetString("updated"),
	}
}

func HasLevelAlert(app core.App, userID string) (bool, error) {
	_, err := app.FindFirstRecordByData(LevelAlerts, "user", userID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// NormalizeText trims and collapses whitespace so stored device labels stay comparable.
func NormalizeText(value string) string {
	return strings.Join(strings.Fields(value), " ")
}
