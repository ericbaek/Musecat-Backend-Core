package explorer_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/ericbaek/musecat-backend-core/developerapp"
	"github.com/ericbaek/musecat-backend-core/explorer"
	"github.com/ericbaek/musecat-backend-core/service/readpolicy"
	"github.com/ericbaek/musecat-backend-core/testutil"
	"github.com/ericbaek/musecat-backend-core/testutil/developerfixture"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	pbtypes "github.com/pocketbase/pocketbase/tools/types"
)

const callback = "https://partner.example/cb"

var verifier = strings.Repeat("x", 55)
var state = strings.Repeat("S", 32)
var session = strings.Repeat("a", 43)

type fixture struct {
	t                  *testing.T
	app                core.App
	mux                http.Handler
	client             developerapp.PickerClient
	token, secret      string
	arcade             *core.Record
	blocked, untrusted bool
}
type payload map[string]any

func TestMain(m *testing.M) { code := m.Run(); testutil.CleanupGoldenDir(); os.Exit(code) }

func setup(t *testing.T) *fixture {
	t.Helper()
	app := testutil.NewTestApp(t)
	f := &fixture{app: app, t: t}
	makeRecord := func(name string) *core.Record {
		c, err := app.FindCollectionByNameOrId(name)
		if err != nil {
			t.Fatal(err)
		}
		return core.NewRecord(c)
	}
	save := func(r *core.Record) {
		if err := app.Save(r); err != nil {
			t.Fatal(err)
		}
	}
	u := makeRecord("user")
	u.SetEmail("owner@example.org")
	u.SetPassword("randomPass1245")
	u.Set("username", "pickerowner")
	save(u)
	var err error
	f.token, err = u.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	f.client, f.secret = developerfixture.Picker(t, app, u.Id, callback)
	a := makeRecord("arcade")
	a.Set("country", "KR")
	a.Set("public", true)
	a.Set("timezone", "Asia/Seoul")
	save(a)
	b := makeRecord("arcade_basic")
	b.Set("arcade", a.Id)
	b.Set("name", "Test venue")
	b.Set("address", "Do not project")
	b.Set("location", pbtypes.GeoPoint{Lat: 37, Lon: 127})
	save(b)
	a.Set("basic", b.Id)
	save(a)
	f.arcade = a
	r, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	readpolicy.RegisterExplorer(app, readpolicy.ExplorerPolicy{Summaries: func(*core.RequestEvent, []string) error { return nil }, Select: func(e *core.RequestEvent, client, owner, id string) error {
		if owner != u.Id || client != f.client.ID || id != a.Id || e.Auth.Id != u.Id {
			t.Fatal("incorrect exposure attribution")
		}
		if f.blocked {
			return apis.NewApiError(429, "blocked", nil)
		}
		return nil
	}})
	r.BindFunc(func(e *core.RequestEvent) error {
		if e.Request.Header.Get("Test-Trusted") == "true" {
			if err := readpolicy.MarkExplorer(e); err != nil {
				return err
			}
		}
		return e.Next()
	})
	explorer.RegisterRoutes(&core.ServeEvent{App: app, Router: r})
	f.mux, err = r.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	return f
}
func (f *fixture) call(path string, p payload, want int) payload {
	f.t.Helper()
	b, _ := json.Marshal(p)
	req := httptest.NewRequest("POST", "/explorer/"+path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	if path == "requests" || path == "exchange" {
		req.SetBasicAuth(f.client.ID, f.secret)
	} else {
		if !f.untrusted {
			req.Header.Set("Test-Trusted", "true")
		}
		if f.token != "" {
			req.Header.Set("Authorization", "Bearer "+f.token)
		}
	}
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, req)
	if w.Code != want {
		f.t.Fatalf("%s got %d want %d: %s", path, w.Code, want, w.Body.String())
	}
	var out payload
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		f.t.Fatal(err)
	}
	if want == 200 && !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
		f.t.Fatal("cacheable selection")
	}
	return out
}
func launch() payload {
	h := sha256.Sum256([]byte(verifier))
	return payload{"state": state, "redirect_uri": callback, "code_challenge": base64.RawURLEncoding.EncodeToString(h[:]), "code_challenge_method": "S256"}
}
func (f *fixture) bound() payload {
	input := payload{"request": f.call("requests", launch(), 200)["request"], "session": session}
	out := f.call("bind", input, 200)
	f.call("bind", input, 400)
	in := payload{"request": out["request"], "session": session}
	f.call("context", in, 200)
	return in
}
func (f *fixture) approve(in payload) payload {
	in["arcade"] = f.arcade.Id
	dest, err := url.Parse(f.call("decision", in, 200)["redirect_uri"].(string))
	if err != nil || dest.Host != "partner.example" || dest.Path != "/cb" || dest.Query().Get("state") != state || len(dest.Query()) != 2 {
		f.t.Fatal("callback")
	}
	return payload{"code": dest.Query().Get("code"), "redirect_uri": callback, "code_verifier": verifier}
}
func TestSelectionBoundAndMinimal(t *testing.T) {
	f := setup(t)
	invalid := launch()
	invalid["redirect_uri"] = "https://other.example/cb"
	f.call("requests", invalid, 400)
	in := f.bound()
	f.call("context", payload{"request": in["request"], "session": strings.Repeat("b", 43)}, 400)
	if out := f.call("context", in, 200); out["name"] != f.client.Name || len(out) != 3 {
		t.Fatal(out)
	}
	f.blocked = true
	in["arcade"] = f.arcade.Id
	f.call("decision", in, 429)
	f.blocked = false
	args := f.approve(in)
	f.call("decision", in, 400)
	args["code_verifier"] = strings.Repeat("y", 55)
	f.call("exchange", args, 400)
	args["code_verifier"] = verifier
	result := f.call("exchange", args, 200)
	if len(result) != 3 || result["id"] != f.arcade.Id || result["name"] != "Test venue" || result["url"] == nil {
		t.Fatal(result)
	}
	f.call("exchange", args, 400)
}
func TestCancelPrivateAndRevokedSelection(t *testing.T) {
	f := setup(t)
	in := f.bound()
	in["cancel"] = true
	out := f.call("decision", in, 200)
	if !strings.Contains(out["redirect_uri"].(string), "error=access_denied") {
		t.Fatal(out)
	}
	f.call("decision", in, 400)
	in = f.bound()
	args := f.approve(in)
	f.arcade.Set("public", false)
	if err := f.app.Save(f.arcade); err != nil {
		t.Fatal(err)
	}
	f.call("exchange", args, 400)
	in = f.bound()
	in["arcade"] = f.arcade.Id
	f.call("decision", in, 400)
	f.arcade.Set("public", true)
	if err := f.app.Save(f.arcade); err != nil {
		t.Fatal(err)
	}
	args = f.approve(in)
	app, err := f.app.FindRecordById(developerapp.Applications, strings.TrimPrefix(f.client.ID, "mc_"))
	if err != nil {
		t.Fatal(err)
	}
	app.Set("status", developerapp.Suspended)
	if err = f.app.Save(app); err != nil {
		t.Fatal(err)
	}
	f.call("exchange", args, 400)

}

func TestAnonymousCancellationAndAccountBinding(t *testing.T) {
	f := setup(t)
	f.untrusted = true
	input := payload{"request": f.call("requests", launch(), 200)["request"], "session": session}
	f.call("bind", input, 400)
	f.untrusted = false
	token := f.token
	f.token = ""
	in := payload{"request": f.call("bind", input, 200)["request"], "session": session}
	f.call("context", in, 200)
	in["arcade"] = f.arcade.Id
	f.call("decision", in, 401)
	delete(in, "arcade")
	in["cancel"] = true
	out := f.call("decision", in, 200)
	if strings.Contains(out["redirect_uri"].(string), "code=") {
		t.Fatal("anonymous cancel returned a code")
	}
	in = f.bound()
	f.token = token
	in["arcade"] = f.arcade.Id
	f.call("decision", in, 400)
	delete(in, "arcade")
	f.call("context", in, 200)
	f.token = ""
	f.call("context", in, 400)
	in["cancel"] = true
	f.call("decision", in, 400)
	f.token = token
	f.call("decision", in, 200)
}

func TestExpiryAndDailyLimit(t *testing.T) {
	f := setup(t)
	if err := explorer.EnsureSchema(f.app); err != nil {
		t.Fatal(err)
	}
	in := f.bound()
	row, err := f.app.FindFirstRecordByFilter(explorer.Requests, "1=1")
	if err != nil {
		t.Fatal(err)
	}
	if row.GetString("handle") == in["request"] || row.GetString("session") == session {
		t.Fatal("secret persisted")
	}
	row.Set("expires", "2020-01-01 00:00:00.000Z")
	if err = f.app.Save(row); err != nil {
		t.Fatal(err)
	}
	f.call("context", in, 400)
	if _, err = f.app.DB().NewQuery("UPDATE explorer_usage SET requests=299").Execute(); err != nil {
		t.Fatal(err)
	}
	f.call("requests", launch(), 200)
	f.call("requests", launch(), 429)
}

// Real HTTP readers can return their final bytes and EOF together. The
// PocketBase router rewinds such bodies, unlike a plain httptest request.
func TestNetworkBodyAndConcurrentExchange(t *testing.T) {
	f := setup(t)
	server := httptest.NewServer(f.mux)
	defer server.Close()
	send := func(path string, b []byte) (int, payload, error) {
		req, err := http.NewRequest(http.MethodPost, server.URL+"/explorer/"+path, bytes.NewReader(b))
		if err != nil {
			return 0, nil, err
		}
		req.SetBasicAuth(f.client.ID, f.secret)
		req.Header.Set("Content-Type", "application/json")
		resp, err := server.Client().Do(req)
		if err != nil {
			return 0, nil, err
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			return 0, nil, err
		}
		var out payload
		err = json.Unmarshal(raw, &out)
		return resp.StatusCode, out, err
	}
	b, _ := json.Marshal(launch())
	status, out, err := send("requests", b)
	if err != nil || status != 200 || out["request"] == nil {
		t.Fatalf("launch %d %v", status, err)
	}
	if status, _, _ := send("requests", append(b, []byte("{}")...)); status != 400 {
		t.Fatalf("trailing JSON: %d", status)
	}
	in := f.bound()
	body, _ := json.Marshal(f.approve(in))
	results := make(chan int, 2)
	for range 2 {
		go func() { status, _, _ := send("exchange", body); results <- status }()
	}
	counts := map[int]int{}
	for range 2 {
		counts[<-results]++
	}
	if counts[200] != 1 || counts[400] != 1 {
		t.Fatalf("expected exactly one exchange: %v", counts)
	}
}

func TestGuideAndMismatchedBasic(t *testing.T) {
	f := setup(t)
	rec := httptest.NewRecorder()
	f.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/developer/explorer.md", nil))
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/markdown") || !strings.Contains(rec.Body.String(), "/explorer/exchange") {
		t.Fatal("missing partner selection guide")
	}
	args := f.approve(f.bound())
	b, err := f.app.FindRecordById("arcade_basic", f.arcade.GetString("basic"))
	if err != nil {
		t.Fatal(err)
	}
	// An inconsistent link must never disclose the name from another venue.
	other := core.NewRecord(f.arcade.Collection())
	other.Set("country", "KR")
	other.Set("timezone", "Asia/Seoul")
	if err := f.app.Save(other); err != nil {
		t.Fatal(err)
	}
	b.Set("arcade", other.Id)
	if err := f.app.Save(b); err != nil {
		t.Fatal(err)
	}
	f.call("exchange", args, 400)
}
