package user_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pocketbase/pocketbase/core"

	"github.com/ericbaek/musecat-backend-core/service/access"
	"github.com/ericbaek/musecat-backend-core/service/access/roles"
	"github.com/ericbaek/musecat-backend-core/service/awards"
	"github.com/ericbaek/musecat-backend-core/testutil/accessfixture"
)

func TestSelfCapabilitiesAreLiveAndPrivate(t *testing.T) {
	app := newUserFetchTestApp(t)
	token, user := createAuthUser(t, app, true)
	for _, field := range []string{"tags", "owns"} {
		if user.Collection().Fields.GetByName(field) != nil {
			t.Fatalf("legacy user.%s still in bootstrap schema", field)
		}
	}
	headers := map[string]string{"Authorization": "Bearer " + token}
	read := func(url string, h map[string]string) map[string]any {
		t.Helper()
		res := doUserRequest(t, app, http.MethodGet, url, h, "")
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s status %d", url, res.StatusCode)
		}
		if url == "/user/me" && !strings.Contains(res.Header.Get("Cache-Control"), "no-store") {
			t.Fatal("self profile must not be cached")
		}
		return decodeJSON(t, res)
	}
	get := func() (map[string]any, map[string]any) {
		t.Helper()
		profile := read("/user/me", headers)
		caps, ok := profile["capabilities"].(map[string]any)
		if !ok {
			t.Fatal("missing self capabilities")
		}
		ids, ok := caps["official_arcade_ids"].([]any)
		if !ok || (len(ids) > 0) != (caps["official_account"] == true) {
			t.Fatal("owner scope must be an explicit array matching the current assignment")
		}
		return profile, caps
	}
	if _, err := awards.GrantManual(app, user.Id, awards.AwardDeveloper, "", ""); err != nil {
		t.Fatal(err)
	}
	profile, caps := get()
	if caps["admin"] != false || caps["moderate"] != false || caps["issue_bot_key"] != false || containsString(profile["tag"], "developer") {
		t.Fatal("display award became an internal role")
	}
	a := seedVisitArcade(t, app, "Asia/Seoul")
	b := seedVisitArcade(t, app, "Asia/Tokyo")
	accessfixture.Membership(t, app, user, b.Id, roles.Manager)
	accessfixture.Grant(t, app, user, roles.Designer)
	profile, caps = get()
	if caps["official_account"] != false || caps["moderate"] != false || caps["create_arcade_account"] != true || containsString(profile["owns"], b.Id) {
		t.Fatal("reserved manager or designer gained owner or staff access")
	}
	accessfixture.Own(t, app, user, a.Id)
	accessfixture.Grant(t, app, user, roles.Admin)
	profile, caps = get()
	if !containsString(caps["official_arcade_ids"], a.Id) || containsString(caps["official_arcade_ids"], b.Id) || caps["official_account"] != true || caps["moderate"] != true || caps["inspect_bot_keys"] != true || !containsString(profile["owns"], a.Id) || containsString(profile["owns"], b.Id) {
		t.Fatalf("mixed role projection: %v, %v", caps, profile["owns"])
	}
	for _, h := range []map[string]string{nil, headers} {
		public := read("/user?id="+user.Id, h)
		if _, ok := public["capabilities"]; ok {
			t.Fatal("private capabilities leaked through a profile lookup")
		}
		if public["owns"] != nil {
			t.Fatal("public lookup exposed raw memberships")
		}
	}
	accessfixture.RevokeGrants(t, app, user)
	profile, caps = get()
	if caps["moderate"] != false || caps["inspect_bot_keys"] != false || caps["create_arcade_account"] != false || caps["official_account"] != false || caps["issue_bot_key"] != false || containsString(profile["owns"], a.Id) {
		t.Fatal("revoked grants survived on the same token")
	}
	accessfixture.Grant(t, app, user, roles.Moderator)
	seedUserBanForUserTest(t, app, user.Id, hashNormalizedEmailForUserTest(user.Email()), "restricted", time.Time{})
	restricted := read("/user/me", headers)
	if restricted["capabilities"] != nil || containsString(restricted["tag"], "moderator") {
		t.Fatal("restricted profile advertised privileged actions")
	}
}

func TestBanBatchMatchesAccountAndNormalizedEmailChecks(t *testing.T) {
	app := newUserFetchTestApp(t)
	_, direct := createAuthUser(t, app, true)
	_, email := createAuthUser(t, app, true)
	_, expired := createAuthUser(t, app, true)
	_, allowed := createAuthUser(t, app, true)
	now := time.Now().UTC().Truncate(time.Second)
	if _, err := access.UpsertBan(app, direct, "by account", time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, err := access.UpsertBan(app, expired, "expired", now); err != nil {
		t.Fatal(err)
	}
	seedUserBanForUserTest(t, app, "emailonly123456", access.EmailHash("  "+strings.ToUpper(email.Email())+"  "), "matched by email", now.Add(time.Minute))
	accounts := []*core.Record{direct, email, expired, allowed}
	emails := map[string]string{}
	for _, u := range accounts {
		emails[u.Id] = u.Email()
	}
	blocked, err := access.BannedAccounts(app, emails, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range accounts {
		ban, err := access.ActiveBan(app, u, now)
		want := u == direct || u == email
		if err != nil || blocked[u.Id] != want || (ban != nil) != want {
			t.Fatalf("batch=%t direct=%t want=%t err=%v", blocked[u.Id], ban != nil, want, err)
		}
	}
}
