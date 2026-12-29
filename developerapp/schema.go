// Package developerapp manages reviewed, server-side client registrations.
// It never imports the bootstrap runner and can be used by Full's forward migration.
package developerapp

import (
	"fmt"

	"github.com/pocketbase/pocketbase/core"

	"github.com/ericbaek/musecat-backend-core/delegation"
	"github.com/ericbaek/musecat-backend-core/developerapp/ownership"
)

const (
	Applications = ownership.Applications
	Events       = ownership.Events

	Draft     = "draft"
	Submitted = "submitted"
	Approved  = "approved"
	Rejected  = "rejected"
	Suspended = "suspended"
)

// EnsureSchema also verifies every access rule, required field and index on rerun.
// Owner IDs stay stable across username changes. Only the API returns selected fields.
func EnsureSchema(app core.App) error {
	return app.RunInTransaction(func(tx core.App) error {
		users, err := tx.FindCollectionByNameOrId("user")
		if err != nil {
			return err
		}
		_, usernameOK := users.Fields.GetByName("username").(*core.TextField)
		_, withdrawnOK := users.Fields.GetByName("withdrawn").(*core.BoolField)
		if !users.IsAuth() || !usernameOK || !withdrawnOK {
			return fmt.Errorf("developer apps require user auth, username and withdrawal status")
		}
		if err := delegation.CheckClientStorage(tx); err != nil {
			return err
		}
		apps := core.NewBaseCollection(Applications)
		apps.Fields.Add(
			&core.TextField{Name: "owner", Hidden: true, Required: true, Max: 128},
			&core.NumberField{Name: "version", Required: true, OnlyInt: true},
			&core.SelectField{Name: "status", Required: true, MaxSelect: 1, Values: []string{Draft, Submitted, Approved, Rejected, Suspended}},
			&core.SelectField{Name: "previous_status", Hidden: true, MaxSelect: 1, Values: []string{Draft, Submitted, Approved, Rejected}},
			&core.JSONField{Name: "form", Hidden: true, Required: true, MaxSize: 65536},
			&core.JSONField{Name: "approved_form", Hidden: true, MaxSize: 65536},
			&core.JSONField{Name: "testers", Hidden: true, MaxSize: 4096},
			&core.TextField{Name: "review_note", Hidden: true, Max: 500},
			&core.TextField{Name: "secret_hash", Hidden: true, Max: 64},
			&core.BoolField{Name: "oauth_active", Hidden: true},
			&core.BoolField{Name: "pick_paused", Hidden: true},
			&core.TextField{Name: "epoch", Hidden: true, Max: 64},
			&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true},
		)
		apps.AddIndex("idx_developer_app_owner", false, "owner, updated", "")
		apps.AddIndex("idx_developer_app_review", false, "status, updated", "")
		apps.AddIndex("idx_developer_app_oauth", false, "oauth_active", "")
		if err := delegation.EnsureLockedCollection(tx, apps); err != nil {
			return err
		}

		events := core.NewBaseCollection(Events)
		events.Fields.Add(
			&core.TextField{Name: "application", Hidden: true, Required: true, Max: 128},
			&core.TextField{Name: "actor", Hidden: true, Required: true, Max: 128},
			&core.NumberField{Name: "version", OnlyInt: true, Required: true},
			&core.SelectField{Name: "kind", Required: true, MaxSelect: 1, Values: []string{"created", "updated", "testers", "submitted", "approved", "rejected", "suspended", "reinstated", "secret_generated", "pick_paused", "pick_resumed"}},
			&core.TextField{Name: "note", Hidden: true, Max: 500},
			&core.AutodateField{Name: "created", OnCreate: true},
		)
		events.AddIndex("idx_developer_app_event_version", true, "application, version", "")
		return delegation.EnsureLockedCollection(tx, events)
	})
}
