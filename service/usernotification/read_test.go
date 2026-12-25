package usernotification_test

import (
	"slices"
	"testing"

	"github.com/pocketbase/pocketbase/core"

	"github.com/ericbaek/musecat-backend-core/service/messaging"
	"github.com/ericbaek/musecat-backend-core/service/usernotification"
	"github.com/ericbaek/musecat-backend-core/testutil"
)

func TestCommunityReadThroughSelectedEventPreservesOtherGroupsAndReceipts(t *testing.T) {
	app := testutil.NewTestApp(t)
	defer testutil.CleanupGoldenDir()
	exec := func(query string) {
		t.Helper()
		if _, err := app.DB().NewQuery(query).Execute(); err != nil {
			t.Fatal(err)
		}
	}
	// Event 2 is already read. The older event still needs acknowledgement,
	// while event 3 arrived at the same time and sorts after the selection.
	exec(`WITH RECURSIVE idx(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM idx WHERE n<7)
		INSERT INTO user_notification(id,user,event_key,kind,created,read,community_post,community_thread)
		SELECT printf('event%010d',n),CASE WHEN n=4 THEN 'other' ELSE 'viewer' END,printf('key:%d',n),
			CASE WHEN n=5 THEN 'community_comment' ELSE 'community_reply' END,
			'2026-10-01 00:00:00.000Z',n=2,CASE WHEN n=6 THEN 'other' ELSE 'post' END,
			CASE WHEN n=7 THEN 'other' ELSE 'thread' END FROM idx`)
	exec(`INSERT INTO user_notification_delivery(id,notification,device,attempts,done,completed_at)
		VALUES('receipt00000001','event0000000001','device',2,true,'2026-10-01 00:01:00.000Z')`)
	hub := messaging.Events(app)
	sub := hub.Subscribe("viewer")
	defer hub.Unsubscribe(sub)
	mark := func(id string) {
		t.Helper()
		if err := app.RunInTransaction(func(tx core.App) error {
			return usernotification.MarkReadTx(tx, "viewer", id, false)
		}); err != nil {
			t.Fatal(err)
		}
	}
	mark("event0000000002")
	mark("event0000000002")
	if len(sub.Events) != 1 || (<-sub.Events).Name != "notifications.changed" {
		t.Fatal("expected one committed invalidation")
	}
	var ids []string
	if err := app.DB().NewQuery("SELECT id FROM user_notification WHERE read=true ORDER BY id").Column(&ids); err != nil || !slices.Equal(ids, []string{"event0000000001", "event0000000002"}) {
		t.Fatalf("read selection=%v err=%v", ids, err)
	}
	var receipts int
	if err := app.DB().NewQuery(`SELECT COUNT(*) FROM user_notification_delivery WHERE
		notification='event0000000001' AND attempts=2 AND done=true AND completed_at='2026-10-01 00:01:00.000Z'`).
		Row(&receipts); err != nil || receipts != 1 {
		t.Fatalf("delivery receipt changed: %d %v", receipts, err)
	}
}
