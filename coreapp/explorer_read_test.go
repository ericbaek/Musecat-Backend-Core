package coreapp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/ericbaek/musecat-backend-core/service/readpolicy"
	"github.com/ericbaek/musecat-backend-core/testutil"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	pbtypes "github.com/pocketbase/pocketbase/tools/types"
)

func TestExplorerAdmissionThroughPublicHandlers(t *testing.T) {
	app := testutil.NewTestApp(t)
	save := func(name string, fields map[string]any) *core.Record {
		t.Helper()
		col, err := app.FindCollectionByNameOrId(name)
		if err != nil {
			t.Fatal(err)
		}
		r := core.NewRecord(col)
		for k, v := range fields {
			r.Set(k, v)
		}
		if err := app.Save(r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	// A second country just outside the first page must not expose a
	// nearest venue. A closed and a private match are nearest of all.
	var ids []string
	for i := range 18 {
		country := "KR"
		if i == 17 {
			country = "JP"
		}
		a := save("arcade", map[string]any{
			"public": i != 0, "closed": i == 1, "country": country, "timezone": "Asia/Seoul",
		})
		b := save("arcade_basic", map[string]any{
			"arcade": a.Id, "name": fmt.Sprintf("Guarded %02d", i), "address": "Seoul",
			"location": pbtypes.GeoPoint{Lat: 37.5 + float64(i)*0.001, Lon: 127},
		})
		a.Set("basic", b.Id)
		if err := app.Save(a); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, a.Id)
	}

	const secret = "test-only-authenticated-forwarding-secret"
	const search = "/search?q=guarded&limit=100"
	const nearby = "/arcades/nearby?lat=37.5&lon=127&expand=true&include_closed=true"
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	router.Bind(clientIPForwarding(secret))
	RegisterAPIRoutes(&core.ServeEvent{App: app, Router: router})
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	request := func(path, proof string, status int) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("X-Musecat-Explorer", "1")
		req.Header.Set("X-Musecat-Client-IP", "203.0.113.9")
		req.Header.Set("X-Musecat-Forward-Secret", proof)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		body := w.Body.String()
		if w.Code != status || status != 200 && strings.Contains(body, "Guarded") {
			t.Fatalf("%s got %d (want %d): %s", path, w.Code, status, body)
		}
		return body
	}
	request(search, secret, 503) // No Full enforcement.
	var counted []string
	block := false
	check := func(e *core.RequestEvent, visible []string) error {
		if !readpolicy.IsExplorer(e) || e.Request.RemoteAddr != "203.0.113.9:0" || e.Request.Header.Get("X-Musecat-Forward-Secret") != "" {
			t.Fatal("missing or unsafe attribution")
		}
		counted = slices.Clone(visible)
		if block {
			return apis.NewApiError(429, "blocked", nil)
		}
		return nil
	}
	readpolicy.RegisterExplorer(app, readpolicy.ExplorerPolicy{
		Summaries: check,
		Select: func(*core.RequestEvent, string, string, string) error {
			t.Fatal("a read cannot count as a selection")
			return nil
		},
	})
	request(search, "forged", 503)
	detail := "/arcade?id=" + ids[2]
	request(detail, secret, 503) // Summary enforcement alone is insufficient.
	readpolicy.Register(app, check)

	checkPage := func(path, key string, size int) {
		t.Helper()
		counted = nil
		body := request(path, secret, 200)
		var response map[string]json.RawMessage
		if err := json.Unmarshal([]byte(body), &response); err != nil {
			t.Fatal(err)
		}
		var items []struct{ ID string }
		if err := json.Unmarshal(response[key], &items); err != nil {
			t.Fatal(err)
		}
		if len(counted) != size || len(items) != size {
			t.Fatalf("expected %d counted results, got %d charged and %d returned", size, len(counted), len(items))
		}
		for i, item := range items {
			if item.ID != counted[i] || !slices.Contains(ids[2:], item.ID) {
				t.Fatalf("uncounted or ineligible item %q", item.ID)
			}
		}
		for _, forbidden := range []string{ids[0], ids[1], `"game_series":`, `"game":`} {
			if strings.Contains(body, forbidden) {
				t.Fatalf("unexpected %s in %s", forbidden, path)
			}
		}
		if key == "arcades" && string(response["users"]) != "[]" {
			t.Fatal("Explorer searched individual users")
		}
		if key == "items" && (string(response["campaigns"]) != "[]" || strings.Contains(body, ids[17])) {
			t.Fatal("nearby returned extra venues outside the admitted page")
		}
	}
	checkPage(search, "arcades", 10)
	checkPage(nearby, "items", 15)
	for _, expansion := range []string{"", "&expand=basic", "&expand=all"} {
		counted = nil
		body := request(detail+expansion, secret, 200)
		if !slices.Equal(counted, ids[2:3]) || strings.Contains(body, "canModerate") || strings.Contains(body, "officialAccountIds") {
			t.Fatal("detail bypassed policy or exposed staff data")
		}
	}
	for _, id := range ids[:2] {
		request("/arcade?id="+id+"&expand=all", secret, 404)
	}
	block = true
	for _, path := range []string{search, nearby, detail, detail + "&expand=all"} {
		request(path, secret, 429)
	}
}
