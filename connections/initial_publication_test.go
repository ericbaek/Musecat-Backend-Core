package connections

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pocketbase/pocketbase/core"
)

func (f *maiFlow) beginInitial(history bool) CompleteInput {
	f.t.Helper()
	start, err := f.m.Start(f.app, f.actor, StartInput{Provider: "maishift", Services: []string{"maimai"}, History: history, PublishCurrent: true})
	f.must(err)
	u, err := url.Parse(start.AuthorizationURL)
	f.must(err)
	if strings.Contains(start.AuthorizationURL, "publish_current") || u.Query().Get("code_challenge_method") != "S256" {
		f.t.Fatal("unexpected provider authorization URL")
	}
	return CompleteInput{Provider: "maishift", State: u.Query().Get("state"), Code: "synthetic-code"}
}

func (f *maiFlow) firstLink(history bool, replies ...maiReply) Connection {
	f.t.Helper()
	in := f.beginInitial(history)
	f.pending = append([]maiReply{{path: "/api/oauth/token", body: flowToken}, maiReplies("intl")[0]}, replies...)
	c, err := f.m.Complete(f.t.Context(), f.app, f.actor, in)
	f.must(err)
	f.id = c.ID
	if _, err = f.m.Complete(f.t.Context(), f.app, f.actor, in); !errors.Is(err, ErrInvalid) {
		f.t.Fatal("publication attempt was reusable")
	}
	return c
}

func TestInitialPublicationScope(t *testing.T) {
	f := newUnlinkedMaiFlow(t)
	start := StartInput{Provider: "maishift", Services: []string{}, PublishCurrent: true}
	if _, err := f.m.Start(f.app, f.actor, start); !errors.Is(err, ErrInvalid) {
		t.Fatal("identity-only publication accepted")
	}
	p := f.m.providers["maishift"]
	p.Development = true
	p.AllowedUserIDs = []string{f.actor.UserID}
	f.m.providers[p.ID] = p
	start.Services = []string{"maimai"}
	if _, err := f.m.Start(f.app, f.actor, start); !errors.Is(err, ErrInvalid) {
		t.Fatal("development publication accepted")
	}
	p.Development = false
	f.m.providers[p.ID] = p
	in := f.beginInitial(false)
	other := f.actor
	other.Session = "different"
	if _, err := f.m.Complete(t.Context(), f.app, other, in); !errors.Is(err, ErrInvalid) {
		t.Fatal("publication transferred across sessions")
	}
	requests, err := f.app.FindAllRecords(Requests)
	f.must(err)
	r := requests[0]
	r.Set("scopes", []string{"profile"})
	f.must(f.app.Save(r))
	if _, err = f.m.Complete(t.Context(), f.app, f.actor, in); !errors.Is(err, ErrInvalid) {
		t.Fatal("changed scopes accepted")
	}
	// A normal start supersedes the old intent and its scalar verifier remains readable.
	c := f.authorize(false)
	if c.Services[0].Visibility != "private" || c.Services[0].Record.Payload != nil {
		t.Fatal("legacy request inherited an opt-in")
	}
	if _, err = f.m.Start(f.app, f.actor, start); !errors.Is(err, ErrConflict) {
		t.Fatal("reconnection accepted one-time publication")
	}
}

func TestInitialPublicationCurrentOnly(t *testing.T) {
	f := newUnlinkedMaiFlow(t)
	c := f.firstLink(true, append(maiReplies("intl"), maiReply{path: "/me/snapshots?limit=200&region=intl", body: flowHead})...)
	service := c.Services[0]
	if service.Visibility != "public" || len(service.Fields) != 26 || !slices.Contains(service.Fields, "fields.region") ||
		!slices.Contains(service.Fields, "sections.best_old") || !slices.Contains(service.Fields, "sections.best_new") {
		t.Fatalf("unexpected current card selection: %v", service.Fields)
	}
	payload := service.Record.Payload
	payload.Fields = append(payload.Fields, RecordField{Key: "new_metric"})
	payload.Sections = append(payload.Sections, RecordSection{Key: "future_scores"})
	if !slices.Equal(initialSelectors(payload), service.Fields) {
		t.Fatal("new fields inherited consent")
	}
	public, err := f.m.PublicMaishift(t.Context(), f.app, f.actor.UserID, nil)
	f.must(err)
	card := public.(*MaiData)
	if card.History || len(card.Snapshots) > 0 || card.HasMore || card.Running || len(card.Latest.Records) != 6 || len(card.Fields) != 24 {
		t.Fatal("public view exceeded authorized current scores")
	}
	raw, err := json.Marshal(card)
	f.must(err)
	for _, private := range []string{"private-friend-code", "in-game-name", "Sample 7", maiSubject, "2025-06-01"} {
		if strings.Contains(string(raw), private) {
			t.Fatal("unexpected private data")
		}
	}
	f.catalog()
	if mine := f.view("view"); !mine.History || len(mine.Snapshots) != 2 || !mine.Snapshots[0].Ready {
		t.Fatal("separate owner-only history missing")
	}
	if renewed := f.authorize(false); renewed.Services[0].Visibility != "private" || len(renewed.Services[0].Fields) > 0 {
		t.Fatal("replacement grant inherited publication")
	}
}

func TestInitialPublicationFailureStaysPrivate(t *testing.T) {
	for _, scenario := range []string{"private", "mismatch", "limited", "bad-key", "revoked"} {
		t.Run(scenario, func(t *testing.T) {
			f := newUnlinkedMaiFlow(t)
			replies := maiReplies("intl")
			switch scenario {
			case "private":
				replies = replies[:3]
				replies[2].status = 403
			case "mismatch":
				replies = replies[:4]
				replies[3].body = strings.Replace(replies[3].body, "Sample 1", "Different", 1)
			case "limited":
				replies = replies[:2]
				replies[1].status = 429
				replies[1].retry = "120"
			case "bad-key", "revoked":
				replies = replies[:2]
				replies[1].status = 401
				replies[1].body = `{"error":{"code":"invalid_api_key"}}`
				if scenario == "revoked" {
					replies[1].body = `{"error":{"code":"invalid_token"}}`
				}
			}
			f.firstLink(false, replies...)
			list, err := f.m.List(f.app, f.actor)
			f.must(err)
			if scenario == "revoked" {
				if len(list.Connections) != 0 {
					t.Fatal("revoked grant persisted")
				}
				return
			}
			if len(list.Connections) != 1 || list.Connections[0].Services[0].Visibility != "private" {
				t.Fatal("failed first sync lost the link or exposed scores")
			}
			row, err := recordRow(f.app, f.id, "maimai")
			f.must(err)
			if row == nil {
				t.Fatal("missing private result")
			}
			row.Set("fetched", time.Now().Add(-11*time.Minute))
			row.Set("retry_at", "")
			f.must(f.app.Save(row))
			f.pending = maiReplies("intl")
			f.must(f.m.Refresh(t.Context(), f.app, f.actor, f.id, f.account().GetString("version"), "maimai"))
			if _, err = f.m.PublicMaishift(t.Context(), f.app, f.actor.UserID, nil); !errors.Is(err, sql.ErrNoRows) {
				t.Fatal("ordinary retry published a previously failed selection")
			}
		})
	}
}

func TestInitialPublicationInFlight(t *testing.T) {
	for _, operation := range []string{"hide", "disconnect", "reauthorize", "replace-token", "revoke-scope", "inactive"} {
		t.Run(operation, func(t *testing.T) {
			f := newUnlinkedMaiFlow(t)
			active := true
			f.actor.Check = func(core.App) error {
				if !active {
					return ErrInvalid
				}
				return nil
			}
			var hook func(*http.Request)
			hook = func(r *http.Request) {
				if r.URL.Path != "/api/v1/me/records" {
					f.intercept = hook
					return
				}
				list, err := f.m.List(f.app, f.actor)
				f.must(err)
				c := list.Connections[0]
				f.id = c.ID
				if c.Services[0].Visibility != "private" {
					t.Fatal("visible before verification")
				}
				switch operation {
				case "hide":
					f.must(f.m.SetVisibility(f.app, f.actor, c.ID, c.Version, "maimai", "private", []string{}))
				case "disconnect":
					f.must(f.m.Disconnect(f.app, f.actor, c.ID, c.Version))
				case "reauthorize":
					remaining := f.pending
					f.pending = nil
					f.authorize(false)
					f.pending = remaining
				case "replace-token", "revoke-scope":
					a := f.account()
					if operation == "replace-token" {
						blob, err := f.m.seal(credentials{Subject: maiSubject, AccessToken: "replacement"}, credentialPurpose(a))
						f.must(err)
						a.Set("credentials", blob)
					} else {
						a.Set("scopes", []string{"profile"})
					}
					f.must(f.app.Save(a))
				case "inactive":
					active = false
				}
			}
			f.intercept = hook
			f.firstLink(false, maiReplies("intl")...)
			if count, err := f.app.CountRecords(Records); err != nil || count != 0 {
				t.Fatal("stale first refresh committed")
			}
			if items, err := f.m.PublicRecords(f.app, f.actor.UserID); err != nil || len(items) != 0 {
				t.Fatal("late response published")
			}
		})
	}
}

func TestInitialPublicationRefreshRotation(t *testing.T) {
	f := newUnlinkedMaiFlow(t)
	in := f.beginInitial(false)
	expiring := strings.Replace(flowToken, "3600", "1", 1)
	rotated := strings.NewReplacer(maiToken, "rotated-access", "synthetic-refresh", "rotated-refresh").Replace(flowToken)
	f.pending = append([]maiReply{
		{path: "/api/oauth/token", body: expiring}, maiReplies("intl")[0], {path: "/api/oauth/token", body: rotated},
	}, maiReplies("intl")...)
	var watch func(*http.Request)
	watch = func(req *http.Request) {
		f.must(req.ParseForm())
		if req.PostForm.Get("grant_type") != "refresh_token" {
			f.intercept = watch
			return
		}
		if req.PostForm.Get("refresh_token") != "synthetic-refresh" {
			t.Fatal("unexpected grant token")
		}
		f.access = "rotated-access"
	}
	f.intercept = watch
	c, err := f.m.Complete(t.Context(), f.app, f.actor, in)
	f.must(err)
	f.id = c.ID
	account := f.account()
	var tokens credentials
	f.must(f.m.open(account.GetString("credentials"), credentialPurpose(account), &tokens))
	if c.Services[0].Visibility != "public" || tokens.AccessToken != f.access || tokens.RefreshToken != "rotated-refresh" {
		t.Fatal("current grant lost its rotated credentials")
	}
}
