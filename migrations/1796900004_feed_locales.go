package migrations

import (
	"errors"
	"fmt"
	"github.com/pocketbase/pocketbase/core"
	m "github.com/pocketbase/pocketbase/migrations"
)

func init() {
	m.Register(func(app core.App) error {
		for _, name := range []string{"community_post", "community_comment"} {
			col, err := app.FindCollectionByNameOrId(name)
			if err != nil {
				return err
			}
			field, ok := col.Fields.GetByName("translations").(*core.JSONField)
			if !ok {
				return fmt.Errorf("expected %s.translations JSON field", name)
			}
			field.MaxSize = 1 << 20
			if err = app.Save(col); err != nil {
				return err
			}
		}
		return nil
	}, func(core.App) error { return errors.New("feed cache expansion is forward only") })
}
