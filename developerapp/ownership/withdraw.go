// Package ownership handles developer data cleanup in the account withdrawal
// transaction, independently of whether the optional console routes are registered.
package ownership

import (
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"

	"github.com/ericbaek/musecat-backend-core/delegation"
)

const (
	Applications = "developer_app"
	Events       = "developer_app_event"
)

// DeleteUserData removes the owner's registrations including contact details and
// revokes grants to those clients. A withdrawn tester's immutable ID is inert,
// cannot be reassigned, and is omitted when projecting other owners' tester lists.
func DeleteUserData(tx core.App, userID string) error {
	if _, err := tx.DB().Delete("explorer_request", dbx.HashExp{"account": userID}).Execute(); err != nil {
		return err
	}
	apps, err := tx.FindRecordsByFilter(Applications, "owner={:user}", "", 0, 0, dbx.Params{"user": userID})
	if err != nil {
		return err
	}
	for _, app := range apps {
		client := "mc_" + app.Id
		if err := delegation.DeleteClientData(tx, client); err != nil {
			return err
		}
		for _, table := range []string{"explorer_request", "explorer_usage"} {
			if _, err := tx.DB().Delete(table, dbx.HashExp{"client": client}).Execute(); err != nil {
				return err
			}
		}
		if _, err := tx.DB().Delete(Events, dbx.HashExp{"application": app.Id}).Execute(); err != nil {
			return err
		}
		if err := tx.Delete(app); err != nil {
			return err
		}
	}
	return nil
}
