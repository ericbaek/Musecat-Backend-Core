package usernotification

import (
	"database/sql"
	"errors"
	"fmt"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"

	"github.com/ericbaek/musecat-backend-core/service/messaging"
)

// MarkReadTx resolves selection inside the write transaction. An unknown or
// foreign selection cannot disclose existence or change any notification.
func MarkReadTx(tx core.App, user, id string, all bool) error {
	if all {
		return messaging.MarkNotificationsReadTx(tx, user, nil)
	}
	row, err := tx.FindFirstRecordByFilter(Inbox, "user={:user} && id={:id}", dbx.Params{"user": user, "id": id})
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	kind := row.GetString("kind")
	switch {
	case IsCommunity(kind):
		// Include older events in the same group even when the selected one
		// was already read. Equal timestamps use the inbox's ID tie-breaker.
		scope := dbx.NewExp(`kind={:kind} AND community_post={:post} AND community_thread={:thread}
			AND (created<{:created} OR (created={:created} AND id<={:id}))`, dbx.Params{
			"kind": kind, "post": row.GetString("community_post"), "thread": row.GetString("community_thread"),
			"created": row.GetString("created"), "id": row.Id,
		})
		return messaging.MarkNotificationsReadTx(tx, user, scope)
	case kind == "message":
		message, err := tx.FindRecordById(messaging.Messages, row.GetString("message"))
		if err != nil {
			return err
		}
		conversation := row.GetString("conversation")
		if message.GetString("conversation") != conversation {
			return fmt.Errorf("inconsistent message notification %s", row.Id)
		}
		return messaging.MarkMessageNotificationsReadTx(tx, user, conversation, message.GetInt("sequence"))
	default:
		return messaging.MarkNotificationsReadTx(tx, user, dbx.HashExp{"id": row.Id})
	}
}
