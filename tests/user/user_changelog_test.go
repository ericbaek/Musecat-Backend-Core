package user_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"

	"github.com/ericbaek/musecat-backend-core/testutil/accessfixture"
)

func TestGetUserChangelog_PublicPrivateVisibilityAndCategoryFilter(t *testing.T) {
	scenario := tests.ApiScenario{
		Name:            "GET /user/changelog scopes authored rows and hides private arcades",
		Method:          http.MethodGet,
		ExpectedStatus:  http.StatusOK,
		ExpectedContent: []string{`"items":[{`},
		TestAppFactory:  func(tb testing.TB) *tests.TestApp { return newUserFetchTestApp(tb) },
	}

	var (
		userID       string
		publicChange string
	)
	scenario.BeforeTestFunc = func(tb testing.TB, app *tests.TestApp, _ *core.ServeEvent) {
		tb.Helper()
		_, user := createAuthUser(tb, app, true)
		userID = user.Id
		publicArcade := seedUserChangelogArcade(tb, app, user.Id, true, "Public Arcade")
		privateArcade := seedUserChangelogArcade(tb, app, user.Id, false, "Private Arcade")
		publicChange = seedUserChangelog(tb, app, publicArcade, "basic", user.Id)
		seedUserChangelog(tb, app, privateArcade, "basic", user.Id)
		seedUserChangelog(tb, app, publicArcade, "flag", user.Id)
		scenario.URL = "/user/changelog?user=" + userID + "&changed=basic&per_page=1"
	}
	scenario.AfterTestFunc = func(tb testing.TB, _ *tests.TestApp, res *http.Response) {
		tb.Helper()
		if res.Header.Get("Cache-Control") != "private, no-store" {
			tb.Fatalf("guest changelog must not be cached: %q", res.Header.Get("Cache-Control"))
		}
		payload := decodeJSON(tb, res)
		assertJSONNumber(tb, payload["total"], 1)
		assertJSONNumber(tb, payload["last_page"], 1)
		items, ok := payload["items"].([]any)
		if !ok || len(items) != 1 {
			tb.Fatalf("expected one filtered item, got %#v", payload["items"])
		}
		item, ok := items[0].(map[string]any)
		if !ok {
			tb.Fatalf("expected changelog item object, got %#v", items[0])
		}
		if item["id"] != publicChange {
			tb.Fatalf("expected public basic changelog %q, got %#v", publicChange, item)
		}
		if item["arcade_name"] != "Public Arcade" {
			tb.Fatalf("expected arcade_name, got %#v", item["arcade_name"])
		}
		if len(item) != 4 {
			tb.Fatalf("detailed profile history leaked: %#v", item)
		}

		if _, exists := item["primary_country"]; exists {
			tb.Fatalf("changelog item must not expose a country badge field: %#v", item)
		}
	}

	scenario.Test(t)
}

func TestGetUserChangelog_OwnerCanReadPrivateRows(t *testing.T) {
	scenario := tests.ApiScenario{
		Name:            "GET /user/changelog permits private rows for owner",
		Method:          http.MethodGet,
		ExpectedStatus:  http.StatusOK,
		ExpectedContent: []string{`"items":[{`},
		TestAppFactory:  func(tb testing.TB) *tests.TestApp { return newUserFetchTestApp(tb) },
	}
	var userID string
	scenario.BeforeTestFunc = func(tb testing.TB, app *tests.TestApp, _ *core.ServeEvent) {
		tb.Helper()
		ownerToken, user := createAuthUser(tb, app, true)
		userID = user.Id
		privateArcade := seedUserChangelogArcade(tb, app, user.Id, false, "Private Arcade")
		seedUserChangelog(tb, app, privateArcade, "game", user.Id)
		scenario.URL = "/user/changelog?user=" + userID
		scenario.Headers = map[string]string{"Authorization": "Bearer " + ownerToken}
	}

	scenario.AfterTestFunc = assertUserChangelogDetails

	scenario.Test(t)
}

func TestGetUserChangelog_DefaultIncludesMemo(t *testing.T) {
	scenario := tests.ApiScenario{
		Name:            "default user history includes only memo category summary",
		Method:          http.MethodGet,
		ExpectedStatus:  http.StatusOK,
		ExpectedContent: []string{`"changed":"memo"`, `"total":1`},
		TestAppFactory:  func(tb testing.TB) *tests.TestApp { return newUserFetchTestApp(tb) },
	}
	scenario.BeforeTestFunc = func(tb testing.TB, app *tests.TestApp, _ *core.ServeEvent) {
		_, user := createAuthUser(tb, app, true)
		arcade := seedUserChangelogArcade(tb, app, user.Id, true, "Memo Arcade")
		seedUserChangelog(tb, app, arcade, "memo", user.Id)
		scenario.URL = "/user/changelog?user=" + user.Id
	}
	scenario.AfterTestFunc = assertUserChangelogSummary

	scenario.Test(t)
}

func TestGetUserChangelog_ReviewerCanReadPrivateRows(t *testing.T) {
	scenario := tests.ApiScenario{
		Name:            "GET /user/changelog permits private rows for strict reviewers",
		Method:          http.MethodGet,
		ExpectedStatus:  http.StatusOK,
		ExpectedContent: []string{`"items":[{`},
		TestAppFactory:  func(tb testing.TB) *tests.TestApp { return newUserFetchTestApp(tb) },
	}
	scenario.BeforeTestFunc = func(tb testing.TB, app *tests.TestApp, _ *core.ServeEvent) {
		tb.Helper()
		_, user := createAuthUser(tb, app, true)
		reviewerToken, reviewer := createAuthUser(tb, app, true)
		accessfixture.Grant(tb, app, reviewer, "moderator")
		privateArcade := seedUserChangelogArcade(tb, app, user.Id, false, "Private Arcade")
		seedUserChangelog(tb, app, privateArcade, "game", user.Id)
		scenario.URL = "/user/changelog?user=" + user.Id
		scenario.Headers = map[string]string{"Authorization": "Bearer " + reviewerToken}
	}

	scenario.AfterTestFunc = assertUserChangelogDetails

	scenario.Test(t)
}

func TestGetUserChangelog_RejectsUnknownCategory(t *testing.T) {
	scenario := tests.ApiScenario{
		Name:           "GET /user/changelog rejects unknown changed category",
		Method:         http.MethodGet,
		URL:            "/user/changelog?user=test&changed=flag",
		ExpectedStatus: http.StatusBadRequest,
		ExpectedContent: []string{
			`"error":"changed must be one of basic,game,hour,sns,gtk,photo,memo"`,
		},
		TestAppFactory: func(tb testing.TB) *tests.TestApp { return newUserFetchTestApp(tb) },
	}
	scenario.Test(t)
}

func TestGetUserChangelog_GuestCannotReadWithdrawnUserHistory(t *testing.T) {
	scenario := tests.ApiScenario{
		Name:            "GET /user/changelog hides withdrawn user history from guests",
		Method:          http.MethodGet,
		ExpectedStatus:  http.StatusOK,
		ExpectedContent: []string{`"total":0`, `"items":[]`},
		TestAppFactory:  func(tb testing.TB) *tests.TestApp { return newUserFetchTestApp(tb) },
	}
	scenario.BeforeTestFunc = func(tb testing.TB, app *tests.TestApp, _ *core.ServeEvent) {
		tb.Helper()
		ensureWithdrawFields(tb, app)
		_, user := createAuthUser(tb, app, true)
		user.Set("withdrawn", true)
		if err := app.Save(user); err != nil {
			tb.Fatalf("failed to withdraw user: %v", err)
		}
		arcade := seedUserChangelogArcade(tb, app, user.Id, true, "Public Arcade")
		seedUserChangelog(tb, app, arcade, "basic", user.Id)
		scenario.URL = "/user/changelog?user=" + user.Id
	}

	scenario.Test(t)
}

func seedUserChangelogArcade(tb testing.TB, app *tests.TestApp, createdBy string, public bool, name string) string {
	tb.Helper()
	arcadeCollection, err := app.FindCollectionByNameOrId("arcade")
	if err != nil {
		tb.Fatalf("failed to load arcade collection: %v", err)
	}
	arcade := core.NewRecord(arcadeCollection)
	arcade.Set("createdBy", createdBy)
	arcade.Set("public", public)
	if err := app.Save(arcade); err != nil {
		tb.Fatalf("failed to save arcade: %v", err)
	}

	basicCollection, err := app.FindCollectionByNameOrId("arcade_basic")
	if err != nil {
		tb.Fatalf("failed to load arcade_basic collection: %v", err)
	}
	basic := core.NewRecord(basicCollection)
	basic.Set("arcade", arcade.Id)
	basic.Set("name", name)
	basic.Set("location", map[string]any{"lat": 37.5, "lon": 126.9})
	basic.Set("createdBy", createdBy)
	if err := app.Save(basic); err != nil {
		tb.Fatalf("failed to save arcade basic: %v", err)
	}
	arcade.Set("basic", basic.Id)
	if err := app.Save(arcade); err != nil {
		tb.Fatalf("failed to link arcade basic: %v", err)
	}
	return arcade.Id
}

func seedUserChangelog(tb testing.TB, app *tests.TestApp, arcadeID, changed, by string) string {
	tb.Helper()
	coll, err := app.FindCollectionByNameOrId("arcade_changelog")
	if err != nil {
		tb.Fatalf("failed to load changelog collection: %v", err)
	}
	rec := core.NewRecord(coll)
	rec.Set("arcade", arcadeID)
	rec.Set("changed", changed)
	rec.Set("by", by)
	rec.Set("from", "before")
	rec.Set("to", "after")
	rec.Set("log", map[string]any{"type": changed})
	if err := app.Save(rec); err != nil {
		tb.Fatalf("failed to save changelog: %v", err)
	}
	return rec.Id
}

func assertUserChangelogSummary(tb testing.TB, _ *tests.TestApp, res *http.Response) {
	tb.Helper()
	payload := decodeJSON(tb, res)
	for _, value := range payload["items"].([]any) {
		item := value.(map[string]any)
		if len(item) != 4 {
			tb.Fatalf("profile history must only expose summary fields: %#v", item)
		}
		for _, key := range []string{"id", "arcade", "arcade_name", "changed"} {
			if _, exists := item[key]; !exists {
				tb.Fatalf("missing %s: %#v", key, item)
			}
		}
	}
}

func assertUserChangelogDetails(tb testing.TB, _ *tests.TestApp, res *http.Response) {
	tb.Helper()
	if res.Header.Get("Cache-Control") != "private, no-store" {
		tb.Fatalf("authenticated changelog must not be cached: %q", res.Header.Get("Cache-Control"))
	}
	payload := decodeJSON(tb, res)
	items, ok := payload["items"].([]any)
	if !ok || len(items) != 1 {
		tb.Fatalf("expected one permitted changelog item, got %#v", payload["items"])
	}
	item := items[0].(map[string]any)
	for _, key := range []string{"id", "arcade", "arcade_name", "changed", "from", "to", "by", "log", "created"} {
		if _, exists := item[key]; !exists {
			tb.Fatalf("missing authenticated detail %s: %#v", key, item)
		}
	}
	if item["from"] != "before" || item["to"] != "after" || item["log"].(map[string]any)["type"] != item["changed"] {
		tb.Fatalf("incorrect authenticated detail: %#v", item)
	}
}

func TestGetUserChangelog_AuthenticatedOtherSeesPublicOnly(t *testing.T) {
	scenario := tests.ApiScenario{
		Name:            "authenticated profile visitor sees public details but no private rows",
		Method:          http.MethodGet,
		ExpectedStatus:  http.StatusOK,
		ExpectedContent: []string{`"items":[{`},
		TestAppFactory:  func(tb testing.TB) *tests.TestApp { return newUserFetchTestApp(tb) },
	}
	scenario.BeforeTestFunc = func(tb testing.TB, app *tests.TestApp, _ *core.ServeEvent) {
		_, author := createAuthUser(tb, app, true)
		viewerToken, _ := createAuthUser(tb, app, true)
		publicArcade := seedUserChangelogArcade(tb, app, author.Id, true, "Public Arcade")
		privateArcade := seedUserChangelogArcade(tb, app, author.Id, false, "Private Arcade")
		seedUserChangelog(tb, app, publicArcade, "basic", author.Id)
		seedUserChangelog(tb, app, privateArcade, "basic", author.Id)
		scenario.URL = "/user/changelog?user=" + author.Id
		scenario.Headers = map[string]string{"Authorization": "Bearer " + viewerToken}
	}
	scenario.AfterTestFunc = func(tb testing.TB, _ *tests.TestApp, res *http.Response) {
		if res.Header.Get("Cache-Control") != "private, no-store" {
			tb.Fatalf("authenticated changelog must not be cached")
		}
		payload := decodeJSON(tb, res)
		assertJSONNumber(tb, payload["total"], 1)
		item := payload["items"].([]any)[0].(map[string]any)
		if item["arcade_name"] != "Public Arcade" || item["from"] != "before" || item["log"] == nil {
			tb.Fatalf("private arcade leaked to another viewer: %#v", item)
		}
	}
	scenario.Test(t)
}

func TestGetUserChangelog_InvalidAuthorizationCannotGetDetails(t *testing.T) {
	scenario := tests.ApiScenario{
		Name:            "invalid bearer token cannot get profile detail",
		Method:          http.MethodGet,
		ExpectedStatus:  http.StatusUnauthorized,
		ExpectedContent: []string{`"error":"authentication required"`},
		TestAppFactory:  func(tb testing.TB) *tests.TestApp { return newUserFetchTestApp(tb) },
		Headers:         map[string]string{"Authorization": "Bearer invalid"},
	}
	scenario.BeforeTestFunc = func(tb testing.TB, app *tests.TestApp, _ *core.ServeEvent) {
		_, user := createAuthUser(tb, app, true)
		scenario.URL = "/user/changelog?user=" + user.Id
	}
	scenario.Test(t)
}

func TestRestrictedReviewersOnlySeePublicHistorySummaries(t *testing.T) {
	app := newUserFetchTestApp(t)
	_, author := createAuthUser(t, app, true)
	token, viewer := createAuthUser(t, app, true)
	accessfixture.Grant(t, app, viewer, "admin")
	for _, public := range []bool{false, true} {
		arcade := seedUserChangelogArcade(t, app, author.Id, public, "Test venue")
		seedUserChangelog(t, app, arcade, "basic", author.Id)
	}
	headers := map[string]string{"Authorization": "Bearer " + token}
	path := "/user/changelog?user=" + author.Id
	get := func() []any {
		t.Helper()
		res := doUserRequest(t, app, http.MethodGet, path, headers, "")
		if res.StatusCode != http.StatusOK {
			t.Fatalf("history status = %d", res.StatusCode)
		}
		return decodeJSON(t, res)["items"].([]any)
	}
	if rows := get(); len(rows) != 2 {
		t.Fatalf("active reviewer saw %d rows", len(rows))
	}
	seedUserBanForUserTest(t, app, viewer.Id, hashNormalizedEmailForUserTest(viewer.Email()), "restricted", time.Time{})
	if rows := get(); len(rows) != 1 || rows[0].(map[string]any)["by"] != nil {
		t.Fatalf("restricted history = %v", rows)
	}
	res := doUserRequest(t, app, http.MethodGet, path+"&bot=all", headers, "")
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("restricted bot history status = %d", res.StatusCode)
	}
}
