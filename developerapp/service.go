package developerapp

import (
	"database/sql"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/security"

	"github.com/ericbaek/musecat-backend-core/delegation"
	"github.com/ericbaek/musecat-backend-core/service/access"
	"github.com/ericbaek/musecat-backend-core/service/awards"
)

const (
	maxOwned   = 8
	maxTesters = 10
	pageSize   = 25
)

type operation string

const (
	create     operation = "created"
	update     operation = "updated"
	setTesters operation = "testers"
	submit     operation = "submitted"
	rotate     operation = "secret_generated"
	approve    operation = "approved"
	reject     operation = "rejected"
	suspend    operation = "suspended"
	reinstate  operation = "reinstated"
	pausePick  operation = "pick_paused"
	resumePick operation = "pick_resumed"
)

func (o operation) review() bool {
	return o == approve || o == reject || o == suspend || o == reinstate || o == pausePick || o == resumePick
}

type change struct {
	op      operation
	id      string
	version int
	form    *Form
	testers []string
	note    string
}

func requireMember(app core.App, actor string) error {
	member, err := awards.DeveloperMember(app, actor)
	if err != nil {
		return err
	}
	if !member {
		return errForbidden
	}
	return nil
}

func getRow(app core.App, id, actor string, review bool) (*core.Record, error) {
	if !appID.MatchString(id) {
		return nil, errMissing
	}
	row, err := app.FindRecordById(Applications, id)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !review && row.GetString("owner") != actor {
		return nil, errMissing
	}
	return row, err
}

func newRow(app core.App, actor string) (*core.Record, error) {
	count, err := app.CountRecords(Applications, dbx.HashExp{"owner": actor})
	if err != nil {
		return nil, err
	}
	if count >= maxOwned {
		return nil, errConflict
	}
	col, err := app.FindCollectionByNameOrId(Applications)
	if err != nil {
		return nil, err
	}
	row := core.NewRecord(col)
	row.Set("owner", actor)
	row.Set("testers", []string{})
	return row, nil
}

// mutate serializes state, audit history and OAuth epoch changes in one DB write.
// An existing approval remains untouched while a new version is being reviewed.
func mutate(app core.App, m *delegation.Manager, actor string, c change) (result, error) {
	var out result
	c.note = strings.TrimSpace(c.note)
	if utf8.RuneCountInString(c.note) > 500 || (c.op == reject || c.op == suspend || c.op == pausePick) && c.note == "" {
		return out, errInvalid
	}
	if c.op == create || c.op == update {
		if c.form == nil || c.form.validate() != nil {
			return out, errInvalid
		}
	}
	err := app.RunInTransaction(func(tx core.App) error {
		user, err := activeUser(tx, actor)
		if err != nil {
			return err
		}
		if c.op.review() && !access.IsStaff(tx, user) {
			return errForbidden
		}
		if !c.op.review() {
			if err := requireMember(tx, actor); err != nil {
				return err
			}
		}
		var row *core.Record
		if c.op == create {
			row, err = newRow(tx, actor)
		} else {
			row, err = getRow(tx, c.id, actor, c.op.review())
		}
		if err != nil {
			return err
		}
		if c.op.review() && row.GetString("owner") == actor {
			return errForbidden
		}
		if c.version != row.GetInt("version") {
			return errConflict
		}

		wasActive := row.GetBool("oauth_active")
		secret, refresh, err := apply(tx, m, row, c)
		if err != nil {
			return err
		}
		row.Set("version", c.version+1)
		if refresh {
			live, _, err := activeForm(row)
			if err != nil {
				return err
			}
			row.Set("oauth_active", live != nil && len(live.Scopes) > 0 && row.GetString("secret_hash") != "")
		}
		if refresh || c.op == pausePick || c.op == resumePick {
			// Selection-only interventions leave OAuth credentials and grants
			// unchanged. Rotate even when no pending rows exist to fence races.
			row.Set("epoch", security.RandomString(43))
			if _, err := tx.DB().Delete("explorer_request", dbx.HashExp{"client": "mc_" + row.Id}).Execute(); err != nil {
				return err
			}
		}
		if err := tx.Save(row); err != nil {
			return err
		}
		if c.op == create {
			if _, exists := m.Client("mc_" + row.Id); exists {
				return errConflict
			}
		}
		if err := recordEvent(tx, row, actor, c); err != nil {
			return err
		}
		if refresh && (wasActive || row.GetBool("oauth_active")) {
			if err := SynchronizeClients(tx, m); err != nil {
				return err
			}
		}
		out.Secret = secret
		out.App, err = detail(tx, row, actor)
		if err == nil && secret != "" && !out.App.HasSecret {
			return errUnavailable
		}
		return err
	})
	if err != nil {
		return result{}, err
	}
	return out, nil
}

func apply(app core.App, m *delegation.Manager, row *core.Record, c change) (secret string, refresh bool, err error) {
	status := row.GetString("status")
	if (status == Suspended) != (c.op == reinstate) {
		return "", false, errConflict
	}
	live, e := readForm(row, "approved_form")
	if e != nil {
		return "", false, e
	}
	// A test key belongs to a single unreviewed form. Neither approval of
	// that same form nor restoration after suspension can promote or revive it.
	if live == nil && row.GetString("secret_hash") != "" && (c.op == update || c.op == approve || c.op == reject || c.op == suspend) {
		row.Set("secret_hash", "")
		refresh = true
	}
	if c.op == create || c.op == update {
		row.Set("form", c.form)
		row.Set("status", Draft)
		row.Set("review_note", "")
		return "", refresh, nil
	}
	// Picker interventions have their own event notes. Preserve any feedback
	// on the current submission even when an earlier approval is still live.
	if c.op.review() && c.op != pausePick && c.op != resumePick {
		row.Set("review_note", c.note)
	}
	if c.op == suspend {
		row.Set("previous_status", status)
		row.Set("status", Suspended)
		return "", true, nil
	}
	if c.op == reinstate || c.op == approve || c.op == resumePick {
		if _, e := activeUser(app, row.GetString("owner")); e != nil {
			return "", false, errForbidden
		}
		if live == nil && requireMember(app, row.GetString("owner")) != nil {
			return "", false, errForbidden
		}
	}
	form, e := readForm(row, "form")
	if e != nil || form == nil {
		return "", false, errUnavailable
	}
	switch c.op {
	case pausePick, resumePick:
		paused := c.op == pausePick
		if live == nil || !live.ExplorerPick || row.GetBool("pick_paused") == paused {
			return "", false, errConflict
		}
		row.Set("pick_paused", paused)
	case setTesters:
		if !form.Development && (live == nil || !live.Development) {
			return "", false, errConflict
		}
		ids, e := resolveTesters(app, row.GetString("owner"), c.testers)
		if e != nil {
			return "", false, e
		}
		row.Set("testers", ids)
		refresh = live != nil && live.Development || live == nil && row.GetString("secret_hash") != ""
	case submit:
		if status != Draft && status != Rejected {
			return "", false, errConflict
		}
		row.Set("status", Submitted)
		row.Set("review_note", "")
	case rotate:
		registration, _, err := activeForm(row)
		if err != nil {
			return "", false, err
		}
		if registration == nil {
			return "", false, errConflict
		}
		if len(registration.Scopes) > 0 && !m.OIDCEnabled() {
			return "", false, errUnavailable
		}
		secret = security.RandomString(48)
		row.Set("secret_hash", hashSecret(secret))
		refresh = true
	case approve:
		if status != Submitted {
			return "", false, errConflict
		}
		if len(form.Scopes) > 0 && !m.OIDCEnabled() {
			return "", false, errUnavailable
		}
		// A development credential must not silently become a production one.
		if live != nil && live.Development != form.Development {
			row.Set("secret_hash", "")
		}
		row.Set("approved_form", form)
		row.Set("status", Approved)
		if !form.Development {
			row.Set("testers", []string{})
		}
		refresh = true
	case reject:
		if status != Submitted {
			return "", false, errConflict
		}
		row.Set("status", Rejected)
	case reinstate:
		previous := row.GetString("previous_status")
		if previous == "" || previous == Suspended {
			return "", false, errConflict
		}
		row.Set("status", previous)
		row.Set("previous_status", "")
		refresh = true
	default:
		return "", false, errInvalid
	}
	return secret, refresh, nil
}

func resolveTesters(app core.App, owner string, names []string) ([]string, error) {
	if names == nil || len(names) > maxTesters {
		return nil, errInvalid
	}
	ids := make([]string, 0, len(names))
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" || len(name) > 128 {
			return nil, errInvalid
		}
		user, err := app.FindFirstRecordByFilter("user", "username={:username}", dbx.Params{"username": name})
		if err != nil || user.GetString("username") != name || owner == user.Id || slices.Contains(ids, user.Id) {
			return nil, errInvalid
		}
		if checked, err := access.ActiveViewer(app, user); err != nil || checked == nil {
			return nil, errInvalid
		}
		ids = append(ids, user.Id)
	}
	slices.Sort(ids)
	return ids, nil
}

func recordEvent(app core.App, row *core.Record, actor string, c change) error {
	col, err := app.FindCollectionByNameOrId(Events)
	if err != nil {
		return err
	}
	record := core.NewRecord(col)
	record.Set("application", row.Id)
	record.Set("actor", actor)
	record.Set("kind", string(c.op))
	record.Set("note", c.note)
	record.Set("version", row.GetInt("version"))
	return app.Save(record)
}
