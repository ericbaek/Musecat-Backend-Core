package messaging

import (
	"database/sql"
	"errors"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/router"
)

// A missing preference is the default. Only an explicit "everyone" permits
// delivery for an existing record, including any unrecognized legacy value.
func dmPreference(app core.App, user string) (*core.Record, string, error) {
	r, err := app.FindFirstRecordByFilter(Preferences, "user={:u}", dbx.Params{"u": user})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "everyone", nil
	}
	if err != nil || r.GetString("receive") != "everyone" {
		return r, "nobody", err
	}
	return r, "everyone", nil
}

// Receive is fail-closed for delivery decisions. The settings API must also
// distinguish an unavailable store from a deliberate opt-out.
func Receive(app core.App, user string) string {
	_, receive, _ := dmPreference(app, user)
	return receive
}

func ReceivePreference(app core.App, user string) (string, error) {
	_, receive, err := dmPreference(app, user)
	return receive, err
}

func Preference(app core.App, user, receive string) error {
	if receive != "nobody" && receive != "everyone" {
		return apis.NewBadRequestError("Invalid receive preference.", nil)
	}
	return app.RunInTransaction(func(tx core.App) error {
		if _, err := ActiveUser(tx, user); err != nil {
			return err
		}
		r, current, err := dmPreference(tx, user)
		if err != nil || current == receive {
			return err
		}
		if r == nil {
			_, err = record(tx, Preferences, map[string]any{"user": user, "receive": receive})
		} else {
			r.Set("receive", receive)
			err = tx.Save(r)
		}
		if err != nil {
			return err
		}

		// Only an existing DM peer has a conversation summary whose sender
		// identities depend on this preference. Inquiries are independent.
		var peers []string
		err = tx.DB().NewQuery(`SELECT DISTINCT peer.party_id
			FROM messaging_party own
			JOIN messaging_conversation c ON c.id=own.conversation AND c.kind='dm'
			JOIN messaging_party peer ON peer.conversation=c.id AND peer.party_type='user'
			WHERE own.party_type='user' AND own.party_id={:user} AND peer.party_id!={:user}`).
			Bind(dbx.Params{"user": user}).Column(&peers)
		if err != nil {
			return err
		}
		invalidateAfterCommit(tx, "resync", append(peers, user)...)
		return nil
	})
}

func Block(app core.App, user, other string, remove bool) error {
	if user == other {
		return apis.NewBadRequestError("Cannot block yourself.", nil)
	}
	return app.RunInTransaction(func(tx core.App) error {
		if _, err := ActiveUser(tx, user); err != nil {
			return err
		}
		row, err := tx.FindFirstRecordByFilter(Blocks, "user={:u} && blocked_user={:b}", dbx.Params{"u": user, "b": other})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		exists := err == nil
		if (remove && !exists) || (!remove && exists) {
			return nil
		}
		if remove {
			if err = tx.Delete(row); err != nil {
				return err
			}
		} else {
			if _, err = tx.FindRecordById("user", other); errors.Is(err, sql.ErrNoRows) {
				return apis.NewNotFoundError("User not found.", nil)
			} else if err != nil {
				return err
			}
			n, err := tx.CountRecords(Blocks, dbx.HashExp{"user": user})
			if err != nil {
				return err
			}
			if n >= 100 {
				return router.NewApiError(429, "Block limit reached.", nil)
			}
			if _, err = record(tx, Blocks, map[string]any{"user": user, "blocked_user": other}); err != nil {
				return err
			}
		}
		invalidateAfterCommit(tx, "resync", user, other)
		return nil
	})
}
