package connections

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pocketbase/pocketbase/core"
)

func (f *maiFlow) linkIdentity(subject, token string) error {
	f.t.Helper()
	start, err := f.m.Start(f.app, f.actor, StartInput{Provider: "maishift", Services: []string{}})
	f.must(err)
	u, err := url.Parse(start.AuthorizationURL)
	f.must(err)
	if !slices.Equal(strings.Fields(u.Query().Get("scope")), []string{"offline.access", "profile"}) {
		f.t.Fatal("expected only profile and persistent authorization")
	}
	f.pending = []maiReply{{path: "/api/oauth/token", body: token}}
	if strings.Contains(token, "refresh_token") {
		me := maiReplies("intl")[0]
		me.body = strings.Replace(me.body, maiSubject, subject, 1)
		f.pending = append(f.pending, me)
	}
	result, err := f.m.Complete(f.t.Context(), f.app, f.actor, CompleteInput{Provider: "maishift", State: u.Query().Get("state"), Code: "synthetic-code"})
	if err == nil {
		f.id = result.ID
		if len(result.Services) != 0 {
			f.t.Fatal("identity link gained service access")
		}
	}
	return err
}

func (f *maiFlow) storedTokens() credentials {
	a := f.account()
	var c credentials
	f.must(f.m.open(a.GetString("credentials"), credentialPurpose(a), &c))
	return c
}

func (f *maiFlow) expireAccess() {
	a, c := f.account(), f.storedTokens()
	c.Expiry = time.Now().Add(-time.Minute)
	raw, err := f.m.seal(c, credentialPurpose(a))
	f.must(err)
	a.Set("credentials", raw)
	f.must(f.app.Save(a))
}

func TestMaishiftRecheckScopes(t *testing.T) {
	f := newUnlinkedMaiFlow(t)
	p := f.m.providers["maishift"]
	before := p
	before.Scopes = []string{"profile"}
	before.Services = slices.Clone(p.Services)
	before.Services[0].Scopes = []string{"records", "offline.access"}
	if before.binding() != p.binding() || !slices.Equal(p.Services[0].Scopes, []string{"records"}) {
		t.Fatal("legacy bindings changed or fresh service scopes mutated")
	}
	before.ClientID = "other-app"
	if before.binding() == p.binding() {
		t.Fatal("cross-application binding")
	}
	if err := f.linkIdentity(maiSubject, strings.Replace(flowToken, `"refresh_token":"synthetic-refresh",`, "", 1)); !errors.Is(err, ErrProvider) {
		t.Fatal("unexpected grant without a refresh token")
	}
	f.must(f.linkIdentity(maiSubject, flowToken))
	a := f.account()
	// Previously issued profile-only authorizations must be renewed
	// interactively. Neither expiry nor a new default confers permission.
	a.Set("scopes", []string{"profile"})
	f.must(f.app.Save(a))
	f.expireAccess()
	f.must(f.m.recheckMaishift(t.Context(), f.app, f.id))
	f.account()
}

func TestMaishiftRecheckConfirmedDisconnect(t *testing.T) {
	for _, kind := range []string{"identity", "paused history", "refresh rejection"} {
		t.Run(kind, func(t *testing.T) {
			var f *maiFlow
			if kind == "identity" {
				f = newUnlinkedMaiFlow(t)
				f.must(f.linkIdentity(maiSubject, flowToken))
			} else {
				f = newMaiFlow(t)
				f.catalog()
				f.view("stop")
				archive, err := f.m.archive(f.app, f.account())
				f.must(err)
				if archive.Running || len(archive.Items) == 0 {
					t.Fatal("missing paused fixture")
				}
			}
			if kind == "refresh rejection" {
				f.expireAccess()
				f.pending = []maiReply{{path: "/api/oauth/token", status: 400, body: `{"error":"invalid_grant"}`}}
			} else {
				f.pending = []maiReply{{path: "/me", status: 401, body: `{"error":{"code":"invalid_token"}}`}}
			}
			f.m.RegisterLifecycle(f.app, func(core.App, *core.Record) error { return nil })
			f.pending = append(f.pending, maiReply{path: "/api/oauth/revoke", body: "{}"})
			var job maishiftRechecks
			f.must(job.run(t.Context(), f.app, f.m))
			for _, table := range []string{Accounts, Services, Archives, Snapshots, Records} {
				n, err := f.app.CountRecords(table)
				f.must(err)
				if n != 0 {
					t.Fatalf("remaining local data in %s", table)
				}
			}
		})
	}
}

func TestMaishiftRecheckProviderErrorsPreserveData(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reply maiReply
	}{
		{"unknown auth", maiReply{path: "/me", status: 401, body: "{}"}},
		{"app denied", maiReply{path: "/me", status: 401, body: `{"error":{"code":"invalid_api_key"}}`}},
		{"suspended", maiReply{path: "/me", status: 403, body: `{"error":{"code":"app_suspended"}}`}},
		{"outage", maiReply{path: "/me", status: 503, body: `{"error":{"code":"invalid_token"}}`}},
		{"different player", maiReply{path: "/me", body: `{"playerId":"foreign"}`}},
		{"refresh outage", maiReply{path: "/api/oauth/token", status: 500, body: `{"error":"invalid_grant"}`}},
		{"refresh client denied", maiReply{path: "/api/oauth/token", status: 401, body: `{"error":"invalid_client"}`}},
		{"refresh malformed", maiReply{path: "/api/oauth/token", status: 200, body: "{}"}},
		{"rate limit", maiReply{path: "/api/oauth/token", status: 429, retry: "125"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMaiFlow(t)
			if tc.reply.path != "/me" {
				f.expireAccess()
			}
			f.pending = []maiReply{tc.reply}
			var q maishiftRechecks
			err := q.run(t.Context(), f.app, f.m)
			switch tc.reply.status {
			case 429:
				f.must(err)
				if time.Until(q.next) < 120*time.Second || f.storedTokens().RefreshToken == "" {
					t.Fatal("backoff or token lost")
				}
				f.must(q.run(t.Context(), f.app, f.m))
			default:
				if err == nil {
					t.Fatal("provider failure silently accepted")
				}
			}
			for _, table := range []string{Accounts, Services, Archives, Snapshots, Records} {
				n, err := f.app.CountRecords(table)
				f.must(err)
				if n == 0 {
					t.Fatalf("deleted local %s during outage", table)
				}
			}
			if tc.name == "refresh outage" || tc.name == "refresh malformed" {
				if f.storedTokens().RefreshToken != "" {
					t.Fatal("ambiguous single-use token restored")
				}
				f.must(f.m.recheckMaishift(t.Context(), f.app, f.id))
				row, err := recordRow(f.app, f.id, "maimai")
				f.must(err)
				row.Set("fetched", time.Now().Add(-time.Hour))
				f.must(f.app.Save(row))
				if err = f.m.Refresh(t.Context(), f.app, f.actor, f.id, f.account().GetString("version"), "maimai"); !errors.Is(err, ErrProvider) {
					t.Fatal("missing credential should require authorization")
				}
				f.account()
			}
		})
	}
}

func TestMaishiftRecheckPreservesNewerGrant(t *testing.T) {
	for _, operation := range []string{"version", "renewed", "credential", "other account", "scope", "other application"} {
		t.Run(operation, func(t *testing.T) {
			f := newMaiFlow(t)
			f.pending = []maiReply{{path: "/me", status: 401, body: `{"error":{"code":"invalid_token"}}`}}
			f.intercept = func(*http.Request) {
				a := f.account()
				switch operation {
				case "version":
					f.must(f.m.SetVisibility(f.app, f.actor, f.id, a.GetString("version"), "maimai", "private", []string{}))
				case "renewed":
					f.authorize(false)
				case "credential":
					c := f.storedTokens()
					c.AccessToken = "replacement"
					raw, err := f.m.seal(c, credentialPurpose(a))
					f.must(err)
					a.Set("credentials", raw)
					f.must(f.app.Save(a))
				case "other account":
					users, err := f.app.FindCollectionByNameOrId("user")
					f.must(err)
					other := core.NewRecord(users)
					other.SetRandomPassword()
					other.SetEmail("other-account@example.test")
					f.must(f.app.Save(other))
					a.Set("user", other.Id)
					f.must(f.app.Save(a))
				case "scope":
					a.Set("scopes", []string{"profile", "offline.access", "records"})
					f.must(f.app.Save(a))
				case "other application":
					p := f.m.providers["maishift"]
					p.ClientID = "other"
					f.m.providers[p.ID] = p
				}
			}
			if err := f.m.recheckMaishift(t.Context(), f.app, f.id); !errors.Is(err, ErrConflict) {
				t.Fatalf("stale response accepted: %v", err)
			}
			f.account()
		})
	}
}

func TestMaishiftRecheckRotationAndLock(t *testing.T) {
	f := newUnlinkedMaiFlow(t)
	f.must(f.linkIdentity(maiSubject, flowToken))
	f.expireAccess()
	lock := f.m.accountLock(f.id)
	lock.Lock()
	f.must(f.m.recheckMaishift(t.Context(), f.app, f.id))
	lock.Unlock()
	rotated := strings.NewReplacer("synthetic-refresh", "next-token", maiToken, "next-access").Replace(flowToken)
	f.pending = []maiReply{{path: "/api/oauth/token", body: rotated}}
	f.intercept = func(req *http.Request) {
		f.must(req.ParseForm())
		if req.PostForm.Get("grant_type") != "refresh_token" || req.PostForm.Get("refresh_token") != "synthetic-refresh" ||
			f.storedTokens().RefreshToken != "" {
			t.Fatal("not claimed exactly once")
		}
	}
	var q maishiftRechecks
	f.must(q.run(t.Context(), f.app, f.m))
	if f.storedTokens().RefreshToken != "next-token" {
		t.Fatal("rotated grant missing")
	}
	f.must(q.run(t.Context(), f.app, f.m))
}

func TestMaishiftRecheckBoundedCursor(t *testing.T) {
	f := newUnlinkedMaiFlow(t)
	users, err := f.app.FindCollectionByNameOrId("user")
	f.must(err)
	for i := 0; i < recheckBatch+1; i++ {
		u := core.NewRecord(users)
		u.SetRandomPassword()
		u.SetEmail(randomToken()[:10] + "@example.test")
		f.must(f.app.Save(u))
		f.actor.UserID = u.Id
		f.must(f.linkIdentity(u.Id, flowToken))
	}
	accounts, err := f.app.FindRecordsByFilter(Accounts, "", "id", 0, 0)
	f.must(err)
	for _, a := range accounts {
		f.pending = append(f.pending, maiReply{path: "/me", body: `{"playerId":"` + a.GetString("user") + `"}`})
	}
	var q maishiftRechecks
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	f.must(q.run(ctx, f.app, f.m))
	f.must(q.run(t.Context(), f.app, f.m))
	if len(f.pending) != 1 || q.after == "" {
		t.Fatal("unexpected batch size")
	}
	f.must(q.run(t.Context(), f.app, f.m))
	if len(f.pending) != 0 || q.after != "" || time.Until(q.next) < 14*time.Minute {
		t.Fatal("cursor did not complete")
	}
	f.must(q.run(t.Context(), f.app, f.m))
}
