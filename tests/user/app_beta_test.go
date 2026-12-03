package user_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"

	userhandler "github.com/ericbaek/musecat-backend-core/handlers/user"
	"github.com/ericbaek/musecat-backend-core/service/appbeta"
	"github.com/ericbaek/musecat-backend-core/service/usernotification"
	"github.com/ericbaek/musecat-backend-core/service/xp"
	"github.com/ericbaek/musecat-backend-core/testutil"
)

func newAppBetaTestApp(tb testing.TB) *tests.TestApp {
	app := testutil.NewTestApp(tb)
	userhandler.RegisterHooks(app)
	appbeta.RegisterHooks(app)
	app.OnServe().BindFunc(func(se *core.ServeEvent) error {
		group := se.Router.Group("/user/app-beta").Bind(apis.RequireAuth("user"), userhandler.RequireActiveUser())
		group.GET("", userhandler.GetAppBeta)
		group.PUT("", userhandler.SaveAppBetaInterest)
		group.DELETE("", userhandler.DeleteAppBetaInterest)
		group.PUT("/level-alert", userhandler.SaveAppBetaLevelAlert)
		return se.Next()
	})
	return app
}

func setAppBetaExp(tb testing.TB, app core.App, userID string, exp int) {
	tb.Helper()
	rec, err := app.FindRecordById(xp.CollectionUserLevel, userID)
	if err != nil {
		col, err := app.FindCollectionByNameOrId(xp.CollectionUserLevel)
		if err != nil {
			tb.Fatal(err)
		}
		rec = core.NewRecord(col)
		rec.Set("id", userID)
		rec.Set("user", userID)
	}
	rec.Set("exp", exp)
	if err := app.Save(rec); err != nil {
		tb.Fatal(err)
	}
}

func appBetaNotices(tb testing.TB, app core.App, userID string) []*core.Record {
	tb.Helper()
	rows, err := app.FindRecordsByFilter(usernotification.Inbox, "user={:user} && kind={:kind}", "", 0, 0, dbx.Params{"user": userID, "kind": usernotification.AppBetaLevelKind})
	if err != nil {
		tb.Fatal(err)
	}
	return rows
}

func TestAppBetaInterestRequiresLevel(t *testing.T) {
	app := newAppBetaTestApp(t)
	token, user := createAuthUser(t, app, true)
	headers := map[string]string{"Authorization": "Bearer " + token}
	setAppBetaExp(t, app, user.Id, xp.LevelBaseExp(appbeta.RequiredLevel)-3)

	state := decodeJSON(t, doUserRequest(t, app, http.MethodGet, "/user/app-beta", headers, ""))
	if state["eligible"] != false || state["level"] != float64(appbeta.RequiredLevel-1) || state["expToRequired"] != float64(3) || state["interest"] != nil {
		t.Fatalf("unexpected ineligible state: %v", state)
	}

	res := doUserRequest(t, app, http.MethodPut, "/user/app-beta", headers, `{"platform":"ios","deviceModel":"iPhone 15 Pro","osVersion":"26.1"}`)
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 below the required level, got %d", res.StatusCode)
	}
	if rec, _ := appbeta.FindInterest(app, user.Id); rec != nil {
		t.Fatal("interest must not be stored below the required level")
	}
}

func TestAppBetaInterestSaveUpdateDelete(t *testing.T) {
	app := newAppBetaTestApp(t)
	token, user := createAuthUser(t, app, true)
	headers := map[string]string{"Authorization": "Bearer " + token}
	setAppBetaExp(t, app, user.Id, xp.LevelBaseExp(18))

	for _, body := range []string{
		`{"platform":"windows","deviceModel":"PC"}`,
		`{"platform":"ios","deviceModel":"   "}`,
		`{"platform":"ios","deviceModel":"` + strings.Repeat("a", 81) + `"}`,
	} {
		if res := doUserRequest(t, app, http.MethodPut, "/user/app-beta", headers, body); res.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s, got %d", body, res.StatusCode)
		}
	}

	state := decodeJSON(t, doUserRequest(t, app, http.MethodPut, "/user/app-beta", headers, `{"platform":"ios","deviceModel":"  iPhone  15 Pro ","osVersion":"26.1"}`))
	interest, _ := state["interest"].(map[string]any)
	if state["eligible"] != true || interest["platform"] != "ios" || interest["deviceModel"] != "iPhone 15 Pro" || interest["osVersion"] != "26.1" {
		t.Fatalf("unexpected saved state: %v", state)
	}

	state = decodeJSON(t, doUserRequest(t, app, http.MethodPut, "/user/app-beta", headers, `{"platform":"android","deviceModel":"Galaxy S25","osVersion":"16"}`))
	interest, _ = state["interest"].(map[string]any)
	if interest["platform"] != "android" || interest["deviceModel"] != "Galaxy S25" {
		t.Fatalf("expected the registration to be replaced: %v", state)
	}
	rows, err := app.FindRecordsByFilter(appbeta.Interests, "user={:user}", "", 0, 0, dbx.Params{"user": user.Id})
	if err != nil || len(rows) != 1 || rows[0].GetInt("level_snapshot") != 18 {
		t.Fatalf("expected one registration with a server level snapshot, got %d rows (%v)", len(rows), err)
	}

	state = decodeJSON(t, doUserRequest(t, app, http.MethodDelete, "/user/app-beta", headers, ""))
	if state["interest"] != nil {
		t.Fatalf("expected registration to be removed: %v", state)
	}
	if res := doUserRequest(t, app, http.MethodDelete, "/user/app-beta", headers, ""); res.StatusCode != http.StatusOK {
		t.Fatalf("repeated delete should succeed, got %d", res.StatusCode)
	}
}

func TestAppBetaLevelAlertNotifiesOnceWhenLevelIsReached(t *testing.T) {
	app := newAppBetaTestApp(t)
	token, user := createAuthUser(t, app, true)
	headers := map[string]string{"Authorization": "Bearer " + token}
	threshold := xp.LevelBaseExp(appbeta.RequiredLevel)
	setAppBetaExp(t, app, user.Id, threshold-10)

	state := decodeJSON(t, doUserRequest(t, app, http.MethodPut, "/user/app-beta/level-alert", headers, ""))
	if state["levelAlert"] != true {
		t.Fatalf("expected level alert to be stored: %v", state)
	}
	decodeJSON(t, doUserRequest(t, app, http.MethodPut, "/user/app-beta/level-alert", headers, ""))
	if rows, _ := app.FindRecordsByFilter(appbeta.LevelAlerts, "user={:user}", "", 0, 0, dbx.Params{"user": user.Id}); len(rows) != 1 {
		t.Fatalf("repeated alert requests must keep one row, got %d", len(rows))
	}

	setAppBetaExp(t, app, user.Id, threshold-1)
	if got := appBetaNotices(t, app, user.Id); len(got) != 0 {
		t.Fatal("no notice before the required level")
	}

	if _, _, err := xp.AwardExpTx(app, user.Id, "test:app-beta", 5, 0); err != nil {
		t.Fatal(err)
	}
	notices := appBetaNotices(t, app, user.Id)
	if len(notices) != 1 {
		t.Fatalf("expected one notice after crossing the level, got %d", len(notices))
	}
	item := usernotification.ItemLocalized(app, notices[0], "ko")
	if item["url"] != usernotification.AppBetaURL || item["title"] == "" {
		t.Fatalf("unexpected notice item: %v", item)
	}
	if !usernotification.Visible(app, user, notices[0]) {
		t.Fatal("notice must be visible to its owner")
	}
	if ok, _ := appbeta.HasLevelAlert(app, user.Id); ok {
		t.Fatal("the alert is consumed once it is sent")
	}

	state = decodeJSON(t, doUserRequest(t, app, http.MethodGet, "/user/app-beta", headers, ""))
	if state["eligible"] != true || state["levelAlert"] != false {
		t.Fatalf("unexpected state after reaching the level: %v", state)
	}
	if res := doUserRequest(t, app, http.MethodPut, "/user/app-beta/level-alert", headers, ""); res.StatusCode != http.StatusConflict {
		t.Fatalf("eligible users cannot request the alert, got %d", res.StatusCode)
	}

	setAppBetaExp(t, app, user.Id, threshold-1)
	setAppBetaExp(t, app, user.Id, threshold+20)
	if got := appBetaNotices(t, app, user.Id); len(got) != 1 {
		t.Fatalf("the notice is sent at most once, got %d", len(got))
	}
}

func TestAppBetaLevelWithoutAlertSendsNothing(t *testing.T) {
	app := newAppBetaTestApp(t)
	_, user := createAuthUser(t, app, true)
	setAppBetaExp(t, app, user.Id, 0)
	setAppBetaExp(t, app, user.Id, xp.LevelBaseExp(appbeta.RequiredLevel))
	if got := appBetaNotices(t, app, user.Id); len(got) != 0 {
		t.Fatalf("users who did not ask are not notified, got %d", len(got))
	}
}

func TestAppBetaRequiresAuthentication(t *testing.T) {
	app := newAppBetaTestApp(t)
	if res := doUserRequest(t, app, http.MethodGet, "/user/app-beta", nil, ""); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", res.StatusCode)
	}
}
