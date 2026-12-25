package migrations

import (
	"testing"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"
)

func TestCatalogBootstrapPersistsSeriesAlias(t *testing.T) {
	app, err := tests.NewTestApp(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)
	series, err := app.FindCollectionByNameOrId("game_series")
	if err != nil {
		t.Fatal(err)
	}
	if err := requireExactRelationField(series, "alias_of", series.Id, false, false); err != nil {
		t.Fatal(err)
	}
	canonical := core.NewRecord(series)
	canonical.Set("en", "Canonical")
	if err := app.Save(canonical); err != nil {
		t.Fatal(err)
	}
	alias := core.NewRecord(series)
	alias.Set("en", "Historical")
	alias.Set("alias_of", canonical.Id)
	if err := app.Save(alias); err != nil {
		t.Fatal(err)
	}
	if err := applyGameCatalogManagement(app); err != nil {
		t.Fatal(err)
	}
	saved, err := app.FindRecordById("game_series", alias.Id)
	if err != nil || saved.GetString("alias_of") != canonical.Id {
		t.Fatalf("series alias did not survive a repeated bootstrap: %v", err)
	}
}
