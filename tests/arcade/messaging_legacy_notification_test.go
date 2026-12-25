package arcade_test

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"

	"github.com/ericbaek/musecat-backend-core/service/messaging"
	"github.com/ericbaek/musecat-backend-core/testutil/accessfixture"
)

func TestLegacyArcadeNotificationsExcludeUninvitedStaffAndQueuedPushes(t *testing.T) {
	app := newArcadeTestApp(t)
	_, requester := createAuthUser(t, app)
	_, owner := createAuthUser(t, app)
	_, staffOwner := createAuthUserWithGrants(t, app, "moderator")
	staffToken, staff := createAuthUserWithGrants(t, app, "moderator")
	arcadeID, _ := seedPublicArcade(t, app, requester.Id, arcadeSeed{Name: "Guest inquiry", Address: "Address", Location: location{Lat: 37.5, Lon: 127}})
	for _, u := range []*core.Record{owner, staffOwner} {
		accessfixture.Own(t, app, u, arcadeID)
	}
	arcade, _ := app.FindRecordById("arcade", arcadeID)
	arcade.Set("inquiry_settings", map[string]any{"mode": "internal"})
	if err := app.Save(arcade); err != nil {
		t.Fatal(err)
	}
	res := executeJSONRequest(t, app, "POST", "/support_feedback", fmt.Sprintf(`{"message":"Guest help","arcade":%q}`, arcadeID), nil)
	var body map[string]any
	_ = json.NewDecoder(res.Body).Decode(&body)
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatal(res.StatusCode, body)
	}
	feedbackID := body["id"].(string)
	rows, err := app.FindRecordsByFilter("user_notification", "conversation={:f}", "", 0, 0, dbx.Params{"f": feedbackID})
	if err != nil || len(rows) != 2 {
		t.Fatalf("guest recipients %d %v", len(rows), err)
	}
	for _, n := range rows {
		if n.GetString("user") != owner.Id && n.GetString("user") != staffOwner.Id {
			t.Fatal("staff-only guest notification", n.Id)
		}
		user, _ := app.FindRecordById("user", n.GetString("user"))
		if !messaging.NotificationDeliverable(app, user, n) {
			t.Fatal("official guest notification suppressed")
		}
	}
	col, _ := app.FindCollectionByNameOrId("user_notification")
	queued := core.NewRecord(col)
	queued.Set("user", staff.Id)
	queued.Set("kind", "message")
	queued.Set("conversation", feedbackID)
	queued.Set("message", rows[0].GetString("message"))
	queued.Set("event_key", "legacy-queued")
	if err := app.Save(queued); err != nil {
		t.Fatal(err)
	}
	if messaging.NotificationDeliverable(app, staff, queued) {
		t.Fatal("old staff-only guest alert delivers")
	}
	// Old queued rows cannot expose an uninvited inquiry in the notification inbox.
	inbox := executeJSONRequest(t, app, "GET", "/user/notifications", "", map[string]string{"Authorization": "Bearer " + staffToken})
	var listed map[string]any
	_ = json.NewDecoder(inbox.Body).Decode(&listed)
	inbox.Body.Close()
	if inbox.StatusCode != 200 || len(listed["items"].([]any)) != 0 || listed["unread"] != float64(0) {
		t.Fatal(listed)
	}
	summary, err := messaging.Create(app, requester.Id, messaging.CreateInput{Kind: "inquiry", Inbox: messaging.Identity{Type: "arcade", ID: arcadeID}, InitialMessage: messaging.SendInput{Text: "Authenticated inquiry", ClientMessageID: "initial"}})
	if err != nil {
		t.Fatal(err)
	}
	makeReply := func(author string, staffReply bool) *core.Record {
		t.Helper()
		message, _, err := messaging.Send(app, author, summary.ID, messaging.SendInput{Text: "Reply", ClientMessageID: fmt.Sprint(author, staffReply)})
		if err != nil {
			t.Fatal(err)
		}
		row, err := app.FindRecordById(messaging.Messages, message.ID)
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	m := makeReply(requester.Id, false)
	replies, err := app.FindRecordsByFilter("user_notification", "message={:m}", "", 0, 0, dbx.Params{"m": m.Id})
	if err != nil || len(replies) != 2 {
		t.Fatalf("legacy requester recipients %d %v", len(replies), err)
	}
	for _, n := range replies {
		u, _ := app.FindRecordById("user", n.GetString("user"))
		if !messaging.NotificationDeliverable(app, u, n) {
			t.Fatal("legacy owner follow-up suppressed")
		}
	}
	m = makeReply(staff.Id, true)
	replies, err = app.FindRecordsByFilter("user_notification", "message={:m}", "", 0, 0, dbx.Params{"m": m.Id})
	if err != nil || len(replies) != 1 || replies[0].GetString("user") != requester.Id || !messaging.NotificationDeliverable(app, requester, replies[0]) {
		t.Fatal("legacy staff reply requester policy", replies, err)
	}
	seedUserBan(t, app, requester.Id, "", "restricted", time.Time{})
	if messaging.NotificationDeliverable(app, requester, replies[0]) {
		t.Fatal("banned requester queued delivery")
	}
}
