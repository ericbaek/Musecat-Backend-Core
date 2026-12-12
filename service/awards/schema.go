package awards

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

const (
	CollectionUserAward    = "user_award"
	CollectionStaffRole    = "staff_role"
	CollectionArcadeMember = "arcade_member"
)

// Sources record how an award row came to exist.
const (
	SourceAuto      = "auto"
	SourceMigration = "migration"
	SourceManual    = "manual"
)

// StaffRoles replace the developer/moderator/designer user tags. "admin" is the
// former internal "developer" tag, renamed so it cannot be confused with
// external app developers.
var StaffRoles = []string{"admin", "moderator", "designer"}

// ArcadeMemberRoles replace the arcade_owner tag plus user.owns.
var ArcadeMemberRoles = []string{"owner", "manager"}

// EnsureSchema creates the locked award, staff role and arcade member
// collections. It is idempotent and shared by the Core and Full migrations.
func EnsureSchema(app core.App) error {
	return app.RunInTransaction(func(tx core.App) error {
		user, err := tx.FindCollectionByNameOrId("user")
		if err != nil {
			return err
		}
		arcade, err := tx.FindCollectionByNameOrId("arcade")
		if err != nil {
			return err
		}
		awards, err := ensureCollection(tx, CollectionUserAward, []core.Field{
			&core.RelationField{Name: "user", CollectionId: user.Id, Required: true, MaxSelect: 1, CascadeDelete: true},
			&core.TextField{Name: "award", Required: true, Max: 64},
			&core.TextField{Name: "season", Max: 16},
			&core.NumberField{Name: "tier", OnlyInt: true},
			&core.SelectField{Name: "source", Values: []string{SourceAuto, SourceMigration, SourceManual}, MaxSelect: 1},
			&core.DateField{Name: "earned_at"},
			&core.DateField{Name: "perks_until"},
			&core.JSONField{Name: "meta", MaxSize: 16 << 10},
			&core.BoolField{Name: "quiet"},
			&core.DateField{Name: "seen_at"},
			&core.DateField{Name: "revoked_at"},
			&core.RelationField{Name: "revoked_by", CollectionId: user.Id, MaxSelect: 1},
			&core.TextField{Name: "revoke_reason", Max: 500},
			&core.AutodateField{Name: "created", OnCreate: true},
			&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true},
		})
		if err != nil {
			return err
		}
		awards.AddIndex("idx_user_award_unique", true, "user, award, season", "")
		awards.AddIndex("idx_user_award_award", false, "award, season, earned_at", "")
		if err := tx.Save(awards); err != nil {
			return err
		}

		roles, err := ensureCollection(tx, CollectionStaffRole, []core.Field{
			&core.RelationField{Name: "user", CollectionId: user.Id, Required: true, MaxSelect: 1, CascadeDelete: true},
			&core.SelectField{Name: "role", Values: StaffRoles, Required: true, MaxSelect: 1},
			&core.RelationField{Name: "granted_by", CollectionId: user.Id, MaxSelect: 1},
			&core.TextField{Name: "reason", Max: 500},
			&core.DateField{Name: "revoked_at"},
			&core.RelationField{Name: "revoked_by", CollectionId: user.Id, MaxSelect: 1},
			&core.AutodateField{Name: "created", OnCreate: true},
			&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true},
		})
		if err != nil {
			return err
		}
		roles.AddIndex("idx_staff_role_user", false, "user, role", "")
		if err := tx.Save(roles); err != nil {
			return err
		}

		members, err := ensureCollection(tx, CollectionArcadeMember, []core.Field{
			&core.RelationField{Name: "arcade", CollectionId: arcade.Id, Required: true, MaxSelect: 1, CascadeDelete: true},
			&core.RelationField{Name: "user", CollectionId: user.Id, Required: true, MaxSelect: 1, CascadeDelete: true},
			&core.SelectField{Name: "role", Values: ArcadeMemberRoles, Required: true, MaxSelect: 1},
			&core.RelationField{Name: "granted_by", CollectionId: user.Id, MaxSelect: 1},
			&core.DateField{Name: "revoked_at"},
			&core.AutodateField{Name: "created", OnCreate: true},
			&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true},
		})
		if err != nil {
			return err
		}
		members.AddIndex("idx_arcade_member_unique", true, "arcade, user", "")
		members.AddIndex("idx_arcade_member_user", false, "user", "")
		if err := tx.Save(members); err != nil {
			return err
		}
		return ensureNameBadgeFields(tx, user)
	})
}

// ensureNameBadgeFields adds the stored name badges (public) and the user's
// picks (hidden; read through the awards API) to the user collection.
func ensureNameBadgeFields(app core.App, user *core.Collection) error {
	changed := false
	for _, field := range []core.Field{
		&core.JSONField{Name: FieldNameBadges, MaxSize: 4 << 10},
		&core.JSONField{Name: FieldNameBadgePicks, MaxSize: 2 << 10, Hidden: true},
	} {
		old := user.Fields.GetByName(field.GetName())
		if old == nil {
			user.Fields.Add(field)
			changed = true
			continue
		}
		if old.Type() != field.Type() {
			return fmt.Errorf("incompatible user.%s", field.GetName())
		}
	}
	if !changed {
		return nil
	}
	return app.Save(user)
}

func ensureCollection(app core.App, name string, fields []core.Field) (*core.Collection, error) {
	col, err := app.FindCollectionByNameOrId(name)
	if errors.Is(err, sql.ErrNoRows) {
		col = core.NewBaseCollection(name)
	} else if err != nil {
		return nil, err
	}
	if !col.IsBase() || col.System || col.ListRule != nil || col.ViewRule != nil || col.CreateRule != nil || col.UpdateRule != nil || col.DeleteRule != nil {
		return nil, fmt.Errorf("incompatible or unlocked %s collection", name)
	}
	for _, field := range fields {
		old := col.Fields.GetByName(field.GetName())
		if old == nil {
			col.Fields.Add(field)
			continue
		}
		if old.Type() != field.Type() {
			return nil, fmt.Errorf("incompatible %s.%s", name, field.GetName())
		}
	}
	return col, nil
}

// Backfill copies the legacy user tags into the new collections. It never
// removes or edits tags, and it skips rows that already exist, so it can run
// again safely. Tags keep being written during the transition.
func Backfill(app core.App) error {
	return app.RunInTransaction(func(tx core.App) error {
		var users []struct {
			ID   string `db:"id"`
			Tags string `db:"tags"`
			Owns string `db:"owns"`
		}
		if err := tx.DB().NewQuery("SELECT id, tags, owns FROM user WHERE tags != '' AND tags != '[]' AND tags IS NOT NULL").All(&users); err != nil {
			return fmt.Errorf("load tagged users: %w", err)
		}
		for _, u := range users {
			rec, err := tx.FindRecordById("user", u.ID)
			if err != nil {
				return err
			}
			for _, tag := range rec.GetStringSlice("tags") {
				switch strings.ToLower(strings.TrimSpace(tag)) {
				case "founding_supporter", "supporter":
					if err := ensureFoundingAward(tx, u.ID, SourceMigration); err != nil {
						return err
					}
				case "developer":
					if err := ensureStaffRole(tx, u.ID, "admin"); err != nil {
						return err
					}
				case "moderator", "designer":
					if err := ensureStaffRole(tx, u.ID, strings.ToLower(strings.TrimSpace(tag))); err != nil {
						return err
					}
				case "arcade_owner":
					for _, arcadeID := range rec.GetStringSlice("owns") {
						if err := ensureArcadeMember(tx, arcadeID, u.ID, "owner"); err != nil {
							return err
						}
					}
				}
			}
		}
		return nil
	})
}

// ensureFoundingAward records the founding supporter badge. Its perks end at
// FoundingPerksEnd; the badge itself is permanent.
func ensureFoundingAward(app core.App, userID, source string) error {
	existing, err := findAward(app, userID, AwardFoundingSupporter, "")
	if err != nil || existing != nil {
		return err
	}
	col, err := app.FindCollectionByNameOrId(CollectionUserAward)
	if err != nil {
		return err
	}
	earned := Now()
	var approved struct {
		Updated string `db:"updated"`
	}
	if err := app.DB().NewQuery("SELECT updated FROM supporter_request WHERE user = {:user} AND status = 'approved' ORDER BY updated LIMIT 1").
		Bind(dbx.Params{"user": userID}).One(&approved); err == nil && approved.Updated != "" {
		if t, perr := parseLedgerTime(approved.Updated); perr == nil {
			earned = t
		}
	}
	rec := core.NewRecord(col)
	rec.Set("user", userID)
	rec.Set("award", AwardFoundingSupporter)
	rec.Set("season", "")
	rec.Set("tier", 1)
	rec.Set("source", source)
	rec.Set("earned_at", earned)
	rec.Set("perks_until", FoundingPerksEnd)
	rec.Set("quiet", true)
	rec.Set("seen_at", earned)
	return app.Save(rec)
}

// EnsureFoundingAwardTx is called when a pre-launch supporter request is approved.
func EnsureFoundingAwardTx(app core.App, userID string) error {
	if _, err := app.FindCollectionByNameOrId(CollectionUserAward); err != nil {
		return nil // databases that have not run the migration yet
	}
	return ensureFoundingAward(app, userID, SourceAuto)
}

func ensureStaffRole(app core.App, userID, role string) error {
	n, err := countRows(app, "SELECT COUNT(*) FROM "+CollectionStaffRole+" WHERE user = {:user} AND role = {:role} AND (revoked_at = '' OR revoked_at IS NULL)", dbx.Params{"user": userID, "role": role})
	if err != nil || n > 0 {
		return err
	}
	col, err := app.FindCollectionByNameOrId(CollectionStaffRole)
	if err != nil {
		return err
	}
	rec := core.NewRecord(col)
	rec.Set("user", userID)
	rec.Set("role", role)
	rec.Set("reason", "migrated from user.tags")
	return app.Save(rec)
}

func ensureArcadeMember(app core.App, arcadeID, userID, role string) error {
	arcadeID = strings.TrimSpace(arcadeID)
	if arcadeID == "" {
		return nil
	}
	if _, err := app.FindRecordById("arcade", arcadeID); err != nil {
		return nil // dangling owns entry
	}
	n, err := countRows(app, "SELECT COUNT(*) FROM "+CollectionArcadeMember+" WHERE arcade = {:arcade} AND user = {:user}", dbx.Params{"arcade": arcadeID, "user": userID})
	if err != nil || n > 0 {
		return err
	}
	col, err := app.FindCollectionByNameOrId(CollectionArcadeMember)
	if err != nil {
		return err
	}
	rec := core.NewRecord(col)
	rec.Set("arcade", arcadeID)
	rec.Set("user", userID)
	rec.Set("role", role)
	return app.Save(rec)
}

func countRows(app core.App, query string, params dbx.Params) (int, error) {
	var n int
	err := app.DB().NewQuery(query).Bind(params).Row(&n)
	return n, err
}

var featIndexes = []struct{ collection, name, columns string }{
	{"user_level_log", "idx_user_level_log_kind_created", "`kind`, `created`"},
	{"arcade_photo", "idx_arcade_photo_arcade_created", "`arcade`, `created`"},
	{"arcade_flag_reaction", "idx_arcade_flag_reaction_flag", "`flag`"},
}

// EnsureFeatIndexes adds the indexes the feat checks need after every XP
// grant: when an arcade went public (ledger by kind), the first photo of an
// arcade, and the reactions on a report. Tables missing on a build are
// skipped. Core and Full both call it from a migration.
func EnsureFeatIndexes(app core.App) error {
	for _, idx := range featIndexes {
		col, err := app.FindCollectionByNameOrId(idx.collection)
		if err != nil || col.GetIndex(idx.name) != "" {
			continue
		}
		col.AddIndex(idx.name, false, idx.columns, "")
		if err := app.Save(col); err != nil {
			return err
		}
	}
	return nil
}

// DropFeatIndexes undoes EnsureFeatIndexes.
func DropFeatIndexes(app core.App) error {
	for _, idx := range featIndexes {
		col, err := app.FindCollectionByNameOrId(idx.collection)
		if err != nil || col.GetIndex(idx.name) == "" {
			continue
		}
		col.RemoveIndex(idx.name)
		if err := app.Save(col); err != nil {
			return err
		}
	}
	return nil
}
