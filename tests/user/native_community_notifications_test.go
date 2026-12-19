package user_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/ericbaek/musecat-backend-core/service/usernotification"
)

func TestNativeFeedRepliesShareTheWebInboxAndReadBoundary(t *testing.T) {
	app := nativeReadApp(t, true)
	web, owner := createAuthUser(t, app, true)
	writerWeb, writer := createAuthUser(t, app, true)
	session := nativeLoginIssue(t, app, web).AccessToken
	writerSession := nativeLoginIssue(t, app, writerWeb).AccessToken
	post := decodeJSON(t, nativeReadRequest(t, app, "POST", "/community/post", web, map[string]string{
		"flair": "question", "body": "Which cabinet?",
	}, 201))["id"].(string)
	inbox := func(token string) map[string]any {
		t.Helper()
		return decodeJSON(t, nativeReadRequest(t, app, "GET", "/user/notifications?locale=en", token, nil, 200))
	}
	answer := func(body string) map[string]any {
		t.Helper()
		id := decodeJSON(t, nativeReadRequest(t, app, "POST", "/community/comment", writerSession, map[string]string{"post": post, "body": body}, 201))["id"].(string)
		page := inbox(session)
		if !reflect.DeepEqual(page, inbox(web)) || page["unread"] != float64(1) || len(page["items"].([]any)) != 1 {
			t.Fatal("web and native inboxes must have the same one unread group")
		}
		item := page["items"].([]any)[0].(map[string]any)
		if item["url"] != "/community/"+post+"?comment="+id+"#comment-"+id || item["title"] != "Question" || item["kind"] != usernotification.CommunityComment {
			t.Fatal(item)
		}
		return item
	}
	initial := answer("First")
	if initial["message"] != writer.GetString("username")+" answered your question." {
		t.Fatal(initial)
	}
	event, err := app.FindRecordById(usernotification.Inbox, initial["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	latest := answer("Next")
	if initial["id"] == latest["id"] || initial["groupKey"] != latest["groupKey"] {
		t.Fatal("new event changed the group identity")
	}
	read := func(token string, id any) {
		t.Helper()
		nativeReadRequest(t, app, "POST", "/user/notifications/read", token, map[string]any{"id": id}, 200)
	}
	read(writerSession, latest["id"])
	read(session, initial["id"])
	if inbox(web)["unread"] != float64(1) {
		t.Fatal("a foreign or stale acknowledgement consumed a newer answer")
	}
	if ok, err := usernotification.CommunityPushDeliverable(app, owner, event, time.Now()); err != nil || ok {
		t.Fatal("a queued event read after loading must not be delivered")
	}
	read(web, latest["id"])
	if inbox(session)["unread"] != float64(0) {
		t.Fatal("web acknowledgement was lost in native")
	}
	nativeReadRequest(t, app, "GET", "/user/notifications", "", nil, 401)
}
