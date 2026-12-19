package supportfeedback

import (
	"database/sql"
	"errors"
	"fmt"

	"github.com/pocketbase/pocketbase/core"
)

const Messages = "support_feedback_message"

func EnsureSchema(app core.App) error {
	return app.RunInTransaction(func(tx core.App) error {
		feedback, err := tx.FindCollectionByNameOrId("support_feedback")
		if err != nil {
			return err
		}
		user, err := tx.FindCollectionByNameOrId("user")
		if err != nil {
			return err
		}
		col, err := tx.FindCollectionByNameOrId(Messages)
		if errors.Is(err, sql.ErrNoRows) {
			col = core.NewBaseCollection(Messages)
		} else if err != nil {
			return err
		} else if !col.IsBase() || col.System {
			return fmt.Errorf("incompatible %s", Messages)
		}
		fields := []core.Field{
			&core.RelationField{Name: "feedback", CollectionId: feedback.Id, Required: true, MaxSelect: 1, CascadeDelete: true},
			&core.RelationField{Name: "author", CollectionId: user.Id, Required: true, MaxSelect: 1, CascadeDelete: false},
			&core.BoolField{Name: "staff"}, &core.BoolField{Name: "official"}, &core.TextField{Name: "message", Max: 4000},
			&core.FileField{Name: "photos", MaxSelect: 3, MaxSize: 15_000_000, Protected: true},
			&core.AutodateField{Name: "created", OnCreate: true},
		}
		for _, field := range fields {
			old := col.Fields.GetByName(field.GetName())
			if old == nil {
				col.Fields.Add(field)
				continue
			}
			if old.Type() != field.Type() {
				return fmt.Errorf("incompatible %s.%s", Messages, field.GetName())
			}
			if want, ok := field.(*core.RelationField); ok {
				got := old.(*core.RelationField)
				if got.CollectionId != want.CollectionId || (got.Required != want.Required && !(field.GetName() == "author" && !got.Required)) || got.CascadeDelete != want.CascadeDelete || got.MaxSelect != 1 {
					return fmt.Errorf("incompatible message relation")
				}
			}
		}
		col.ListRule = nil
		col.ViewRule = nil
		col.CreateRule = nil
		col.UpdateRule = nil
		col.DeleteRule = nil
		col.AddIndex("idx_feedback_messages", false, "feedback,created,id", "")
		return tx.Save(col)
	})
}

func EnsureArcadeSchema(app core.App) error {
	if err := EnsureSchema(app); err != nil {
		return err
	}
	return app.RunInTransaction(func(tx core.App) error {
		arcade, err := tx.FindCollectionByNameOrId("arcade")
		if err != nil {
			return err
		}
		feedback, err := tx.FindCollectionByNameOrId("support_feedback")
		if err != nil {
			return err
		}
		old := feedback.Fields.GetByName("arcade")
		if old == nil {
			feedback.Fields.Add(&core.RelationField{Name: "arcade", CollectionId: arcade.Id, MaxSelect: 1})
		} else {
			field, ok := old.(*core.RelationField)
			if !ok || field.CollectionId != arcade.Id || field.MaxSelect != 1 || field.Required || field.CascadeDelete {
				return fmt.Errorf("incompatible support feedback arcade relation")
			}
		}
		feedback.AddIndex("idx_feedback_arcade", false, "arcade,updated", "")
		return tx.Save(feedback)
	})
}
