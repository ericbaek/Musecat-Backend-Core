package awards

import (
	"database/sql"
	"errors"
	"fmt"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"

	"github.com/ericbaek/musecat-backend-core/service/access/roles"
)

const (
	CollectionUserAward    = "user_award"
	CollectionStaffRole    = roles.StaffRole
	CollectionArcadeMember = roles.ArcadeMember
)

// Sources record how an award row came to exist.
const (
	SourceAuto      = "auto"
	SourceMigration = "migration"
	SourceManual    = "manual"
)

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

		staff, err := ensureCollection(tx, CollectionStaffRole, []core.Field{
			&core.RelationField{Name: "user", CollectionId: user.Id, Required: true, MaxSelect: 1, CascadeDelete: true},
			&core.SelectField{Name: "role", Values: []string{roles.Admin, roles.Moderator, roles.Designer}, Required: true, MaxSelect: 1},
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
		staff.AddIndex("idx_staff_role_user", false, "user, role", "")
		staff.AddIndex("idx_staff_role_active", true, "user, role", "revoked_at = '' OR revoked_at IS NULL")
		if err := tx.Save(staff); err != nil {
			return err
		}

		members, err := ensureCollection(tx, CollectionArcadeMember, []core.Field{
			&core.RelationField{Name: "arcade", CollectionId: arcade.Id, Required: true, MaxSelect: 1, CascadeDelete: true},
			&core.RelationField{Name: "user", CollectionId: user.Id, Required: true, MaxSelect: 1, CascadeDelete: true},
			&core.SelectField{Name: "role", Values: []string{roles.Owner, roles.Manager}, Required: true, MaxSelect: 1},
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

// ErrFoundingAwardRevoked prevents a manual approval from silently succeeding
// when the account can no longer receive the benefit.
var ErrFoundingAwardRevoked = errors.New("founding supporter award already revoked")

// EnsureFoundingAwardTx records the founding supporter badge. Its perks end at
// FoundingPerksEnd; the badge itself is permanent.
func EnsureFoundingAwardTx(app core.App, userID, source string) error {
	existing, err := findAward(app, userID, AwardFoundingSupporter, "")
	if err != nil {
		return err
	}
	if existing != nil {
		if !existing.GetDateTime("revoked_at").IsZero() {
			return ErrFoundingAwardRevoked
		}
		return nil
	}
	col, err := app.FindCollectionByNameOrId(CollectionUserAward)
	if err != nil {
		return err
	}
	earned := Now()
	// Only legacy imports have an earlier approval timestamp. New approvals
	// are issued at review time in the same transaction as the decision.
	if source == SourceMigration {
		var approved string
		err := app.DB().NewQuery("SELECT updated FROM supporter_request WHERE user = {:user} AND status = 'approved' ORDER BY updated LIMIT 1").
			Bind(dbx.Params{"user": userID}).Row(&approved)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("read legacy approval: %w", err)
		}
		if approved != "" {
			earned, err = parseLedgerTime(approved)
			if err != nil {
				return fmt.Errorf("read legacy approval time: %w", err)
			}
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
