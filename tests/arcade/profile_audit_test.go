package arcade_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/pocketbase/pocketbase/tools/types"

	"github.com/ericbaek/musecat-backend-core/service/xp"
	"github.com/ericbaek/musecat-backend-core/testutil/accessfixture"
)

const profileAuditURL = "/moderation/user/profile?user="

func TestProfileAuditRequiresCurrentStaff(t *testing.T) {
	app := newArcadeTestApp(t)
	member, target := createAuthUser(t, app)
	admin, adminUser := createAuthUserWithGrants(t, app, "admin")
	moderator, mod := createAuthUserWithGrants(t, app, "moderator")
	path := profileAuditURL + target.Id

	moderationRead(t, app, path, "", "", 401)
	moderationRead(t, app, path, member, "", 403)
	for _, role := range []string{"designer", "owner", "founding_supporter"} {
		token, _ := createAuthUserWithGrants(t, app, role)
		moderationRead(t, app, path, token, "", 403)
	}
	moderationRead(t, app, profileAuditURL, admin, "", 400)
	moderationRead(t, app, profileAuditURL+"aaaaaaaaaaaaaaa", admin, "", 404)
	res := executeJSONRequest(t, app, http.MethodGet, path, "", reviewBearer(admin))
	if res.StatusCode != http.StatusOK || res.Header.Get("Cache-Control") != "private, no-store" {
		t.Fatalf("unexpected audit response %d %v", res.StatusCode, res.Header)
	}
	data := decodeJSONMap(t, res)
	ledger := data["xp"].(map[string]any)
	if data["withdrawn"] != false || data["withdrawn_at"] != nil || data["first_edit"] != nil || data["last_edit"] != nil || data["restriction"] != "none" || ledger["total"] != float64(0) || len(ledger["sources"].([]any)) != 0 || len(data["arcades"].([]any)) != 0 {
		t.Fatalf("bad empty audit: %#v", data)
	}
	moderationRead(t, app, path, moderator, "", 200)
	accessfixture.RevokeGrants(t, app, mod)
	moderationRead(t, app, path, moderator, "", 403)
	seedUserBan(t, app, adminUser.Id, hashNormalizedEmailForTest(adminUser.Email()), "restricted", time.Time{})
	moderationRead(t, app, path, admin, "", 403)
}

func TestProfileAuditFollowsImmutableEditorAndLedger(t *testing.T) {
	app := newArcadeTestApp(t)
	staff, _ := createAuthUserWithGrants(t, app, "moderator")
	token, target := createAuthUser(t, app)
	reporter, member := createAuthUser(t, app)
	path := profileAuditURL + target.Id
	public, _ := seedPublicArcade(t, app, member.Id, arcadeSeed{Name: "Public"})
	private, _ := seedArcade(t, app, member.Id, arcadeSeed{Name: "Staff-visible draft"})
	first := time.Now().UTC().Add(-time.Hour)
	last := first.Add(time.Minute)
	change := seedArcadeChangelog(t, app, public, "game", target.Id, first)
	seedArcadeChangelog(t, app, public, "game", target.Id, first.Add(time.Second))
	seedArcadeChangelog(t, app, private, "memo", target.Id, last)
	seedArcadeChangelog(t, app, public, "basic", member.Id, last.Add(time.Hour))
	seedUserReport(t, app, member.Id, target.Id, "private report reason", "processing")
	seedUserReport(t, app, member.Id, target.Id, "closed", "done")
	seedUserReport(t, app, target.Id, member.Id, "outgoing", "waiting")
	body := fmt.Sprintf(`{"arcade":%q,"changelog":%q,"message":"private report text"}`, public, change)
	assertContractStatus(t, executeJSONRequest(t, app, http.MethodPost, "/arcade/edit_report", body, reviewBearer(reporter)), 200)

	// The first 12 XP predate the ledger. Neither the ledger sum nor another
	// account's grants may replace the stored balance.
	seedSupporterLedgerEntry(t, app, target.Id, xp.ArcadeEditGrantKind(public, "game", first), 12, 14, first)
	seedSupporterLedgerEntry(t, app, target.Id, xp.ArcadeVisitKind("private-visit"), 14, 19, first)
	seedSupporterLedgerEntry(t, app, target.Id, "xp:community:post:hidden-post", 19, 21, first)
	seedSupporterLedgerEntry(t, app, target.Id, "xp:community-revoke:post:hidden-post", 21, 19, last)
	seedSupporterLedgerEntry(t, app, member.Id, xp.CheckInKind("2026-05-05"), 0, 1, first)
	seedUserLevelExp(t, app, target.Id, 19)
	before := moderationRead(t, app, path, staff, "", 200)
	if before["withdrawn"] != false || before["withdrawn_at"] != nil || before["joined"] != target.GetString("created") || before["joined"] == "" {
		t.Fatalf("missing signup: %v", before)
	}
	assertContractStatus(t, executeJSONRequest(t, app, http.MethodPost, "/user/withdraw", `{"password":"secret123","reason":"private withdrawal reason"}`, reviewBearer(token)), 200)
	after := moderationRead(t, app, path, staff, "", 200)
	stored, err := app.FindRecordById("user", target.Id)
	if err != nil {
		t.Fatal(err)
	}
	if after["user"] != target.Id || after["joined"] != before["joined"] || after["withdrawn"] != true || after["withdrawn_at"] != stored.GetString("withdrawnAt") || after["withdrawn_at"] == "" || after["restriction"] != "cooldown" || after["restricted_until"] == nil {
		t.Fatalf("incomplete lifecycle: %v", after)
	}
	for _, key := range []string{"xp", "arcades", "reports", "edit_count", "first_edit", "last_edit"} {
		if !reflect.DeepEqual(before[key], after[key]) {
			t.Fatalf("%s changed after withdrawal: %v", key, after)
		}
	}
	if after["first_edit"] != first.Format(types.DefaultDateLayout) || after["last_edit"] != last.Format(types.DefaultDateLayout) || after["edit_count"] != float64(3) || after["arcade_count"] != float64(2) {
		t.Fatalf("incorrect edit scope: %v", after)
	}
	arcades := after["arcades"].([]any)
	if len(arcades) != 2 || arcades[0].(map[string]any)["id"] != public || arcades[0].(map[string]any)["contribution_xp"] != float64(2) || arcades[1].(map[string]any)["public"] != false || arcades[1].(map[string]any)["edit_count"] != float64(1) {
		t.Fatalf("wrong arcade credit: %v", arcades)
	}
	reports := after["reports"].(map[string]any)
	if reports["user_total"] != float64(2) || reports["user_open"] != float64(1) || reports["edit_total"] != float64(1) || reports["edit_open"] != float64(1) {
		t.Fatalf("incorrect reports: %v", reports)
	}
	ledger := after["xp"].(map[string]any)
	if ledger["total"] != float64(19) || ledger["level"] != float64(xp.LevelFromExp(19)) {
		t.Fatalf("wrong balance: %v", ledger)
	}
	sources := ledger["sources"].([]any)
	if len(sources) != 3 || sources[0].(map[string]any)["source"] != "visit" || sources[2].(map[string]any)["source"] != "post" || sources[2].(map[string]any)["earned"] != float64(2) || sources[2].(map[string]any)["revoked"] != float64(2) {
		t.Fatalf("incorrect grants: %v", sources)
	}
	raw, _ := json.Marshal(after)
	for _, value := range []string{target.Email(), target.GetString("username"), member.Id, "private withdrawal reason", "private report", "private-visit", "hidden-post", "xp:", "hashed_email", "withdrawReason"} {
		if strings.Contains(string(raw), value) {
			t.Fatalf("unexpected private value %q in audit: %s", value, raw)
		}
	}
	moderationRead(t, app, path, reporter, "", 403)
	publicProfile := decodeJSONMap(t, executeJSONRequest(t, app, http.MethodGet, "/user?id="+target.Id, "", reviewBearer(reporter)))
	for _, field := range []string{"withdrawnAt", "withdrawn_at", "restriction", "xp", "reports", "first_edit", "last_edit"} {
		if _, present := publicProfile[field]; present {
			t.Fatalf("audit leaked into public profile: %s", field)
		}
	}
}

func TestProfileAuditDoesNotInferWithdrawalTimeOrModeration(t *testing.T) {
	app := newArcadeTestApp(t)
	staff, _ := createAuthUserWithGrants(t, app, "admin")
	_, user := createAuthUser(t, app)
	user.Set("withdrawn", true)
	if err := app.Save(user); err != nil {
		t.Fatal(err)
	}
	path := profileAuditURL + user.Id
	seedUserBan(t, app, user.Id, hashNormalizedEmailForTest(user.Email()), "old ban", time.Now().Add(-time.Hour))
	old := moderationRead(t, app, path, staff, "", 200)
	if old["withdrawn"] != true || old["withdrawn_at"] != nil || old["restriction"] != "none" || old["restricted_until"] != nil {
		t.Fatalf("expired ban or invented date: %v", old)
	}
	seedUserBan(t, app, user.Id, hashNormalizedEmailForTest(user.Email()), "existing ban", time.Time{})
	blocked := moderationRead(t, app, path, staff, "", 200)
	if blocked["restriction"] != "permanent" || blocked["restricted_until"] != nil {
		t.Fatalf("lost permanent block: %v", blocked)
	}
}
