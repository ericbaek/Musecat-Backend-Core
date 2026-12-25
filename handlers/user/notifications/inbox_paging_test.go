package notifications

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pocketbase/pocketbase/core"

	"github.com/ericbaek/musecat-backend-core/testutil"
)

func TestInboxHandlerQueryCountIndependentOfUnreadSources(t *testing.T) {
	app := testutil.NewTestApp(t)
	exec := func(statement string) {
		t.Helper()
		if _, err := app.DB().NewQuery(statement).Execute(); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO user (id,username,tokenKey) VALUES ('inboxrecipient1','recipient','recipient'), ('inboxrecipient2','other','other')")
	user, err := app.FindRecordById("user", "inboxrecipient1")
	if err != nil {
		t.Fatal(err)
	}
	exec("INSERT INTO game_series (id,kr,en) VALUES ('gameseries00001','','fallback')")
	insert := func(start, end int) {
		t.Helper()
		// Distinct fully populated report sources, all at the same timestamp.
		prefix := fmt.Sprintf("WITH RECURSIVE idx(n) AS (SELECT %d UNION ALL SELECT n+1 FROM idx WHERE n<%d) ", start, end)
		exec(prefix + `INSERT INTO arcade_basic(id,name) SELECT printf('basic%010d',n),printf('Venue %d',n) FROM idx`)
		exec(prefix + `INSERT INTO arcade(id,basic,public) SELECT printf('venue%010d',n),printf('basic%010d',n),true FROM idx`)
		exec(prefix + `INSERT INTO arcade_game_id(id,arcade,series) SELECT printf('entry%010d',n),printf('venue%010d',n),'gameseries00001' FROM idx`)
		exec(prefix + `INSERT INTO arcade_flag(id,arcade,game_id,message)
			SELECT printf('flags%010d',n),printf('venue%010d',n),printf('entry%010d',n),printf('Message %d',n) FROM idx`)
		exec(prefix + `INSERT INTO arcade_flag_reaction(id,flag,reaction)
			SELECT printf('react%010d',n),printf('flags%010d',n),'issue_persist' FROM idx`)
		exec(prefix + `INSERT INTO user_notification(id,user,kind,arcade,flag,reaction_record,created,event_key)
			SELECT printf('event%010d',n),'inboxrecipient1','report_reaction',printf('venue%010d',n),
			printf('flags%010d',n),printf('react%010d',n),'2026-10-01 00:00:00.000Z',printf('test:%d',n) FROM idx`)
	}
	type page struct {
		Items  []map[string]any `json:"items"`
		Unread int              `json:"unread"`
		Next   string           `json:"next"`
	}
	queryPage := func(before string) (page, int) {
		t.Helper()
		r := &core.RequestEvent{App: app, Auth: user}
		r.Request = httptest.NewRequest("GET", "/user/notifications?before="+before, nil)
		w := httptest.NewRecorder()
		r.Response = w
		queries := testutil.CaptureQueries(t, app, func() {
			if err := List(r); err != nil {
				t.Fatal(err)
			}
		})
		if w.Code != 200 || w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatal("inbox response headers changed")
		}
		var got page
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		unreadQueries, reportQueries := 0, 0
		for _, query := range queries {
			q := strings.ToLower(query)
			if strings.Contains(q, "count(*)") && strings.Contains(q, "from user_notification") && strings.Contains(q, "read") {
				unreadQueries++
			}
			if strings.Contains(q, "join arcade_flag_reaction") {
				reportQueries++
			}
		}
		if unreadQueries != 1 || reportQueries != 1 {
			t.Fatalf("unread queries=%d report projections=%d", unreadQueries, reportQueries)
		}
		return got, len(queries)
	}
	insert(1, 1)
	first, small := queryPage("")
	if first.Unread != 1 || len(first.Items) != 1 || first.Next != "" {
		t.Fatalf("single source: %#v", first)
	}
	insert(2, 1001)
	exec(`INSERT INTO user_notification(id,user,kind,arcade,created,event_key)
		SELECT 'other'||substr(id,6),'inboxrecipient2',kind,arcade,created,event_key FROM user_notification`)
	full, large := queryPage("")
	if full.Unread != 1001 || len(full.Items) != 20 || full.Next != "event0000000982" {
		t.Fatalf("full inbox: unread=%d len=%d next=%s", full.Unread, len(full.Items), full.Next)
	}
	if large != small || large > 8 {
		t.Fatalf("handler query amplification: one=%d many=%d", small, large)
	}
	for i, item := range full.Items {
		n := 1001 - i
		if item["id"] != fmt.Sprintf("event%010d", n) || item["arcadeName"] != fmt.Sprintf("Venue %d", n) || item["gameName"] != "fallback" || item["message"] != fmt.Sprintf("Message %d", n) || item["reaction"] != "issue_persist" {
			t.Fatalf("out-of-order or incomplete item %d: %#v", i, item)
		}
	}
	next, withCursor := queryPage(full.Next)
	if next.Unread != 1001 || len(next.Items) != 20 || next.Items[0]["id"] != "event0000000981" || withCursor > large+1 {
		t.Fatalf("cursor changed the count or query bound: unread=%d queries=%d", next.Unread, withCursor)
	}
	t.Logf("List SQL statements: one source=%d, 1001 sources plus 1001 unrelated=%d, with cursor=%d", small, large, withCursor)

	// Mix three domains on the same page. Adding distinct senders, DMs,
	// achievement posts and commenters should not add per-item lookups.
	addPairs := func(start, end int) {
		t.Helper()
		prefix := fmt.Sprintf("WITH RECURSIVE idx(n) AS (SELECT %d UNION ALL SELECT n+1 FROM idx WHERE n<%d) ", start, end)
		exec(prefix + `INSERT INTO user(id,username,tokenKey)
			SELECT printf('actor%010d',n),printf('Sender%d',n),printf('token%d',n) FROM idx`)
		exec(prefix + `INSERT INTO messaging_conversation(id,kind,pair_key)
			SELECT printf('convo%010d',n),'dm',printf('pair:%d',n) FROM idx`)
		exec(prefix + `INSERT INTO messaging_party(id,conversation,party_type,party_id)
			SELECT printf('party%010d',n),printf('convo%010d',n),'user','inboxrecipient1' FROM idx`)
		exec(prefix + `INSERT INTO messaging_message(id,conversation,sequence,sender_user,acting_type,acting_id,text)
			SELECT printf('entry%010d',n),printf('convo%010d',n),1,printf('actor%010d',n),
			'user',printf('actor%010d',n),printf('Hello %d',n) FROM idx`)
		exec(prefix + `INSERT INTO user_notification(id,user,kind,conversation,message,created,event_key)
			SELECT printf('dmevt%010d',n),'inboxrecipient1','message',printf('convo%010d',n),
			printf('entry%010d',n),'2026-10-03 00:00:00.000Z',printf('dm:%d',n) FROM idx`)
		exec(prefix + `INSERT INTO community_post(id,status,flair,author)
			SELECT printf('posts%010d',n),'active','achievement','inboxrecipient1' FROM idx`)
		exec(prefix + `INSERT INTO community_comment(id,post,status,author)
			SELECT printf('reply%010d',n),printf('posts%010d',n),'active',printf('actor%010d',n) FROM idx`)
		exec(prefix + `INSERT INTO user_notification(id,user,kind,actor,community_post,community_comment,created,event_key)
			SELECT printf('reply%010d',n),'inboxrecipient1','community_comment',printf('actor%010d',n),
			printf('posts%010d',n),printf('reply%010d',n),'2026-10-02 00:00:00.000Z',printf('post:%d',n) FROM idx`)
	}
	addPairs(1, 1)
	onePair, oneCount := queryPage("")
	addPairs(2, 9)
	ninePairs, nineCount := queryPage("")
	if oneCount != nineCount || onePair.Unread != 1003 || ninePairs.Unread != 1019 || len(ninePairs.Items) != 20 {
		t.Fatalf("mixed inbox: queries=%d/%d unread=%d/%d", oneCount, nineCount, onePair.Unread, ninePairs.Unread)
	}
	for i := 0; i < 9; i++ {
		sender := fmt.Sprintf("Sender%d", 9-i)
		message, comment := ninePairs.Items[i], ninePairs.Items[i+9]
		if message["title"] != sender || message["message"] != fmt.Sprintf("Hello %d", 9-i) ||
			comment["kind"] != "community_comment" || !strings.HasPrefix(fmt.Sprint(comment["message"]), sender) {
			t.Fatalf("incorrect mixed projections for %s: %v %v", sender, message, comment)
		}
	}
	t.Logf("Mixed report + DM + community list SQL statements: one pair=%d, nine pairs=%d", oneCount, nineCount)
}

func TestInboxMessageRankingPrecedesReadAndCursorAndIsAccountScoped(t *testing.T) {
	app := testutil.NewTestApp(t)
	exec := func(statement string) {
		t.Helper()
		if _, err := app.DB().NewQuery(statement).Execute(); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO user(id,username) VALUES ('inboxrecipient1','recipient')")
	user, err := app.FindRecordById("user", "inboxrecipient1")
	if err != nil {
		t.Fatal(err)
	}
	exec("INSERT INTO messaging_conversation(id,kind,pair_key) VALUES ('busy','dm','a:b')")
	exec("INSERT INTO messaging_party(id,conversation,party_type,party_id) VALUES ('party','busy','user','inboxrecipient1')")
	exec(`WITH RECURSIVE idx(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM idx WHERE n<1001)
		INSERT INTO messaging_message(id,conversation,sequence) SELECT printf('entry%010d',n),'busy',n FROM idx`)
	// A later message delivered to somebody else cannot hide our latest one.
	// Older unread rows cannot reappear when that latest event is read.
	exec(`INSERT INTO user_notification(id,user,kind,conversation,message,created,event_key,read)
		SELECT printf('event%010d',sequence),CASE WHEN sequence=1001 THEN 'other' ELSE 'inboxrecipient1' END,
			'message','busy',id,'2026-10-01 00:00:00.000Z','message:'||id,sequence=1000 FROM messaging_message`)
	rows, unread, next, err := listInbox(app, user, "")
	if err != nil || len(rows) != 1 || rows[0].Id != "event0000001000" || unread != 0 || next != "" {
		t.Fatalf("latest received event: len=%d unread=%d next=%q err=%v", len(rows), unread, next, err)
	}
	exec("UPDATE user_notification SET read=false WHERE id='event0000001000'")
	rows, unread, next, err = listInbox(app, user, rows[0].Id)
	if err != nil || len(rows) != 0 || unread != 1 || next != "" {
		t.Fatalf("group cursor: len=%d unread=%d next=%q err=%v", len(rows), unread, next, err)
	}
	exec("DELETE FROM messaging_party")
	rows, unread, _, err = listInbox(app, user, "")
	if err != nil || len(rows) != 0 || unread != 0 {
		t.Fatalf("removed party: len=%d unread=%d err=%v", len(rows), unread, err)
	}
}
