package messaging

import (
	"errors"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

// MarkNotificationsReadTx changes only the account's unread bit. A nil scope
// means its entire inbox. This set update bypasses record callbacks, so publish
// the same invalidation once after commit, only if something actually changed.
func MarkNotificationsReadTx(tx core.App, user string, scope dbx.Expression) error {
	if tx.TxInfo() == nil || user == "" {
		return errors.New("notification acknowledgment requires a transaction and user")
	}
	where := dbx.And(dbx.HashExp{"user": user, "read": false}, scope)
	result, err := tx.DB().Update("user_notification", dbx.Params{"read": true}, where).Execute()
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n > 0 {
		invalidateAfterCommit(tx, "notifications.changed", user)
	}
	return nil
}

// MarkMessageNotificationsReadTx is shared by the conversation read cursor
// and inbox selection. Later arrivals in the same conversation stay unread.
func MarkMessageNotificationsReadTx(tx core.App, user, conversation string, through int) error {
	return MarkNotificationsReadTx(tx, user, dbx.NewExp(`kind='message' AND conversation={:conversation} AND
		message IN (SELECT id FROM messaging_message WHERE conversation={:conversation} AND sequence<={:through})`,
		dbx.Params{"conversation": conversation, "through": through}))
}
