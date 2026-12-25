// Package roles owns the private staff and arcade assignments. A public
// developer badge, display preferences and the draft creator are unrelated.
package roles

import (
	"encoding/json"
	"slices"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

const (
	StaffRole    = "staff_role"
	ArcadeMember = "arcade_member"
	Admin        = "admin"
	Moderator    = "moderator"
	Designer     = "designer"
	Owner        = "owner"
	Manager      = "manager"
)

// AffectedUsers covers both sides of an assignment or award transfer. Hooks
// also receive a record on create and delete, when only one ID may be set.
func AffectedUsers(record *core.Record) []string {
	current, previous := record.GetString("user"), record.Original().GetString("user")
	var ids []string
	if current != "" {
		ids = append(ids, current)
	}
	if previous != "" && previous != current {
		ids = append(ids, previous)
	}
	return ids
}

// Assignments is a snapshot for one read or transaction. Manager is reserved
// by the schema, and does not imply official-account or owner privileges.
type Assignments struct {
	Admin, Moderator, Designer bool
	OwnedArcades               []string
}

func (a Assignments) Staff() bool         { return a.Admin || a.Moderator }
func (a Assignments) Official() bool      { return len(a.OwnedArcades) > 0 }
func (a Assignments) Owns(id string) bool { return id != "" && slices.Contains(a.OwnedArcades, id) }

func Load(app core.App, user *core.Record) (Assignments, error) {
	if user == nil || user.Id == "" || user.Collection().Name != "user" || user.GetBool("withdrawn") {
		return Assignments{}, nil
	}
	byID, err := LoadMany(app, []string{user.Id})
	return byID[user.Id], err
}

// LoadMany keeps author and conversation lists independent of their page size.
func LoadMany(app core.App, ids []string) (map[string]Assignments, error) {
	out := make(map[string]Assignments, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		User   string `db:"user"`
		Role   string `db:"role"`
		Arcade string `db:"arcade"`
	}
	err = app.DB().NewQuery(`
WITH subjects AS (SELECT id FROM user WHERE id IN (SELECT value FROM json_each({:ids})) AND withdrawn = false)
SELECT user, role, arcade FROM (
 SELECT s.user, s.role, '' AS arcade, s.created, s.id FROM staff_role s
 WHERE s.user IN subjects AND (s.revoked_at = '' OR s.revoked_at IS NULL)
 UNION ALL
 SELECT m.user, m.role, m.arcade, m.created, m.id FROM arcade_member m JOIN arcade a ON a.id = m.arcade
 WHERE m.user IN subjects AND m.role = 'owner' AND (m.revoked_at = '' OR m.revoked_at IS NULL)
) ORDER BY created, id`).Bind(dbx.Params{"ids": string(raw)}).All(&rows)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		a := out[row.User]
		switch row.Role {
		case Admin:
			a.Admin = true
		case Moderator:
			a.Moderator = true
		case Designer:
			a.Designer = true
		case Owner:
			if row.Arcade != "" {
				a.OwnedArcades = append(a.OwnedArcades, row.Arcade)
			}
		}
		out[row.User] = a
	}
	return out, nil
}

// Responders returns current official accounts for the specified arcade and,
// when requested, strict staff. The union deduplicates staff who also own it.
func Responders(app core.App, arcadeID string, includeStaff bool, limit int) ([]*core.Record, error) {
	col, err := app.FindCollectionByNameOrId("user")
	if err != nil {
		return nil, err
	}
	q := app.RecordQuery(col).AndWhere(dbx.NewExp(`withdrawn=false AND id IN (
 SELECT m.user FROM arcade_member m JOIN arcade a ON a.id=m.arcade
 WHERE m.arcade={:arcade} AND m.role='owner' AND (m.revoked_at='' OR m.revoked_at IS NULL)
 UNION
 SELECT s.user FROM staff_role s WHERE {:staff}=1 AND s.role IN ('admin','moderator') AND (s.revoked_at='' OR s.revoked_at IS NULL)
)`, dbx.Params{"arcade": arcadeID, "staff": includeStaff})).OrderBy("created", "id")
	if limit > 0 {
		q.Limit(int64(limit))
	}
	var users []*core.Record
	if err := q.All(&users); err != nil {
		return nil, err
	}
	return users, nil
}

func AddOwnerTx(app core.App, userID, arcadeID, grantedBy string) error {
	col, err := app.FindCollectionByNameOrId(ArcadeMember)
	if err != nil {
		return err
	}
	r := core.NewRecord(col)
	r.Set("user", userID)
	r.Set("arcade", arcadeID)
	r.Set("role", Owner)
	r.Set("granted_by", grantedBy)
	return app.Save(r)
}

// RevokeAllTx retains the history when an account is withdrawn.
func RevokeAllTx(app core.App, userID string, now time.Time) error {
	for _, col := range []string{StaffRole, ArcadeMember} {
		collection, err := app.FindCollectionByNameOrId(col)
		if err != nil {
			return err
		}
		var rows []*core.Record
		if err := app.RecordQuery(collection).AndWhere(dbx.NewExp("user={:user} AND (revoked_at='' OR revoked_at IS NULL)", dbx.Params{"user": userID})).All(&rows); err != nil {
			return err
		}
		for _, row := range rows {
			row.Set("revoked_at", now)
			if col == StaffRole {
				row.Set("revoked_by", userID)
			}
			if err := app.Save(row); err != nil {
				return err
			}
		}
	}
	return nil
}

func (a Assignments) CanCreateArcadeAccount() bool { return a.Staff() || a.Designer }
func (a Assignments) CanManage(arcadeID string) bool {
	return arcadeID != "" && (a.Staff() || a.Owns(arcadeID))
}
