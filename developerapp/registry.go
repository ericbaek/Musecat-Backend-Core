package developerapp

import (
	"fmt"
	"slices"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"

	"github.com/ericbaek/musecat-backend-core/delegation"
	"github.com/ericbaek/musecat-backend-core/service/awards"
)

// Membership is revocable independently of the app. A re-grant updates
// earned_at on the same award, so require a key issued in the current term.
// Both timestamps are server-written PocketBase UTC dates.
func checkTestKey(app core.App, owner, id string) error {
	var ok bool
	err := app.DB().NewQuery(`SELECT EXISTS (
		SELECT 1 FROM ` + awards.CollectionUserAward + ` AS a
		JOIN ` + Events + ` AS e ON e.application={:id} AND e.kind={:issued}
		WHERE a.user={:owner} AND a.award={:award} AND a.season=''
		AND COALESCE(a.revoked_at,'')='' AND e.created>=a.earned_at
	)`).Bind(dbx.Params{"owner": owner, "award": awards.AwardDeveloper, "id": id, "issued": string(rotate)}).Row(&ok)
	if err != nil {
		return err
	}
	if !ok {
		return errForbidden
	}
	return nil
}

// SynchronizeClients combines static and console registrations before the first
// epoch synchronization. Calling static synchronization first would revoke every
// reviewed grant on each restart. Changes call this inside the same transaction.
func SynchronizeClients(app core.App, m *delegation.Manager) error {
	return app.RunInTransaction(func(tx core.App) error {
		if m == nil {
			return delegation.SynchronizeClients(tx, nil)
		}
		// Console OAuth apps require OIDC. Removing signing keys must not leave
		// non-identity scopes usable through a previously approved registration.
		if !m.OIDCEnabled() {
			return m.Reload(tx, nil)
		}
		// Picker-only clients never consume a slot in the OAuth registry.
		rows, err := tx.FindRecordsByFilter(Applications, "oauth_active=true", "id", 129, 0)
		if err != nil {
			return err
		}
		if len(rows) > 128 {
			return fmt.Errorf("too many dynamic OAuth registrations")
		}
		clients := make([]delegation.Client, 0, len(rows))
		for _, row := range rows {
			f, testing, err := activeForm(row)
			if err != nil || f == nil || len(f.Scopes) == 0 || row.GetString("secret_hash") == "" {
				return fmt.Errorf("inconsistent active OAuth registration")
			}
			ownerID := row.GetString("owner")
			if ownerID == "" {
				return fmt.Errorf("missing developer owner")
			}
			var testers []string
			if f.Development {
				testers, err = audience(row)
				if err != nil {
					return err
				}
				slices.Sort(testers)
				testers = append(testers, ownerID)
			}
			client := delegation.Client{
				ID: "mc_" + row.Id, OwnerID: ownerID, Name: f.Name, Description: f.Description, RedirectURIs: f.RedirectURIs,
				Development: f.Development, AllowedUserIDs: testers, Scopes: f.Scopes, PolicyURI: f.PolicyURI, SecretHash: row.GetString("secret_hash"),
			}
			if testing {
				id := row.Id
				client.CheckRegistration = func(current core.App) error { return checkTestKey(current, ownerID, id) }
				if err := client.CheckRegistration(tx); err == errForbidden {
					continue
				} else if err != nil {
					return err
				}
			}
			clients = append(clients, client)
		}
		return m.Reload(tx, clients)
	})
}
