package connections

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"

	links "github.com/ericbaek/musecat-backend-core/connections"
	"github.com/ericbaek/musecat-backend-core/service/access"
	"github.com/ericbaek/musecat-backend-core/service/messaging"
)

const (
	maiOwnerPath  = accountPath + "/maishift"
	maiPublicPath = "/user/records/maishift"
	maiCurrent    = "2025-03-01T00:00:00Z"
	maiPast       = "2025-02-01T00:00:00Z"
)

// One new Best, one old Best and one unranked chart. The optional history
// grant exposes a second, older snapshot exclusively to the linked account.
type maiRoutes struct {
	*routes
	id                  string
	calls, historyCalls int
	private, limited    bool
}

func (f *maiRoutes) RoundTrip(r *http.Request) (*http.Response, error) {
	f.calls++
	path := strings.TrimPrefix(r.URL.Path, "/api/v1")
	auth := ""
	if strings.HasPrefix(path, "/me") {
		auth = "Bearer synthetic-access-1"
	}
	if r.URL.Scheme != "https" || r.URL.Host != "maimai.shiftpsh.com" || r.Header.Get("X-API-Key") != testSecret ||
		r.Header.Get("Authorization") != auth || r.Header.Get("Cookie") != "" {
		f.t.Fatal("unexpected destination or credential forwarding")
	}
	out := input{"region": "intl", "handle": "demo"}
	status := 200
	switch path {
	case "/api/oauth/token":
		out = input{"token_type": "Bearer", "access_token": "synthetic-access-1", "refresh_token": "synthetic-refresh-1", "expires_in": 3600}
	case "/me", "/profiles/demo":
		out["profile"] = input{"rating": 12345, "name": "private-player", "syncedAt": maiCurrent}
		if path == "/me" {
			out["playerId"] = testSubject
			out["regions"] = []string{"intl", "bad", "jp", "intl"}
			out["profile"].(input)["title"] = input{"text": "private-title", "tier": "GOLD"}
			out["profile"].(input)["friendCode"] = "unneeded"
		} else if f.private {
			status = 403
		}
	case "/me/snapshots":
		f.historyCalls++
		out["snapshots"] = []input{
			{"id": 82, "rating": 12345, "version": 25, "syncedAt": maiCurrent},
			{"id": 81, "rating": 12000, "version": 25, "syncedAt": maiPast},
		}
		out["nextCursor"] = nil
	case "/me/records", "/profiles/demo/records", "/me/snapshots/81":
		var rows []input
		for i, title := range []string{"New chart", "Old chart", "Unranked chart"} {
			rows = append(rows, input{"chartId": 4 * (i + 1), "title": title, "type": "DX", "difficulty": "MASTER", "level": "14+", "internalLevel": 148,
				"achievement": 1007840, "combo": "FULL_COMBO", "sync": "FULL_SYNC_PLUS", "dxScore": 2494, "dxScoreMax": 2781, "rating": 330, "ratingAccurate": true})
		}
		out["syncedAt"], out["version"], out["records"] = maiCurrent, 25, rows
		out["best"] = input{"new": []int{4}, "old": []int{8}}
		if path == "/me/snapshots/81" {
			f.historyCalls++
			out["snapshotId"], out["syncedAt"], rows[0]["achievement"] = 81, maiPast, 987654
			if f.limited {
				status, out = 429, input{"debug": testSecret}
			}
		}
	case "/songs":
		out["version"], out["songs"] = 25, []input{{"id": 40, "artist": "Demo", "version": 25,
			"charts": []input{{"id": 4, "difficulty": "MASTER", "level": "14+", "internalLevel": 148, "internalLevelSource": "community"}}}}
	case "/versions":
		out["latestVersion"], out["versions"] = 25, []input{{"id": 25, "name": "Demo"}}
	case "/charts/4/distribution":
		out["chartId"], out["computedAt"] = 4, maiCurrent
		out["coarse"] = []input{{"from": 13000, "to": 13500, "players": 2, "suppressed": true, "counts": nil}}
	default:
		f.t.Fatalf("unexpected maishift request %s", path)
	}
	b, err := json.Marshal(out)
	if err != nil {
		f.t.Fatal(err)
	}
	return &http.Response{StatusCode: status, Request: r, Body: io.NopCloser(bytes.NewReader(b)), Header: http.Header{"Content-Type": {"application/json"}, "Retry-After": {"120"}}}, nil
}

func maiDecode[T any](t *testing.T, raw []byte) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func newUnlinkedMaiRoutes(t *testing.T) *maiRoutes {
	t.Helper()
	f := &maiRoutes{routes: newRoutes(t, false)}
	p := links.Provider{ID: "maishift", Adapter: "maishift", Region: "intl", ClientID: "test-client", ClientSecret: testSecret,
		RedirectURI: "https://musecat.example/api/connections/callback/maishift"}
	manager, err := links.NewManager([]links.Provider{p}, bytes.Repeat([]byte{42}, 32), &http.Client{Transport: f})
	if err != nil {
		t.Fatal(err)
	}
	r, err := apis.NewRouter(f.app)
	if err != nil {
		t.Fatal(err)
	}
	RegisterRoutes(&core.ServeEvent{App: f.app, Router: r}, manager)
	f.mux, err = r.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	return f
}

func newMaiRoutes(t *testing.T, history bool, services ...string) *maiRoutes {
	t.Helper()
	f := newUnlinkedMaiRoutes(t)
	start := input{"provider": "maishift", "services": append([]string{}, services...), "history": history}
	auth := maiDecode[links.StartResult](t, f.request(f.owner.token, accountPath+"/start", start, 200))
	u, err := url.Parse(auth.AuthorizationURL)
	if err != nil || slices.Contains(strings.Fields(u.Query().Get("scope")), "history") != history {
		t.Fatal("unexpected history authorization")
	}
	f.request(f.owner.token, accountPath+"/complete", input{"provider": "maishift", "code": testCode, "state": u.Query().Get("state")}, 200)
	c := f.list(f.owner.token).Connections[0]
	f.id = c.ID
	if len(services) > 0 {
		f.mutate(c, "refresh", input{"service": "maimai"}, 200)
	}
	return f
}

func (f *maiRoutes) command(token, action string, id, status int) []byte {
	f.t.Helper()
	body := input{"id": f.id, "action": action}
	switch action {
	case "chart":
		body["chartId"] = id
	case "frame":
		body["snapshotId"] = id
	}
	return f.request(token, maiOwnerPath, body, status)
}

func (f *maiRoutes) publicMai(token, query string, status int) []byte {
	f.t.Helper()
	before := f.calls
	raw := f.request(token, maiPublicPath+"?user="+f.owner.record.Id+query, nil, status)
	if before != f.calls {
		f.t.Fatal("public GET contacted maishift")
	}
	for _, private := range []string{f.id, f.owner.record.Id, "private-player", "private-title", "ownerProfile", "unneeded", "playerId", "handle", "Unranked chart", maiPast, "987654", "rate_limited", "retryAt", "snapshotId"} {
		if bytes.Contains(raw, []byte(private)) {
			f.t.Fatal("non-public data in public response")
		}
	}
	return raw
}

func (f *maiRoutes) expose(fields ...string) {
	f.t.Helper()
	f.mutate(f.list(f.owner.token).Connections[0], "visibility", publish("maimai", fields...), 200)
}

func TestMaishiftPublicEditionRequiresSelection(t *testing.T) {
	f := newMaiRoutes(t, false, "maimai")
	calls := f.calls
	f.expose("fields.rating")
	for _, token := range []string{"", f.viewer.token, f.owner.token} {
		card := f.public(token, 1)[0]
		if card.ServiceName != "maimai DX" || len(card.Payload.Fields) != 1 || card.Payload.Fields[0].Key != "rating" {
			t.Fatal("public service name or fields disclosed an unselected edition")
		}
	}
	f.expose("fields.region")
	card := f.public("", 1)[0]
	if card.ServiceName != "maimai DX" || len(card.Payload.Fields) != 1 || card.Payload.Fields[0].Key != "region" || card.Payload.Fields[0].Value != "intl" {
		t.Fatal("selected region must be a field, not part of the service name")
	}
	providers := f.list(f.owner.token).Providers
	if len(providers) != 1 || len(providers[0].Services) != 1 || providers[0].Services[0].Name != "maimai DX · INTL" {
		t.Fatal("public projection changed the owner's configured service name")
	}
	if f.calls != calls {
		t.Fatal("local publication or public reads contacted maishift")
	}
}

func TestMaishiftPrivateArchiveAndPublicSelection(t *testing.T) {
	f := newMaiRoutes(t, true, "maimai")
	owner, viewer := f.owner.token, f.viewer.token
	for _, token := range []string{"", viewer, owner} {
		f.publicMai(token, "", 404)
	}
	f.expose("fields.rating")
	v := maiDecode[links.MaiData](t, f.publicMai("", "", 200))
	if len(v.Fields) != 1 || v.Fields[0].Key != "rating" || v.Region != "" || v.Latest == nil || len(v.Latest.Records)+len(v.Latest.Best.New)+len(v.Latest.Best.Old) != 0 {
		t.Fatal("rating-only publication exposed scores or region")
	}
	f.publicMai(viewer, "&chart=4", 404)
	f.expose("sections.best_new")
	cold := maiDecode[links.MaiChartDetail](t, f.publicMai("", "&chart=4", 200))
	if cold.Distribution != nil || len(cold.Points) != 0 {
		t.Fatal("unexpected chart data before cache warmup")
	}

	raw := f.command(owner, "view", 0, 200)
	v = maiDecode[links.MaiData](t, raw)
	if p := v.OwnerProfile; p == nil || p.Name != "private-player" || p.Title != "private-title" || p.Tier != "GOLD" || !slices.Equal(p.Regions, []string{"intl", "jp"}) || bytes.Contains(raw, []byte("unneeded")) || !v.Running {
		t.Fatal("missing owner metadata, excessive fields or history import did not start")
	}
	if !v.History || v.Region != "intl" || len(v.Snapshots) != 2 || !v.Snapshots[0].Ready || v.Snapshots[1].Ready || v.Latest == nil || len(v.Latest.Records) != 3 || v.Latest.Records[0].Info == nil {
		t.Fatal("owner did not receive the full latest frame, metadata and archive index")
	}
	if !maiDecode[links.MaiData](t, f.command(owner, "resume", 0, 200)).Running {
		t.Fatal("missing import state")
	}
	f.command(viewer, "stop", 0, 404)
	if !maiDecode[links.MaiData](t, f.command(owner, "view", 0, 200)).Running || maiDecode[links.MaiData](t, f.publicMai(viewer, "", 200)).Running {
		t.Fatal("another user could inspect or stop the import")
	}
	if maiDecode[links.MaiData](t, f.command(owner, "stop", 0, 200)).Running {
		t.Fatal("owner could not stop import")
	}
	old := maiDecode[links.MaiFrame](t, f.command(owner, "frame", 81, 200))
	if len(old.Records) != 3 || old.Records[0].Achievement != 987654 {
		t.Fatal("missing private score")
	}
	before := f.calls
	f.command(owner, "frame", 81, 200)
	if f.calls != before {
		t.Fatal("stored frame fetched again")
	}
	chart := maiDecode[links.MaiChartDetail](t, f.command(owner, "chart", 4, 200))
	if len(chart.Points) != 2 || chart.Distribution == nil {
		t.Fatal("owner trend or distribution missing")
	}

	for _, token := range []string{"", viewer, owner} {
		v = maiDecode[links.MaiData](t, f.publicMai(token, "", 200))
		if v.History || v.HasMore || v.Running || v.Problem != "" || v.RetryAt != nil || len(v.Snapshots)+len(v.Fields) != 0 || v.Region != "" ||
			v.Latest == nil || len(v.Latest.Records) != 1 || v.Latest.Records[0].ChartID != 4 || !slices.Equal(v.Latest.Best.New, []int64{4}) || len(v.Latest.Best.Old) != 0 {
			t.Fatal("public details exceeded the selected new Best")
		}
		d := maiDecode[links.MaiChartDetail](t, f.publicMai(token, "&chart=4", 200))
		if len(d.Points) != 0 || d.Distribution == nil || len(d.Distribution.Bands) != 1 || d.Distribution.Bands[0].Players != nil || d.Distribution.Bands[0].Counts != nil {
			t.Fatal("public trend or unsuppressed statistics")
		}
		f.publicMai(token, "&chart=8", 404)
		f.publicMai(token, "&chart=12", 404)
	}
	f.expose("fields.region", "sections.best_old")
	v = maiDecode[links.MaiData](t, f.publicMai(viewer, "", 200))
	if v.Region != "intl" || v.Latest == nil || len(v.Latest.Records) != 1 || v.Latest.Records[0].ChartID != 8 || len(v.Latest.Best.New) != 0 {
		t.Fatal("changed selection did not replace old publication")
	}
	f.publicMai(viewer, "&chart=4", 404)
}

func TestMaishiftPublicationGuards(t *testing.T) {
	f := newMaiRoutes(t, false, "maimai")
	f.expose("sections.best_new")
	f.publicMai("expired-token", "", 404)
	for _, pair := range [][2]string{{f.viewer.record.Id, f.owner.record.Id}, {f.owner.record.Id, f.viewer.record.Id}} {
		if err := messaging.Block(f.app, pair[0], pair[1], false); err != nil {
			t.Fatal(err)
		}
		f.publicMai(f.viewer.token, "", 404)
		f.publicMai(f.viewer.token, "&chart=4", 404)
		if err := messaging.Block(f.app, pair[0], pair[1], true); err != nil {
			t.Fatal(err)
		}
		f.publicMai(f.viewer.token, "", 200)
	}
	f.age("maimai", 16*time.Minute)
	f.publicMai("", "", 404)
	f.command(f.owner.token, "view", 0, 404)
	f.private = true
	f.mutate(f.list(f.owner.token).Connections[0], "refresh", input{"service": "maimai"}, 200)
	f.command(f.owner.token, "view", 0, 200)
	f.publicMai("", "", 404)
	f.mutate(f.list(f.owner.token).Connections[0], "visibility", publish("maimai", "sections.best_new"), 400)
	if _, err := access.UpsertBan(f.app, f.owner.record, "synthetic ban", time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	f.command(f.owner.token, "view", 0, 403)
}

func TestMaishiftOwnerAndHistoryGrants(t *testing.T) {
	identity := newMaiRoutes(t, false)
	identity.request(identity.owner.token, accountPath+"/start", input{"provider": "maishift", "services": []string{}, "history": true}, 400)
	identity.command(identity.owner.token, "view", 0, 404)
	identity.publicMai("", "", 404)

	f := newMaiRoutes(t, false, "maimai")
	v := maiDecode[links.MaiData](t, f.command(f.owner.token, "view", 0, 200))
	d := maiDecode[links.MaiChartDetail](t, f.command(f.owner.token, "chart", 4, 200))
	if v.History || v.Latest == nil || len(v.Snapshots)+len(d.Points) != 0 || f.historyCalls != 0 {
		t.Fatal("history used without consent")
	}
	for _, action := range []string{"frame", "resume", "stop", "more", "retry"} {
		f.command(f.owner.token, action, 81, 400)
	}
	if f.historyCalls != 0 {
		t.Fatal("history fetched without consent")
	}

	f = newMaiRoutes(t, true, "maimai")
	before := f.calls
	for _, action := range []string{"view", "chart", "frame", "resume", "stop", "more", "retry"} {
		id := 4
		if action == "frame" {
			id = 81
		}
		f.command("", action, id, 401)
		f.command(f.viewer.token, action, id, 404)
	}
	f.command(f.owner.token, "frame", 999, 404)
	f.command(f.owner.token, "more", 0, 400)
	if f.calls != before {
		t.Fatal("unowned or unknown resource triggered partner request")
	}
}

func TestMaishiftRouteInputs(t *testing.T) {
	f := newMaiRoutes(t, true, "maimai")
	f.expose("sections.best_new")
	f.command(f.owner.token, "view", 0, 200)
	before := f.calls
	f.command(f.owner.token, "chart", 999, 404)
	f.publicMai("", "&chart=999", 404)
	for _, q := range []string{"&user=" + f.owner.record.Id, "&chart=", "&chart=0", "&chart=-1", "&chart=04", "&chart=2147483648", "&chart=4&chart=4", "&chart=4&action=stop", "&snapshotId=81", "&handle=demo"} {
		f.publicMai("", q, 400)
	}
	for _, q := range []string{"", "?user=short", "?chart=4", "?user=aaaaaaaaaaaaaa!"} {
		f.request("", maiPublicPath+q, nil, 400)
	}
	for _, b := range []input{
		{"id": "short", "action": "view"}, {"id": f.id, "action": "import"}, {"id": f.id, "action": "view", "user": f.owner.record.Id},
		{"id": f.id, "action": "chart"}, {"id": f.id, "action": "chart", "chartId": "4"}, {"id": f.id, "action": "chart", "chartId": 0},
		{"id": f.id, "action": "frame", "snapshotId": -1}, {"id": f.id, "action": "frame", "snapshotId": 2147483648},
		{"id": f.id, "action": "frame", "snapshotId": 81, "chartId": 4}, {"id": f.id, "action": "stop", "snapshotId": 81},
	} {
		f.request(f.owner.token, maiOwnerPath, b, 400)
	}
	f.request(f.owner.token, maiOwnerPath+"?user="+f.viewer.record.Id, input{"id": f.id, "action": "view"}, 400)
	// PocketBase can reject a large body before the route's privacy middleware.
	req := httptest.NewRequest("POST", maiOwnerPath, strings.NewReader(strings.Repeat(" ", bodyLimit+1)))
	req.Header.Set("Authorization", "Bearer "+f.owner.token)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, req)
	if w.Code != 413 || bytes.Contains(w.Body.Bytes(), []byte(f.id)) {
		t.Fatal("invalid body limit response")
	}
	if f.calls != before {
		t.Fatal("invalid operation contacted partner")
	}
}

func TestMaishiftRateLimitIsPrivateAndEnforced(t *testing.T) {
	f := newMaiRoutes(t, true, "maimai")
	f.expose("sections.best_new")
	f.limited = true
	f.command(f.owner.token, "stop", 0, 200)
	f.command(f.owner.token, "frame", 81, 429)
	v := maiDecode[links.MaiData](t, f.command(f.owner.token, "view", 0, 200))
	if v.RetryAt == nil || time.Until(*v.RetryAt) < time.Minute || v.Problem != "rate_limited" {
		t.Fatal("missing owner retry state")
	}
	before := f.calls
	for _, action := range []string{"frame", "retry", "resume"} {
		f.command(f.owner.token, action, 81, 429)
	}
	f.command(f.owner.token, "frame", 82, 200)
	f.publicMai("", "", 200)
	if f.calls != before {
		t.Fatal("partner retry window ignored")
	}
}

func TestMaishiftFirstLinkPublication(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		optIn, private, history bool
	}{
		{"selected", true, false, true},
		{"selected without history", true, false, false},
		{"source private", true, true, false},
		{"explicit false", false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newUnlinkedMaiRoutes(t)
			f.private = tc.private
			owner := f.owner.token
			start := input{"provider": "maishift", "services": []string{"maimai"}, "history": tc.history, "publish_current": tc.optIn}
			result := maiDecode[links.StartResult](t, f.request(owner, accountPath+"/start", start, 200))
			u, err := url.Parse(result.AuthorizationURL)
			if err != nil || u.Query().Has("publish_current") || strings.Contains(u.Query().Get("scope"), "publish") {
				t.Fatal("local disclosure sent to provider")
			}
			callback := input{"provider": "maishift", "state": u.Query().Get("state"), "code": testCode}
			path := accountPath + "/complete"
			f.request(owner, path+"?publish_current=true", callback, 400)
			callback["publish_current"] = true
			f.request(owner, path, callback, 400)
			delete(callback, "publish_current")
			f.request(f.viewer.token, path, callback, 400)
			if f.calls != 0 {
				t.Fatal("invalid callbacks contacted provider")
			}
			out := maiDecode[input](t, f.request(owner, path, callback, 200))
			if len(out) != 1 || out["ok"] != true {
				t.Fatal("completion response changed")
			}
			f.request(owner, path, callback, 400)
			c := f.list(owner).Connections[0]
			f.id = c.ID
			grant := c.Services[0]
			if !tc.optIn {
				if f.calls != 2 || grant.Record.Payload != nil {
					t.Fatal("unselected connection fetched scores")
				}
			}
			start["publish_current"] = true
			f.request(owner, accountPath+"/start", start, 409)
			if !tc.optIn || tc.private {
				if grant.Visibility != "private" || len(grant.Fields) != 0 {
					t.Fatal("expected private grant")
				}
				f.publicMai("", "", 404)
				f.public("", 0)
				return
			}
			if grant.Visibility != "public" || grant.Record.Payload == nil ||
				len(grant.Fields) != len(grant.Record.Payload.Fields)+len(grant.Record.Payload.Sections) {
				t.Fatal("current selections missing")
			}
			if (f.historyCalls == 1) != tc.history {
				t.Fatal("wrong owner-only snapshot requests")
			}
			for _, token := range []string{"", f.viewer.token} {
				public := maiDecode[links.MaiData](t, f.publicMai(token, "", 200))
				if public.History || public.Running || public.HasMore || len(public.Snapshots) > 0 ||
					len(public.Latest.Records) != 2 || public.Region != "intl" {
					t.Fatal("incorrect public selection")
				}
			}
			if tc.history {
				mine := maiDecode[links.MaiData](t, f.command(owner, "view", 0, 200))
				if !mine.History || len(mine.Snapshots) != 2 {
					t.Fatal("private history missing")
				}
			}
			f.mutate(c, "visibility", input{"service": "maimai", "visibility": "private", "fields": []string{}}, 200)
			f.publicMai("", "", 404)
		})
	}
}

func TestFirstLinkPublicationInput(t *testing.T) {
	generic := newRoutes(t, false)
	generic.request(generic.owner.token, accountPath+"/start", input{"provider": "rhythm", "services": []string{"maimai"}, "publish_current": true}, 400)
	f := newUnlinkedMaiRoutes(t)
	for _, entry := range []string{`"publish_current":null`, `"publish_current":"true"`, `"PUBLISH_CURRENT":true`, `"publish_current":false,"publish_current":true`, `"unknown":true`} {
		body := json.RawMessage(`{"provider":"maishift","services":["maimai"],` + entry + `}`)
		f.request(f.owner.token, accountPath+"/start", body, 400)
	}
	f.request(f.owner.token, accountPath+"/start", input{"provider": "maishift", "services": []string{}, "publish_current": true}, 400)
	if f.calls != 0 {
		t.Fatal("invalid request contacted provider")
	}
}
