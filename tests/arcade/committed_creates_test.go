package arcade_test

import (
	"slices"
	"testing"

	"github.com/pocketbase/pocketbase/core"
)

// Check the post-commit events observed by private integrations on this app.
// Rendering, queues and transport failures are tested by the integration.
type committedCreates []string

func (ids *committedCreates) observe(app core.App, collections ...string) {
	app.OnRecordAfterCreateSuccess(collections...).BindFunc(func(e *core.RecordEvent) error {
		if err := e.Next(); err != nil {
			return err
		}
		*ids = append(*ids, e.Record.Id)
		return nil
	})
}

func (ids committedCreates) expect(t testing.TB, want ...string) {
	t.Helper()
	if !slices.Equal(ids, want) {
		t.Fatalf("committed IDs %v, want %v", ids, want)
	}
}
