package delegation

import (
	"database/sql"
	"errors"
	"fmt"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

// SynchronizeClients runs at startup after migrations. Persistent registration epochs
// prevent configuration removal/change and later restoration from resurrecting tokens.
// Work is bounded by the maximum of 128 enabled clients; secrets are never persisted.
func SynchronizeClients(app core.App, m *Manager) error {
	return app.RunInTransaction(func(tx core.App) error {
		var clients map[string]registeredClient
		if m != nil {
			clients = m.snapshot()
		}
		return synchronizeRegistrations(tx, clients)
	})
}

func synchronizeRegistrations(tx core.App, clients map[string]registeredClient) error {
	active, e := tx.FindRecordsByFilter(Registrations, "enabled=true", "", 129, 0)
	if e != nil {
		return e
	}
	if len(active) > 128 {
		return fmt.Errorf("too many active OAuth registrations")
	}
	for _, r := range active {
		_, ok := clients[r.GetString("client")]
		if !ok {
			r.Set("enabled", false)
			r.Set("epoch", random())
			if e = tx.Save(r); e != nil {
				return e
			}
		}
	}
	for _, c := range clients {
		r, e := find(tx, Registrations, "client={:client}", dbx.Params{"client": c.ID})
		if errors.Is(e, sql.ErrNoRows) {
			r, e = newRecord(tx, Registrations)
			if e != nil {
				return e
			}
			r.Set("client", c.ID)
		} else if e != nil {
			return e
		}
		if r.GetBool("enabled") && r.GetString("config_hash") == c.fingerprint {
			continue
		}
		r.Set("enabled", true)
		r.Set("config_hash", c.fingerprint)
		r.Set("epoch", random())
		if e = tx.Save(r); e != nil {
			return e
		}
	}
	return nil
}

func (m *Manager) clientHash(app core.App, c registeredClient) (string, error) {
	r, e := find(app, Registrations, "client={:client}", dbx.Params{"client": c.ID})
	if e != nil || !r.GetBool("enabled") || r.GetString("config_hash") != c.fingerprint {
		return "", &OAuthError{Code: "temporarily_unavailable", Status: 503}
	}
	if c.OwnerID != "" {
		owner, err := app.FindRecordById("user", c.OwnerID)
		if err != nil || owner.GetString("username") == "" || m.checkUser(app, owner) != nil ||
			c.CheckRegistration != nil && c.CheckRegistration(app) != nil {
			return "", &OAuthError{Code: "access_denied", Status: 403}
		}
	}
	return hash(c.fingerprint + r.GetString("epoch")), nil
}

// DeleteClientData removes the OAuth state of a permanently withdrawn developer
// inside the account closure transaction. Remove children before their parent
// grants in bulk so closure does not load every connected user's records.
func DeleteClientData(tx core.App, client string) error {
	for _, table := range []string{Codes, Tokens} {
		children := dbx.NewExp("[[grant]] IN (SELECT [[id]] FROM {{oauth_grant}} WHERE [[client]]={:client})", dbx.Params{"client": client})
		if _, err := tx.DB().Delete(table, children).Execute(); err != nil {
			return err
		}
	}
	for _, table := range []string{Requests, Grants, Usage, Registrations} {
		if _, err := tx.DB().Delete(table, dbx.HashExp{"client": client}).Execute(); err != nil {
			return err
		}
	}
	return nil
}
