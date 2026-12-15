package user

import "github.com/pocketbase/pocketbase/core"

// MigrateVisitVisibilityToPending retires "summary" passport visibility.
// Everyone who had not chosen "private" waits in "pending" until they answer
// again: summary members never chose to show visit dates, and full members
// never saw the new visit order. "pending" passports stay hidden; rankings and
// the home feed keep listing them as before. Answers and the notice version
// are recorded in two new fields. Rerunning only touches legacy values, so
// answers given since are kept.
func MigrateVisitVisibilityToPending(app core.App) error {
	info, err := app.FindCollectionByNameOrId("user_info")
	if err != nil {
		return err
	}
	field, ok := info.Fields.GetByName("visit_visibility").(*core.SelectField)
	if !ok || field == nil {
		field = &core.SelectField{Name: "visit_visibility", MaxSelect: 1}
		info.Fields.Add(field)
	}
	field.Values = []string{"private", "pending", "public"}
	if info.Fields.GetByName("visit_visibility_confirmed_at") == nil {
		info.Fields.Add(&core.DateField{Name: "visit_visibility_confirmed_at"})
	}
	if info.Fields.GetByName("visit_visibility_notice") == nil {
		info.Fields.Add(&core.NumberField{Name: "visit_visibility_notice", OnlyInt: true})
	}
	if err := app.Save(info); err != nil {
		return err
	}
	_, err = app.DB().NewQuery(`
UPDATE user_info
SET visit_visibility = 'pending'
WHERE COALESCE(visit_visibility, '') NOT IN ('private', 'public', 'pending')
`).Execute()
	return err
}

// RevertVisitVisibilityMigration restores the three-way select. Pending maps
// back to summary, the old default.
func RevertVisitVisibilityMigration(app core.App) error {
	info, err := app.FindCollectionByNameOrId("user_info")
	if err != nil {
		return err
	}
	if _, err := app.DB().NewQuery(`
UPDATE user_info
SET visit_visibility = CASE visit_visibility WHEN 'public' THEN 'full' WHEN 'private' THEN 'private' ELSE 'summary' END
`).Execute(); err != nil {
		return err
	}
	if field, ok := info.Fields.GetByName("visit_visibility").(*core.SelectField); ok && field != nil {
		field.Values = []string{"private", "summary", "full"}
	}
	for _, name := range []string{"visit_visibility_confirmed_at", "visit_visibility_notice"} {
		if f := info.Fields.GetByName(name); f != nil {
			info.Fields.RemoveById(f.GetId())
		}
	}
	return app.Save(info)
}
