package testutil

import (
	"context"
	"database/sql"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

// CountQueries returns only counts for the supplied SQL fragments. It is
// suitable for synthetic requests that include credentials.
func CountQueries(t testing.TB, app core.App, run func(), fragments ...string) map[string]int {
	t.Helper()
	counts := make(map[string]int, len(fragments))
	observeQueries(app, run, func(q string) {
		q = strings.ToLower(q)
		for _, part := range fragments {
			if strings.Contains(q, part) {
				counts[part]++
			}
		}
	})
	return counts
}

// CaptureQueries is for fixtures that must check which synthetic record IDs
// were read. Statements may contain bound values. Do not log or persist them.
func CaptureQueries(t testing.TB, app core.App, run func()) []string {
	t.Helper()
	var queries []string
	observeQueries(app, run, func(q string) { queries = append(queries, q) })
	return queries
}

// Observe both pools on an isolated app only for the duration of run.
func observeQueries(app core.App, run func(), observe func(string)) {
	var mu sync.Mutex
	unquote := strings.NewReplacer("`", "", `"`, "")
	capture := func(_ context.Context, _ time.Duration, q string, _ *sql.Rows, _ error) {
		mu.Lock()
		defer mu.Unlock()
		observe(strings.Join(strings.Fields(unquote.Replace(q)), " "))
	}
	for _, builder := range []dbx.Builder{app.ConcurrentDB(), app.NonconcurrentDB()} {
		db := builder.(*dbx.DB)
		old := db.QueryLogFunc
		db.QueryLogFunc = capture
		defer func() { db.QueryLogFunc = old }()
	}
	run()
}
