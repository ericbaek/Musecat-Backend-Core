// Package delegation implements Musecat-issued, scope-limited OAuth grants.
package delegation

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/pocketbase/pocketbase/core"
	"io"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
)

const (
	Registrations = "oauth_client_registration"
	Grants        = "oauth_grant"
	Requests      = "oauth_authorization_request"
	Codes         = "oauth_authorization_code"
	Tokens        = "oauth_delegated_token"
	AccessSeconds = 600

	GamesRead     = "games:read"
	FavoritesRead = "favorites:read"
	VisitsRead    = "visits:read"
	ArcadeRead    = "arcade:read"
)

// scopeLabels is the complete read-only pilot scope set. Write and general account
// delegation are intentionally absent: a client configured with them fails startup.
var scopeLabels = map[string]string{
	OpenID:        "Sign in to this app with your Musecat account",
	Profile:       "Read your nickname, profile image, level, country and profile link",
	GamesRead:     "Read the games you play",
	FavoritesRead: "Read your favorite arcades",
	VisitsRead:    "Read your arcade visit summary",
	ArcadeRead:    "Read public arcade information",
}
var identifier = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,127}$`)
var pkce = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
var verifierPattern = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)

type Client struct {
	Development    bool     `json:"development,omitempty"`
	AllowedUserIDs []string `json:"allowed_user_ids,omitempty"`
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Description    string   `json:"description"`
	Secret         string   `json:"secret"`
	RedirectURIs   []string `json:"redirect_uris"`
	Scopes         []string `json:"scopes"`
	// SecretHash is the hex SHA-256 of an already generated secret. Dynamic
	// registrations (Developer Center) supply it instead of Secret so plaintext
	// never leaves the one-time generation response.
	SecretHash string `json:"-"`
	// OwnerID is set only for console-managed clients. Never expose it to the
	// caller or allow a static configuration to claim a dynamic app's owner.
	OwnerID string `json:"-"`
	// CheckRegistration is an optional live policy for console test clients.
	// Its database checks run for pending requests and existing grants alike.
	CheckRegistration func(core.App) error `json:"-"`
	// LogoURI, PolicyURI and TermsURI are shown on the consent page. Production
	// clients must publish a privacy policy before users can be asked to connect.
	LogoURI   string `json:"logo_uri,omitempty"`
	PolicyURI string `json:"policy_uri,omitempty"`
	TermsURI  string `json:"tos_uri,omitempty"`
}
type registeredClient struct {
	Client
	secretHash  string
	fingerprint string
}

// Manager keeps a static client set from the executable configuration plus a
// dynamic set supplied through Reload. Lookups are lock-protected so approved
// Developer Center applications activate without a restart.
type Manager struct {
	oidcKeys                  []oidcKey
	issuer                    string
	consentURL                string
	static                    []Client
	mu                        sync.RWMutex
	clients                   map[string]registeredClient
	nextReload, appliedReload uint64
	checkUser                 func(core.App, *core.Record) error
}

func (m *Manager) lookup(id string) (registeredClient, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.clients[id]
	return c, ok
}
func (m *Manager) snapshot() map[string]registeredClient {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[string]registeredClient, len(m.clients))
	for k, v := range m.clients {
		out[k] = v
	}
	return out
}

// ClientInfo is the public projection of a registered client; no secret material.
type ClientInfo struct {
	ID, Name, Description        string
	LogoURI, PolicyURI, TermsURI string
	RedirectURIs, Scopes         []string
}

// Issuer is the configured authorization server issuer (empty when disabled).
func (m *Manager) Issuer() string {
	if m == nil {
		return ""
	}
	return m.issuer
}

// ConsentOrigin is the HTTPS origin of the configured consent application, i.e. the
// Musecat web deployment. Executables may use it to derive callback URLs.
func (m *Manager) ConsentOrigin() string {
	if m == nil {
		return ""
	}
	u, err := url.Parse(m.consentURL)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func (m *Manager) Client(id string) (ClientInfo, bool) {
	if m == nil {
		return ClientInfo{}, false
	}
	c, ok := m.lookup(id)
	if !ok {
		return ClientInfo{}, false
	}
	return ClientInfo{ID: c.ID, Name: c.Name, Description: c.Description, LogoURI: c.LogoURI, PolicyURI: c.PolicyURI, TermsURI: c.TermsURI, RedirectURIs: append([]string(nil), c.RedirectURIs...), Scopes: append([]string(nil), c.Scopes...)}, true
}

type OAuthError struct {
	Code   string
	Status int
}

func (e *OAuthError) Error() string { return e.Code }
func oauthError(code string) error  { return &OAuthError{Code: code, Status: 400} }
func hash(v string) string          { s := sha256.Sum256([]byte(v)); return hex.EncodeToString(s[:]) }
func random() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic("secure randomness unavailable")
	}
	return base64.RawURLEncoding.EncodeToString(b)
}
func same(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }
func validHTTPS(raw string) bool {
	if len(raw) > 2048 {
		return false
	}
	u, e := url.Parse(raw)
	return e == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Fragment == "" && u.RawQuery == "" && !u.ForceQuery
}
func uniqueScopes(values []string, allowed []string) ([]string, error) {
	if len(values) == 0 || len(values) > len(scopeLabels) {
		return nil, oauthError("invalid_scope")
	}
	seen := map[string]bool{}
	result := []string{}
	for _, s := range values {
		if scopeLabels[s] == "" || seen[s] || !contains(allowed, s) {
			return nil, oauthError("invalid_scope")
		}
		seen[s] = true
		result = append(result, s)
	}
	sort.Strings(result)
	return result, nil
}
func contains(values []string, v string) bool {
	for _, s := range values {
		if s == v {
			return true
		}
	}
	return false
}
func NewManager(issuer, consentURL string, clients []Client, check func(core.App, *core.Record) error) (*Manager, error) {
	if !validHTTPS(issuer) || !validHTTPS(consentURL) || check == nil {
		return nil, fmt.Errorf("invalid OAuth issuer, consent URL, or account policy")
	}
	origin, _ := url.Parse(issuer)
	if origin.Path != "" && origin.Path != "/" {
		return nil, fmt.Errorf("OAuth issuer must be an origin")
	}
	m := &Manager{issuer: strings.TrimSuffix(issuer, "/"), consentURL: consentURL, static: append([]Client(nil), clients...), checkUser: check}
	built, err := buildClients(m.issuer, clients, nil)
	if err != nil {
		return nil, err
	}
	m.clients = built
	return m, nil
}

// Reload stages the combined registry inside the caller's transaction. The
// in-memory client set changes only after the matching epochs are committed.
// A delayed callback may not replace a newer committed registry.
func (m *Manager) Reload(app core.App, dynamic []Client) error {
	if m == nil {
		return fmt.Errorf("OAuth delegation is not configured")
	}
	built, err := buildClients(m.issuer, m.static, dynamic)
	if err != nil {
		return err
	}
	return app.RunInTransaction(func(tx core.App) error {
		if err := synchronizeRegistrations(tx, built); err != nil {
			return err
		}
		m.mu.Lock()
		m.nextReload++
		seq := m.nextReload
		m.mu.Unlock()
		tx.TxInfo().OnComplete(func(err error) error {
			if err == nil {
				m.mu.Lock()
				if m.appliedReload < seq {
					m.clients = built
					m.appliedReload = seq
				}
				m.mu.Unlock()
			}
			return nil
		})
		return nil
	})
}

// Check validates a prospective dynamic set against the static set without swapping.
func (m *Manager) Check(dynamic []Client) error {
	if m == nil {
		return fmt.Errorf("OAuth delegation is not configured")
	}
	_, err := buildClients(m.issuer, m.static, dynamic)
	return err
}

func buildClients(issuer string, static, dynamic []Client) (map[string]registeredClient, error) {
	if len(static)+len(dynamic) > 128 {
		return nil, fmt.Errorf("too many OAuth clients")
	}
	out := map[string]registeredClient{}
	for _, c := range append(append([]Client(nil), static...), dynamic...) {
		c.RedirectURIs = append([]string(nil), c.RedirectURIs...)
		c.AllowedUserIDs = append([]string(nil), c.AllowedUserIDs...)
		secretHash := c.SecretHash
		if c.Secret != "" {
			if len(c.Secret) < 32 || len(c.Secret) > 256 {
				return nil, fmt.Errorf("invalid OAuth client configuration")
			}
			secretHash = hash(c.Secret)
		}
		if !identifier.MatchString(c.ID) || c.Name == "" || len(c.Name) > 128 || len(c.Description) > 1024 || len(secretHash) != 64 || len(c.RedirectURIs) == 0 || len(c.RedirectURIs) > 16 {
			return nil, fmt.Errorf("invalid OAuth client configuration")
		}
		if _, ok := out[c.ID]; ok {
			return nil, fmt.Errorf("duplicate OAuth client")
		}
		for _, u := range []string{c.LogoURI, c.PolicyURI, c.TermsURI} {
			if u != "" && !validHTTPS(u) {
				return nil, fmt.Errorf("invalid OAuth client link")
			}
		}
		if !c.Development && c.PolicyURI == "" {
			return nil, fmt.Errorf("OAuth production clients require policy_uri")
		}
		seen := map[string]bool{}
		for _, u := range c.RedirectURIs {
			if (!validHTTPS(u) && !(c.Development && validLoopbackRedirect(u))) || seen[u] {
				return nil, fmt.Errorf("invalid OAuth redirect URI")
			}
			seen[u] = true
		}
		all := []string{}
		for s := range scopeLabels {
			all = append(all, s)
		}
		scopes, e := uniqueScopes(c.Scopes, all)
		if e != nil {
			return nil, fmt.Errorf("invalid OAuth client scopes")
		}
		c.Scopes = scopes
		// The fingerprint covers the secret hash rather than the plaintext so static and
		// dynamic registrations with identical material produce identical epochs.
		c.Secret = secretHash
		c.SecretHash = ""
		encoded, _ := json.Marshal(struct {
			Issuer string
			Client Client
		}{issuer, c})
		rc := registeredClient{Client: c, secretHash: secretHash, fingerprint: hash(string(encoded))}
		rc.Secret = ""
		out[c.ID] = rc
	}
	return out, nil
}

// ParseConfig is used only at executable composition roots; no ambient env reads.
func ParseConfig(raw, issuer, consentURL string, check func(core.App, *core.Record) error) (*Manager, error) {
	if strings.TrimSpace(raw) == "" {
		if issuer != "" || consentURL != "" {
			return nil, fmt.Errorf("OAuth clients are required")
		}
		return nil, nil
	}
	var clients []Client
	d := json.NewDecoder(strings.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&clients); err != nil {
		return nil, fmt.Errorf("invalid OAuth clients JSON")
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		return nil, fmt.Errorf("invalid OAuth clients JSON")
	}
	return NewManager(issuer, consentURL, clients, check)
}
func (m *Manager) AuthenticateClient(id, secret string) error {
	return m.authenticateClient(nil, id, secret)
}

// AuthenticateRequest checks the committed registration as well as the secret.
// A cached client may outlive its owner's membership or a key rotation.
func (m *Manager) AuthenticateRequest(app core.App, id, secret string) error {
	if app == nil {
		return &OAuthError{Code: "temporarily_unavailable", Status: 503}
	}
	return m.authenticateClient(app, id, secret)
}

func (m *Manager) authenticateClient(app core.App, id, secret string) error {
	if m == nil {
		return &OAuthError{Code: "temporarily_unavailable", Status: 503}
	}
	c, ok := m.lookup(id)
	if !ok || !same(c.secretHash, hash(secret)) {
		return &OAuthError{Code: "invalid_client", Status: 401}
	}
	if app != nil && c.OwnerID != "" {
		if _, err := m.clientHash(app, c); err != nil {
			return &OAuthError{Code: "invalid_client", Status: 401}
		}
	}
	return nil
}
func (m *Manager) Metadata() map[string]any {
	if m == nil {
		return nil
	}
	scopes := []string{}
	for s := range scopeLabels {
		if (s == OpenID || s == Profile) && !m.OIDCEnabled() {
			continue
		}
		scopes = append(scopes, s)
	}
	sort.Strings(scopes)
	return map[string]any{"issuer": m.issuer, "authorization_endpoint": m.issuer + "/oauth/authorize", "token_endpoint": m.issuer + "/oauth/token", "revocation_endpoint": m.issuer + "/oauth/revoke", "response_types_supported": []string{"code"}, "grant_types_supported": []string{"authorization_code", "refresh_token"}, "token_endpoint_auth_methods_supported": []string{"client_secret_basic"}, "code_challenge_methods_supported": []string{"S256"}, "authorization_response_iss_parameter_supported": true, "scopes_supported": scopes}
}

// CheckUser revalidates queued account-owned work against the current restrictions.
func (m *Manager) CheckUser(app core.App, user *core.Record) error {
	if m == nil || user == nil {
		return oauthError("access_denied")
	}
	return m.checkUser(app, user)
}

func (c Client) AllowsUser(userID string) bool {
	if !c.Development {
		return true
	}
	return userID != "" && contains(c.AllowedUserIDs, userID)
}
func validLoopbackRedirect(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.ForceQuery {
		return false
	}
	switch strings.ToLower(u.Hostname()) {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}
