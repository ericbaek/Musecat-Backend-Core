package user_test

import (
	"net/http"
	"testing"

	userhandler "github.com/ericbaek/musecat-backend-core/handlers/user"
	"github.com/pocketbase/dbx"
)

// Legacy values wait for an answer; private and answers given since a first
// run survive a rerun.
func TestVisitVisibilityMigrationIsRerunSafe(t *testing.T) {
	app := newUserFetchTestApp(t)
	set := func(id, v string) {
		t.Helper()
		if _, err := app.DB().NewQuery("UPDATE user_info SET visit_visibility = {:v} WHERE id = {:id}").
			Bind(dbx.Params{"v": v, "id": id}).Execute(); err != nil {
			t.Fatal(err)
		}
	}
	get := func(id string) string {
		t.Helper()
		var v string
		if err := app.DB().NewQuery("SELECT COALESCE(visit_visibility, '') FROM user_info WHERE id = {:id}").
			Bind(dbx.Params{"id": id}).Row(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	ids := map[string]string{}
	for _, legacy := range []string{"full", "summary", "", "private"} {
		_, u := createAuthUser(t, app, true)
		ids[legacy] = u.Id
		set(u.Id, legacy)
	}
	if err := userhandler.MigrateVisitVisibilityToPending(app); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"full": "pending", "summary": "pending", "": "pending", "private": "private"}
	for legacy, id := range ids {
		if got := get(id); got != want[legacy] {
			t.Fatalf("%q migrated to %q, want %q", legacy, got, want[legacy])
		}
	}

	// A member answers public; running the migration again keeps it.
	set(ids["full"], "public")
	if err := userhandler.MigrateVisitVisibilityToPending(app); err != nil {
		t.Fatal(err)
	}
	if got := get(ids["full"]); got != "public" {
		t.Fatalf("rerun reset an answer to %q", got)
	}
	if got := get(ids["private"]); got != "private" {
		t.Fatalf("rerun changed private to %q", got)
	}
}

// The record API cannot set visibility: only the consent endpoint can.
func TestRecordAPICannotSetVisitVisibility(t *testing.T) {
	app := newUserFetchTestApp(t)
	token, u := createAuthUser(t, app, false)
	headers := map[string]string{"Authorization": "Bearer " + token}
	for _, body := range []string{
		`{"id":"` + u.Id + `","nickname":"x","visit_visibility":"public"}`,
		`{"id":"` + u.Id + `","nickname":"x","visit_visibility_notice":1}`,
		`{"id":"` + u.Id + `","nickname":"x","visit_visibility_confirmed_at":"2026-12-15 00:00:00.000Z"}`,
	} {
		res := doUserRequest(t, app, http.MethodPost, "/api/collections/user_info/records", headers, body)
		if res.StatusCode != http.StatusBadRequest {
			t.Fatalf("create with %s: status %d", body, res.StatusCode)
		}
	}
	if _, err := app.FindRecordById("user_info", u.Id); err == nil {
		t.Fatal("user_info was created with a visibility field")
	}
	// Without those fields the owner still creates their record.
	res := doUserRequest(t, app, http.MethodPost, "/api/collections/user_info/records", headers, `{"id":"`+u.Id+`","nickname":"x"}`)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("plain create status %d", res.StatusCode)
	}
}
