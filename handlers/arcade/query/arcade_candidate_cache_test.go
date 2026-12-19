package query

import (
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/pocketbase/dbx"
	"testing"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"

	arcadeinternal "github.com/ericbaek/musecat-backend-core/handlers/arcade/internal"
	"github.com/ericbaek/musecat-backend-core/testutil"
)

func TestMain(m *testing.M) {
	code := m.Run()
	testutil.CleanupGoldenDir()
	os.Exit(code)
}

func TestGetArcadeCandidates_RebuildsAndInvalidates(t *testing.T) {
	t.Parallel()

	app := testutil.NewTestApp(t)
	RegisterCandidateSnapshotHooks(app)

	arcadeID, basicID := seedArcadeCandidateRecord(t, app, "Original Name", "Seoul Arcade")
	versionID := seedArcadeCandidateVersion(t, app, "Initial Series")
	cabinetAID := seedArcadeCandidateCabinet(t, app, "Cabinet A")
	cabinetBID := seedArcadeCandidateCabinet(t, app, "Cabinet B")
	revisionID := seedArcadeCandidateGameState(t, app, arcadeID, versionID, cabinetAID)

	candidates, err := GetArcadeCandidates(app)
	if err != nil {
		t.Fatalf("expected initial cache rebuild to succeed: %v", err)
	}
	candidate := findArcadeCandidate(candidates, arcadeID)
	if candidate == nil {
		t.Fatalf("expected candidate %q to be present after cache rebuild", arcadeID)
	}
	if got := candidate.Name; got != "Original Name" {
		t.Fatalf("expected initial candidate name %q, got %q", "Original Name", got)
	}
	if len(candidate.GameSeries) != 1 {
		t.Fatalf("expected one initial game series, got %#v", candidate.GameSeries)
	}
	if len(candidate.GameInstallations) != 1 || candidate.GameInstallations[0].CabinetID != cabinetAID {
		t.Fatalf("expected cabinet projection %q, got %#v", cabinetAID, candidate.GameInstallations)
	}
	candidate.GameInstallations[0].CabinetID = "mutated clone"
	candidates, err = GetArcadeCandidates(app)
	if err != nil {
		t.Fatalf("expected cached candidate clone to load: %v", err)
	}
	if got := findArcadeCandidate(candidates, arcadeID).GameInstallations[0].CabinetID; got != cabinetAID {
		t.Fatalf("expected cached projection clone to remain %q, got %q", cabinetAID, got)
	}

	revision, err := app.FindRecordById("arcade_game_history", revisionID)
	if err != nil {
		t.Fatalf("failed to load game revision: %v", err)
	}
	revision.Set("cabinet", cabinetBID)
	if err := app.Save(revision); err != nil {
		t.Fatalf("failed to update game revision cabinet: %v", err)
	}
	candidates, err = GetArcadeCandidates(app)
	if err != nil {
		t.Fatalf("expected cache rebuild after cabinet update to succeed: %v", err)
	}
	if got := findArcadeCandidate(candidates, arcadeID).GameInstallations[0].CabinetID; got != cabinetBID {
		t.Fatalf("expected updated cabinet projection %q, got %q", cabinetBID, got)
	}

	basicRec, err := app.FindRecordById("arcade_basic", basicID)
	if err != nil {
		t.Fatalf("failed to load arcade_basic: %v", err)
	}
	basicRec.Set("name", "Updated Name")
	if err := app.Save(basicRec); err != nil {
		t.Fatalf("failed to update arcade_basic name: %v", err)
	}

	candidates, err = GetArcadeCandidates(app)
	if err != nil {
		t.Fatalf("expected cache rebuild after basic update to succeed: %v", err)
	}
	candidate = findArcadeCandidate(candidates, arcadeID)
	if candidate == nil {
		t.Fatalf("expected candidate %q after basic update", arcadeID)
	}
	if got := candidate.Name; got != "Updated Name" {
		t.Fatalf("expected updated candidate name %q, got %q", "Updated Name", got)
	}

	seriesID := seedArcadeCandidateSeries(t, app, "Series B")
	versionRec, err := app.FindRecordById("game_series_version", versionID)
	if err != nil {
		t.Fatalf("failed to load game_series_version: %v", err)
	}
	versionRec.Set("series", seriesID)
	if err := app.Save(versionRec); err != nil {
		t.Fatalf("failed to update game_series_version series: %v", err)
	}

	candidates, err = GetArcadeCandidates(app)
	if err != nil {
		t.Fatalf("expected cache rebuild after version update to succeed: %v", err)
	}
	candidate = findArcadeCandidate(candidates, arcadeID)
	if candidate == nil {
		t.Fatalf("expected candidate %q after version update", arcadeID)
	}
	if len(candidate.GameSeries) != 1 || candidate.GameSeries[0] != seriesID {
		t.Fatalf("expected updated game series %q, got %#v", seriesID, candidate.GameSeries)
	}
}

func TestGetArcadeCandidates_UsesSelectedBasicAfterRollback(t *testing.T) {
	app := testutil.NewTestApp(t)
	RegisterCandidateSnapshotHooks(app)
	arcadeID, originalID := seedArcadeCandidateRecord(t, app, "Original", "Original address")

	basics, err := app.FindCollectionByNameOrId("arcade_basic")
	if err != nil {
		t.Fatal(err)
	}
	later := core.NewRecord(basics)
	later.Set("arcade", arcadeID)
	later.Set("name", "Later")
	later.Set("address", "Later address")
	if err := app.Save(later); err != nil {
		t.Fatal(err)
	}
	arcade, err := app.FindRecordById("arcade", arcadeID)
	if err != nil {
		t.Fatal(err)
	}
	arcade.Set("basic", later.Id)
	if err := app.Save(arcade); err != nil {
		t.Fatal(err)
	}
	arcade.Set("basic", originalID)
	if err := app.Save(arcade); err != nil {
		t.Fatal(err)
	}

	candidates, err := GetArcadeCandidates(app)
	if err != nil {
		t.Fatal(err)
	}
	if got := findArcadeCandidate(candidates, arcadeID).Name; got != "Original" {
		t.Fatalf("expected selected basic name after rollback, got %q", got)
	}
}

func findArcadeCandidate(candidates []ArcadeCandidate, arcadeID string) *ArcadeCandidate {
	for i := range candidates {
		if candidates[i].ID == arcadeID {
			return &candidates[i]
		}
	}
	return nil
}

func seedArcadeCandidateRecord(tb testing.TB, app *tests.TestApp, name, address string) (arcadeID, basicID string) {
	tb.Helper()

	arcadeColl, err := app.FindCollectionByNameOrId("arcade")
	if err != nil {
		tb.Fatalf("failed to load arcade collection: %v", err)
	}

	arcadeRec := core.NewRecord(arcadeColl)
	arcadeRec.Set("country", "KR")
	arcadeRec.Set("public", true)
	arcadeRec.Set("closed", false)
	if err := app.Save(arcadeRec); err != nil {
		tb.Fatalf("failed to save arcade: %v", err)
	}

	basicColl, err := app.FindCollectionByNameOrId("arcade_basic")
	if err != nil {
		tb.Fatalf("failed to load arcade_basic collection: %v", err)
	}

	basicRec := core.NewRecord(basicColl)
	basicRec.Set("name", name)
	basicRec.Set("address", address)
	basicRec.Set("nickname", []string{"Cache Test"})
	basicRec.Set("arcade", arcadeRec.Id)
	basicRec.Set("location", map[string]any{"lat": 37.5665, "lon": 126.9780})
	if err := app.Save(basicRec); err != nil {
		tb.Fatalf("failed to save arcade_basic: %v", err)
	}

	arcadeRec.Set("basic", basicRec.Id)
	if err := app.Save(arcadeRec); err != nil {
		tb.Fatalf("failed to link arcade.basic: %v", err)
	}

	return arcadeRec.Id, basicRec.Id
}

func seedArcadeCandidateSeries(tb testing.TB, app *tests.TestApp, name string) string {
	tb.Helper()

	coll, err := app.FindCollectionByNameOrId("game_series")
	if err != nil {
		tb.Fatalf("failed to load game_series collection: %v", err)
	}

	rec := core.NewRecord(coll)
	rec.Set("seriesNumber", 999)
	rec.Set("en", name)
	rec.Set("kr", name)
	rec.Set("jp", name)
	rec.Set("en_short", name)
	rec.Set("kr_short", name)
	rec.Set("jp_short", name)
	if err := app.Save(rec); err != nil {
		tb.Fatalf("failed to save game_series: %v", err)
	}

	return rec.Id
}

func seedArcadeCandidateVersion(tb testing.TB, app *tests.TestApp, seriesName string) string {
	tb.Helper()

	seriesID := seedArcadeCandidateSeries(tb, app, seriesName)
	coll, err := app.FindCollectionByNameOrId("game_series_version")
	if err != nil {
		tb.Fatalf("failed to load game_series_version collection: %v", err)
	}

	rec := core.NewRecord(coll)
	rec.Set("series", seriesID)
	rec.Set("released_on", "2025-01-01")
	rec.Set("en", seriesName)
	rec.Set("kr", seriesName)
	rec.Set("jp", seriesName)
	if err := app.Save(rec); err != nil {
		tb.Fatalf("failed to save game_series_version: %v", err)
	}

	return rec.Id
}

func seedArcadeCandidateCabinet(tb testing.TB, app *tests.TestApp, name string) string {
	tb.Helper()
	series, err := app.FindFirstRecordByFilter("game_series", "", nil)
	if err != nil {
		tb.Fatalf("failed to load game_series: %v", err)
	}
	coll, err := app.FindCollectionByNameOrId("game_cabinet")
	if err != nil {
		tb.Fatalf("failed to load game_cabinet: %v", err)
	}
	record := core.NewRecord(coll)
	record.Set("en", name)
	record.Set("kr", name)
	record.Set("jp", name)
	record.Set("series", series.Id)
	if err := app.Save(record); err != nil {
		tb.Fatalf("failed to save game_cabinet: %v", err)
	}
	return record.Id
}

func seedArcadeCandidateGameState(tb testing.TB, app *tests.TestApp, arcadeID, versionID, cabinetID string) string {
	tb.Helper()

	version, err := app.FindRecordById("game_series_version", versionID)
	if err != nil {
		tb.Fatalf("failed to load game_series_version: %v", err)
	}
	entryColl, err := app.FindCollectionByNameOrId("arcade_game_id")
	if err != nil {
		tb.Fatalf("failed to load arcade_game_id: %v", err)
	}
	entry := core.NewRecord(entryColl)
	entry.Set("arcade", arcadeID)
	entry.Set("series", version.GetString("series"))
	if err := app.Save(entry); err != nil {
		tb.Fatalf("failed to save arcade_game_id: %v", err)
	}

	batchColl, err := app.FindCollectionByNameOrId("arcade_game_history_batch")
	if err != nil {
		tb.Fatalf("failed to load arcade_game_revision_batch: %v", err)
	}
	batch := core.NewRecord(batchColl)
	batch.Set("arcade", arcadeID)
	batch.Set("reason", "candidate cache test")
	if err := app.Save(batch); err != nil {
		tb.Fatalf("failed to save arcade_game_revision_batch: %v", err)
	}

	revisionColl, err := app.FindCollectionByNameOrId("arcade_game_history")
	if err != nil {
		tb.Fatalf("failed to load arcade_game_revision: %v", err)
	}
	revision := core.NewRecord(revisionColl)
	revision.Set("batch", batch.Id)
	revision.Set("entry", entry.Id)
	revision.Set("version", versionID)
	revision.Set("cabinet", cabinetID)
	revision.Set("location", "1F")
	revision.Set("quantity", 1)
	revision.Set("price", map[string]any{
		"currency": "KRW",
		"type":     "custom",
		"list":     []map[string]any{{"value": 500}},
		"accept":   []string{"Cash"},
	})
	if err := app.Save(revision); err != nil {
		tb.Fatalf("failed to save arcade_game_revision: %v", err)
	}

	arcade, err := app.FindRecordById("arcade", arcadeID)
	if err != nil {
		tb.Fatalf("failed to load arcade: %v", err)
	}
	arcade.Set("game_v2", batch.Id)
	if err := app.Save(arcade); err != nil {
		tb.Fatalf("failed to link arcade.game_v2: %v", err)
	}
	return revision.Id
}

func TestFindRecordsByValues_ExceedsFilterExprLimit(t *testing.T) {
	t.Parallel()

	app := testutil.NewTestApp(t)
	_, basicID := seedArcadeCandidateRecord(t, app, "Test Basic", "Test Address")

	// Generate 450 IDs to exceed PocketBase's DefaultFilterExprLimit (200) and batchSize (400).
	ids := make([]string, 450)
	ids[0] = basicID
	for i := 1; i < 450; i++ {
		ids[i] = fmt.Sprintf("nonexistent_id_%04d", i)
	}

	records, err := arcadeinternal.FindRecordsByValues(app, "arcade_basic", "id", ids)
	if err != nil {
		t.Fatalf("expected FindRecordsByValues to succeed with >200 IDs: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("expected 1 record found, got %d", len(records))
	}
	if records[0].Id != basicID {
		t.Fatalf("expected record ID %q, got %q", basicID, records[0].Id)
	}
}

// Hold the first public-arcade read after it has observed the old visibility.
type pausedCandidateApp struct {
	core.App
	once         sync.Once
	read, resume chan struct{}
}

func (app *pausedCandidateApp) FindRecordsByFilter(collection any, filter, sort string, limit, offset int, params ...dbx.Params) ([]*core.Record, error) {
	records, err := app.App.FindRecordsByFilter(collection, filter, sort, limit, offset, params...)
	if collection == "arcade" {
		app.once.Do(func() { close(app.read); <-app.resume })
	}
	return records, err
}

func TestGetArcadeCandidates_InvalidationDuringBuildPreventsStaleCache(t *testing.T) {
	app := testutil.NewTestApp(t)
	RegisterCandidateSnapshotHooks(app)
	arcadeID, _ := seedArcadeCandidateRecord(t, app, "Active Arcade", "Public Street")
	paused := &pausedCandidateApp{App: app, read: make(chan struct{}), resume: make(chan struct{})}
	type result struct {
		candidates []ArcadeCandidate
		err        error
	}
	first := make(chan result, 1)
	go func() {
		candidates, err := GetArcadeCandidates(paused)
		first <- result{candidates, err}
	}()
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(paused.resume) }) }
	defer release()
	select {
	case <-paused.read:
	case <-time.After(5 * time.Second):
		t.Fatal("first build did not reach public-arcade read")
	}
	arcade, err := app.FindRecordById("arcade", arcadeID)
	if err != nil {
		t.Fatal(err)
	}
	arcade.Set("public", false)
	if err := app.Save(arcade); err != nil {
		t.Fatal(err)
	}

	// A request starting after commit must not join the obsolete build.
	second := make(chan result, 1)
	go func() {
		candidates, err := GetArcadeCandidates(app)
		second <- result{candidates, err}
	}()
	select {
	case got := <-second:
		if got.err != nil || findArcadeCandidate(got.candidates, arcadeID) != nil {
			t.Errorf("post-commit request exposed private arcade: %+v", got)
		}
	case <-time.After(5 * time.Second):
		t.Error("post-commit request joined an obsolete build")
	}
	release()
	select {
	case got := <-first:
		if got.err != nil || findArcadeCandidate(got.candidates, arcadeID) != nil {
			t.Errorf("in-flight request returned stale visibility: %+v", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("first build did not finish")
	}
	candidates, err := GetArcadeCandidates(app)
	if err != nil || findArcadeCandidate(candidates, arcadeID) != nil {
		t.Fatalf("private arcade remained cached: %v, %v", candidates, err)
	}
}

func TestArcadeCandidateSummary_UsesAggregateUpdatedTimestamp(t *testing.T) {
	app := testutil.NewTestApp(t)
	RegisterCandidateSnapshotHooks(app)
	arcadeID, _ := seedArcadeCandidateRecord(t, app, "Venue", "Address")
	// Use an old persisted timestamp to distinguish content updates from cache rebuild time.
	if _, err := app.DB().NewQuery("UPDATE arcade SET updated = '2025-01-02 03:04:05.000Z' WHERE id = {:id}").Bind(dbx.Params{"id": arcadeID}).Execute(); err != nil {
		t.Fatal(err)
	}
	assertTimestamp := func() string {
		t.Helper()
		arcade, err := app.FindRecordById("arcade", arcadeID)
		if err != nil {
			t.Fatal(err)
		}
		candidates, err := GetArcadeCandidates(app)
		if err != nil {
			t.Fatal(err)
		}
		candidate := findArcadeCandidate(candidates, arcadeID)
		if candidate == nil {
			t.Fatal("missing public arcade")
		}
		expected := arcade.GetString("updated")
		if got := candidate.Summary(true, true)["updated"]; got != expected || expected == "" {
			t.Fatalf("summary updated = %v, want persisted aggregate timestamp %q", got, expected)
		}
		return expected
	}
	before := assertTimestamp()
	InvalidateArcadeCandidateSnapshots(app)
	if got := assertTimestamp(); got != before {
		t.Fatalf("cache rebuild changed timestamp: %q", got)
	}
	arcade, err := app.FindRecordById("arcade", arcadeID)
	if err != nil {
		t.Fatal(err)
	}
	arcade.Set("closed", true)
	if err := app.Save(arcade); err != nil {
		t.Fatal(err)
	}
	if got := assertTimestamp(); got == before {
		t.Fatal("content update did not refresh summary timestamp")
	}
}
