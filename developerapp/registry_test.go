package developerapp_test

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/hook"

	"github.com/ericbaek/musecat-backend-core/delegation"
	"github.com/ericbaek/musecat-backend-core/developerapp"
	"github.com/ericbaek/musecat-backend-core/service/access"
)

func token(t *testing.T, app core.App, m *delegation.Manager, clientID string, account account) string {
	t.Helper()
	verifier := strings.Repeat("x", 43)
	sum := sha256.Sum256([]byte(verifier))
	scopes := []string{"openid", "games:read"}
	start, err := m.Begin(app, delegation.AuthorizationInput{
		ClientID: clientID, ResponseType: "code", RedirectURI: callback, State: "session-state", Nonce: "one-time-authorization-nonce",
		Challenge: base64.RawURLEncoding.EncodeToString(sum[:]), ChallengeMethod: "S256", Scope: scopes,
	})
	if err != nil {
		t.Fatal(err)
	}
	prompt, err := url.Parse(start)
	if err != nil {
		t.Fatal(err)
	}
	handle := prompt.Query().Get("request")
	actor := delegation.Actor{UserID: account.record.Id, Session: account.token}
	if _, err := m.ReadConsent(app, actor, handle); err != nil {
		t.Fatal(err)
	}
	target, err := m.Decide(app, actor, delegation.Decision{Request: handle, Approve: true, Scopes: scopes})
	if err != nil {
		t.Fatal(err)
	}
	cb, err := url.Parse(target)
	if err != nil {
		t.Fatal(err)
	}
	result, err := m.Exchange(app, clientID, delegation.TokenInput{GrantType: "authorization_code", Code: cb.Query().Get("code"), RedirectURI: callback, Verifier: verifier})
	if err != nil {
		t.Fatal(err)
	}
	if result.IDToken == "" || result.AccessToken == "" {
		t.Fatal("expected a login token and an access token")
	}
	return result.AccessToken
}

func TestOAuthAndPickerShareReviewedOwnerButNotGrants(t *testing.T) {
	f := fixtureApp(t)
	form := sample()
	form.Scopes = []string{"openid", "games:read"}
	out := f.reviewed(form)
	a := out.App
	path := ownerPath + "/" + a.ID
	review := reviewPath + "/" + a.ID

	if err := f.m.AuthenticateClient(a.ClientID, out.Secret); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.m.Client("static"); !ok {
		t.Fatal("static client disappeared")
	}
	f.check(f.owner.token, "PUT", path+"/testers", payload{"version": 4, "usernames": []string{"apptester"}}, 200)
	accessToken := token(t, f.app, f.m, a.ClientID, f.tester)
	f.check(accessToken, "GET", ownerPath, nil, 401)
	if _, _, err := f.m.ResolveAccess(f.app, accessToken, "arcade:read"); err == nil {
		t.Fatal("picker implied a delegated arcade scope")
	}
	restarted := f.manager()
	if _, _, err := restarted.ResolveAccess(f.app, accessToken, "games:read"); err != nil {
		t.Fatalf("restart invalidated unchanged grant: %v", err)
	}
	f.check(f.owner.token, "PUT", path+"/testers", payload{"version": 5, "usernames": []string{}}, 200)
	if _, _, err := restarted.ResolveAccess(f.app, accessToken, "games:read"); err == nil {
		t.Fatal("stale registry could use removed tester approval")
	}
	f.check(f.owner.token, "PUT", path+"/testers", payload{"version": 6, "usernames": []string{"apptester"}}, 200)
	if _, _, err := f.m.ResolveAccess(f.app, accessToken, "games:read"); err == nil {
		t.Fatal("restored audience revived old token")
	}
	accessToken = token(t, f.app, f.m, a.ClientID, f.tester)
	f.check(f.staff.token, "POST", review+"/suspend", payload{"version": 7, "note": "paused"}, 200)
	if _, ok := f.m.Client(a.ClientID); ok {
		t.Fatal("suspended entry is still active")
	}
	if _, _, err := restarted.ResolveAccess(f.app, accessToken, "games:read"); err == nil {
		t.Fatal("stale process ignored suspension")
	}
	f.check(f.staff.token, "POST", review+"/reinstate", payload{"version": 8}, 200)
	if _, _, err := f.m.ResolveAccess(f.app, accessToken, "games:read"); err == nil {
		t.Fatal("restored app revived old token")
	}
	accessToken = token(t, f.app, f.m, a.ClientID, f.tester)
	rotated := f.check(f.owner.token, "POST", path+"/secret", payload{"version": 9}, 200)
	if f.m.AuthenticateClient(a.ClientID, out.Secret) == nil || f.m.AuthenticateClient(a.ClientID, rotated.Secret) != nil {
		t.Fatal("credential rotation not synchronized")
	}
	if _, _, err := f.m.ResolveAccess(f.app, accessToken, "games:read"); err == nil {
		t.Fatal("credential rotation preserved prior token")
	}
	accessToken = token(t, f.app, f.m, a.ClientID, f.tester)
	if _, err := access.UpsertBan(f.app, f.owner.record, "test", time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.m.ResolveAccess(f.app, accessToken, "games:read"); err == nil {
		t.Fatal("banned owner left active user grant")
	}
	if _, err := developerapp.AuthenticatePicker(f.app, a.ClientID, rotated.Secret, callback); err == nil {
		t.Fatal("banned owner left active picker")
	}
}

func TestDeveloperProductionRequiresNewSecretAndFreshApproval(t *testing.T) {
	f := fixtureApp(t)
	form := sample()
	out := f.reviewed(form)
	path := ownerPath + "/" + out.App.ID
	form.Development = false
	form.PolicyURI = "https://partner.example/privacy"
	f.check(f.owner.token, "PUT", path, payload{"version": 4, "form": form}, 200)
	f.check(f.owner.token, "POST", path+"/submit", payload{"version": 5}, 200)
	res := f.check(f.staff.token, "POST", reviewPath+"/"+out.App.ID+"/approve", payload{"version": 6}, 200)
	if res.App.HasSecret {
		t.Fatal("development credential promoted to production")
	}
	if _, err := developerapp.AuthenticatePicker(f.app, out.App.ClientID, out.Secret, callback); err == nil {
		t.Fatal("old secret works for production")
	}
	rotation := f.check(f.owner.token, "POST", path+"/secret", payload{"version": 7}, 200)
	c, err := developerapp.AuthenticatePicker(f.app, out.App.ClientID, rotation.Secret, callback)
	if err != nil || c.Development {
		t.Fatal("production app inactive", err)
	}
	if _, err := developerapp.ResolvePicker(f.app, c.ID, c.Epoch, f.tester.record.Id); err != nil {
		t.Fatal(err)
	}
}

func TestDeveloperUsageHasNoCrossAppCountsOrUserRecords(t *testing.T) {
	f := fixtureApp(t)
	out := f.reviewed(sample())
	for _, kind := range []string{"api", "code", "refresh"} {
		f.m.RecordUsage(f.app, out.App.ClientID, kind, 200)
	}
	f.m.RecordUsage(f.app, out.App.ClientID, "api", 403)
	f.m.RecordUsage(f.app, "other", "api", 403)
	col, err := f.app.FindCollectionByNameOrId("explorer_usage")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{out.App.ClientID, "other"} {
		r := core.NewRecord(col)
		r.Set("client", id)
		r.Set("day", time.Now().UTC().Format(time.DateOnly))
		r.Set("requests", 5)
		r.Set("exchanges", 3)
		if err := f.app.Save(r); err != nil {
			t.Fatal(err)
		}
	}
	usage := f.check(f.owner.token, "GET", ownerPath+"/"+out.App.ID, nil, 200).App.Usage
	if len(usage) != 14 {
		t.Fatalf("got %d usage days", len(usage))
	}
	today := usage[13]
	if len(today) != 7 || today["api"] != float64(2) || today["refreshes"] != float64(1) || today["codes"] != float64(1) || today["errors"] != float64(1) || today["explorer_requests"] != float64(5) || today["explorer_exchanges"] != float64(3) {
		t.Fatalf("invalid usage summary %+v", today)
	}
}

func TestRegistrationRollbackNeverPublishesUncommittedConfiguration(t *testing.T) {
	f := fixtureApp(t)
	errAbort := errors.New("rollback deliberate")
	err := f.app.RunInTransaction(func(tx core.App) error {
		if err := f.m.Reload(tx, []delegation.Client{{ID: "example", Name: "Test", Secret: strings.Repeat("s", 48), PolicyURI: "https://example.org/privacy", RedirectURIs: []string{callback}, Scopes: []string{"openid"}}}); err != nil {
			return err
		}
		if _, ok := f.m.Client("example"); ok {
			t.Fatal("client became visible before commit")
		}
		return errAbort
	})
	if !errors.Is(err, errAbort) {
		t.Fatal(err)
	}
	if _, ok := f.m.Client("example"); ok {
		t.Fatal("client visible after rollback")
	}
	if _, ok := f.m.Client("static"); !ok {
		t.Fatal("static registration changed")
	}
	form := sample()
	form.Scopes = []string{"openid", "games:read"}
	out := f.reviewed(form)
	f.app.OnRecordCreate(developerapp.Events).Bind(&hook.Handler[*core.RecordEvent]{Id: "testBlockEvent", Func: func(e *core.RecordEvent) error { return errAbort }})
	f.check(f.owner.token, "POST", ownerPath+"/"+out.App.ID+"/secret", payload{"version": 4}, 503)
	if err := f.m.AuthenticateClient(out.App.ClientID, out.Secret); err != nil {
		t.Fatal("failed rotation discarded previous secret")
	}
	if a := f.check(f.owner.token, "GET", ownerPath+"/"+out.App.ID, nil, 200).App; a.Version != 4 || len(a.Events) != 4 {
		t.Fatal("failed mutation left data behind")
	}
}

func TestWithdrawalClosesOwnedClientsAndLeavesUnrelatedAppsIntact(t *testing.T) {
	f := fixtureApp(t)
	form := sample()
	form.Scopes = []string{"openid", "games:read"}
	registered := f.reviewed(form)
	a := registered.App
	f.check(f.owner.token, "PUT", ownerPath+"/"+a.ID+"/testers", payload{"version": 4, "usernames": []string{"apptester"}}, 200)
	accessToken := token(t, f.app, f.m, a.ClientID, f.tester)
	other := f.check(f.tester.token, "POST", ownerPath, payload{"form": sample()}, 200).App
	w := f.req(f.owner.token, "POST", "/user/withdraw", payload{"password": "testPass2375"})
	if w.Code != 200 {
		t.Fatalf("withdraw = %d %s", w.Code, w.Body)
	}
	if _, _, err := f.m.ResolveAccess(f.app, accessToken, "games:read"); err == nil {
		t.Fatal("withdrawn owner's token still active")
	}
	if _, err := developerapp.AuthenticatePicker(f.app, a.ClientID, registered.Secret, callback); err == nil {
		t.Fatal("withdrawn owner's picker still active")
	}
	remaining, err := f.m.ListGrants(f.app, f.tester.record.Id)
	if err != nil || len(remaining) != 0 {
		t.Fatalf("remaining grants: %v (%v)", remaining, err)
	}
	f.check(f.staff.token, "GET", reviewPath+"/"+a.ID, nil, 404)
	survivor := f.check(f.tester.token, "GET", ownerPath+"/"+other.ID, nil, 200).App
	if len(survivor.Events) != 1 || survivor.Status != "draft" {
		t.Fatalf("unrelated registration changed: %+v", survivor)
	}
	if n, err := f.app.CountRecords(developerapp.Events); err != nil || n != 1 {
		t.Fatalf("retained events for withdrawn owner: %d (%v)", n, err)
	}
	fresh := f.manager()
	if _, ok := fresh.Client(a.ClientID); ok {
		t.Fatal("withdrawn client reactivated on startup")
	}
	if _, ok := fresh.Client("static"); !ok {
		t.Fatal("static registration removed")
	}
}

func TestRemovingOIDCDisablesReviewedOAuthAccessWithoutRevivingOldGrants(t *testing.T) {
	f := fixtureApp(t)
	form := sample()
	form.Scopes = []string{"openid", "games:read"}
	approved := f.reviewed(form)
	old := token(t, f.app, f.m, approved.App.ClientID, f.owner)
	disabled, err := delegation.NewManager("https://api.example.org", "https://musecat.example/oauth/authorize", nil, f.m.CheckUser)
	if err != nil {
		t.Fatal(err)
	}
	if err := developerapp.SynchronizeClients(f.app, disabled); err != nil {
		t.Fatal(err)
	}
	if _, ok := disabled.Client(approved.App.ClientID); ok {
		t.Fatal("OIDC disabled with reviewed login still present")
	}
	if _, _, err := f.m.ResolveAccess(f.app, old, "games:read"); err == nil {
		t.Fatal("stale process accepted disabled OAuth access")
	}
	restored := f.manager()
	if _, _, err := restored.ResolveAccess(f.app, old, "games:read"); err == nil {
		t.Fatal("re-enabling OIDC revived old access")
	}
	if _, ok := restored.Client(approved.App.ClientID); !ok {
		t.Fatal("reviewed client not restored")
	}
}
