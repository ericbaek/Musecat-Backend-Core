// Package connections owns external account linking, independently of game data and partner grants.
package connections

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

const (
	Accounts = "external_account_connection"
	Services = "external_service_connection"
	Requests = "external_connection_request"
)

// EnsureSchema is shared schema only. Core bootstraps fresh databases; Full owns existing DB migrations.
// Existing incompatible collections fail closed instead of changing their rules or data.
func EnsureSchema(app core.App) error {
	return app.RunInTransaction(func(tx core.App) error {
		users, err := tx.FindCollectionByNameOrId("user")
		if err != nil {
			return err
		}
		if !users.IsAuth() {
			return fmt.Errorf("user must be an auth collection")
		}
		account := core.NewBaseCollection(Accounts)
		account.Fields.Add(
			&core.RelationField{Name: "user", CollectionId: users.Id, Required: true, MaxSelect: 1, CascadeDelete: true},
			&core.TextField{Name: "provider", Required: true, Max: 128},
			&core.TextField{Name: "issuer", Required: true, Max: 2048},
			&core.TextField{Name: "subject", Required: true, Max: 64, Hidden: true},
			&core.JSONField{Name: "scopes", MaxSize: 16384},
			&core.TextField{Name: "config_hash", Required: true, Hidden: true, Max: 64},
			&core.TextField{Name: "generation", Required: true, Hidden: true, Max: 64},
			&core.TextField{Name: "version", Required: true, Max: 64},
			&core.TextField{Name: "credentials", Hidden: true, Max: 65536},
			&core.AutodateField{Name: "created", OnCreate: true},
			&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true},
		)
		account.AddIndex("idx_external_account_identity", true, "issuer, subject", "")
		account.AddIndex("idx_external_account_user_issuer", true, "user, issuer", "")
		if err := EnsureLockedCollection(tx, account); err != nil {
			return err
		}
		account, err = tx.FindCollectionByNameOrId(Accounts)
		if err != nil {
			return err
		}
		service := core.NewBaseCollection(Services)
		service.Fields.Add(
			&core.RelationField{Name: "connection", CollectionId: account.Id, Required: true, MaxSelect: 1, CascadeDelete: true},
			&core.TextField{Name: "service", Required: true, Max: 128},
			&core.SelectField{Name: "visibility", Required: true, Values: []string{"private", "public"}, MaxSelect: 1},
			&core.JSONField{Name: "fields", MaxSize: 16384},
			&core.AutodateField{Name: "created", OnCreate: true},
			&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true},
		)
		service.AddIndex("idx_external_service_connection", true, "connection, service", "")
		if err := EnsureLockedCollection(tx, service); err != nil {
			return err
		}
		request := core.NewBaseCollection(Requests)
		request.Fields.Add(
			&core.RelationField{Name: "user", CollectionId: users.Id, Required: true, MaxSelect: 1, CascadeDelete: true},
			&core.TextField{Name: "provider", Required: true, Max: 128},
			&core.TextField{Name: "issuer", Required: true, Max: 2048},
			&core.TextField{Name: "state_hash", Required: true, Hidden: true, Max: 64},
			&core.TextField{Name: "session_hash", Required: true, Hidden: true, Max: 64},
			&core.TextField{Name: "config_hash", Required: true, Hidden: true, Max: 64},
			&core.TextField{Name: "verifier", Hidden: true, Max: 1024},
			&core.JSONField{Name: "scopes", MaxSize: 16384},
			&core.JSONField{Name: "services", MaxSize: 16384},
			&core.SelectField{Name: "status", Required: true, Values: []string{"pending", "exchanging"}, MaxSelect: 1},
			&core.DateField{Name: "expires", Required: true},
			&core.AutodateField{Name: "created", OnCreate: true},
		)
		request.AddIndex("idx_external_request_state", true, "state_hash", "")
		request.AddIndex("idx_external_request_user_issuer", true, "user, issuer", "")
		request.AddIndex("idx_external_request_expires", false, "expires", "")
		if err := EnsureLockedCollection(tx, request); err != nil {
			return err
		}
		if err := ensureRecordSchema(tx); err != nil {
			return err
		}
		return ensureArchiveSchema(tx, account.Id)
	})
}

// EnsureLockedCollection creates a locked base collection on a fresh database or verifies
// that an existing one is compatible (locked rules, identical fields, indexes present).
func EnsureLockedCollection(app core.App, want *core.Collection) error {
	got, err := app.FindCollectionByNameOrId(want.Name)
	if errors.Is(err, sql.ErrNoRows) {
		return app.Save(want)
	}
	if err != nil {
		return err
	}
	if !got.IsBase() || got.System || got.ListRule != nil || got.ViewRule != nil || got.CreateRule != nil || got.UpdateRule != nil || got.DeleteRule != nil {
		return fmt.Errorf("%s must be a locked base collection", want.Name)
	}
	for _, field := range want.Fields {
		actual := got.Fields.GetByName(field.GetName())
		if actual == nil {
			return fmt.Errorf("missing %s.%s", want.Name, field.GetName())
		}
		a, _ := json.Marshal(actual)
		b, _ := json.Marshal(field)
		var left, right map[string]any
		if err := json.Unmarshal(a, &left); err != nil {
			return err
		}
		if err := json.Unmarshal(b, &right); err != nil {
			return err
		}
		delete(left, "id")
		delete(right, "id")
		if !reflect.DeepEqual(left, right) {
			return fmt.Errorf("incompatible %s.%s", want.Name, field.GetName())
		}
	}
	for _, index := range want.Indexes {
		found := false
		for _, actual := range got.Indexes {
			if actual == index {
				found = true
			}
		}
		if !found {
			return fmt.Errorf("%s index mismatch: %s", want.Name, index)
		}
	}
	return nil
}

// ensureRecordSchema adds the locked record cache. Core bootstraps fresh databases;
// Full owns the guarded existing-database migration.
func ensureRecordSchema(app core.App) error {
	return app.RunInTransaction(func(tx core.App) error {
		account, err := tx.FindCollectionByNameOrId(Accounts)
		if err != nil {
			return err
		}
		c := core.NewBaseCollection(Records)
		c.Fields.Add(
			&core.RelationField{Name: "connection", CollectionId: account.Id, Required: true, MaxSelect: 1, CascadeDelete: true},
			&core.TextField{Name: "service", Required: true, Max: 128},
			&core.SelectField{Name: "status", Required: true, MaxSelect: 1, Values: []string{RecordOK, RecordPrivate, RecordUnavailable, RecordUnsupported}},
			&core.TextField{Name: "error", Max: 64},
			&core.TextField{Name: "detail", Hidden: true, Max: 16 << 20},
			&core.TextField{Name: "payload", Hidden: true, Max: 2 * recordMaxBytes},
			&core.DateField{Name: "source_updated"},
			&core.DateField{Name: "fetched", Required: true},
			&core.DateField{Name: "retry_at"},
			&core.AutodateField{Name: "created", OnCreate: true},
			&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true},
		)
		c.AddIndex("idx_external_record_connection_service", true, "connection, service", "")
		c.AddIndex("idx_external_record_fetched", false, "status, fetched", "")
		return EnsureLockedCollection(tx, c)
	})
}

// DeleteUserData is called by the account withdrawal transaction even when
// linking is disabled. Deleting an account cascades to consents and cards.
func DeleteUserData(tx core.App, userID string) error {
	for _, name := range []string{Requests, Accounts} {
		rows, err := tx.FindRecordsByFilter(name, "user={:uid}", "", 0, 0, dbx.Params{"uid": userID})
		if err != nil {
			return err
		}
		for _, row := range rows {
			if err := tx.Delete(row); err != nil {
				return err
			}
		}
	}
	return nil
}
