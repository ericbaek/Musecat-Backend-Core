package arcade_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"

	"github.com/ericbaek/musecat-backend-core/service/messaging"
	"github.com/ericbaek/musecat-backend-core/service/usernotification"
	"github.com/ericbaek/musecat-backend-core/testutil"
)

func TestMessagingNotificationGroupsPreviewAndRead(t *testing.T) {
	app := newArcadeTestApp(t)
	_, sender := createAuthUser(t, app)
	token, recipient := createAuthUser(t, app)
	_, other := createAuthUser(t, app)
	c, err := messaging.Create(app, sender.Id, messaging.CreateInput{Kind: "dm", PeerUserID: recipient.Id})
	if err != nil {
		t.Fatal(err)
	}
	send := func(i int) string {
		t.Helper()
		m, _, err := messaging.Send(app, sender.Id, c.ID, messaging.SendInput{Text: fmt.Sprintf("내용 %d", i), ClientMessageID: fmt.Sprint(i)})
		if err != nil {
			t.Fatal(err)
		}
		n, err := app.FindFirstRecordByFilter(usernotification.Inbox, "user={:u} && message={:m}", dbx.Params{"u": recipient.Id, "m": m.ID})
		if err != nil {
			t.Fatal(err)
		}
		return n.Id
	}
	call := func(method, path, body string) map[string]any {
		t.Helper()
		res := executeJSONRequest(t, app, method, path, body, map[string]string{"Authorization": "Bearer " + token})
		defer res.Body.Close()
		out := map[string]any{}
		_ = json.NewDecoder(res.Body).Decode(&out)
		if res.StatusCode != 200 {
			t.Fatalf("%s: %d %v", path, res.StatusCode, out)
		}
		return out
	}
	first := send(1)
	for i := 2; i <= 10; i++ {
		send(i)
	}
	// Same-timestamp random event IDs must not change latest-message selection.
	if _, err := app.DB().NewQuery("UPDATE user_notification SET created='2026-10-01 00:00:00.000Z' WHERE conversation={:c}").Bind(dbx.Params{"c": c.ID}).Execute(); err != nil {
		t.Fatal(err)
	}
	inbox := call("GET", "/user/notifications", "")
	items := inbox["items"].([]any)
	if len(items) != 1 || inbox["unread"] != float64(1) {
		t.Fatal(inbox)
	}
	latest := items[0].(map[string]any)
	if latest["message"] != "내용 10" || latest["title"] == "" || latest["title"] == "뮤즈캣" {
		t.Fatal(latest)
	}
	page := call("GET", "/user/notifications?before="+latest["id"].(string), "")
	if len(page["items"].([]any)) != 0 {
		t.Fatal("older group members reappear", page)
	}
	call("POST", "/user/notifications/read", fmt.Sprintf(`{"id":%q}`, first))
	if got := call("GET", "/user/notifications", ""); got["unread"] != float64(1) {
		t.Fatal("stale acknowledgement cleared newer messages", got)
	}
	if _, err := messaging.SetRead(app, recipient.Id, c.ID, 9); err != nil {
		t.Fatal(err)
	}
	if got := call("GET", "/user/notifications", ""); got["unread"] != float64(1) {
		t.Fatal("partial read cleared latest", got)
	}
	call("POST", "/user/notifications/read", fmt.Sprintf(`{"id":%q}`, latest["id"]))
	if got := call("GET", "/user/notifications", ""); got["unread"] != float64(0) {
		t.Fatal(got)
	}
	send(11)
	if _, err := messaging.SetRead(app, recipient.Id, c.ID, 11); err != nil {
		t.Fatal(err)
	}
	if got := call("GET", "/user/notifications", ""); got["unread"] != float64(0) {
		t.Fatal("conversation read did not clear notification", got)
	}
	otherC, err := messaging.Create(app, other.Id, messaging.CreateInput{Kind: "dm", PeerUserID: recipient.Id})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := messaging.Send(app, other.Id, otherC.ID, messaging.SendInput{Text: "다른 대화", ClientMessageID: "other"}); err != nil {
		t.Fatal(err)
	}
	if got := call("GET", "/user/notifications", ""); len(got["items"].([]any)) != 2 || got["unread"] != float64(1) {
		t.Fatal("different conversations merged", got)
	}
	n, err := app.FindFirstRecordByFilter(usernotification.Inbox, "user={:u} && conversation={:c}", dbx.Params{"u": recipient.Id, "c": otherC.ID})
	if err != nil {
		t.Fatal(err)
	}
	m, err := app.FindRecordById(messaging.Messages, n.GetString("message"))
	if err != nil {
		t.Fatal(err)
	}
	m.Set("text", strings.Repeat("한", 200))
	if err := app.Save(m); err != nil {
		t.Fatal(err)
	}
	item := messaging.NotificationItem(app, n)
	if len([]rune(item["message"].(string))) != 161 {
		t.Fatal("preview is not rune bounded", item)
	}
	m.Set("text", "")
	m.Set("legacy_photos", []string{"photo.jpg"})
	if err := app.Save(m); err != nil {
		t.Fatal(err)
	}
	if got := messaging.NotificationItemLocalized(app, n, "en"); got["message"] != "Sent a photo" {
		t.Fatal(got)
	}
}

func TestMessagePreviewLoadsOnlyDisplayNames(t *testing.T) {
	app := newArcadeTestApp(t)
	_, sender := createAuthUser(t, app)
	_, recipient := createAuthUser(t, app)
	c, err := messaging.Create(app, sender.Id, messaging.CreateInput{Kind: "dm", PeerUserID: recipient.Id})
	if err != nil {
		t.Fatal(err)
	}
	msg, _, err := messaging.Send(app, sender.Id, c.ID, messaging.SendInput{Text: "preview", ClientMessageID: "1"})
	if err != nil {
		t.Fatal(err)
	}
	row, err := app.FindFirstRecordByFilter(usernotification.Inbox, "user={:u} && message={:m}", dbx.Params{"u": recipient.Id, "m": msg.ID})
	if err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		counts := testutil.CountQueries(t, app, func() {
			items, err := messaging.NotificationItemsLocalized(app, []*core.Record{row}, "ko")
			if err != nil {
				t.Fatal(err)
			}
			if got := items[row.Id]; got["title"] != want || got["message"] != "preview" {
				t.Fatalf("got %v, want %q", got, want)
			}
		}, "from user ", "join user_info ", "from user_info ", "from user_award ", "from staff_role ", "from arcade_member ")
		if counts["from user "] != 1 || counts["join user_info "] != 1 || len(counts) != 2 {
			t.Fatalf("unexpected identity reads: %v", counts)
		}
	}
	info := ensureUserInfo(t, app, sender.Id)
	info.Set("nickname", "Reader")
	if err := app.Save(info); err != nil {
		t.Fatal(err)
	}
	check("Reader")
	info.Set("nickname", "")
	if err := app.Save(info); err != nil {
		t.Fatal(err)
	}
	check(sender.GetString("username"))
	sender.Set("withdrawn", true)
	if err := app.Save(sender); err != nil {
		t.Fatal(err)
	}
	check("탈퇴한 사용자")
}
