package arcade_test

import (
	"context"
	"database/sql"
	"strings"
	"sync"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

// captureArcadeQueries records reads on both the normal and transaction pools
// for one operation. Normalize quoting and whitespace without logging values.
func captureArcadeQueries(app core.App, run func()) []string {
	var mu sync.Mutex
	var queries []string
	unquote := strings.NewReplacer("`", "", `"`, "")
	for _, builder := range []dbx.Builder{app.ConcurrentDB(), app.NonconcurrentDB()} {
		db := builder.(*dbx.DB)
		previous := db.QueryLogFunc
		defer func() { db.QueryLogFunc = previous }()
		db.QueryLogFunc = func(_ context.Context, _ time.Duration, query string, _ *sql.Rows, _ error) {
			mu.Lock()
			defer mu.Unlock()
			queries = append(queries, strings.Join(strings.Fields(unquote.Replace(query)), " "))
		}
	}
	run()
	mu.Lock()
	defer mu.Unlock()
	return append([]string(nil), queries...)
}
