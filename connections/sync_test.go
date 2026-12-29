package connections

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

func TestPublicRefreshAdvancesPastIneligibleConnections(t *testing.T) {
	for _, n := range []int{65, 131} {
		t.Run(fmt.Sprintf("skipped_%d", n), func(t *testing.T) {
			f := newUnlinkedMaiFlow(t)
			f.firstLink(false, maiReplies("intl")...)
			old := time.Now().UTC().Add(-time.Hour)
			current, err := recordRow(f.app, f.id, "maimai")
			f.must(err)
			current.Set("fetched", old.Add(time.Minute))
			f.must(f.app.Save(current))

			// The same fetched time straddles both page and tick boundaries.
			// Use distinct account and user IDs but no additional credentials.
			f.must(f.app.RunInTransaction(func(tx core.App) error {
				for i := 0; i < n+2; i++ {
					id := fmt.Sprintf("skip%011d", i)
					params := dbx.Params{"id": id, "user": f.actor.UserID, "linked": f.id,
						"fetched": old.Format("2006-01-02 15:04:05.000Z"), "retry": "", "visibility": "public"}
					if i == n {
						params["visibility"] = "private"
					}
					if i == n+1 {
						params["retry"] = time.Now().UTC().Add(time.Hour).Format("2006-01-02 15:04:05.000Z")
					}
					for _, query := range []string{
						`INSERT INTO user (id,tokenKey,password,email)
						 SELECT {:id},{:id},password,{:id}||'@example.test' FROM user WHERE id={:user}`,
						`INSERT INTO external_account_connection (id,user,provider,issuer,subject,config_hash,generation,version)
						 SELECT {:id},{:id},provider,issuer,{:id},config_hash,generation,version FROM external_account_connection WHERE id={:linked}`,
						`INSERT INTO external_service_connection (id,connection,service,visibility)
						 VALUES ({:id},{:id},'maimai',{:visibility})`,
						`INSERT INTO external_service_record (id,connection,service,status,fetched,retry_at)
						 VALUES ({:id},{:id},'maimai','ok',{:fetched},{:retry})`,
					} {
						if _, err := tx.DB().NewQuery(query).Bind(params).Execute(); err != nil {
							return err
						}
					}
				}
				return nil
			}))
			visited := make(map[string]int)
			active := func(_ core.App, user *core.Record) error {
				if user.Id == f.actor.UserID {
					return nil
				}
				visited[user.Id]++
				return ErrUnavailable
			}
			f.pending = maiReplies("intl")
			done, cancel := context.WithCancel(t.Context())
			cancel()
			f.must(f.m.refreshPublic(done, f.app, active))
			if len(visited) != 0 {
				t.Fatal("canceled refresh advanced")
			}
			f.must(f.m.refreshPublic(t.Context(), f.app, active))
			if len(visited) != min(n, 128) {
				t.Fatalf("checked %d ineligible accounts", len(visited))
			}
			if n > 128 {
				if len(f.pending) == 0 {
					t.Fatal("unbounded refresh batch")
				}
				f.must(f.m.refreshPublic(t.Context(), f.app, active))
			}
			if len(visited) != n || len(f.pending) != 0 {
				t.Fatalf("checked %d accounts, %d expected requests left", len(visited), len(f.pending))
			}
			for _, calls := range visited {
				if calls != 1 {
					t.Fatal("revisited a skipped connection")
				}
			}
			fresh, err := recordRow(f.app, f.id, "maimai")
			f.must(err)
			if fresh.GetString("status") != RecordOK || time.Since(fresh.GetDateTime("fetched").Time()) > time.Minute {
				t.Fatal("eligible card was not refreshed")
			}
			var changed int
			f.must(f.app.DB().NewQuery(`SELECT count(*) FROM external_service_record WHERE connection!={:id} AND fetched!={:old}`).
				Bind(dbx.Params{"id": f.id, "old": old.Format("2006-01-02 15:04:05.000Z")}).Row(&changed))
			if changed != 0 {
				t.Fatal("modified another account's freshness")
			}
		})
	}
}
