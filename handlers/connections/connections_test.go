package connections

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"golang.org/x/oauth2"

	links "github.com/ericbaek/musecat-backend-core/connections"
	"github.com/ericbaek/musecat-backend-core/handlers/user"
	"github.com/ericbaek/musecat-backend-core/service/access"
	"github.com/ericbaek/musecat-backend-core/service/messaging"
	"github.com/ericbaek/musecat-backend-core/testutil"
)

const (
	accountPath  = "/user/connections"
	testIssuer   = "https://rhythm.example.org"
	testRedirect = "https://musecat.example/api/connections/callback/rhythm"
	testSecret   = "synthetic-app-secret"
	testSubject  = "synthetic-opaque-subject"
	testPassword = "testPass2375"
	testCode     = "synthetic-short-code"
)

type input map[string]any

func TestMain(m *testing.M) {
	status := m.Run()
	testutil.CleanupGoldenDir()
	os.Exit(status)
}

// The test transport is the entire partner. It has no network fallback, and
// validates the token request against the actual start URL returned by the mux.
type fakePartner struct {
	t                          *testing.T
	challenge, scopes, subject string
	narrow                     bool
	recordStatus               int
	cards                      map[string]input
	grants, identities, reads  int
	revoked                    []string
}

func (p *fakePartner) RoundTrip(req *http.Request) (*http.Response, error) {
	p.t.Helper()
	if req.URL.Scheme != "https" || req.URL.Host != "rhythm.example.org" || req.URL.RawQuery != "" || req.Header.Get("Cookie") != "" {
		p.t.Fatal("unexpected partner destination or ambient credentials")
	}
	if _, ok := req.Context().Deadline(); !ok {
		p.t.Fatal("unbounded partner request")
	}
	respond := func(status int, data any) (*http.Response, error) {
		body, err := json.Marshal(data)
		if err != nil {
			p.t.Fatal(err)
		}
		return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(bytes.NewReader(body)), Request: req}, nil
	}
	switch req.URL.Path {
	case "/token", "/revoke":
		client, secret, ok := req.BasicAuth()
		if !ok || client != "test-client" || secret != testSecret || req.Method != "POST" || req.ParseForm() != nil || req.Form.Has("client_secret") {
			p.t.Fatal("unexpected client authentication")
		}
		if req.URL.Path == "/revoke" {
			p.revoked = append(p.revoked, req.Form.Get("token"))
			return respond(200, input{})
		}
		verifier := req.Form.Get("code_verifier")
		if req.Form.Get("grant_type") != "authorization_code" || req.Form.Get("code") != testCode || req.Form.Get("redirect_uri") != testRedirect ||
			len(verifier) < 43 || oauth2.S256ChallengeFromVerifier(verifier) != p.challenge {
			p.t.Fatal("invalid authorization-code exchange or S256 verifier")
		}
		p.grants++
		granted := p.scopes
		if p.narrow {
			granted = "identity"
		}
		return respond(200, input{"access_token": fmt.Sprintf("synthetic-access-%d", p.grants), "refresh_token": fmt.Sprintf("synthetic-refresh-%d", p.grants),
			"token_type": "Bearer", "expires_in": 3600, "scope": granted})
	}
	if req.Method != "GET" || req.Header.Get("Authorization") != fmt.Sprintf("Bearer synthetic-access-%d", p.grants) ||
		req.Header.Get("Cache-Control") != "no-cache" {
		p.t.Fatal("wrong player token or request policy")
	}
	if req.URL.Path == "/me" {
		p.identities++
		return respond(200, input{"sub": p.subject, "iss": testIssuer})
	}
	for id, card := range p.cards {
		if req.URL.Path != "/v1/services/"+id+"/records" {
			continue
		}
		if !slices.Contains(strings.Fields(p.scopes), "records:"+id) {
			p.t.Fatal("fetched a game outside the approved scopes")
		}
		p.reads++
		if p.recordStatus != 0 {
			return respond(p.recordStatus, input{"error": "records_private", "debug": testSecret})
		}
		return respond(200, card)
	}
	p.t.Fatal("unexpected partner path")
	return nil, nil
}

type routeUser struct {
	record *core.Record
	token  string
}

type routes struct {
	t             *testing.T
	app           core.App
	mux           http.Handler
	owner, viewer routeUser
	provider      links.Provider
	partner       *fakePartner
}

func newRoutes(t *testing.T, development bool) *routes {
	t.Helper()
	f := &routes{t: t, app: testutil.NewTestApp(t)}
	seed := func(name string) routeUser {
		col, err := f.app.FindCollectionByNameOrId("user")
		if err != nil {
			t.Fatal(err)
		}
		r := core.NewRecord(col)
		r.SetEmail(name + "@example.org")
		r.SetPassword(testPassword)
		r.Set("username", name)
		if err := f.app.Save(r); err != nil {
			t.Fatal(err)
		}
		token, err := r.NewAuthToken()
		if err != nil {
			t.Fatal(err)
		}
		return routeUser{r, token}
	}
	f.owner, f.viewer = seed("linkowner"), seed("linkviewer")
	f.provider = links.Provider{
		ID: "rhythm", Name: "Rhythm", Issuer: testIssuer, ClientID: "test-client", ClientSecret: testSecret,
		RedirectURI: testRedirect, ClientAuthMethod: "client_secret_basic", RequireIssuer: true, SubjectField: "sub",
		AuthorizationURL: testIssuer + "/authorize", TokenURL: testIssuer + "/token", UserInfoURL: testIssuer + "/me",
		RevokeURL: testIssuer + "/revoke", RecordsURL: testIssuer + "/v1", Scopes: []string{"identity"},
		Development: development, AllowedUserIDs: []string{f.owner.record.Id},
	}
	f.partner = &fakePartner{t: t, subject: testSubject, cards: map[string]input{}}
	for _, id := range []string{"orbit-beat", "maimai"} {
		f.provider.Services = append(f.provider.Services, links.Service{ID: id, Name: id, Scopes: []string{"records:" + id}})
		raw, err := os.ReadFile("../../sdk/records/examples/" + id + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var card input
		if err := json.Unmarshal(raw, &card); err != nil {
			t.Fatal(err)
		}
		card["sub"] = testSubject
		card["source"].(map[string]any)["url"] = testIssuer + "/account"
		if id == "orbit-beat" {
			recent := card["recent_plays"].(map[string]any)
			recent["more_url"] = testIssuer + "/history"
			play := recent["plays"].([]any)[0].(map[string]any)
			play["song"].(map[string]any)["image_url"] = testIssuer + "/jacket"
		} else {
			card["sections"].([]any)[0].(map[string]any)["more_url"] = testIssuer + "/best"
		}
		f.partner.cards[id] = card
	}
	f.mount(f.provider, true)
	return f
}

func (f *routes) mount(p links.Provider, lifecycle bool) {
	f.t.Helper()
	manager, err := links.NewManager([]links.Provider{p}, bytes.Repeat([]byte{42}, 32), &http.Client{Transport: f.partner})
	if err != nil {
		f.t.Fatal(err)
	}
	if lifecycle {
		manager.RegisterLifecycle(f.app, user.CheckActiveUser)
	}
	r, err := apis.NewRouter(f.app)
	if err != nil {
		f.t.Fatal(err)
	}
	RegisterRoutes(&core.ServeEvent{App: f.app, Router: r}, manager)
	r.POST("/user/withdraw", user.Withdraw).Bind(apis.RequireAuth("user"))
	f.mux, err = r.BuildMux()
	if err != nil {
		f.t.Fatal(err)
	}
}

func (f *routes) request(token, path string, body any, status int) []byte {
	f.t.Helper()
	method := "GET"
	var raw []byte
	if body != nil {
		method = "POST"
		var err error
		raw, err = json.Marshal(body)
		if err != nil {
			f.t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, req)
	if w.Code != status {
		f.t.Fatalf("%s %s returned %d, want %d", method, path, w.Code, status)
	}
	if path != "/user/withdraw" && status != 401 {
		if !strings.Contains(w.Header().Get("Cache-Control"), "no-store") || w.Header().Get("Referrer-Policy") != "no-referrer" {
			f.t.Fatalf("missing privacy headers at %s", path)
		}
	}
	for _, secret := range []string{testSubject, testSecret, testCode, f.owner.token, f.viewer.token, "synthetic-refresh-", "synthetic-access-", "code_verifier", "session_hash", "state_hash", "credentials", "config_hash"} {
		if strings.Contains(w.Body.String(), secret) {
			f.t.Fatalf("sensitive data in %s response", path)
		}
	}
	if path != accountPath+"/start" && strings.Contains(w.Body.String(), "code_challenge") {
		f.t.Fatal("unexpected authorization response")
	}
	return w.Body.Bytes()
}

func (f *routes) start(token string, services ...string) input {
	f.t.Helper()
	if services == nil {
		services = []string{}
	}
	var start links.StartResult
	raw := f.request(token, accountPath+"/start", input{"provider": "rhythm", "services": services}, 200)
	if err := json.Unmarshal(raw, &start); err != nil {
		f.t.Fatal(err)
	}
	u, err := url.Parse(start.AuthorizationURL)
	if err != nil {
		f.t.Fatal(err)
	}
	q := u.Query()
	want := []string{"identity"}
	for _, id := range services {
		want = append(want, "records:"+id)
	}
	slices.Sort(want)
	if u.Scheme != "https" || u.Host != "rhythm.example.org" || u.Path != "/authorize" ||
		q.Get("response_type") != "code" || q.Get("client_id") != "test-client" || q.Get("redirect_uri") != testRedirect ||
		q.Get("code_challenge_method") != "S256" || len(q.Get("code_challenge")) != 43 || len(q.Get("state")) != 43 ||
		q.Get("scope") != strings.Join(want, " ") || time.Until(start.ExpiresAt) <= 0 || time.Until(start.ExpiresAt) > 5*time.Minute {
		f.t.Fatal("bad consent URL, scope or expiry")
	}
	f.partner.challenge, f.partner.scopes = q.Get("code_challenge"), q.Get("scope")
	return input{"provider": "rhythm", "code": testCode, "iss": testIssuer, "state": q.Get("state")}
}

func (f *routes) list(token string) links.ConnectionList {
	f.t.Helper()
	var list links.ConnectionList
	if err := json.Unmarshal(f.request(token, accountPath, nil, 200), &list); err != nil {
		f.t.Fatal(err)
	}
	return list
}

func (f *routes) current() links.Connection {
	f.t.Helper()
	list := f.list(f.owner.token)
	if len(list.Connections) != 1 {
		f.t.Fatal("expected one owned connection")
	}
	c := list.Connections[0]
	if c.Provider != "rhythm" || c.ID == "" || c.Version == "" {
		f.t.Fatal("missing connection identity or version")
	}
	return c
}

func (f *routes) connect(services ...string) links.Connection {
	f.t.Helper()
	cb := f.start(f.owner.token, services...)
	raw := f.request(f.owner.token, accountPath+"/complete", cb, 200)
	if strings.TrimSpace(string(raw)) != `{"ok":true}` {
		f.t.Fatal("unexpected callback payload")
	}
	return f.current()
}

func (f *routes) mutate(c links.Connection, action string, extra input, status int) {
	f.t.Helper()
	body := input{"id": c.ID, "version": c.Version}
	for k, v := range extra {
		body[k] = v
	}
	f.request(f.owner.token, accountPath+"/"+action, body, status)
}

func (f *routes) change(c links.Connection, action string, extra input) links.Connection {
	f.t.Helper()
	f.mutate(c, action, extra, 200)
	next := f.current()
	if next.ID != c.ID || next.Version == c.Version {
		f.t.Fatal("mutation failed to advance the version")
	}
	return next
}

func (f *routes) public(token string, n int) []links.PublicRecord {
	f.t.Helper()
	before := *f.partner
	raw := f.request(token, "/user/records?user="+f.owner.record.Id, nil, 200)
	if before.reads != f.partner.reads || before.identities != f.partner.identities || before.grants != f.partner.grants || len(before.revoked) != len(f.partner.revoked) {
		f.t.Fatal("public reader contacted the partner")
	}
	for _, secret := range []string{testIssuer, "round-008", "track-7", "7-A", f.owner.record.Id, "world_rank", "Orbit Beat Demo", "Sample Rhythm Club", "scopes", "more_url", "image_url"} {
		if strings.Contains(string(raw), secret) {
			f.t.Fatal("owner-only metadata in public response")
		}
	}
	var view struct {
		Items []links.PublicRecord `json:"items"`
	}
	if err := json.Unmarshal(raw, &view); err != nil || view.Items == nil || len(view.Items) != n {
		f.t.Fatalf("got %d public items, want %d: %v", len(view.Items), n, err)
	}
	return view.Items
}

func (f *routes) age(service string, age time.Duration) {
	f.t.Helper()
	row, err := f.app.FindFirstRecordByFilter(links.Records, "service={:s}", dbx.Params{"s": service})
	if err != nil {
		f.t.Fatal(err)
	}
	row.Set("fetched", time.Now().UTC().Add(-age))
	if err := f.app.Save(row); err != nil {
		f.t.Fatal(err)
	}
}

func (f *routes) emptyTables(tables ...string) {
	f.t.Helper()
	for _, table := range tables {
		if n, err := f.app.CountRecords(table); err != nil || n != 0 {
			f.t.Fatalf("expected empty %s, got %d: %v", table, n, err)
		}
	}
}

func TestConnectionConsentIsSingleUseAndSessionBound(t *testing.T) {
	f := newRoutes(t, false)
	token := f.owner.token
	f.request("", accountPath, nil, 401)
	f.request(token, accountPath+"?user="+f.viewer.record.Id, nil, 400)
	for _, bad := range []input{
		{"provider": "rhythm"},
		{"provider": "rhythm", "services": []string{"unknown"}},
		{"provider": "rhythm", "services": []string{"maimai", "maimai"}},
		{"provider": "rhythm", "services": []string{"maimai"}, "history": true},
		{"provider": "rhythm", "services": []string{}, "redirect_uri": "https://other.example/"},
	} {
		f.request(token, accountPath+"/start", bad, 400)
	}
	first := f.start(token, "maimai")
	second := f.start(token)
	if first["state"] == second["state"] {
		t.Fatal("state reused")
	}
	callback := accountPath + "/complete"
	f.request(token, callback, first, 400)
	f.request(f.viewer.token, callback, second, 400)
	different, err := f.owner.record.NewStaticAuthToken(time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	f.request(different, callback, second, 400)
	for _, issuer := range []string{"", "https://other.example"} {
		second["iss"] = issuer
		f.request(token, callback, second, 400)
	}
	second["iss"] = testIssuer
	if f.partner.grants != 0 {
		t.Fatal("invalid callback reached token exchange")
	}
	f.request(token, callback, second, 200)
	f.request(token, callback, second, 400)
	if f.partner.grants != 1 || f.partner.identities != 1 || f.partner.reads != 0 {
		t.Fatal("replayed callback or fetched unsolicited service")
	}
	c := f.current()
	if !slices.Equal(c.Scopes, []string{"identity"}) || c.Services == nil || len(c.Services) != 0 {
		t.Fatal("identity-only consent was widened")
	}
	f.mutate(c, "refresh", input{"service": "maimai"}, 404)
	f.mutate(c, "visibility", input{"service": "maimai", "visibility": "public", "fields": []string{"fields.rating"}}, 404)
	f.emptyTables(links.Requests, links.Services, links.Records)
	if len(f.list(f.viewer.token).Connections) != 0 {
		t.Fatal("listed another user's account")
	}
	f.public("", 0)
}

func TestConnectionCancelledOrReducedConsent(t *testing.T) {
	f := newRoutes(t, false)
	token := f.owner.token
	cb := f.start(token, "orbit-beat")
	pending, err := f.app.FindFirstRecordByFilter(links.Requests, "user={:u}", dbx.Params{"u": f.owner.record.Id})
	if err != nil {
		t.Fatal(err)
	}
	pending.Set("expires", time.Now().UTC().Add(-time.Minute))
	if err := f.app.Save(pending); err != nil {
		t.Fatal(err)
	}
	f.request(token, accountPath+"/complete", cb, 400)
	cb = f.start(token, "orbit-beat")
	f.request(token, accountPath+"/complete", input{"provider": "rhythm", "iss": testIssuer, "state": cb["state"], "error": "access_denied"}, 400)
	f.request(token, accountPath+"/complete", cb, 400)
	f.partner.narrow = true
	cb = f.start(token, "maimai")
	f.request(token, accountPath+"/complete", cb, 502)
	f.request(token, accountPath+"/complete", cb, 400)
	if f.partner.grants != 1 || f.partner.identities != 0 {
		t.Fatal("insufficient grant accepted or state reused")
	}
	f.emptyTables(links.Requests, links.Accounts, links.Services, links.Records)
}

func TestConnectionSubjectAndOwnerIsolation(t *testing.T) {
	f := newRoutes(t, false)
	c := f.connect("maimai")
	for _, operation := range []string{"refresh", "visibility", "disconnect"} {
		body := input{"id": c.ID, "version": c.Version}
		if operation != "disconnect" {
			body["service"] = "maimai"
		}
		if operation == "visibility" {
			body["visibility"] = "private"
			body["fields"] = []string{}
		}
		f.request(f.viewer.token, accountPath+"/"+operation, body, 404)
	}
	f.request(f.viewer.token, accountPath+"/complete", f.start(f.viewer.token, "maimai"), 409)
	f.partner.subject = "other-subject"
	f.request(f.owner.token, accountPath+"/complete", f.start(f.owner.token, "maimai"), 409)
	if len(f.list(f.viewer.token).Connections) != 0 || f.current().Version != c.Version || f.partner.reads != 0 ||
		!slices.Equal(f.partner.revoked, []string{"synthetic-refresh-2", "synthetic-refresh-3"}) {
		t.Fatal("conflict changed the existing link or left a new grant active")
	}
	f.emptyTables(links.Requests)
}

func publish(service string, fields ...string) input {
	return input{"service": service, "visibility": "public", "fields": fields}
}

func TestConnectionPublicationUsesExplicitServiceFields(t *testing.T) {
	f := newRoutes(t, false)
	c := f.connect("orbit-beat", "maimai")
	if !slices.Equal(c.Scopes, []string{"identity", "records:maimai", "records:orbit-beat"}) || len(c.Services) != 2 {
		t.Fatal("wrong granted services")
	}
	for _, s := range c.Services {
		if s.Visibility != "private" || len(s.Fields) != 0 || s.Record.Payload != nil {
			t.Fatal("new connection exposed data")
		}
	}
	f.mutate(c, "visibility", publish("maimai", "fields.rating"), 400)
	prev := c
	c = f.change(c, "refresh", input{"service": "maimai"})
	f.mutate(prev, "visibility", publish("maimai", "fields.rating"), 409)
	f.mutate(prev, "disconnect", nil, 409)
	f.mutate(prev, "refresh", input{"service": "orbit-beat"}, 409)
	f.mutate(c, "refresh", input{"service": "maimai"}, 429)
	c = f.change(c, "refresh", input{"service": "orbit-beat"})
	if f.partner.reads != 2 {
		t.Fatal("unexpected upstream refresh")
	}
	f.public("", 0)
	for _, bad := range []input{
		publish("maimai", "fields.skill"),
		publish("maimai", "fields.rating", "fields.rating"),
		publish("maimai", "player"),
		publish("orbit-beat", "*"),
		publish("orbit-beat", "fields.world_rank"),
		{"service": "maimai", "visibility": "private", "fields": []string{"fields.rating"}},
		{"service": "maimai", "visibility": "public", "fields": []string{}},
	} {
		f.mutate(c, "visibility", bad, 400)
	}
	c = f.change(c, "visibility", publish("maimai", "fields.rating"))
	item := f.public("", 1)[0]
	if item.Service != "maimai" || item.ServiceName != "maimai" || len(item.Payload.Fields) != 1 || item.Payload.Fields[0].Key != "rating" ||
		fmt.Sprint(item.Payload.Fields[0].Value) != "15342" || len(item.Payload.Sections) != 0 || item.Payload.Source.Name != "Rhythm" {
		t.Fatal("wrong public score or source")
	}
	c = f.change(c, "visibility", publish("maimai", "sections.highlights"))
	item = f.public(f.viewer.token, 1)[0]
	if len(item.Payload.Fields) != 0 || len(item.Payload.Sections) != 1 || item.Payload.Sections[0].Key != "highlights" {
		t.Fatal("old selection remained public")
	}
	c = f.change(c, "visibility", publish("orbit-beat", "recent_plays", "fields.skill"))
	items := f.public(f.viewer.token, 2)
	idx := slices.IndexFunc(items, func(r links.PublicRecord) bool { return r.Service == "orbit-beat" })
	if idx < 0 {
		t.Fatal("missing Orbit Beat")
	}
	orbit := items[idx].Payload
	if orbit.Player != nil || orbit.RecentPlays == nil || len(orbit.RecentPlays.Plays) != 1 || orbit.RecentPlays.Plays[0].Song.Title != "Moonrise" ||
		len(orbit.Fields) != 1 || orbit.Fields[0].Key != "skill" || len(orbit.Selection) != 0 {
		t.Fatal("unselected game data escaped or selected play missing")
	}
	for _, pair := range [][2]string{{f.owner.record.Id, f.viewer.record.Id}, {f.viewer.record.Id, f.owner.record.Id}} {
		if err := messaging.Block(f.app, pair[0], pair[1], false); err != nil {
			t.Fatal(err)
		}
		f.request(f.viewer.token, "/user/records?user="+f.owner.record.Id, nil, 404)
		f.public(f.owner.token, 2)
		if err := messaging.Block(f.app, pair[0], pair[1], true); err != nil {
			t.Fatal(err)
		}
		f.public(f.viewer.token, 2)
	}
	f.request(f.viewer.token, "/user/records?user="+f.owner.record.Id+"&user="+f.viewer.record.Id, nil, 400)
	f.request("invalid-token", "/user/records?user="+f.owner.record.Id, nil, 404)
	c = f.change(c, "visibility", input{"service": "maimai", "visibility": "private", "fields": []string{}})
	if f.public("", 1)[0].Service != "orbit-beat" {
		t.Fatal("wrong service hidden")
	}
	identity := f.connect()
	if c.ID != identity.ID || c.Version == identity.Version || len(identity.Services) != 0 || !slices.Equal(f.partner.revoked, []string{"synthetic-refresh-1"}) {
		t.Fatal("narrower consent retained records or previous credentials")
	}
	f.emptyTables(links.Requests, links.Records, links.Services)
	f.public("", 0)
}

func TestConnectionFreshnessAndUpstreamPrivacy(t *testing.T) {
	f := newRoutes(t, false)
	c := f.connect("maimai")
	refresh := input{"service": "maimai"}
	show := publish("maimai", "fields.rating")
	c = f.change(c, "refresh", refresh)
	c = f.change(c, "visibility", show)
	f.public("", 1)
	f.age("maimai", 16*time.Minute)
	f.public("", 0)
	if v := f.current().Services[0].Record; v.Status != links.RecordUnavailable || v.Payload != nil || v.Error != "stale" {
		t.Fatal("expired records still visible")
	}
	f.mutate(c, "visibility", show, 400)
	f.partner.cards["maimai"]["visibility"] = "private"
	c = f.change(c, "refresh", refresh)
	if v := c.Services[0]; v.Record.Payload == nil || v.Record.Payload.Visibility != "private" || v.Visibility != "private" || len(v.Fields) != 0 {
		t.Fatal("partner privacy change failed to clear publication")
	}
	f.mutate(c, "visibility", show, 400)
	f.public("", 0)
	f.age("maimai", 2*time.Minute)
	f.partner.cards["maimai"]["visibility"] = "public"
	c = f.change(c, "refresh", refresh)
	f.public("", 0)
	c = f.change(c, "visibility", show)
	f.public("", 1)
	f.age("maimai", 2*time.Minute)
	f.partner.recordStatus = 403
	c = f.change(c, "refresh", refresh)
	if v := c.Services[0]; v.Record.Status != links.RecordPrivate || v.Record.Payload != nil || v.Visibility != "private" {
		t.Fatal("denied records not cleared")
	}
	f.public("", 0)
	f.age("maimai", 2*time.Minute)
	f.partner.recordStatus = 0
	f.partner.cards["maimai"]["sub"] = "someone-else"
	f.mutate(c, "refresh", refresh, 502)
	if v := f.current().Services[0].Record; v.Status != links.RecordUnavailable || v.Payload != nil {
		t.Fatal("other player's records retained")
	}
	f.public("", 0)
}

func TestConnectionDisconnectAndWithdrawalRevoke(t *testing.T) {
	for _, operation := range []string{"disconnect", "withdraw", "revoked"} {
		t.Run(operation, func(t *testing.T) {
			f := newRoutes(t, false)
			token := f.owner.token
			c := f.connect("maimai")
			c = f.change(c, "refresh", input{"service": "maimai"})
			c = f.change(c, "visibility", publish("maimai", "fields.rating"))
			f.public("", 1)
			if operation == "revoked" {
				f.age("maimai", 2*time.Minute)
				f.partner.recordStatus = 401
				f.mutate(c, "refresh", input{"service": "maimai"}, 502)
			} else {
				pending := f.start(token)
				if operation == "disconnect" {
					f.mutate(c, "disconnect", nil, 200)
					f.request(token, accountPath+"/complete", pending, 400)
					f.mutate(c, "disconnect", nil, 404)
				} else {
					f.request(token, "/user/withdraw", input{"password": testPassword}, 200)
					f.request(token, accountPath, nil, 401)
				}
			}
			if !slices.Equal(f.partner.revoked, []string{"synthetic-refresh-1"}) {
				t.Fatal("missing or repeated revocation")
			}
			f.emptyTables(links.Requests, links.Records, links.Services, links.Accounts)
			if operation == "withdraw" {
				f.request("", "/user/records?user="+f.owner.record.Id, nil, 404)
			} else {
				f.public("", 0)
			}
		})
	}
}

func TestConnectionTesterRestriction(t *testing.T) {
	f := newRoutes(t, true)
	ownerList := f.list(f.owner.token)
	if len(ownerList.Providers) != 1 || !ownerList.Providers[0].Development || len(f.list(f.viewer.token).Providers) != 0 {
		t.Fatal("development provider discovered by a non-tester")
	}
	f.request(f.viewer.token, accountPath+"/start", input{"provider": "rhythm", "services": []string{}}, 503)
	cb := f.start(f.owner.token, "maimai")
	f.request(f.viewer.token, accountPath+"/complete", cb, 503)
	f.request(f.owner.token, accountPath+"/complete", cb, 200)
	c := f.change(f.current(), "refresh", input{"service": "maimai"})
	if c.Services[0].Record.Payload == nil {
		t.Fatal("no tester preview")
	}
	f.mutate(c, "visibility", publish("maimai", "fields.rating"), 400)
	f.public("", 0)
	// Removing a tester hides the preview immediately without trapping the user.
	changed := f.provider
	changed.AllowedUserIDs = nil
	f.mount(changed, false)
	if len(f.list(f.owner.token).Providers) != 0 || len(f.current().Services) != 0 {
		t.Fatal("removed tester retained preview")
	}
	f.mutate(c, "refresh", input{"service": "maimai"}, 400)
	f.mutate(c, "disconnect", nil, 200)
	f.emptyTables(links.Records, links.Services, links.Accounts)
}

func TestConnectionReconfiguredProviderDoesNotInheritTokens(t *testing.T) {
	f := newRoutes(t, false)
	c := f.connect("maimai")
	c = f.change(c, "refresh", input{"service": "maimai"})
	c = f.change(c, "visibility", publish("maimai", "fields.rating"))
	pending := f.start(f.owner.token)
	changed := f.provider
	changed.RecordsURL = "https://replacement.example.org/v2"
	f.mount(changed, false)
	f.request(f.owner.token, accountPath+"/complete", pending, 400)
	f.mutate(c, "refresh", input{"service": "maimai"}, 400)
	current := f.current()
	if len(current.Services) != 0 || len(current.Scopes) != 0 || f.partner.reads != 1 || f.partner.grants != 1 {
		t.Fatal("old grant reused after provider change")
	}
	f.public("", 0)
}

func TestConnectionStorageKeepsPersonalDataOutOfPlaintext(t *testing.T) {
	f := newRoutes(t, false)
	cb := f.start(f.owner.token, "orbit-beat")
	pending, err := f.app.FindFirstRecordByFilter(links.Requests, "user={:u}", dbx.Params{"u": f.owner.record.Id})
	if err != nil {
		t.Fatal(err)
	}
	if pending.GetString("state_hash") == cb["state"] || pending.GetString("session_hash") == f.owner.token || pending.GetString("verifier") == "" {
		t.Fatal("plain state, session token or missing verifier")
	}
	f.request(f.owner.token, accountPath+"/complete", cb, 200)
	c := f.change(f.current(), "refresh", input{"service": "orbit-beat"})
	account, err := f.app.FindRecordById(links.Accounts, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	score, err := f.app.FindFirstRecordByFilter(links.Records, "connection={:c}", dbx.Params{"c": c.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, stored := range []string{account.GetString("subject"), account.GetString("credentials"), score.GetString("payload")} {
		if stored == "" {
			t.Fatal("missing protected data")
		}
		for _, s := range []string{testSecret, testSubject, "synthetic-access-", "synthetic-refresh-", "Moonrise", "round-008"} {
			if strings.Contains(stored, s) {
				t.Fatal("personal data stored in plaintext")
			}
		}
	}
	for _, name := range []string{links.Requests, links.Accounts, links.Services, links.Records} {
		col, err := f.app.FindCollectionByNameOrId(name)
		if err != nil || col.ListRule != nil || col.ViewRule != nil || col.CreateRule != nil || col.UpdateRule != nil || col.DeleteRule != nil {
			t.Fatalf("unlocked collection: %s", name)
		}
	}
}

func TestConnectionHTTPBoundary(t *testing.T) {
	f := newRoutes(t, false)
	const validBody = `{"provider":"rhythm","services":[]}`
	for _, tc := range []struct {
		contentType, raw string
		status           int
	}{
		{"text/plain", validBody, 400},
		{"application/json", validBody + " {}", 400},
		{"application/json", validBody + strings.Repeat(" ", bodyLimit), 413},
	} {
		req := httptest.NewRequest("POST", accountPath+"/start", strings.NewReader(tc.raw))
		req.Header.Set("Authorization", "Bearer "+f.owner.token)
		req.Header.Set("Content-Type", tc.contentType)
		w := httptest.NewRecorder()
		f.mux.ServeHTTP(w, req)
		if w.Code != tc.status {
			t.Fatalf("invalid request returned %d, want %d", w.Code, tc.status)
		}
	}
	f.request(f.owner.token, accountPath+"/start?provider=rhythm", input{"provider": "rhythm", "services": []string{}}, 400)
	f.emptyTables(links.Requests)
	c := f.connect("maimai")
	c = f.change(c, "refresh", input{"service": "maimai"})
	c = f.change(c, "visibility", publish("maimai", "fields.rating"))
	f.public("", 1)
	if _, err := access.UpsertBan(f.app, f.owner.record, "synthetic ban", time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	f.request(f.owner.token, accountPath, nil, 403)
	f.mutate(c, "refresh", input{"service": "maimai"}, 403)
	f.request("", "/user/records?user="+f.owner.record.Id, nil, 404)
	if f.partner.reads != 1 {
		t.Fatal("restricted account made an extra provider call")
	}
}
