package migrations

import (
	"github.com/pocketbase/pocketbase/core"
	m "github.com/pocketbase/pocketbase/migrations"
)

// Indexes for the fun-badge (feat) checks, which run after every XP grant:
// when an arcade went public (ledger by kind), the first photo of an arcade,
// and the reactions on a report. Tables missing on this build are skipped.
func init() {
	m.Register(func(app core.App) error {
		for _, idx := range []struct{ collection, name, columns string }{
			{"user_level_log", "idx_user_level_log_kind_created", "`kind`, `created`"},
			{"arcade_photo", "idx_arcade_photo_arcade_created", "`arcade`, `created`"},
			{"arcade_flag_reaction", "idx_arcade_flag_reaction_flag", "`flag`"},
		} {
			col, err := app.FindCollectionByNameOrId(idx.collection)
			if err != nil {
				continue
			}
			if col.GetIndex(idx.name) != "" {
				continue
			}
			col.AddIndex(idx.name, false, idx.columns, "")
			if err := app.Save(col); err != nil {
				return err
			}
		}
		return nil
	}, func(app core.App) error {
		for _, idx := range []struct{ collection, name string }{
			{"user_level_log", "idx_user_level_log_kind_created"},
			{"arcade_photo", "idx_arcade_photo_arcade_created"},
			{"arcade_flag_reaction", "idx_arcade_flag_reaction_flag"},
		} {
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
	})
}
