package delegation_test

import (
	"strings"
	"testing"

	"github.com/ericbaek/musecat-backend-core/delegation"
	"github.com/ericbaek/musecat-backend-core/handlers/user"
	"github.com/pocketbase/pocketbase/core"
)

// The pilot consent page continues without asking only when this account already
// granted every requested scope under the current client configuration.
func TestConsentReportsExistingApproval(t *testing.T) {
	f := newFixture(t)
	h := f.begin("chuniinfo", callback, "games:read")
	if f.read(h, f.token, 200)["approved"] != false {
		t.Fatal("first request reported as approved")
	}
	f.decision(h, f.token, true, []string{"games:read"}, 200)
	if f.read(f.begin("chuniinfo", callback, "games:read"), f.token, 200)["approved"] != true {
		t.Fatal("same scopes not recognized as approved")
	}
	if f.read(f.begin("chuniinfo", callback, "games:read favorites:read"), f.token, 200)["approved"] != false {
		t.Fatal("new scope skipped consent")
	}
	other, _ := f.newUser()
	if f.read(f.begin("chuniinfo", callback, "games:read"), other, 200)["approved"] != false {
		t.Fatal("another account inherited approval")
	}
	delegation.RevokeGrant(f.app, f.user.Id, firstGrant(t, f))
	if f.read(f.begin("chuniinfo", callback, "games:read"), f.token, 200)["approved"] != false {
		t.Fatal("revoked grant reported as approved")
	}
}

// The consent page previews the real values and marks items the user keeps private.
func TestConsentPreviewAndOwnDataEndpoints(t *testing.T) {
	f := newFixture(t)
	c, err := f.app.FindCollectionByNameOrId("user_info")
	if err != nil {
		t.Fatal(err)
	}
	info := core.NewRecord(c)
	info.Id = f.user.Id
	info.Set("nickname", "Pilot cat")
	info.Set("favorite_visibility", "private")
	info.Set("visit_visibility", "summary")
	info.Set("series_public", true)
	if err = f.app.Save(info); err != nil {
		t.Fatal(err)
	}
	consent := f.read(f.begin("chuniinfo", callback, strings.Join(allScopes, " ")), f.token, 200)
	preview, _ := consent["preview"].(map[string]any)
	favorites, _ := preview["favorites"].(map[string]any)
	games, _ := preview["games"].(map[string]any)
	visits, _ := preview["visits"].(map[string]any)
	if favorites["private"] != true || games["private"] != false || visits["private"] != false || preview["profile"] != nil {
		t.Fatal("unexpected preview", consent)
	}
	if consent["policy_uri"] != "https://partner.example/privacy" {
		t.Fatal("client links missing", consent)
	}
	at := f.exchange(f.authorize("favorites:read", "visits:read", "games:read"), verifier, 200)["access_token"].(string)
	// Private favorites are shared after consent (OIDC-SCOPES.md decision 2).
	if items, ok := f.access(at, "/developer/v1/me/favorites", 200)["items"].([]any); !ok || items == nil {
		t.Fatal("favorites missing")
	}
	v := f.access(at, "/developer/v1/me/visits", 200)
	if _, ok := v["arcades"]; !ok || v["visit_days"] != nil || v["timeline"] != nil {
		t.Fatal("visit projection", v)
	}
}

func TestOIDCProfileClaims(t *testing.T) {
	f := newFixture(t)
	setupOIDC(t, f)
	code := signinCode(t, f, []string{delegation.OpenID, delegation.Profile})
	tokens, err := f.m.Exchange(f.app, "signin", delegation.TokenInput{GrantType: "authorization_code", Code: code, RedirectURI: callback, Verifier: verifier})
	if err != nil {
		t.Fatal(err)
	}
	info := f.access(tokens.AccessToken, "/oauth/userinfo", 200)
	username := f.user.GetString("username")
	if info["preferred_username"] != username || info["profile"] != "https://musecat.example/p/"+username || info["musecat_level"] == nil {
		t.Fatal(info)
	}
	for _, private := range []string{"email", "id", "bio", "favorite_arcades", "visit_stats"} {
		if info[private] != nil {
			t.Fatal("unapproved field", private, info)
		}
	}
}

func TestPilotClientConfiguration(t *testing.T) {
	base := delegation.Client{ID: "app", Name: "App", Secret: secret, RedirectURIs: []string{callback}, Scopes: []string{delegation.OpenID}, PolicyURI: "https://partner.example/privacy"}
	cases := map[string]func(*delegation.Client){
		"general account": func(c *delegation.Client) { c.Scopes = []string{"account:access"} },
		"legacy profile":  func(c *delegation.Client) { c.Scopes = []string{"profile:read"} },
		"write scope":     func(c *delegation.Client) { c.Scopes = []string{"arcade:report:create"} },
		"no policy":       func(c *delegation.Client) { c.PolicyURI = "" },
		"insecure logo":   func(c *delegation.Client) { c.LogoURI = "http://partner.example/logo.png" },
		"query in terms":  func(c *delegation.Client) { c.TermsURI = "https://partner.example/terms?x=1" },
	}
	for name, mutate := range cases {
		c := base
		mutate(&c)
		if _, err := delegation.NewManager("https://api.musecat.example", "https://musecat.example/oauth/authorize", []delegation.Client{c}, user.CheckActiveUser); err == nil {
			t.Error(name, "accepted")
		}
	}
	dev := base
	dev.PolicyURI, dev.Development = "", true
	if _, err := delegation.NewManager("https://api.musecat.example", "https://musecat.example/oauth/authorize", []delegation.Client{dev}, user.CheckActiveUser); err != nil {
		t.Error("development client without policy rejected", err)
	}
}
