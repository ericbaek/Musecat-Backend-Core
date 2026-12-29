package connections

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

var errClientRejected = errors.New("external service rejected client authentication")
var errAuthorization = errors.New("external authorization is no longer valid")
var errPrivate = errors.New("record not public")
var errUnsupported = errors.New("record service not supported")
var ErrRate = errors.New("external service rate limited")

func validCredential(s string) bool {
	return len(s) > 0 && len(s) <= 4096 && strings.IndexFunc(s, func(r rune) bool { return r < 33 || r > 126 }) < 0
}

func (m *Manager) tokenRequest(ctx context.Context, p Provider, target string, values url.Values) (*http.Response, error) {
	if p.ClientAuthMethod == "client_secret_post" {
		values.Set("client_id", p.ClientID)
		values.Set("client_secret", p.ClientSecret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(values.Encode()))
	if err != nil {
		return nil, ErrProvider
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if p.Adapter == "maishift" {
		req.Header.Set("X-API-Key", p.ClientSecret)
	} else if p.ClientAuthMethod == "client_secret_basic" {
		req.SetBasicAuth(url.QueryEscape(p.ClientID), url.QueryEscape(p.ClientSecret))
	}
	return m.client.Do(req)
}

func (m *Manager) token(ctx context.Context, p Provider, input url.Values, scopes []string) (credentials, error) {
	var empty credentials
	res, err := m.tokenRequest(ctx, p, p.TokenURL, input)
	if err != nil {
		return empty, ErrProvider
	}
	defer res.Body.Close()
	if res.StatusCode == 429 {
		return empty, &maishiftRateLimitError{RetryAfter: maishiftRetryAfter(res.Header.Get("Retry-After"))}
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 65537))
	var payload struct {
		Access  string  `json:"access_token"`
		Refresh string  `json:"refresh_token"`
		Expires int64   `json:"expires_in"`
		Type    string  `json:"token_type"`
		Scope   *string `json:"scope"`
		Error   string  `json:"error"`
	}
	if err != nil || len(raw) > 65536 || json.Unmarshal(raw, &payload) != nil {
		return empty, ErrProvider
	}
	if payload.Error == "invalid_client" && (res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusBadRequest) {
		return empty, errors.Join(ErrProvider, errClientRejected)
	}
	if payload.Error == "invalid_grant" && (p.Adapter != "maishift" || res.StatusCode == http.StatusBadRequest) {
		return empty, errAuthorization
	}
	if res.StatusCode != 200 || payload.Error != "" || !validCredential(payload.Access) || !strings.EqualFold(payload.Type, "Bearer") || payload.Expires <= 0 || payload.Expires > 366*24*60*60 || (payload.Refresh != "" && !validCredential(payload.Refresh)) {
		return empty, ErrProvider
	}
	// An omitted scope in an OAuth response means that access was not narrowed.
	if payload.Scope != nil {
		granted := strings.Fields(*payload.Scope)
		for _, s := range scopes {
			if !slices.Contains(granted, s) {
				if p.Adapter == "maishift" {
					return empty, ErrProvider
				}
				return empty, errAuthorization
			}
		}
	}
	if p.Adapter == "maishift" && slices.Contains(scopes, "offline.access") && payload.Refresh == "" {
		return empty, ErrProvider
	}
	return credentials{AccessToken: payload.Access, RefreshToken: payload.Refresh, Expiry: time.Now().UTC().Add(time.Duration(payload.Expires) * time.Second)}, nil
}

func (m *Manager) exchange(ctx context.Context, p Provider, code, verifier string, scopes []string) (credentials, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	c, err := m.token(ctx, p, url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {p.RedirectURI}, "code_verifier": {verifier}}, scopes)
	if err != nil {
		return credentials{}, err
	}
	c.Subject, err = m.identity(ctx, p, c.AccessToken)
	if err != nil || strings.TrimSpace(c.Subject) == "" || len(c.Subject) > 256 {
		m.revoke(p, c)
		return credentials{}, ErrProvider
	}
	return c, nil
}

func (m *Manager) identity(ctx context.Context, p Provider, access string) (string, error) {
	if p.Adapter == "maishift" {
		var info struct {
			PlayerID string `json:"playerId"`
		}
		// Without a region /me also identifies players who have no synced scores.
		err := maishiftQuery(ctx, m.client, p.ClientSecret, access, "/me", nil, &info)
		return info.PlayerID, err
	}
	raw, err := m.get(ctx, p.UserInfoURL, access, 65536)
	if err != nil {
		return "", err
	}
	var body map[string]json.RawMessage
	if json.Unmarshal(raw, &body) != nil {
		return "", ErrProvider
	}
	var id, issuer string
	if json.Unmarshal(body[p.SubjectField], &id) != nil {
		return "", ErrProvider
	}
	if value, ok := body["iss"]; ok && (json.Unmarshal(value, &issuer) != nil || issuer != p.Issuer) {
		return "", ErrProvider
	}
	return id, nil
}

func (m *Manager) get(ctx context.Context, target, token string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, ErrProvider
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Cache-Control", "no-cache")
	res, err := m.client.Do(req)
	if err != nil {
		return nil, ErrProvider
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 401:
		return nil, errAuthorization
	case 403:
		return nil, errPrivate
	case 404:
		return nil, errUnsupported
	case 429:
		return nil, &maishiftRateLimitError{RetryAfter: maishiftRetryAfter(res.Header.Get("Retry-After"))}
	case 200:
	default:
		return nil, ErrProvider
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || int64(len(raw)) > limit || !utf8.Valid(raw) {
		return nil, ErrProvider
	}
	return raw, nil
}

// Remote revocation is best effort. It cannot block local erasure or keep
// credentials in a persistent retry queue after the owner has disconnected.
func (m *Manager) revoke(p Provider, c credentials) {
	if p.RevokeURL == "" {
		return
	}
	token := c.RefreshToken
	if token == "" {
		token = c.AccessToken
	}
	if !validCredential(token) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	res, err := m.tokenRequest(ctx, p, p.RevokeURL, url.Values{"token": {token}})
	if err == nil {
		res.Body.Close()
	}
}
