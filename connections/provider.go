package connections

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"
)

// Service describes a game data service, not an authentication identity or partner API client.
type Service struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Scopes []string `json:"scopes"`
}

type Provider struct {
	Attribution *RecordLabel `json:"attribution,omitempty"`
	Adapter     string       `json:"adapter,omitempty"`
	Region      string       `json:"region,omitempty"`
	RevokeURL   string       `json:"revoke_url,omitempty"`
	// Development providers are usable only by the owner and explicitly assigned testers.
	Development      bool     `json:"development,omitempty"`
	AllowedUserIDs   []string `json:"allowed_user_ids,omitempty"`
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Issuer           string   `json:"issuer"`
	AuthorizationURL string   `json:"authorization_url"`
	TokenURL         string   `json:"token_url"`
	UserInfoURL      string   `json:"userinfo_url"`
	SubjectField     string   `json:"subject_field"`
	ClientID         string   `json:"client_id"`
	ClientSecret     string   `json:"client_secret"`
	RedirectURI      string   `json:"redirect_uri"`
	// client_secret_basic or client_secret_post; no automatic authentication retries.
	ClientAuthMethod string    `json:"client_auth_method"`
	RequireIssuer    bool      `json:"require_issuer"`
	Scopes           []string  `json:"scopes"`
	Services         []Service `json:"services"`
	// RecordsURL is the base of the musecat-records/v1 API. Optional;
	// providers without it have identity linking only.
	RecordsURL string `json:"records_url,omitempty"`
}

type ProviderInfo struct {
	Attribution *RecordLabel `json:"attribution,omitempty"`
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Development bool         `json:"development"`
	Records     bool         `json:"records"`
	Services    []Service    `json:"services"`
}

type Manager struct {
	publicRefresh publicRefreshQueue
	maiCatalog    maishiftCatalogCache
	providers     map[string]Provider
	aead          cipher.AEAD
	client        *http.Client
	// Serialize rotating refresh credentials per account. Never hold a
	// database writer while an external request is in flight.
	refresh [128]sync.Mutex
}

func (m *Manager) lookup(id string) (Provider, bool) {
	if m == nil {
		return Provider{}, false
	}
	p, ok := m.providers[id]
	return p, ok
}

// ParseConfig accepts only deployment-owned, reviewed provider endpoints.
func ParseConfig(raw, encodedKey string) (*Manager, error) {
	if strings.TrimSpace(raw) == "" && strings.TrimSpace(encodedKey) == "" {
		return nil, nil
	}
	var providers []Provider
	if strings.TrimSpace(raw) != "" {
		decoder := json.NewDecoder(strings.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&providers); err != nil {
			return nil, fmt.Errorf("invalid external provider configuration")
		}
		if err := decoder.Decode(new(any)); err != io.EOF {
			return nil, fmt.Errorf("invalid external provider configuration")
		}
	}
	key, err := base64.StdEncoding.DecodeString(encodedKey)
	if err != nil {
		return nil, fmt.Errorf("external connection key must be base64 encoded")
	}
	return NewManager(providers, key, nil)
}

func NewManager(providers []Provider, key []byte, client *http.Client) (*Manager, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("external connection key must contain 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	m := &Manager{aead: aead, client: NewPartnerHTTPClient(client), providers: make(map[string]Provider)}
	if len(providers) > 16 {
		return nil, fmt.Errorf("too many external providers")
	}
	issuers := map[string]bool{}
	total := 0
	for _, raw := range providers {
		data, err := json.Marshal(raw)
		if err != nil {
			return nil, err
		}
		var p Provider
		if json.Unmarshal(data, &p) != nil || !p.configure() {
			return nil, fmt.Errorf("invalid external provider configuration")
		}
		total += len(p.Services)
		if _, exists := m.providers[p.ID]; exists || issuers[p.Issuer] || total > 16 {
			return nil, fmt.Errorf("duplicate provider or too many services")
		}
		m.providers[p.ID] = p
		issuers[p.Issuer] = true
	}
	return m, nil
}

const maishiftOrigin = "https://maimai.shiftpsh.com"

func (p *Provider) configure() bool {
	if !identifier.MatchString(p.ID) || strings.TrimSpace(p.ClientID) == "" || len(p.ClientID) > 256 || !validCredential(p.ClientSecret) || len(p.AllowedUserIDs) > 10 {
		return false
	}
	if !httpsLink(p.RedirectURI) || !strings.HasSuffix(p.RedirectURI, "/api/connections/callback/"+p.ID) {
		return false
	}
	if p.Adapter == "maishift" {
		// The API key must never be attached to an operator-provided endpoint.
		if p.ID != "maishift" || p.Issuer != "" || p.SubjectField != "" || p.RecordsURL != "" || p.UserInfoURL != "" || p.TokenURL != "" || p.AuthorizationURL != "" || p.RevokeURL != "" || p.ClientAuthMethod != "" || p.RequireIssuer || len(p.Scopes) != 0 || len(p.Services) != 0 {
			return false
		}
		if p.Region == "" {
			p.Region = "intl"
		}
		if !slices.Contains([]string{"intl", "jp", "na"}, p.Region) {
			return false
		}
		p.Issuer = maishiftOrigin
		p.Name = "maishift"
		p.Attribution = &RecordLabel{
			Ko: "maishift 제공 · 뮤즈캣은 SEGA와 제휴하지 않은 비공식 서비스입니다.",
			En: "Data from maishift. Musecat is an unofficial service unaffiliated with SEGA.",
			Ja: "データ提供 maishift · MusecatはSEGAとは提携していない非公式サービスです。",
		}
		p.SubjectField = "playerId"
		p.AuthorizationURL = p.Issuer + "/oauth/authorize"
		p.TokenURL = p.Issuer + "/api/oauth/token"
		p.RevokeURL = p.Issuer + "/api/oauth/revoke"
		p.UserInfoURL = p.Issuer + "/api/v1/me"
		p.Scopes = []string{"profile", "offline.access"}
		p.Services = []Service{{ID: "maimai", Name: "maimai DX · " + strings.ToUpper(p.Region), Scopes: []string{"records"}}}
		return true
	}
	if (p.Attribution != nil && !validLabel(*p.Attribution)) || p.Adapter != "" || p.ID == "maishift" || p.Region != "" || strings.TrimSpace(p.Name) == "" || len(p.Name) > 128 || p.Issuer == maishiftOrigin || p.SubjectField == "" || !validScopes(p.Scopes) {
		return false
	}
	if p.ClientAuthMethod != "client_secret_basic" && p.ClientAuthMethod != "client_secret_post" {
		return false
	}
	for _, endpoint := range []string{p.Issuer, p.AuthorizationURL, p.TokenURL, p.UserInfoURL} {
		if endpoint == "" || !httpsLink(endpoint) {
			return false
		}
	}
	if !httpsLink(p.RecordsURL) || !httpsLink(p.RevokeURL) {
		return false
	}
	p.RecordsURL = strings.TrimSuffix(p.RecordsURL, "/")
	seen := map[string]bool{}
	for i, s := range p.Services {
		if p.RecordsURL == "" || !identifier.MatchString(s.ID) || strings.TrimSpace(s.Name) == "" || len(s.Name) > 128 || seen[s.ID] || !validScopes(s.Scopes) {
			return false
		}
		if s.Scopes == nil {
			p.Services[i].Scopes = []string{}
		}
		seen[s.ID] = true
	}
	if p.Services == nil {
		p.Services = []Service{}
	}
	return true
}

// A provider change cannot route an existing bearer token to a different
// service. Rotating only the application secret preserves existing links.
func (p Provider) binding() string {
	// Moving offline.access from the game to the base grant does not
	// invalidate existing maishift links. The saved scopes, never these
	// defaults, decide whether a particular grant can be renewed.
	if p.Adapter == "maishift" && len(p.Services) == 1 && p.Services[0].ID == "maimai" &&
		slices.Equal(p.Scopes, []string{"profile", "offline.access"}) && slices.Equal(p.Services[0].Scopes, []string{"records"}) {
		p.Scopes = []string{"profile"}
		p.Services = slices.Clone(p.Services)
		p.Services[0].Scopes = []string{"records", "offline.access"}
	}
	p.ClientSecret = ""
	p.AllowedUserIDs = nil
	return fingerprint(p)
}

func (m *Manager) ProvidersFor(uid string) []ProviderInfo {
	items := []ProviderInfo{}
	if m == nil {
		return items
	}
	for _, p := range m.providers {
		if p.AllowsUser(uid) {
			services := slices.Clone(p.Services)
			for i, s := range services {
				services[i].Scopes = slices.Clone(s.Scopes)
			}
			items = append(items, ProviderInfo{ID: p.ID, Name: p.Name, Attribution: p.Attribution, Development: p.Development, Records: p.RecordsURL != "" || p.Adapter == "maishift", Services: services})
		}
	}
	slices.SortFunc(items, func(a, b ProviderInfo) int { return strings.Compare(a.ID, b.ID) })
	return items
}

func validScopes(scopes []string) bool {
	for _, s := range scopes {
		if s == "" || strings.ContainsAny(s, " \t\r\n") || len(s) > 256 {
			return false
		}
	}
	return len(scopes) <= 64
}

func (p Provider) AllowsUser(userID string) bool {
	return !p.Development || (userID != "" && slices.Contains(p.AllowedUserIDs, userID))
}

func (p Provider) oauth(scopes []string) *oauth2.Config {
	style := oauth2.AuthStyleInHeader
	if p.ClientAuthMethod == "client_secret_post" {
		style = oauth2.AuthStyleInParams
	}
	return &oauth2.Config{ClientID: p.ClientID, ClientSecret: p.ClientSecret, RedirectURL: p.RedirectURI, Scopes: scopes, Endpoint: oauth2.Endpoint{AuthURL: p.AuthorizationURL, TokenURL: p.TokenURL, AuthStyle: style}}
}

func fingerprint(value any) string { data, _ := json.Marshal(value); return digest(string(data)) }
func digest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}
func randomToken() string {
	var value [32]byte
	_, _ = rand.Read(value[:])
	return base64.RawURLEncoding.EncodeToString(value[:])
}
func (m *Manager) seal(value any, purpose string) (string, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, m.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.RawStdEncoding.EncodeToString(m.aead.Seal(nonce, nonce, data, []byte(purpose))), nil
}
func (m *Manager) open(value, purpose string, target any) error {
	data, err := base64.RawStdEncoding.DecodeString(value)
	if err != nil || len(data) < m.aead.NonceSize() {
		return fmt.Errorf("invalid encrypted connection data")
	}
	nonce := data[:m.aead.NonceSize()]
	data, err = m.aead.Open(nil, nonce, data[m.aead.NonceSize():], []byte(purpose))
	if err != nil {
		return err
	}
	return json.Unmarshal(data, target)
}

type credentials struct {
	Subject      string    `json:"subject"`
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	Expiry       time.Time `json:"expiry"`
}
