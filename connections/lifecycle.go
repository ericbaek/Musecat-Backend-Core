package connections

import (
	"context"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

// RegisterLifecycle runs once per executable. The after-success hook also
// covers account withdrawal, without calling the provider in a write transaction.
func (m *Manager) RegisterLifecycle(app core.App, active func(core.App, *core.Record) error) {
	if m == nil {
		return
	}
	m.registerImporter(app, active)
	if p, ok := m.lookup("maishift"); ok && p.Adapter == "maishift" {
		var checks maishiftRechecks
		app.Cron().MustAdd("maishift_authorizations", "* * * * *", func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if err := checks.run(ctx, app, m); err != nil {
				app.Logger().Warn("Could not verify maishift authorizations")
			}
		})
	}
	app.OnRecordAfterDeleteSuccess(Accounts).BindFunc(func(e *core.RecordEvent) error {
		p, ok := m.lookup(e.Record.GetString("provider"))
		var c credentials
		if ok && p.binding() == e.Record.GetString("config_hash") && m.open(e.Record.GetString("credentials"), credentialPurpose(e.Record), &c) == nil {
			m.revoke(p, c)
		}
		return e.Next()
	})
	app.Cron().MustAdd("connection_requests", "*/5 * * * *", func() {
		_, err := app.DB().NewQuery("DELETE FROM external_connection_request WHERE expires <= {:now}").Bind(dbx.Params{"now": time.Now().UTC().Format("2006-01-02 15:04:05.000Z")}).Execute()
		if err != nil {
			app.Logger().Warn("Could not expire external account requests")
		}
	})
	app.Cron().MustAdd("connection_cards", "* * * * *", func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		if err := m.refreshPublic(ctx, app, active); err != nil {
			app.Logger().Warn("Could not update external record cards")
		}
	})
}
