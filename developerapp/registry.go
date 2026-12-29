package developerapp

import (
	"fmt"
	"slices"

	"github.com/pocketbase/pocketbase/core"

	"github.com/ericbaek/musecat-backend-core/delegation"
)

// SynchronizeClients combines static and approved registrations before the first
// epoch synchronization. Calling static synchronization first would revoke every
// reviewed grant on each restart. Changes call this inside the same transaction.
func SynchronizeClients(app core.App, m *delegation.Manager) error {
	return app.RunInTransaction(func(tx core.App) error {
		if m == nil {
			return delegation.SynchronizeClients(tx, nil)
		}
		// Reviewed OAuth apps require OIDC. Removing signing keys must not leave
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
			f, err := readForm(row, "approved_form")
			if err != nil || f == nil || len(f.Scopes) == 0 || row.GetString("status") == Suspended || row.GetString("secret_hash") == "" {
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
			clients = append(clients, delegation.Client{
				ID: "mc_" + row.Id, OwnerID: ownerID, Name: f.Name, Description: f.Description, RedirectURIs: f.RedirectURIs,
				Development: f.Development, AllowedUserIDs: testers, Scopes: f.Scopes, PolicyURI: f.PolicyURI, SecretHash: row.GetString("secret_hash"),
			})
		}
		return m.Reload(tx, clients)
	})
}
