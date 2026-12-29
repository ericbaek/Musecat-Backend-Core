package connections

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/pocketbase/pocketbase/core"
	_ "github.com/pocketbase/pocketbase/migrations"
)

// Exercise the real grant, storage and importer with a script of expected
// requests. Public reads, retries during backoff and cached frames consume none.
type maiFlow struct {
	t         *testing.T
	app       core.App
	m         *Manager
	actor     Actor
	id        string
	access    string
	pending   []maiReply
	intercept func(*http.Request)
}

const (
	flowToken = `{"access_token":"` + maiToken + `","refresh_token":"synthetic-refresh","token_type":"Bearer","expires_in":3600}`
	flowHead  = `{"region":"intl","snapshots":[{"id":3,"syncedAt":"` + maiSync + `","version":13,"rating":15342},{"id":2,"syncedAt":"2025-06-01T12:00:00Z","version":13,"rating":15200}],"nextCursor":100}`
	flowOlder = `{"region":"intl","snapshots":[{"id":2,"syncedAt":"2025-06-01T12:00:00Z","version":13,"rating":15200},{"id":1,"syncedAt":"2025-05-01T12:00:00Z","version":13,"rating":15000}],"nextCursor":null}`
)

func flowPast(id int) maiReply {
	body := strings.Replace(maiReplies("intl")[1].body, maiSync, fmt.Sprintf("2025-0%d-01T12:00:00Z", id+4), 1)
	body = strings.ReplaceAll(body, `"achievement":1005000`, fmt.Sprintf(`"achievement":%d`, 980000+id*10000))
	return maiReply{path: fmt.Sprintf("/me/snapshots/%d", id), body: fmt.Sprintf(`{"snapshotId":%d,`, id) + body[1:]}
}

func (f *maiFlow) transport(r *http.Request) (*http.Response, error) {
	path := strings.TrimPrefix(r.URL.EscapedPath(), "/api/v1")
	if len(f.pending) == 0 {
		f.t.Errorf("unexpected upstream call: %s", path)
		return nil, ErrProvider
	}
	next := f.pending[0]
	f.pending = f.pending[1:]
	if path == "/me/snapshots" {
		path += "?" + r.URL.RawQuery
	}
	if path != next.path || r.Header.Get("X-API-Key") != maiAPIKey {
		f.t.Errorf("unexpected request %s, expected %s", path, next.path)
		return nil, ErrProvider
	}
	auth := ""
	if strings.HasPrefix(path, "/me") {
		auth = "Bearer " + f.access
	}
	if r.Header.Get("Authorization") != auth {
		f.t.Errorf("wrong token scope on %s", path)
	}
	if hook := f.intercept; hook != nil {
		f.intercept = nil
		hook(r)
	}
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	if next.status == 0 {
		next.status = 200
	}
	h := http.Header{}
	h.Set("Content-Type", "application/json")
	h.Set("Retry-After", next.retry)
	return &http.Response{StatusCode: next.status, Header: h, Body: io.NopCloser(strings.NewReader(next.body)), Request: r}, nil
}

func (f *maiFlow) must(err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
}

func (f *maiFlow) authorize(history bool) Connection {
	f.t.Helper()
	start, err := f.m.Start(f.app, f.actor, StartInput{Provider: "maishift", History: history, Services: []string{"maimai"}})
	f.must(err)
	u, err := url.Parse(start.AuthorizationURL)
	f.must(err)
	f.pending = append(f.pending, maiReply{path: "/api/oauth/token", body: flowToken}, maiReplies("intl")[0])
	conn, err := f.m.Complete(f.t.Context(), f.app, f.actor, CompleteInput{Provider: "maishift", State: u.Query().Get("state"), Code: "synthetic-code"})
	f.must(err)
	return conn
}

func newUnlinkedMaiFlow(t *testing.T) *maiFlow {
	t.Helper()
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: t.TempDir()})
	f := &maiFlow{t: t, app: app, access: maiToken}
	f.must(app.Bootstrap())
	t.Cleanup(func() { _ = app.ResetBootstrapState() })
	users := core.NewAuthCollection("user")
	f.must(app.Save(users))
	f.must(EnsureSchema(app))
	user := core.NewRecord(users)
	user.SetEmail("flow@example.test")
	user.SetRandomPassword()
	f.must(app.Save(user))
	f.actor = Actor{UserID: user.Id, Session: "test", Check: func(core.App) error { return nil }}
	p := Provider{ID: "maishift", Adapter: "maishift", ClientID: "fixture", ClientSecret: maiAPIKey, RedirectURI: "https://example.test/api/connections/callback/maishift"}
	var err error
	f.m, err = NewManager([]Provider{p}, make([]byte, 32), &http.Client{Transport: maiTransport(f.transport)})
	f.must(err)
	t.Cleanup(func() {
		if !t.Failed() && len(f.pending) > 0 {
			t.Errorf("missing upstream request %s", f.pending[0].path)
		}
	})
	return f
}

func newMaiFlow(t *testing.T) *maiFlow {
	t.Helper()
	f := newUnlinkedMaiFlow(t)
	conn := f.authorize(true)
	f.id = conn.ID
	f.pending = append(maiReplies("intl"), maiReply{path: "/me/snapshots?limit=200&region=intl", body: flowHead})
	f.must(f.m.Refresh(t.Context(), f.app, f.actor, f.id, conn.Version, "maimai"))
	return f
}

func (f *maiFlow) catalog() {
	f.pending = append(f.pending, maiReply{path: "/songs", body: strings.Replace(maiTestSongs, `"id":42`, `"id":6`, 1)}, maiReply{path: "/versions", body: maiTestVersions})
}

func (f *maiFlow) account() *core.Record {
	f.t.Helper()
	account, err := f.app.FindRecordById(Accounts, f.id)
	f.must(err)
	return account
}

func (f *maiFlow) run(action string, id int64) (any, error) {
	command := MaiCommand{Action: action, ID: f.id}
	if action == "chart" {
		command.ChartID = &id
	}
	if action == "frame" {
		command.SnapshotID = &id
	}
	return f.m.Maishift(f.t.Context(), f.app, f.actor, command)
}

func (f *maiFlow) view(action string) *MaiData {
	f.t.Helper()
	result, err := f.run(action, 0)
	f.must(err)
	return result.(*MaiData)
}

func (f *maiFlow) tick(ctx context.Context) error {
	return f.m.importDue(ctx, f.app, func(_ core.App, u *core.Record) error {
		if u.Id != f.actor.UserID {
			return ErrInvalid
		}
		return nil
	})
}

func TestMaiFlowImport(t *testing.T) {
	f := newMaiFlow(t)
	f.catalog()
	initial := f.view("view")
	if !initial.History || !initial.Running || !initial.HasMore || len(initial.Snapshots) != 2 || !initial.Snapshots[0].Ready || initial.Snapshots[1].Ready {
		t.Fatal("latest matching frame should be available immediately")
	}
	if f.view("stop").Running {
		t.Fatal("manual pagination requires a paused import")
	}
	for _, action := range []string{"frame", "chart"} {
		if _, err := f.run(action, 999); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("unknown %s: %v", action, err)
		}
	}
	other := f.actor
	other.UserID = "different-player"
	snapshot := int64(3)
	if _, err := f.m.Maishift(t.Context(), f.app, other, MaiCommand{ID: f.id, Action: "frame", SnapshotID: &snapshot}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("other player read a cached frame: %v", err)
	}
	current, err := f.run("frame", 3)
	f.must(err)
	f.pending = append(f.pending, flowPast(2))
	earlier, err := f.run("frame", 2)
	f.must(err)
	if current.(*MaiFrame).Records[0].Achievement != 1005000 || earlier.(*MaiFrame).Records[0].Achievement != 1000000 {
		t.Fatal("snapshot comparison reused current score")
	}
	f.pending = append(f.pending, maiReply{path: "/me/snapshots?cursor=100&limit=200&region=intl", body: flowOlder})
	next := f.view("more")
	if next.HasMore || len(next.Snapshots) != 3 || next.Snapshots[1].ID != 2 || !next.Snapshots[1].Ready {
		t.Fatal("overlapping page lost a cached frame")
	}
	_, err = f.run("frame", 2)
	f.must(err)
	if !f.view("resume").Running {
		t.Fatal("resume did not queue unfinished frame")
	}
	f.must(f.m.importDue(t.Context(), f.app, func(core.App, *core.Record) error { return ErrInvalid }))
	if f.view("view").Running {
		t.Fatal("inactive player still queued")
	}
	f.view("resume")
	f.pending = append(f.pending, flowPast(1))
	f.must(f.tick(t.Context()))
	done := f.view("view")
	if done.Running || !done.Snapshots[2].Ready || done.Problem != "" {
		t.Fatal("worker did not finish")
	}
	f.pending = append(f.pending, maiReply{path: "/charts/6/distribution", body: strings.Replace(maiTestStats, `"chartId":42`, `"chartId":6`, 1)})
	result, err := f.run("chart", 6)
	f.must(err)
	chart := result.(*MaiChartDetail)
	if len(chart.Points) != 3 || chart.Distribution == nil {
		t.Fatal("missing history or distribution")
	}
	for i, score := range []int64{990000, 1000000, 1005000} {
		pt := chart.Points[i]
		if pt.Achievement != score || pt.Combo != "FULL_COMBO" || pt.Sync != "FULL_SYNC_PLUS" || !pt.RatingAccurate || !pt.SyncedAt.Equal(done.Snapshots[2-i].SyncedAt) {
			t.Fatalf("incorrect chronological point %d: %+v", i, pt)
		}
	}
}

func TestMaiFlowBackoff(t *testing.T) {
	f := newMaiFlow(t)
	f.catalog()
	f.view("resume")
	limit := flowPast(2)
	limit.status, limit.retry = 429, "180"
	f.pending = append(f.pending, limit)
	start := time.Now()
	f.must(f.tick(t.Context()))
	limited := f.view("view")
	if !limited.Running || limited.Problem != "rate_limited" || limited.RetryAt == nil || limited.RetryAt.Before(start.Add(180*time.Second)) || limited.Snapshots[1].Ready {
		t.Fatal("rate limit did not preserve progress and deadline")
	}
	f.must(f.tick(t.Context()))
	if f.view("stop").Running {
		t.Fatal("stop did not pause")
	}
	for _, action := range []string{"frame", "more", "resume", "retry"} {
		if _, err := f.run(action, 2); !errors.Is(err, ErrRate) {
			t.Fatalf("%s ignored Retry-After: %v", action, err)
		}
	}
	// Advance only the persisted deadline, without sleeping or bypassing the retry action.
	account := f.account()
	a, err := f.m.archive(f.app, account)
	f.must(err)
	elapsed := time.Now().Add(-time.Second)
	a.RetryAt = &elapsed
	f.must(f.m.saveArchive(f.app, account, a))
	f.pending = append(f.pending, flowPast(2))
	retried := f.view("retry")
	if !retried.Snapshots[1].Ready || retried.Problem != "" || retried.RetryAt != nil || retried.Running {
		t.Fatal("retry did not repair only the failed frame")
	}
}

func TestMaiFlowCanceledWorker(t *testing.T) {
	for _, stage := range []string{"frame", "refresh"} {
		t.Run(stage, func(t *testing.T) {
			f := newMaiFlow(t)
			f.catalog()
			f.view("resume")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			reply := flowPast(2)
			if stage == "refresh" {
				card, err := recordRow(f.app, f.id, "maimai")
				f.must(err)
				card.Set("fetched", time.Now().Add(-11*time.Minute))
				f.must(f.app.Save(card))
				reply = maiReplies("intl")[0]
			}
			f.pending = append(f.pending, reply)
			f.intercept = func(*http.Request) { cancel() }
			if err := f.tick(ctx); err != nil && !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			state, err := f.m.archive(f.app, f.account())
			f.must(err)
			if !state.Running || state.Problem != "" || state.RetryAt != nil || state.Items[1].Ready {
				t.Fatalf("worker shutdown changed saved job: running=%v problem=%q retry=%v ready=%v", state.Running, state.Problem, state.RetryAt, state.Items[1].Ready)
			}
		})
	}
}

func TestMaiFlowStopExpired(t *testing.T) {
	f := newMaiFlow(t)
	f.catalog()
	f.view("resume")
	card, err := recordRow(f.app, f.id, "maimai")
	f.must(err)
	card.Set("fetched", time.Now().Add(-2*recordFreshFor))
	f.must(f.app.Save(card))
	result, err := f.run("stop", 0)
	after, readErr := f.m.archive(f.app, f.account())
	f.must(readErr)
	wire, encodeErr := json.Marshal(result)
	f.must(encodeErr)
	if after.Running || err != nil || string(wire) != `{"stopped":true}` {
		t.Fatalf("expired card stop: running=%v err=%v wire=%s", after.Running, err, wire)
	}
}

func TestMaiFlowPublicRead(t *testing.T) {
	f := newMaiFlow(t)
	read := func(id int64) (any, error) {
		if id == 0 {
			return f.m.PublicMaishift(t.Context(), f.app, f.actor.UserID, nil)
		}
		return f.m.PublicMaishift(t.Context(), f.app, f.actor.UserID, &id)
	}
	if _, err := read(0); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("private read: %v", err)
	}
	f.must(f.m.SetVisibility(f.app, f.actor, f.id, f.account().GetString("version"), "maimai", "public", []string{"sections.best_new"}))
	raw, err := read(0)
	f.must(err)
	data := raw.(*MaiData)
	if data.History || data.Region != "" || len(data.Snapshots) != 0 || len(data.Fields) != 0 || len(data.Latest.Best.Old) != 0 || len(data.Latest.Records) != 3 {
		t.Fatal("public grant revealed unselected data")
	}
	if _, err = read(5); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("private chart: %v", err)
	}
	raw, err = read(6)
	f.must(err)
	if d := raw.(*MaiChartDetail); len(d.Points) != 0 || d.Distribution != nil {
		t.Fatal("cold public chart should be empty")
	}
	f.catalog()
	f.pending = append(f.pending, maiReply{path: "/charts/6/distribution", body: strings.Replace(maiTestStats, `"chartId":42`, `"chartId":6`, 1)})
	if _, err = f.run("chart", 6); err != nil {
		t.Fatal(err)
	}
	raw, err = read(6)
	f.must(err)
	if d := raw.(*MaiChartDetail); len(d.Points) != 0 || d.Distribution == nil {
		t.Fatal("public chart should reuse public statistics only")
	}
	raw, err = read(43)
	f.must(err)
	if d := raw.(*MaiChartDetail); len(d.Points) != 0 || d.Distribution != nil {
		t.Fatal("sibling metadata granted private data")
	}
}

func TestMaiFlowInFlight(t *testing.T) {
	for _, action := range []string{"stop", "disconnect", "reauthorize"} {
		t.Run(action, func(t *testing.T) {
			f := newMaiFlow(t)
			f.catalog()
			f.view("resume")
			f.pending = append(f.pending, flowPast(2))
			reached, release := make(chan struct{}), make(chan struct{})
			f.intercept = func(r *http.Request) {
				close(reached)
				select {
				case <-release:
				case <-r.Context().Done():
				}
			}
			done := make(chan error, 1)
			go func() { _, err := f.run("frame", 2); done <- err }()
			select {
			case <-reached:
			case err := <-done:
				t.Fatalf("request finished early: %v", err)
			}
			var result error
			func() {
				defer func() { close(release); result = <-done }()
				if _, err := f.run("frame", 2); !errors.Is(err, ErrRate) {
					t.Fatalf("duplicate request accepted: %v", err)
				}
				switch action {
				case "stop":
					if f.view("stop").Running {
						t.Fatal("job did not pause")
					}
				case "disconnect":
					f.must(f.m.Disconnect(f.app, f.actor, f.id, f.account().GetString("version")))
				case "reauthorize":
					if f.authorize(false).ID != f.id || grantedHistory(f.account()) {
						t.Fatal("previous grant was not replaced")
					}
				}
			}()
			if !errors.Is(result, ErrConflict) {
				t.Fatalf("stale frame returned %v", result)
			}
			if action == "stop" {
				if v := f.view("view"); v.Running || v.Snapshots[1].Ready {
					t.Fatal("late response overwrote pause")
				}
				if _, err := f.m.past(f.app, f.account(), 2); !errors.Is(err, sql.ErrNoRows) {
					t.Fatal("late frame persisted")
				}
				return
			}
			for _, collection := range []string{Archives, Snapshots, Records} {
				n, err := f.app.CountRecords(collection)
				f.must(err)
				if n != 0 {
					t.Fatalf("stale %s after %s", collection, action)
				}
			}
			if action == "reauthorize" {
				f.pending = append(f.pending, maiReplies("intl")...)
				f.must(f.m.Refresh(t.Context(), f.app, f.actor, f.id, f.account().GetString("version"), "maimai"))
				v := f.view("view")
				if v.History || len(v.Snapshots) != 0 {
					t.Fatal("revoked history returned")
				}
				if _, err := f.run("frame", 2); !errors.Is(err, ErrInvalid) {
					t.Fatalf("revoked frame: %v", err)
				}
			}
		})
	}
}

func TestMaiFlowRenew(t *testing.T) {
	f := newMaiFlow(t)
	account := f.account()
	load := func() credentials {
		current := f.account()
		var c credentials
		f.must(f.m.open(current.GetString("credentials"), credentialPurpose(current), &c))
		return c
	}
	c := load()
	c.Expiry = time.Now().Add(-time.Minute)
	expired, err := f.m.seal(c, credentialPurpose(account))
	f.must(err)
	account.Set("credentials", expired)
	f.must(f.app.Save(account))
	f.access = "next-synthetic-access"
	body := strings.NewReplacer("synthetic-refresh", "next-refresh", maiToken, f.access).Replace(flowToken)
	f.pending = append(f.pending, maiReply{path: "/api/oauth/token", body: body}, flowPast(2))
	f.intercept = func(r *http.Request) {
		f.must(r.ParseForm())
		if r.PostForm.Get("grant_type") != "refresh_token" || r.PostForm.Get("refresh_token") != c.RefreshToken || load().RefreshToken != "" {
			t.Fatal("refresh was not claimed before exchange")
		}
	}
	_, err = f.run("frame", 2)
	f.must(err)
	if rotated := load(); rotated.AccessToken != f.access || rotated.RefreshToken != "next-refresh" || rotated.Subject != maiSubject || !rotated.Expiry.After(time.Now()) {
		t.Fatal("renewed credentials or account binding lost")
	}
}

func TestMaiFlowMerge(t *testing.T) {
	var archive maiArchive
	merge := func(head bool, cursor int64, ids ...int64) error {
		page := &maiPage{}
		if cursor > 0 {
			page.Next = &cursor
		}
		for _, id := range ids {
			page.Snapshots = append(page.Snapshots, MaiSnapshot{ID: id, SyncedAt: time.Unix(id, 0)})
		}
		return archive.merge(page, head)
	}
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(merge(true, 30, 5, 4))
	archive.Items[1].Ready = true
	must(merge(false, 20, 4, 3))
	must(merge(true, 40, 6, 5))
	if archive.Cursor != 20 || len(archive.Items) != 4 || !archive.Items[2].Ready {
		t.Fatal("overlapping head rewound pagination")
	}
	if err := merge(false, 30, 2); !errors.Is(err, ErrProvider) {
		t.Fatal("cursor cycle accepted")
	}
	if err := archive.merge(&maiPage{Snapshots: []MaiSnapshot{{ID: 4, SyncedAt: time.Unix(77, 0)}}}, false); !errors.Is(err, ErrProvider) {
		t.Fatal("duplicate ID with changed timestamp accepted")
	}
	if archive.Cursor != 20 || len(archive.Items) != 4 || !archive.Items[2].Ready {
		t.Fatal("invalid page partially applied")
	}
	must(merge(true, 60, 9, 8))
	must(merge(false, 40, 7, 6))
	must(merge(false, 0, 3, 2, 1))
	if archive.Cursor != 0 || len(archive.Items) != 9 || !archive.Items[5].Ready {
		t.Fatal("catch-up lost old frames")
	}
}

func TestMaiFlowCredentialFailures(t *testing.T) {
	for _, tc := range []struct {
		name    string
		step    int
		status  int
		body    string
		deleted bool
	}{
		{"app key on private endpoint", 0, 401, `{"error":{"code":"invalid_api_key"}}`, false},
		{"app key on public endpoint", 2, 401, `{"error":{"code":"invalid_api_key"}}`, false},
		{"public endpoint never receives a player token", 3, 401, `{"error":{"code":"invalid_token"}}`, false},
		{"unrecognized upstream response", 1, 401, "", false},
		{"player token rejected", 1, 401, `{"error":{"code":"invalid_token"}}`, true},
		{"app key on refresh", -1, 401, `{"error":"invalid_client"}`, false},
		{"player refresh revoked", -1, 400, `{"error":"invalid_grant"}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMaiFlow(t)
			f.must(f.m.SetVisibility(f.app, f.actor, f.id, f.account().GetString("version"), "maimai", "public", []string{"sections.best_new"}))
			refresh := func() error {
				row, err := recordRow(f.app, f.id, "maimai")
				f.must(err)
				row.Set("fetched", time.Now().Add(-11*time.Minute))
				f.must(f.app.Save(row))
				return f.m.Refresh(t.Context(), f.app, f.actor, f.id, f.account().GetString("version"), "maimai")
			}
			failure := maiReply{status: tc.status, body: tc.body}
			if tc.step < 0 {
				account := f.account()
				var c credentials
				f.must(f.m.open(account.GetString("credentials"), credentialPurpose(account), &c))
				c.Expiry = time.Now().Add(-time.Minute)
				blob, err := f.m.seal(c, credentialPurpose(account))
				f.must(err)
				account.Set("credentials", blob)
				f.must(f.app.Save(account))
				failure.path = "/api/oauth/token"
			} else {
				replies := maiReplies("intl")
				failure.path = replies[tc.step].path
				f.pending = append(f.pending, replies[:tc.step]...)
			}
			f.pending = append(f.pending, failure)
			if err := refresh(); !errors.Is(err, ErrProvider) {
				t.Fatalf("refresh result: %v", err)
			}
			if _, err := f.m.PublicMaishift(t.Context(), f.app, f.actor.UserID, nil); !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("stale public data after failure: %v", err)
			}
			if tc.deleted {
				if _, err := f.app.FindRecordById(Accounts, f.id); !errors.Is(err, sql.ErrNoRows) {
					t.Fatalf("revoked player link still present: %v", err)
				}
				return
			}
			if tc.step < 0 {
				f.pending = append(f.pending, maiReply{path: "/api/oauth/token", body: strings.Replace(flowToken, "synthetic-refresh", "new-refresh", 1)})
			}
			f.pending = append(f.pending, maiReplies("intl")...)
			f.pending = append(f.pending, maiReply{path: "/me/snapshots?limit=200&region=intl", body: flowHead})
			f.must(refresh())
			_, err := f.m.PublicMaishift(t.Context(), f.app, f.actor.UserID, nil)
			f.must(err)
		})
	}
}

func TestMaiFlowArchiveCredentialFailures(t *testing.T) {
	for _, code := range []string{"invalid_token", "invalid_api_key"} {
		t.Run(code, func(t *testing.T) {
			f := newMaiFlow(t)
			f.pending = append(f.pending, maiReply{path: "/me/snapshots/2", status: 401, body: `{"error":{"code":"` + code + `"}}`})
			if _, err := f.run("frame", 2); !errors.Is(err, ErrProvider) {
				t.Fatalf("frame result: %v", err)
			}
			_, err := f.app.FindRecordById(Accounts, f.id)
			if code == "invalid_token" {
				if !errors.Is(err, sql.ErrNoRows) {
					t.Fatalf("revoked player link still present: %v", err)
				}
			} else {
				f.must(err)
			}
		})
	}
}
