package community_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	userhandler "github.com/ericbaek/musecat-backend-core/handlers/user"
	"github.com/ericbaek/musecat-backend-core/service/communitymention"
	"github.com/ericbaek/musecat-backend-core/service/usernotification"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"
)

func feedPostBody(t *testing.T, flair string, users ...*core.Record) string {
	t.Helper()
	body := "Hello"
	mentions := []communitymention.Mention{}
	for _, user := range users {
		label := user.GetString("username")
		start := len(body) + 1 // ASCII fixture labels
		body += " @" + label
		mentions = append(mentions, communitymention.Mention{Kind: "user", ID: user.Id, Label: label, Start: start, End: len(body)})
	}
	raw, err := json.Marshal(map[string]any{"flair": flair, "body": body, "mentions": mentions})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func feedInbox(t *testing.T, app *tests.TestApp, token, locale string, count, unread int) []any {
	t.Helper()
	res := communityRequest(t, app, "GET", "/user/notifications?locale="+locale, "", token)
	page := decodeBody(t, res)
	items, ok := page["items"].([]any)
	if res.StatusCode != 200 || !ok || len(items) != count || page["unread"] != float64(unread) {
		t.Fatalf("inbox expected %d items, %d unread, got %#v", count, unread, page)
	}
	return items
}

func TestFeedNotificationRecipientsAndLinks(t *testing.T) {
	for _, flair := range []string{"question", "tip", "news", "event", "art", "chitchat"} {
		t.Run(flair, func(t *testing.T) {
			app := newCommunityNotificationApp(t)
			defer app.Cleanup()
			ownerToken, owner := createCommunityUser(t, app)
			writerToken, writer := createCommunityUser(t, app)
			taggedToken, tagged := createCommunityUser(t, app)
			body := feedPostBody(t, flair, tagged, owner, tagged)
			res := communityRequest(t, app, "POST", "/community/post", body, ownerToken)
			post := decodeBody(t, res)
			if res.StatusCode != 201 {
				t.Fatalf("post: %#v", post)
			}
			assertNoXPFeedback(t, post)
			id := post["id"].(string)
			expectSocialStatus(t, app, "PUT", "/community/post?id="+id, body, ownerToken, 200)
			expectSocialStatus(t, app, "PUT", "/community/post/like?id="+id, "", writerToken, 200)
			assertNoXPFeedback(t, socialCreate(t, app, ownerToken, id, "", "", "self comment"))
			comment := socialCreate(t, app, writerToken, id, "", "", "comment")
			assertNoXPFeedback(t, comment)
			cid := comment["id"].(string)
			expectSocialStatus(t, app, "PUT", "/community/comment?id="+cid, `{"body":"edited"}`, writerToken, 200)
			expectSocialStatus(t, app, "PUT", "/community/comment/like?id="+cid, "", ownerToken, 200)
			assertNoXPFeedback(t, socialCreate(t, app, writerToken, id, cid, cid, "self reply"))
			reply := socialCreate(t, app, taggedToken, id, cid, cid, "reply")
			assertNoXPFeedback(t, reply)
			rid := reply["id"].(string)
			for _, tc := range []struct{ token, kind, target, thread string }{
				{ownerToken, "community_comment", cid, ""},
				{writerToken, "community_reply", rid, cid},
				{taggedToken, "community_mention", "", ""},
			} {
				item := feedInbox(t, app, tc.token, "ko", 1, 1)[0].(map[string]any)
				url := "/community/" + id
				if tc.target != "" {
					url += "?comment=" + tc.target + "#comment-" + tc.target
				}
				if item["kind"] != tc.kind || item["url"] != url || item["groupKey"] != tc.kind+":"+id+":"+tc.thread {
					t.Fatalf("wrong event %#v", item)
				}
			}
			for collection, want := range map[string]int64{usernotification.Inbox: 3, usernotification.Deliveries: 0, "user_level_log": 0, "arcade_changelog": 0} {
				if n, err := app.CountRecords(collection); err != nil || n != want {
					t.Fatalf("%s: got %d want %d (%v)", collection, n, want, err)
				}
			}
			for _, user := range []*core.Record{owner, writer, tagged} {
				activity, err := userhandler.BuildUserActivity(app, &userhandler.Profile{ID: user.Id}, time.UTC, "UTC", 2, time.Now().UTC())
				if err != nil || activity.Totals.AchievementCount != 0 || activity.Totals.TotalCount != 0 {
					t.Fatalf("feed event changed activity: %v %#v", err, activity)
				}
			}
			expectSocialStatus(t, app, "DELETE", "/community/post?id="+id, "", ownerToken, 204)
			for _, token := range []string{ownerToken, writerToken, taggedToken} {
				feedInbox(t, app, token, "ko", 0, 0)
			}
		})
	}
}

func TestFeedNotificationSameActorDifferentTopics(t *testing.T) {
	app := newCommunityNotificationApp(t)
	defer app.Cleanup()
	ownerToken, _ := createCommunityUser(t, app)
	writerToken, writer := createCommunityUser(t, app)
	wantByGroup := map[string]string{}
	for flair, title := range map[string]string{"tip": "팁", "news": "소식"} {
		body := fmt.Sprintf(`{"flair":%q,"title":"source-title","body":"source-body"}`, flair)
		post := decodeBody(t, communityRequest(t, app, "POST", "/community/post", body, ownerToken))
		id := post["id"].(string)
		socialCreate(t, app, writerToken, id, "", "", "source-comment")
		wantByGroup["community_comment:"+id+":"] = title
	}
	for _, raw := range feedInbox(t, app, ownerToken, "ko", 2, 2) {
		item := raw.(map[string]any)
		group := item["groupKey"].(string)
		title, ok := wantByGroup[group]
		if !ok || item["title"] != title || item["message"] != writer.GetString("username")+"님이 내 글에 댓글을 남겼습니다." {
			t.Fatalf("wrong post group or copy: %#v", item)
		}
		delete(wantByGroup, group)
		encoded, err := json.Marshal(item)
		if err != nil || strings.Contains(string(encoded), "source-") {
			t.Fatalf("notification exposed source text: %s (%v)", encoded, err)
		}
	}
}

func TestFeedNotificationLocalizedGroupsAndRetraction(t *testing.T) {
	app := newCommunityNotificationApp(t)
	defer app.Cleanup()
	ownerToken, owner := createCommunityUser(t, app)
	writerToken, writer := createCommunityUser(t, app)
	otherToken, other := createCommunityUser(t, app)
	for _, user := range []*core.Record{owner, writer, other} {
		if _, err := usernotification.UpsertDeviceTx(app, user.Id, "https://fcm.googleapis.com/fcm/send/"+user.Id, map[string]string{"endpoint": "test"}, "ko"); err != nil {
			t.Fatal(err)
		}
	}
	// Plain text is not an alert. An edit adding a verified mention node is.
	label := other.GetString("username")
	plain := fmt.Sprintf(`{"flair":"question","body":"@%s"}`, label)
	res := communityRequest(t, app, "POST", "/community/post", plain, ownerToken)
	id := decodeBody(t, res)["id"].(string)
	feedInbox(t, app, otherToken, "ko", 0, 0)
	doc := communitymention.DocumentFromText("@"+label, []communitymention.Mention{{Kind: "user", ID: other.Id, Label: label, Start: 0, End: len(label) + 1}})
	raw, err := json.Marshal(map[string]any{"flair": "question", "body_document": doc})
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)
	expectSocialStatus(t, app, "PUT", "/community/post?id="+id, body, ownerToken, 200)
	first := socialCreate(t, app, writerToken, id, "", "", "one")["id"].(string)
	second := socialCreate(t, app, writerToken, id, "", "", "two")["id"].(string)
	reply := socialCreate(t, app, ownerToken, id, first, first, "reply one")["id"].(string)
	socialCreate(t, app, ownerToken, id, first, first, "reply two")
	if n, err := app.CountRecords(usernotification.Deliveries); err != nil || n != 5 {
		t.Fatalf("delivery outbox count %d (%v)", n, err)
	}
	check := func(locale, title, comment, reply, mention string) {
		t.Helper()
		for _, tc := range []struct{ token, actor, suffix string }{
			{ownerToken, writer.GetString("username"), comment},
			{writerToken, owner.GetString("username"), reply},
			{otherToken, owner.GetString("username"), mention},
		} {
			item := feedInbox(t, app, tc.token, locale, 1, 1)[0].(map[string]any)
			if item["title"] != title || item["message"] != tc.actor+tc.suffix {
				t.Fatalf("%s: want %s %s, got %#v", locale, title, tc.suffix, item)
			}
		}
	}
	check("ko", "질문", "님이 내 질문에 답변을 남겼습니다. (답변 2개)", "님이 내 댓글에 답글을 남겼습니다. (답글 2개)", "님이 질문에서 나를 언급했습니다.")
	check("en", "Question", " answered your question. (2 answers)", " replied to your comment. (2 replies)", " mentioned you in a question.")
	check("ja", "質問", "さんが質問に回答しました。（回答2件）", "さんがコメントに返信しました。（返信2件）", "さんが質問であなたをメンションしました。")
	for _, topic := range []struct{ flair, ko, en, ja string }{
		{"chitchat", "잡담", "Chat", "雑談"},
		{"news", "소식", "News", "ニュース"},
		{"tip", "팁", "Tip", "攻略"},
		{"event", "모집·이벤트", "Meetups & events", "募集・イベント"},
		{"art", "창작", "Creation", "創作"},
	} {
		expectSocialStatus(t, app, "PUT", "/community/post?id="+id, feedPostBody(t, topic.flair, other), ownerToken, 200)
		check("ko", topic.ko, "님이 내 글에 댓글을 남겼습니다. (댓글 2개)", "님이 내 댓글에 답글을 남겼습니다. (답글 2개)", "님이 글에서 나를 언급했습니다.")
		check("en", topic.en, " commented on your post. (2 comments)", " replied to your comment. (2 replies)", " mentioned you in a post.")
		check("ja", topic.ja, "さんが投稿にコメントしました。（コメント2件）", "さんがコメントに返信しました。（返信2件）", "さんが投稿であなたをメンションしました。")
	}
	if n, err := app.CountRecords(usernotification.Deliveries); err != nil || n != 5 {
		t.Fatalf("flair edits changed queued deliveries: %d (%v)", n, err)
	}
	deliverable := func(user *core.Record, want bool) {
		t.Helper()
		for _, n := range mustCommunityNotices(t, app, user.Id) {
			ok, err := usernotification.CommunityPushDeliverable(app, user, n, time.Now().UTC())
			if err != nil || ok != want {
				t.Fatalf("delivery eligibility %v want %v: %v", ok, want, err)
			}
		}
	}
	deliverable(other, true)
	expectSocialStatus(t, app, "PUT", "/community/post?id="+id, feedPostBody(t, "tip"), ownerToken, 200)
	feedInbox(t, app, otherToken, "ko", 0, 0)
	deliverable(other, false)
	expectSocialStatus(t, app, "PUT", "/community/post?id="+id, body, ownerToken, 200)
	if len(mustCommunityNotices(t, app, other.Id)) != 1 {
		t.Fatal("readding a mention repeated its alert")
	}
	expectSocialStatus(t, app, "DELETE", "/community/comment?id="+second, "", writerToken, 204)
	item := feedInbox(t, app, ownerToken, "en", 1, 1)[0].(map[string]any)
	if !strings.HasSuffix(item["url"].(string), "#comment-"+first) || strings.Contains(item["message"].(string), "2 answers") {
		t.Fatal("deleted comment remained in group", item)
	}
	socialCreate(t, app, otherToken, id, first, reply, "reply to a reply")
	feedInbox(t, app, ownerToken, "ko", 2, 2)
	expectSocialStatus(t, app, "DELETE", "/community/comment?id="+first, "", writerToken, 204)
	feedInbox(t, app, writerToken, "ko", 0, 0)
	deliverable(writer, false)
	expectSocialStatus(t, app, "PUT", "/community/post/view?id="+id, `{"session":"reading"}`, ownerToken, 200)
	deliverable(owner, false)
	before, _ := app.CountRecords(usernotification.Deliveries)
	socialCreate(t, app, otherToken, id, "", "", "while viewing")
	feedInbox(t, app, ownerToken, "ko", 2, 0)
	if after, err := app.CountRecords(usernotification.Deliveries); err != nil || before != after {
		t.Fatal("live view queued a push")
	}
}

func TestFeedNotificationWriteRollsBackWithSource(t *testing.T) {
	app := newCommunityNotificationApp(t)
	defer app.Cleanup()
	ownerToken, _ := createCommunityUser(t, app)
	writerToken, writer := createCommunityUser(t, app)
	post := socialPost(t, app, ownerToken)
	app.OnRecordCreate(usernotification.Inbox).BindFunc(func(*core.RecordEvent) error { return fmt.Errorf("simulated inbox failure") })
	for path, body := range map[string]string{
		"/community/post":    feedPostBody(t, "question", writer),
		"/community/comment": fmt.Sprintf(`{"post":%q,"body":"rollback"}`, post),
	} {
		token := ownerToken
		if path == "/community/comment" {
			token = writerToken
		}
		res := communityRequest(t, app, "POST", path, body, token)
		res.Body.Close()
		if res.StatusCode < 400 {
			t.Fatalf("%s did not fail with the inbox write", path)
		}
	}
	for collection, want := range map[string]int64{"community_post": 1, "community_comment": 0, usernotification.Inbox: 0, usernotification.Deliveries: 0} {
		if n, err := app.CountRecords(collection); err != nil || n != want {
			t.Errorf("%s: got %d want %d (%v)", collection, n, want, err)
		}
	}
}

func TestFeedNotificationLikesRequireCurrentAchievementFlair(t *testing.T) {
	app := newCommunityNotificationApp(t)
	defer app.Cleanup()
	ownerToken, owner := createCommunityUser(t, app)
	writerToken, writer := createCommunityUser(t, app)
	series := achievementSeries(t, app)
	res := achievementRequest(t, app, "POST", "", ownerToken, map[string]string{"flair": "achievement", "game_series": series.Id}, 1)
	id := decodeBody(t, res)["id"].(string)
	expectSocialStatus(t, app, "PUT", "/community/post/like?id="+id, "", writerToken, 200)
	socialCreate(t, app, writerToken, id, "", "", "new comment")
	name := writer.GetString("username")
	checkAchievement := func(locale, title, comment, like string) {
		t.Helper()
		for _, raw := range feedInbox(t, app, ownerToken, locale, 2, 2) {
			item := raw.(map[string]any)
			suffix := map[string]string{"community_comment": comment, "community_like": like}[item["kind"].(string)]
			if suffix == "" || item["title"] != title || item["message"] != name+suffix {
				t.Fatalf("achievement changed: %#v", item)
			}
		}
	}
	checkAchievement("ko", "성과", "님이 내 성과에 댓글을 남겼습니다.", "님이 내 성과를 좋아합니다.")
	checkAchievement("en", "Achievements", " commented on your achievement.", " liked your achievement.")
	checkAchievement("ja", "実績", "さんが実績にコメントしました。", "さんが実績にいいねしました。")
	change := func(flair string) {
		t.Helper()
		body := fmt.Sprintf(`{"body":"updated","flair":%q,"game_series":%q}`, flair, series.Id)
		expectSocialStatus(t, app, "PUT", "/community/post?id="+id, body, ownerToken, 200)
	}
	change("question")
	item := feedInbox(t, app, ownerToken, "en", 1, 1)[0].(map[string]any)
	if item["title"] != "Question" || item["message"] != name+" answered your question." {
		t.Fatal(item)
	}
	change("achievement")
	checkAchievement("en", "Achievements", " commented on your achievement.", " liked your achievement.")
	if len(mustCommunityNotices(t, app, owner.Id)) != 2 {
		t.Fatal("editing a flair generated a second copy of an existing event")
	}
}

func TestFeedNotificationsExcludeWithdrawnRecipients(t *testing.T) {
	app := newCommunityNotificationApp(t)
	defer app.Cleanup()
	ownerToken, owner := createCommunityUser(t, app)
	otherToken, _ := createCommunityUser(t, app)
	post := socialPost(t, app, ownerToken)
	socialCreate(t, app, otherToken, post, "", "", "before withdrawal")
	notices := mustCommunityNotices(t, app, owner.Id)
	if len(notices) != 1 {
		t.Fatal("expected a notification before withdrawal")
	}
	event := notices[0]
	owner.Set("withdrawn", true)
	if err := app.Save(owner); err != nil {
		t.Fatal(err)
	}
	socialCreate(t, app, otherToken, post, "", "", "after withdrawal")
	if len(mustCommunityNotices(t, app, owner.Id)) != 1 || usernotification.Visible(app, owner, event) {
		t.Fatal("withdrawn recipient received an alert")
	}
	if ok, err := usernotification.CommunityPushDeliverable(app, owner, event, time.Now()); ok || err != nil {
		t.Fatal("withdrawn recipient retained a queued push")
	}
}
