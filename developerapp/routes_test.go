package developerapp_test

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"

	"github.com/ericbaek/musecat-backend-core/delegation"
	"github.com/ericbaek/musecat-backend-core/developerapp"
	"github.com/ericbaek/musecat-backend-core/handlers/user"
	"github.com/ericbaek/musecat-backend-core/service/access"
	"github.com/ericbaek/musecat-backend-core/service/awards"
	"github.com/ericbaek/musecat-backend-core/testutil"
	"github.com/ericbaek/musecat-backend-core/testutil/accessfixture"
)

const ownerPath = "/developer/apps"
const reviewPath = "/moderation/developer/apps"
const callback = "https://partner.example/callback"

type payload map[string]any
type account struct {
	record *core.Record
	token  string
}
type fixture struct {
	t                    *testing.T
	app                  core.App
	m                    *delegation.Manager
	owner, staff, tester account
	mux                  http.Handler
}
type application struct {
	PickPaused bool               `json:"pick_paused"`
	ReviewNote string             `json:"review_note"`
	ID         string             `json:"id"`
	ClientID   string             `json:"client_id"`
	Version    int                `json:"version"`
	Status     string             `json:"status"`
	Form       developerapp.Form  `json:"form"`
	Approved   *developerapp.Form `json:"approved_form"`
	HasSecret  bool               `json:"has_secret"`
	Events     []struct {
		Kind    string `json:"kind"`
		Note    string `json:"note"`
		Version int    `json:"version"`
	} `json:"events"`
	Usage           []map[string]any `json:"usage"`
	TesterUsernames []string         `json:"tester_usernames"`
}
type response struct {
	App    application   `json:"app"`
	Items  []application `json:"items"`
	Secret string        `json:"secret"`
}

func fixtureApp(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, app: testutil.NewTestApp(t)}
	seed := func(name string) account {
		col, err := f.app.FindCollectionByNameOrId("user")
		if err != nil {
			t.Fatal(err)
		}
		u := core.NewRecord(col)
		u.SetEmail(name + "@example.org")
		u.SetPassword("testPass2375")
		u.Set("username", name)
		if err := f.app.Save(u); err != nil {
			t.Fatal(err)
		}
		token, err := u.NewAuthToken()
		if err != nil {
			t.Fatal(err)
		}
		return account{u, token}
	}
	f.owner, f.staff, f.tester = seed("appowner"), seed("reviewer"), seed("apptester")
	accessfixture.Grant(t, f.app, f.staff.record, "moderator")
	for _, actor := range []account{f.owner, f.tester} {
		if _, err := awards.GrantManual(f.app, actor.record.Id, awards.AwardDeveloper, f.staff.record.Id, ""); err != nil {
			t.Fatal(err)
		}
	}
	f.m = f.manager()
	r, err := apis.NewRouter(f.app)
	if err != nil {
		t.Fatal(err)
	}
	developerapp.RegisterRoutes(&core.ServeEvent{App: f.app, Router: r}, f.m)
	r.POST("/user/withdraw", user.Withdraw).Bind(apis.RequireAuth("user"))
	f.mux, err = r.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) manager() *delegation.Manager {
	f.t.Helper()
	m, err := delegation.NewManager("https://api.example.org", "https://musecat.example/oauth/authorize", []delegation.Client{{
		ID: "static", Name: "Static app", RedirectURIs: []string{callback}, PolicyURI: "https://example.org/privacy", Secret: strings.Repeat("s", 36), Scopes: []string{"openid", "arcade:read"},
	}}, user.CheckActiveUser)
	if err != nil {
		f.t.Fatal(err)
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		f.t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		f.t.Fatal(err)
	}
	wire, _ := json.Marshal([]string{base64.StdEncoding.EncodeToString(der)})
	if err := m.ConfigureOIDC(string(wire)); err != nil {
		f.t.Fatal(err)
	}
	if err := developerapp.SynchronizeClients(f.app, m); err != nil {
		f.t.Fatal(err)
	}
	return m
}
func (f *fixture) req(token, method, path string, body any) *httptest.ResponseRecorder {
	var raw []byte
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	r := httptest.NewRequest(method, path, bytes.NewReader(raw))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, r)
	return w
}

func (f *fixture) check(token, method, path string, body any, want int) response {
	f.t.Helper()
	w := f.req(token, method, path, body)
	if w.Code != want {
		f.t.Fatalf("%s %s: got %d, want %d. %s", method, path, w.Code, want, w.Body)
	}
	if !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
		f.t.Fatalf("%s lacks no-store", path)
	}
	var out response
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		f.t.Fatal(err)
	}
	if strings.Contains(w.Body.String(), "secret_hash") || strings.Contains(w.Body.String(), "epoch") || strings.Contains(w.Body.String(), f.owner.record.Id) {
		f.t.Fatal("internal ledger fields in response")
	}
	if out.Secret != "" && (!strings.HasSuffix(path, "/secret") || w.Code != 200) {
		f.t.Fatal("secret returned outside rotation")
	}
	return out
}

func sample() developerapp.Form {
	return developerapp.Form{Name: "Partner", Description: "Pick a venue", ContactEmail: "contact@example.org", RedirectURIs: []string{callback}, Development: true, ExplorerPick: true, Scopes: []string{}}
}

func (f *fixture) reviewed(form developerapp.Form) response {
	f.t.Helper()
	app := f.check(f.owner.token, "POST", ownerPath, payload{"form": form}, 200).App
	if app.Status != "draft" || app.Version != 1 || app.HasSecret || app.Approved != nil {
		f.t.Fatal("automatic app approval")
	}
	app = f.check(f.owner.token, "POST", ownerPath+"/"+app.ID+"/submit", payload{"version": 1}, 200).App
	app = f.check(f.staff.token, "POST", reviewPath+"/"+app.ID+"/approve", payload{"version": 2}, 200).App
	return f.check(f.owner.token, "POST", ownerPath+"/"+app.ID+"/secret", payload{"version": 3}, 200)
}

func TestReviewedPickerLifecycle(t *testing.T) {
	f := fixtureApp(t)
	form := sample()
	out := f.reviewed(form)
	a := out.App
	path := ownerPath + "/" + a.ID
	review := reviewPath + "/" + a.ID
	if len(out.Secret) < 32 || !a.HasSecret || len(a.Events) != 4 || a.Events[0].Kind != "secret_generated" || a.Events[0].Version != a.Version || a.Status != "approved" {
		t.Fatal("missing approval, secret or audit trail")
	}
	if _, ok := f.m.Client(a.ClientID); ok {
		t.Fatal("picker registered as OAuth client")
	}
	c, err := developerapp.AuthenticatePicker(f.app, a.ClientID, out.Secret, callback)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := developerapp.AuthenticatePicker(f.app, a.ClientID, out.Secret, callback+"/"); err == nil {
		t.Fatal("callback mismatch")
	}
	if _, err := developerapp.ResolvePicker(f.app, c.ID, c.Epoch, f.tester.record.Id); err == nil {
		t.Fatal("new tester authorized")
	}
	f.check(f.owner.token, "PUT", path+"/testers", payload{"version": 4, "usernames": []string{"appowner"}}, 400)
	a = f.check(f.owner.token, "PUT", path+"/testers", payload{"version": 4, "usernames": []string{"apptester"}}, 200).App
	if len(a.TesterUsernames) != 1 || a.TesterUsernames[0] != "apptester" {
		t.Fatal("missing tester")
	}
	if _, err := developerapp.ResolvePicker(f.app, c.ID, c.Epoch, f.owner.record.Id); err == nil {
		t.Fatal("audience update kept pending request")
	}
	c, err = developerapp.AuthenticatePicker(f.app, a.ClientID, out.Secret, callback)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := developerapp.ResolvePicker(f.app, c.ID, c.Epoch, f.tester.record.Id); err != nil {
		t.Fatal(err)
	}
	form.RedirectURIs = []string{"https://new.example/return"}
	f.check(f.owner.token, "PUT", path, payload{"version": 5, "form": form}, 200)
	f.check(f.owner.token, "POST", path+"/submit", payload{"version": 6}, 200)
	f.check(f.staff.token, "POST", review+"/approve", payload{"version": 5}, 409)
	f.check(f.staff.token, "POST", review+"/reject", payload{"version": 7, "note": "callback changed"}, 200)
	if _, err := developerapp.AuthenticatePicker(f.app, c.ID, out.Secret, callback); err != nil {
		t.Fatal("old approval should still be active", err)
	}
	if _, err := developerapp.AuthenticatePicker(f.app, c.ID, out.Secret, form.RedirectURIs[0]); err == nil {
		t.Fatal("unapproved callback became active")
	}
	f.check(f.staff.token, "POST", review+"/suspend", payload{"version": 8, "note": "paused"}, 200)
	f.check(f.owner.token, "POST", path+"/secret", payload{"version": 9}, 409)
	if _, err := developerapp.AuthenticatePicker(f.app, c.ID, out.Secret, callback); err == nil {
		t.Fatal("suspended app still active")
	}
	reopened := f.check(f.staff.token, "POST", review+"/reinstate", payload{"version": 9}, 200).App
	if reopened.Status != "rejected" {
		t.Fatal("reinstatement bypassed rejection")
	}
	if _, err := developerapp.ResolvePicker(f.app, c.ID, c.Epoch, f.owner.record.Id); err == nil {
		t.Fatal("old request revived")
	}
	f.check(f.owner.token, "POST", path+"/secret", payload{"version": 10}, 200)
	if _, err := developerapp.AuthenticatePicker(f.app, c.ID, out.Secret, callback); err == nil {
		t.Fatal("old secret accepted")
	}
}

func TestConsoleAccessAndValidation(t *testing.T) {
	f := fixtureApp(t)
	f.check("", "GET", ownerPath, nil, 401)
	f.check("mcat_at_"+strings.Repeat("a", 43), "GET", ownerPath, nil, 401)
	f.check(f.tester.token, "GET", reviewPath, nil, 403)
	for _, bad := range []string{"arcade:read", "arcade:search", "account:access", "openid", "campaign:respond"} {
		form := sample()
		form.Scopes = []string{"openid", bad}
		f.check(f.owner.token, "POST", ownerPath, payload{"form": form}, 400)
	}
	for _, bad := range []string{"http://partner.example/return", "https://user@partner.example/", "https://partner.example/#x", "https://partner.example/cb?foo=42", "https://example.org:99999"} {
		form := sample()
		form.RedirectURIs = []string{bad}
		f.check(f.owner.token, "POST", ownerPath, payload{"form": form}, 400)
	}
	form := sample()
	form.Development = false
	f.check(f.owner.token, "POST", ownerPath, payload{"form": form}, 400)
	form.PolicyURI = "https://example.org/privacy"
	form.RedirectURIs = []string{"http://localhost:8080/return"}
	f.check(f.owner.token, "POST", ownerPath, payload{"form": form}, 400)
	f.check(f.owner.token, "POST", ownerPath, payload{"form": sample(), "approved": true}, 400)
	form.RedirectURIs = []string{callback}
	app := f.check(f.owner.token, "POST", ownerPath, payload{"form": form}, 200).App
	path := ownerPath + "/" + app.ID
	f.check(f.tester.token, "GET", path, nil, 404)
	f.check(f.tester.token, "PUT", path, payload{"form": sample(), "version": 1}, 404)
	f.check(f.owner.token, "POST", path+"/secret", payload{"version": 1}, 409)
	if len(f.check(f.tester.token, "GET", ownerPath, nil, 200).Items) != 0 {
		t.Fatal("cross-owner list")
	}
	f.check(f.owner.token, "POST", path+"/submit", payload{"version": 1}, 200)
	if len(f.check(f.staff.token, "GET", reviewPath, nil, 200).Items) != 1 {
		t.Fatal("moderation queue")
	}
	accessfixture.Grant(t, f.app, f.owner.record, "admin")
	f.check(f.owner.token, "POST", reviewPath+"/"+app.ID+"/approve", payload{"version": 2}, 403)
	f.check(f.owner.token, "PUT", path, payload{"version": 2, "form": sample()}, 200)
	f.check(f.staff.token, "POST", reviewPath+"/"+app.ID+"/approve", payload{"version": 3}, 409)
}

func TestConsoleWritesRejectUnexpectedFieldsAndInactiveReviewers(t *testing.T) {
	f := fixtureApp(t)
	wrapped, _ := json.Marshal(sample())
	var form payload
	if err := json.Unmarshal(wrapped, &form); err != nil {
		t.Fatal(err)
	}
	for _, body := range []payload{
		{"form": form, "version": 0},
		{"form": form, "usernames": nil},
		{"form": form, "note": ""},
		{"form": form, "secret": "replacement"},
	} {
		f.check(f.owner.token, "POST", ownerPath, body, 400)
	}
	delete(form, "development")
	f.check(f.owner.token, "POST", ownerPath, payload{"form": form}, 400)
	form["development"] = nil
	f.check(f.owner.token, "POST", ownerPath, payload{"form": form}, 400)
	for _, uri := range []string{
		"https://*.example.org/callback", "https://partner.example/cb/*", "https://partner.localhost/callback",
		"https://127.1.1.1/cb", "https://127.1/cb", "https://2130706433/cb", "https://0x7f000001/cb",
		"https://１２７。０。０。１/cb", "https://ｌｏｃａｌｈｏｓｔ/cb", "https://[::ffff:127.0.0.1]/cb",
	} {
		invalid := sample()
		invalid.Development = false
		invalid.PolicyURI = "https://partner.example/privacy"
		invalid.RedirectURIs = []string{uri}
		f.check(f.owner.token, "POST", ownerPath, payload{"form": invalid}, 400)
	}
	production := sample()
	production.Development = false
	production.PolicyURI = "https://partner.example/privacy"
	a := f.check(f.owner.token, "POST", ownerPath, payload{"form": production}, 200).App
	f.check(f.owner.token, "POST", ownerPath+"/"+a.ID+"/submit", payload{"version": 1}, 200)
	for _, op := range []string{"reject", "suspend"} {
		f.check(f.staff.token, "POST", reviewPath+"/"+a.ID+"/"+op, payload{"version": 2, "note": "  "}, 400)
	}
	f.check(f.staff.token, "POST", reviewPath+"/"+a.ID+"/approve", payload{"version": 2, "form": sample()}, 400)
	if _, err := access.UpsertBan(f.app, f.staff.record, "disabled", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	f.check(f.staff.token, "POST", reviewPath+"/"+a.ID+"/approve", payload{"version": 2}, 403)
	f.check(f.staff.token, "GET", reviewPath, nil, 403)
	f.check(f.owner.token, "POST", ownerPath+"/"+a.ID+"/secret", payload{"version": 2}, 409)
}

func TestConsoleOptionalOIDCAndOwnershipLimits(t *testing.T) {
	f := fixtureApp(t)
	r, err := apis.NewRouter(f.app)
	if err != nil {
		t.Fatal(err)
	}
	developerapp.RegisterRoutes(&core.ServeEvent{App: f.app, Router: r}, nil)
	f.mux, err = r.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	pick := f.reviewed(sample())
	if _, err := developerapp.AuthenticatePicker(f.app, pick.App.ClientID, pick.Secret, callback); err != nil {
		t.Fatalf("picker-only registration needs no OIDC: %v", err)
	}
	login := sample()
	login.Scopes = []string{"openid"}
	login.ExplorerPick = false
	app := f.check(f.owner.token, "POST", ownerPath, payload{"form": login}, 200).App
	f.check(f.owner.token, "POST", ownerPath+"/"+app.ID+"/secret", payload{"version": 1}, 503)
	f.check(f.owner.token, "POST", ownerPath+"/"+app.ID+"/submit", payload{"version": 1}, 200)
	f.check(f.staff.token, "POST", reviewPath+"/"+app.ID+"/approve", payload{"version": 2}, 503)
	draft := f.check(f.owner.token, "POST", ownerPath, payload{"form": sample()}, 200).App
	key := f.check(f.owner.token, "POST", ownerPath+"/"+draft.ID+"/secret", payload{"version": 1}, 200)
	f.draftPicker(key)
	for range 5 {
		f.check(f.owner.token, "POST", ownerPath, payload{"form": sample()}, 200)
	}
	f.check(f.owner.token, "POST", ownerPath, payload{"form": sample()}, 409)
	f.check(f.tester.token, "POST", ownerPath, payload{"form": sample()}, 200)
	items := f.check(f.owner.token, "GET", ownerPath, nil, 200).Items
	if len(items) != 8 {
		t.Fatalf("app limit = %d", len(items))
	}
	for _, app := range items {
		if len(app.Usage) != 0 || len(app.Events) != 0 {
			t.Fatal("app list included detailed history")
		}
	}
	f.check(f.owner.token, "GET", ownerPath+"?page=0", nil, 400)
	f.check(f.owner.token, "GET", ownerPath+"?page=1&page=2", nil, 400)
}

func TestConcurrentRotationIssuesOnlyOneSecret(t *testing.T) {
	f := fixtureApp(t)
	form := sample()
	form.Scopes = []string{"openid"}
	registered := f.reviewed(form)
	start := make(chan struct{})
	done := make(chan *httptest.ResponseRecorder, 2)
	path := ownerPath + "/" + registered.App.ID + "/secret"
	for range 2 {
		go func() {
			<-start
			done <- f.req(f.owner.token, "POST", path, payload{"version": 4})
		}()
	}
	close(start)
	a, b := <-done, <-done
	if b.Code == 200 {
		a, b = b, a
	}
	if a.Code != 200 || b.Code != 409 {
		t.Fatalf("concurrent rotations returned %d and %d", a.Code, b.Code)
	}
	var winner, loser response
	if err := json.Unmarshal(a.Body.Bytes(), &winner); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b.Body.Bytes(), &loser); err != nil {
		t.Fatal(err)
	}
	if winner.App.Version != 5 || len(winner.App.Events) != 5 || loser.Secret != "" || winner.Secret == "" {
		t.Fatal("rotation did not publish exactly one change")
	}
	if err := f.m.AuthenticateClient(registered.App.ClientID, winner.Secret); err != nil {
		t.Fatalf("winning secret unavailable: %v", err)
	}
	if err := f.m.AuthenticateClient(registered.App.ClientID, registered.Secret); err == nil {
		t.Fatal("previous secret still active")
	}
}

func TestProgramMembershipIndependentOfDisplayAndStaff(t *testing.T) {
	f := fixtureApp(t)
	f.check(f.staff.token, "GET", ownerPath, nil, 403)
	f.check(f.staff.token, "POST", ownerPath, payload{"form": sample()}, 403)
	f.check(f.staff.token, "GET", reviewPath, nil, 200)
	f.check(f.owner.token, "GET", reviewPath, nil, 403)
	u := f.owner.record
	// Choosing to display no badge cannot opt the account out of the program.
	u.Set(awards.FieldNameBadgePicks, []string{})
	if err := f.app.Save(u); err != nil {
		t.Fatal(err)
	}
	state, err := awards.LoadNameBadgeState(f.app, u, time.Now())
	if err != nil || !state.DeveloperProgram {
		t.Fatal("hidden membership", err)
	}
	app := f.check(f.owner.token, "POST", ownerPath, payload{"form": sample()}, 200).App
	award, err := f.app.FindFirstRecordByData(awards.CollectionUserAward, "user", u.Id)
	if err != nil {
		t.Fatal(err)
	}
	award.Set("revoked_at", time.Now())
	if err = f.app.Save(award); err != nil {
		t.Fatal(err)
	}
	state, err = awards.LoadNameBadgeState(f.app, u, time.Now())
	if err != nil || state.DeveloperProgram {
		t.Fatal("revoked program membership", err)
	}
	f.check(f.owner.token, "GET", ownerPath, nil, 403)
	f.check(f.owner.token, "POST", ownerPath+"/"+app.ID+"/submit", payload{"version": 1}, 403)
	if _, err = awards.GrantManual(f.app, u.Id, awards.AwardDeveloper, f.staff.record.Id, ""); err != nil {
		t.Fatal(err)
	}
	f.check(f.owner.token, "POST", ownerPath+"/"+app.ID+"/submit", payload{"version": 1}, 200)
}
