package developerapp_test

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/pocketbase/pocketbase/core"

	"github.com/ericbaek/musecat-backend-core/delegation"
	"github.com/ericbaek/musecat-backend-core/developerapp"
	"github.com/ericbaek/musecat-backend-core/service/access"
	"github.com/ericbaek/musecat-backend-core/service/awards"
)

func (f *fixture) draftKey() response {
	f.t.Helper()
	form := sample()
	form.Scopes = []string{"openid", "games:read"}
	a := f.check(f.owner.token, "POST", ownerPath, payload{"form": form}, 200).App
	key := f.check(f.owner.token, "POST", ownerPath+"/"+a.ID+"/secret", payload{"version": 1}, 200)
	if key.App.Approved != nil || key.App.Status != "draft" || !key.App.HasSecret || len(key.Secret) != 48 || f.m.AuthenticateClient(a.ClientID, key.Secret) != nil {
		f.t.Fatal("test key not issued for unapproved draft")
	}
	return key
}

func (f *fixture) draftPicker(key response) developerapp.PickerClient {
	f.t.Helper()
	p, err := developerapp.AuthenticatePicker(f.app, key.App.ClientID, key.Secret, callback)
	if err != nil || !p.Development || p.OwnerID != f.owner.record.Id {
		f.t.Fatal("bad development picker", err)
	}
	return p
}

func TestDevelopmentDraftAudience(t *testing.T) {
	f := fixtureApp(t)
	key := f.draftKey()
	id := key.App.ClientID
	path := ownerPath + "/" + key.App.ID
	p := f.draftPicker(key)
	if _, err := developerapp.ResolvePicker(f.app, id, p.Epoch, f.owner.record.Id); err != nil {
		t.Fatal(err)
	}
	if _, err := developerapp.ResolvePicker(f.app, id, p.Epoch, f.staff.record.Id); err == nil {
		t.Fatal("staff bypassed tester requirement")
	}
	token(t, f.app, f.m, id, f.owner)
	in := delegation.AuthorizationInput{ClientID: id, ResponseType: "code", RedirectURI: callback, State: "session-state", Nonce: "one-time-authorization-nonce", Scope: []string{"openid"}}
	if _, err := f.m.Begin(f.app, in); err == nil {
		t.Fatal("development login bypassed PKCE")
	}
	in.Challenge, in.ChallengeMethod = strings.Repeat("a", 43), "S256"
	start, err := f.m.Begin(f.app, in)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(start)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.m.ReadConsent(f.app, delegation.Actor{UserID: f.staff.record.Id, Session: f.staff.token}, u.Query().Get("request")); err == nil {
		t.Fatal("non-tester could consent")
	}
	names := []string{"apptester", "reviewer"}
	col, err := f.app.FindCollectionByNameOrId("user")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 9; i++ {
		name := fmt.Sprintf("member%d", i)
		r := core.NewRecord(col)
		r.Set("username", name)
		r.SetEmail(name + "@example.org")
		r.SetPassword("testPass2375")
		if err := f.app.Save(r); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	f.check(f.owner.token, "PUT", path+"/testers", payload{"version": 2, "usernames": names}, 400)
	f.check(f.owner.token, "PUT", path+"/testers", payload{"version": 2, "usernames": names[:10]}, 200)
	if _, err := developerapp.ResolvePicker(f.app, id, p.Epoch, f.owner.record.Id); err == nil {
		t.Fatal("old picker epoch survived tester change")
	}
	p = f.draftPicker(key)
	if _, err := developerapp.ResolvePicker(f.app, id, p.Epoch, f.staff.record.Id); err != nil {
		t.Fatal(err)
	}
	at := token(t, f.app, f.m, id, f.staff)
	restarted := f.manager()
	if _, _, err := restarted.ResolveAccess(f.app, at, "games:read"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := restarted.ResolveAccess(f.app, at, "arcade:read"); err == nil {
		t.Fatal("development key exposed arcade API")
	}
	f.pendingSelection(p, true)
	f.check(f.owner.token, "PUT", path+"/testers", payload{"version": 3, "usernames": []string{"apptester"}}, 200)
	f.expectPending(id, 0)
	if _, _, err := restarted.ResolveAccess(f.app, at, "games:read"); err == nil {
		t.Fatal("stale registry accepted removed tester")
	}
	p = f.draftPicker(key)
	if _, err := developerapp.ResolvePicker(f.app, id, p.Epoch, f.staff.record.Id); err == nil {
		t.Fatal("removed tester could select")
	}
	at = token(t, f.app, f.m, id, f.tester)
	if _, err := access.UpsertBan(f.app, f.tester.record, "disabled", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.m.ResolveAccess(f.app, at, "games:read"); err == nil {
		t.Fatal("banned tester retained access")
	}
	if _, err := developerapp.ResolvePicker(f.app, id, p.Epoch, f.tester.record.Id); err == nil {
		t.Fatal("banned tester could select")
	}
	f.check(f.owner.token, "PUT", path+"/testers", payload{"version": 4, "usernames": []string{"apptester"}}, 400)
}

func TestDevelopmentKeyNeverSurvivesReviewOrDraftReplacement(t *testing.T) {
	for _, op := range []string{"approve", "reject", "suspend", "edit", "production", "rotate"} {
		t.Run(op, func(t *testing.T) {
			f := fixtureApp(t)
			key := f.draftKey()
			path, review := ownerPath+"/"+key.App.ID, reviewPath+"/"+key.App.ID
			p := f.draftPicker(key)
			at := token(t, f.app, f.m, p.ID, f.owner)
			f.pendingSelection(p, false)
			f.pendingSelection(p, true)
			f.check(f.owner.token, "POST", path+"/submit", payload{"version": 2}, 200)
			if _, _, err := f.m.ResolveAccess(f.app, at, "games:read"); err != nil || f.draftPicker(key).Epoch != p.Epoch {
				t.Fatal("submission broke an unchanged test registration")
			}
			var result response
			switch op {
			case "approve", "reject", "suspend":
				result = f.check(f.staff.token, "POST", review+"/"+op, payload{"version": 3, "note": "reviewed"}, 200)
			case "edit", "production":
				form := key.App.Form
				form.Description = "replacement"
				if op == "production" {
					form.Development = false
					form.PolicyURI = "https://partner.example/privacy"
				}
				result = f.check(f.owner.token, "PUT", path, payload{"version": 3, "form": form}, 200)
			case "rotate":
				result = f.check(f.owner.token, "POST", path+"/secret", payload{"version": 3}, 200)
			}
			if op != "rotate" && result.App.HasSecret || f.m.AuthenticateClient(p.ID, key.Secret) == nil {
				t.Fatal("test secret survived transition")
			}
			if _, err := developerapp.AuthenticatePicker(f.app, p.ID, key.Secret, callback); err == nil {
				t.Fatal("picker used previous test key")
			}
			if _, _, err := f.m.ResolveAccess(f.app, at, "games:read"); err == nil {
				t.Fatal("delegated access survived transition")
			}
			f.expectPending(p.ID, 0)
			switch op {
			case "production", "reject":
				f.check(f.owner.token, "POST", path+"/secret", payload{"version": 4}, 409)
				return
			case "suspend":
				f.check(f.owner.token, "POST", path+"/secret", payload{"version": 4}, 409)
				result = f.check(f.staff.token, "POST", review+"/reinstate", payload{"version": 4}, 200)
				if result.App.HasSecret || f.m.AuthenticateClient(p.ID, key.Secret) == nil {
					t.Fatal("reinstate revived test key")
				}
			}
			if op != "rotate" {
				result = f.check(f.owner.token, "POST", path+"/secret", payload{"version": result.App.Version}, 200)
			}
			if result.App.ClientID != p.ID || result.Secret == key.Secret || f.draftPicker(result).Epoch == p.Epoch {
				t.Fatal("failed to rotate in place")
			}
			if _, _, err := f.m.ResolveAccess(f.app, at, "games:read"); err == nil {
				t.Fatal("issuing another secret revived an old grant")
			}
		})
	}
}

func TestDevelopmentMembershipCheckedDuringUse(t *testing.T) {
	f := fixtureApp(t)
	key := f.draftKey()
	p := f.draftPicker(key)
	at := token(t, f.app, f.m, p.ID, f.owner)
	path := ownerPath + "/" + key.App.ID
	f.check(f.owner.token, "POST", path+"/submit", payload{"version": 2}, 200)
	member, err := f.app.FindFirstRecordByData(awards.CollectionUserAward, "user", f.owner.record.Id)
	if err != nil {
		t.Fatal(err)
	}
	member.Set("revoked_at", time.Now())
	if err := f.app.Save(member); err != nil {
		t.Fatal(err)
	}
	f.check(f.staff.token, "POST", reviewPath+"/"+key.App.ID+"/approve", payload{"version": 3}, 403)
	denied := func() {
		t.Helper()
		if f.m.AuthenticateRequest(f.app, p.ID, key.Secret) == nil {
			t.Fatal("accepted stale client authentication")
		}
		if _, err := developerapp.AuthenticatePicker(f.app, p.ID, key.Secret, callback); err == nil {
			t.Fatal("key from a previous membership could start a selection")
		}
		if _, err := developerapp.ResolvePicker(f.app, p.ID, p.Epoch, p.OwnerID); err == nil {
			t.Fatal("accepted pending selection after revocation")
		}
		if _, _, err := f.m.ResolveAccess(f.app, at, "games:read"); err == nil {
			t.Fatal("old membership still authorized a grant")
		}
	}
	denied()
	if _, err := awards.GrantManual(f.app, p.OwnerID, awards.AwardDeveloper, f.staff.record.Id, ""); err != nil {
		t.Fatal(err)
	}
	denied()
	if f.check(f.owner.token, "GET", path, nil, 200).App.HasSecret {
		t.Fatal("console presented old key as active")
	}
	if _, ok := f.manager().Client(p.ID); ok {
		t.Fatal("restart revived old registration")
	}
	rotated := f.check(f.owner.token, "POST", path+"/secret", payload{"version": 3}, 200)
	f.draftPicker(rotated)
	token(t, f.app, f.m, p.ID, f.owner)
	denied()
}
