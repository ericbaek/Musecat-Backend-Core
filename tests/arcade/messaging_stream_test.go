package arcade_test

import (
	"bufio"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"

	"github.com/ericbaek/musecat-backend-core/service/access/roles"
	"github.com/ericbaek/musecat-backend-core/service/messaging"
	"github.com/ericbaek/musecat-backend-core/testutil/accessfixture"
)

func TestMessagingStreamCommitAccountRevocationAndCleanup(t *testing.T) {
	app := newArcadeTestApp(t)
	_, a := createAuthUser(t, app)
	token, b := createAuthUser(t, app)
	_ = messaging.Preference(app, b.Id, "everyone")
	c, err := messaging.Create(app, a.Id, messaging.CreateInput{Kind: "dm", PeerUserID: b.Id})
	if err != nil {
		t.Fatal(err)
	}
	r, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	event := &core.ServeEvent{App: app, Router: r}
	if err = app.OnServe().Trigger(event, func(e *core.ServeEvent) error { return e.Next() }); err != nil {
		t.Fatal(err)
	}
	mux, err := r.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(mux)
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	request, _ := http.NewRequestWithContext(ctx, "GET", server.URL+"/user/events", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != 200 || response.Header.Get("X-Accel-Buffering") != "no" || response.Header.Get("Cache-Control") != "private, no-store" {
		t.Fatal(response.StatusCode, response.Header)
	}
	frames := make(chan string, 16)
	done := make(chan struct{})
	go func() {
		defer close(done)
		reader := bufio.NewReader(response.Body)
		frame := ""
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			frame += line
			if line == "\n" {
				select {
				case frames <- frame:
				case <-ctx.Done():
					return
				}
				frame = ""
			}
		}
	}()
	await := func(name string) string {
		t.Helper()
		timer := time.NewTimer(3 * time.Second)
		defer timer.Stop()
		for {
			select {
			case frame := <-frames:
				if strings.Contains(frame, "event: "+name+"\n") {
					return frame
				}
			case <-timer.C:
				t.Fatal("missing stream event", name)
				return ""
			}
		}
	}
	await("ready")
	m, _, err := messaging.Send(app, a.Id, c.ID, messaging.SendInput{Text: "private content", ClientMessageID: "stream"})
	if err != nil {
		t.Fatal(err)
	}
	frame := await("conversation.changed")
	if !strings.Contains(frame, c.ID) || strings.Contains(frame, m.Text) {
		t.Fatal("event payload", frame)
	}
	b.Set("withdrawn", true)
	if err = app.Save(b); err != nil {
		t.Fatal(err)
	}
	await("session.expired")
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("revoked stream did not close")
	}
	hub := messaging.Events(app)
	subs := []*messaging.Subscription{}
	for i := 0; i < 4; i++ {
		s := hub.Subscribe(b.Id)
		if s == nil {
			t.Fatal("stream slot leaked")
		}
		subs = append(subs, s)
	}
	if hub.Subscribe(b.Id) != nil {
		t.Fatal("stream limit missing")
	}
	for _, s := range subs {
		hub.Unsubscribe(s)
	}
}
func TestMessagingSlowConsumerQueueBounded(t *testing.T) {
	app := newArcadeTestApp(t)
	hub := messaging.Events(app)
	s := hub.Subscribe("recipient")
	defer hub.Unsubscribe(s)
	for i := 0; i < 100; i++ {
		hub.Publish(messaging.Event{Name: "conversation.changed", ID: "conversation", LatestSequence: i, Audience: []string{"recipient"}})
	}
	if len(s.Events) != 32 {
		t.Fatalf("unbounded queue %d", len(s.Events))
	}
	select {
	case <-s.Overflow:
	default:
		t.Fatal("slow subscriber must resync")
	}
}

func TestMessagingStreamCancellationReleasesSlot(t *testing.T) {
	app := newArcadeTestApp(t)
	token, user := createAuthUser(t, app)
	r, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	event := &core.ServeEvent{App: app, Router: r}
	if err = app.OnServe().Trigger(event, func(e *core.ServeEvent) error { return e.Next() }); err != nil {
		t.Fatal(err)
	}
	mux, err := r.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(mux)
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	request, _ := http.NewRequestWithContext(ctx, "GET", server.URL+"/user/events", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != 200 {
		t.Fatal(response.StatusCode)
	}
	cancel()
	response.Body.Close()
	hub := messaging.Events(app)
	deadline := time.Now().Add(time.Second)
	for {
		n := 0
		subscriptions := []*messaging.Subscription{}
		for i := 0; i < 4; i++ {
			s := hub.Subscribe(user.Id)
			if s != nil {
				n++
				subscriptions = append(subscriptions, s)
			}
		}
		for _, s := range subscriptions {
			hub.Unsubscribe(s)
		}
		if n == 4 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("cancelled stream retained its slot")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestMessagingReadReceiptInvalidatesOnlyDMPeer(t *testing.T) {
	app := newArcadeTestApp(t)
	_, a := createAuthUser(t, app)
	_, b := createAuthUser(t, app)
	_, outsider := createAuthUserWithGrants(t, app, "moderator")
	c, err := messaging.Create(app, a.Id, messaging.CreateInput{Kind: "dm", PeerUserID: b.Id})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = messaging.Send(app, a.Id, c.ID, messaging.SendInput{Text: "read me", ClientMessageID: "receipt"}); err != nil {
		t.Fatal(err)
	}
	hub := messaging.Events(app)
	sender, reader, unrelated := hub.Subscribe(a.Id), hub.Subscribe(b.Id), hub.Subscribe(outsider.Id)
	defer hub.Unsubscribe(sender)
	defer hub.Unsubscribe(reader)
	defer hub.Unsubscribe(unrelated)
	rollback := errors.New("rollback read")
	if err = app.RunInTransaction(func(tx core.App) error {
		if _, err := messaging.SetRead(tx, b.Id, c.ID, 1); err != nil {
			return err
		}
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	if len(sender.Events) != 0 || len(reader.Events) != 0 {
		t.Fatal("rolled-back read emitted an event")
	}
	if summary, err := messaging.Get(app, a.Id, c.ID); err != nil || summary.CounterpartReadSequence == nil || *summary.CounterpartReadSequence != 0 {
		t.Fatal("rolled-back read persisted", summary, err)
	}
	if _, err = messaging.SetRead(app, b.Id, c.ID, 1); err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-sender.Events:
		if event.Name != "conversation.changed" || event.Reason != "read" || event.ID != c.ID || event.LatestSequence != 1 {
			t.Fatalf("wrong receipt event: %+v", event)
		}
	default:
		t.Fatal("sender did not receive read receipt invalidation")
	}
	if len(reader.Events) != 2 {
		t.Fatalf("reader should receive an inbox invalidation and its cursor, got %d events", len(reader.Events))
	}
	if event := <-reader.Events; event.Name != "notifications.changed" || event.UserID != b.Id {
		t.Fatalf("wrong inbox invalidation: %+v", event)
	}
	select {
	case event := <-reader.Events:
		if event.Name != "conversation.read" || event.LastReadSequence != 1 {
			t.Fatalf("own read event changed: %+v", event)
		}
	default:
		t.Fatal("reader did not receive own cursor")
	}
	if len(unrelated.Events) != 0 {
		t.Fatal("read receipt leaked to nonparticipant")
	}
	for _, sequence := range []int{1, 0} {
		if _, err = messaging.SetRead(app, b.Id, c.ID, sequence); err != nil {
			t.Fatal(err)
		}
	}
	if len(sender.Events) != 0 || len(reader.Events) != 0 {
		t.Fatal("unchanged cursor must not notify either account")
	}

	inquiry, err := messaging.Create(app, a.Id, messaging.CreateInput{Kind: "inquiry", Inbox: messaging.Identity{Type: "team", ID: "musecat"}, InitialMessage: messaging.SendInput{Text: "help", ClientMessageID: "inquiry"}})
	if err != nil {
		t.Fatal(err)
	}
	for len(sender.Events) > 0 {
		<-sender.Events
	}
	if _, err = messaging.SetRead(app, outsider.Id, inquiry.ID, 1); err != nil {
		t.Fatal(err)
	}
	if len(sender.Events) != 0 {
		t.Fatal("inquiry must not expose responder reads")
	}
	if summary, err := messaging.Get(app, a.Id, inquiry.ID); err != nil || summary.CounterpartReadSequence != nil {
		t.Fatal("inquiry receipt must be null", summary, err)
	}
}

func TestMessagingAssignmentChangesResyncAffectedAccountsAfterCommit(t *testing.T) {
	app := newArcadeTestApp(t)
	messaging.RegisterEvents(app)
	_, a := createAuthUser(t, app)
	_, b := createAuthUser(t, app)
	_, c := createAuthUser(t, app)
	arcade, _ := seedPublicArcade(t, app, a.Id, arcadeSeed{Name: "Other", Address: "Here", Location: location{Lat: 37.5, Lon: 127}})
	hub := messaging.Events(app)
	first, second, other := hub.Subscribe(a.Id), hub.Subscribe(b.Id), hub.Subscribe(c.Id)
	defer hub.Unsubscribe(first)
	defer hub.Unsubscribe(second)
	defer hub.Unsubscribe(other)
	// User updates may invalidate all profiles. Check the targeted events,
	// which must also be sent when name badges are unchanged.
	check := func(wantFirst, wantSecond bool) {
		t.Helper()
		for sub, want := range map[*messaging.Subscription]bool{first: wantFirst, second: wantSecond, other: false} {
			n := 0
			for len(sub.Events) > 0 {
				event := <-sub.Events
				if event.Name == "resync" && event.UserID == sub.User {
					n++
				}
			}
			if (n == 1) != want || n > 1 {
				t.Fatalf("targeted resync count %d, expected event %v", n, want)
			}
		}
	}
	rollback := errors.New("rollback")
	if err := app.RunInTransaction(func(tx core.App) error {
		if err := roles.AddOwnerTx(tx, a.Id, arcade, ""); err != nil {
			return err
		}
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	check(false, false)
	accessfixture.Own(t, app, a, arcade)
	check(true, false)
	member, err := app.FindFirstRecordByData(roles.ArcadeMember, "user", a.Id)
	if err != nil {
		t.Fatal(err)
	}
	member.Set("user", b.Id)
	if err := app.Save(member); err != nil {
		t.Fatal(err)
	}
	check(true, true)
	accessfixture.RevokeMemberships(t, app, b)
	check(false, true)
	accessfixture.Grant(t, app, a, roles.Moderator)
	check(true, false)
	staff, err := app.FindFirstRecordByData(roles.StaffRole, "user", a.Id)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Delete(staff); err != nil {
		t.Fatal(err)
	}
	check(true, false)
}

func TestMessagingDMResyncTargetsOnlyChangedAccountsAfterCommit(t *testing.T) {
	app := newArcadeTestApp(t)
	_, a := createAuthUser(t, app)
	_, b := createAuthUser(t, app)
	_, outsider := createAuthUserWithGrants(t, app, "moderator")
	if _, err := messaging.Create(app, a.Id, messaging.CreateInput{Kind: "dm", PeerUserID: b.Id}); err != nil {
		t.Fatal(err)
	}
	hub := messaging.Events(app)
	first, second, peer, other := hub.Subscribe(a.Id), hub.Subscribe(a.Id), hub.Subscribe(b.Id), hub.Subscribe(outsider.Id)
	for _, sub := range []*messaging.Subscription{first, second, peer, other} {
		defer hub.Unsubscribe(sub)
	}
	check := func(changed bool) {
		t.Helper()
		for _, sub := range []*messaging.Subscription{first, second, peer, other} {
			want := 0
			if changed && sub != other {
				want = 1
			}
			if len(sub.Events) != want {
				t.Fatalf("resyncs=%d want=%d for %s", len(sub.Events), want, sub.User)
			}
			if want > 0 {
				ev := <-sub.Events
				if ev.Name != "resync" || ev.UserID != sub.User || ev.ID != "" {
					t.Fatalf("unexpected resync: %+v", ev)
				}
			}
		}
	}
	// The implicit preference and an absent block are already effective.
	if err := messaging.Preference(app, a.Id, "everyone"); err != nil {
		t.Fatal(err)
	}
	if n, err := app.CountRecords(messaging.Preferences); err != nil || n != 0 {
		t.Fatalf("default persisted: %d %v", n, err)
	}
	if err := messaging.Block(app, a.Id, b.Id, true); err != nil {
		t.Fatal(err)
	}
	check(false)

	update := func(tx core.App) error {
		if err := messaging.Preference(tx, a.Id, "nobody"); err != nil {
			return err
		}
		if err := messaging.Block(tx, a.Id, b.Id, false); err != nil {
			return err
		}
		check(false)
		return nil
	}
	rollback := errors.New("rollback policy")
	err := app.RunInTransaction(func(tx core.App) error {
		if err := update(tx); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) || messaging.Receive(app, a.Id) != "everyone" {
		t.Fatalf("rollback: %v", err)
	}
	check(false)
	if err := app.RunInTransaction(update); err != nil {
		t.Fatal(err)
	}
	check(true)
	if err := messaging.Preference(app, a.Id, "nobody"); err != nil {
		t.Fatal(err)
	}
	if err := messaging.Block(app, a.Id, b.Id, false); err != nil {
		t.Fatal(err)
	}
	check(false)
	if err := messaging.Block(app, a.Id, b.Id, true); err != nil {
		t.Fatal(err)
	}
	check(true)
	if err := messaging.Preference(app, a.Id, "everyone"); err != nil {
		t.Fatal(err)
	}
	check(true)
}

func TestMessagingPolicyStorageErrorNeverAcknowledgesOrPublishes(t *testing.T) {
	app := newArcadeTestApp(t)
	token, a := createAuthUser(t, app)
	_, b := createAuthUser(t, app)
	hub := messaging.Events(app)
	first, peer := hub.Subscribe(a.Id), hub.Subscribe(b.Id)
	defer hub.Unsubscribe(first)
	defer hub.Unsubscribe(peer)
	path := "/user/messaging/blocks/" + b.Id
	check := func(n int) {
		t.Helper()
		for _, sub := range []*messaging.Subscription{first, peer} {
			if len(sub.Events) != n {
				t.Fatalf("resyncs=%d want=%d", len(sub.Events), n)
			}
			for len(sub.Events) > 0 {
				<-sub.Events
			}
		}
	}
	exec := func(q string) {
		t.Helper()
		if _, err := app.DB().NewQuery(q).Execute(); err != nil {
			t.Fatal(err)
		}
	}
	nativeDMPolicyRequest(t, app, "DELETE", path, token, nil, 204)
	check(0)
	nativeDMPolicyRequest(t, app, "PUT", path, token, nil, 204)
	check(1)
	exec("ALTER TABLE messaging_block RENAME TO unavailable_blocks")
	for _, method := range []string{"PUT", "DELETE"} {
		nativeDMPolicyRequest(t, app, method, path, token, nil, 500)
		check(0)
	}
	exec("ALTER TABLE unavailable_blocks RENAME TO messaging_block")
	if n, err := app.CountRecords(messaging.Blocks); err != nil || n != 1 {
		t.Fatalf("block lost: %d %v", n, err)
	}
	nativeDMPolicyRequest(t, app, "DELETE", path, token, nil, 204)
	check(1)
	nativeDMPolicyRequest(t, app, "DELETE", path, token, nil, 204)
	check(0)
	exec("ALTER TABLE messaging_preference RENAME TO unavailable_preferences")
	nativeDMPolicyRequest(t, app, "PUT", "/user/messaging/preferences", token, map[string]string{"receive": "nobody"}, 500)
	nativeDMPolicyRequest(t, app, "GET", "/user/messaging/preferences", token, nil, 500)
	if messaging.CanDM(app, b.Id, a.Id) {
		t.Fatal("missing preference store allowed delivery")
	}
	check(0)
}

func TestMessagingIgnoresUnrelatedArcadeChangesAndTargetsCredentialRotation(t *testing.T) {
	app := newArcadeTestApp(t)
	_, a := createAuthUser(t, app)
	_, b := createAuthUser(t, app)
	id, _ := seedPublicArcade(t, app, a.Id, arcadeSeed{Name: "Venue", Address: "Here", Location: location{Lat: 37.5, Lon: 127}})
	messaging.RegisterEvents(app)
	hub := messaging.Events(app)
	first, other := hub.Subscribe(a.Id), hub.Subscribe(b.Id)
	defer hub.Unsubscribe(first)
	defer hub.Unsubscribe(other)
	arcade, err := app.FindRecordById("arcade", id)
	if err != nil {
		t.Fatal(err)
	}
	arcade.Set("country", "JP")
	if err = app.Save(arcade); err != nil {
		t.Fatal(err)
	}
	if len(first.Events) != 0 || len(other.Events) != 0 {
		t.Fatal("unrelated arcade edit invalidated inboxes")
	}
	account, err := app.FindRecordById("user", a.Id)
	if err != nil {
		t.Fatal(err)
	}
	account.RefreshTokenKey()
	if err = app.Save(account); err != nil {
		t.Fatal(err)
	}
	if len(first.Events) != 1 || (<-first.Events).UserID != a.Id || len(other.Events) != 0 {
		t.Fatal("credential rotation did not target the account")
	}
	arcade.Set("public", false)
	if err = app.Save(arcade); err != nil {
		t.Fatal(err)
	}
	if len(first.Events) != 1 || len(other.Events) != 1 {
		t.Fatal("shared visibility change lost its invalidation")
	}
}
