package developerapp

import (
	"errors"
	"net/mail"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/pocketbase/pocketbase/core"
	"golang.org/x/net/idna"

	"github.com/ericbaek/musecat-backend-core/delegation"
)

var (
	errInvalid     = errors.New("invalid_request")
	errForbidden   = errors.New("access_denied")
	errMissing     = errors.New("not_found")
	errConflict    = errors.New("state_conflict")
	errUnavailable = errors.New("temporarily_unavailable")
	appID          = regexp.MustCompile("^[a-z0-9]{15}$")
	numericSuffix  = regexp.MustCompile("(?i)(^|[.])([0-9]+|0x[0-9a-f]*)$")
)

type Form struct {
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	ContactEmail string   `json:"contact_email"`
	RedirectURIs []string `json:"redirect_uris"`
	PolicyURI    string   `json:"policy_uri"`
	Scopes       []string `json:"scopes"`
	ExplorerPick bool     `json:"explorer_pick"`
	Development  bool     `json:"development"`
}

// Exact URLs only. There are no outbound HTTP requests to these addresses.
func validURL(raw string, loopback bool) bool {
	if len(raw) > 2048 || strings.ContainsAny(raw, "*?#\\") || strings.IndexFunc(raw, unicode.IsSpace) >= 0 {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || !strings.HasPrefix(raw, u.Scheme+"://") || u.User != nil || u.Opaque != "" || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return false
		}
	}
	host := strings.ToLower(u.Hostname())
	local := host == "localhost" || host == "127.0.0.1" || host == "::1"
	if local {
		return loopback && (u.Scheme == "http" || u.Scheme == "https")
	}
	if u.Scheme != "https" {
		return false
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Zone() == "" && !ip.Unmap().IsLoopback()
	}
	// Match browser host normalization before rejecting reserved domains
	// and numeric IPv4 aliases. Only literal loopback spellings above are
	// valid for development, including when IDNA maps Unicode digits.
	ascii, err := idna.Lookup.ToASCII(host)
	return err == nil && ascii != "" && ascii != "localhost" &&
		!strings.HasSuffix(ascii, ".") && !strings.HasSuffix(ascii, ".localhost") &&
		!numericSuffix.MatchString(ascii)
}

func (f *Form) validate() error {
	f.Name = strings.TrimSpace(f.Name)
	f.Description = strings.TrimSpace(f.Description)
	f.ContactEmail = strings.TrimSpace(f.ContactEmail)
	f.PolicyURI = strings.TrimSpace(f.PolicyURI)
	if f.Name == "" || utf8.RuneCountInString(f.Name) > 80 || len(f.Name) > 128 || strings.IndexFunc(f.Name, unicode.IsControl) >= 0 ||
		f.Description == "" || utf8.RuneCountInString(f.Description) > 500 || len(f.Description) > 1024 ||
		len(f.RedirectURIs) == 0 || len(f.RedirectURIs) > 8 || (!f.Development || f.PolicyURI != "") && !validURL(f.PolicyURI, false) {
		return errInvalid
	}
	if len(f.ContactEmail) > 254 {
		return errInvalid
	}
	email, err := mail.ParseAddress(f.ContactEmail)
	if err != nil || email.Address != f.ContactEmail || !strings.Contains(email.Address, "@") {
		return errInvalid
	}
	for i, uri := range f.RedirectURIs {
		uri = strings.TrimSpace(uri)
		if !validURL(uri, f.Development) || slices.Contains(f.RedirectURIs[:i], uri) {
			return errInvalid
		}
		f.RedirectURIs[i] = uri
	}
	if f.Scopes == nil {
		f.Scopes = []string{}
	}
	slices.Sort(f.Scopes)
	if len(f.Scopes) == 0 && !f.ExplorerPick || len(f.Scopes) > 0 && !slices.Contains(f.Scopes, delegation.OpenID) {
		return errInvalid
	}
	for i, scope := range f.Scopes {
		// Arcade detail stays available only to explicitly configured static clients.
		switch scope {
		case delegation.OpenID, delegation.Profile, delegation.GamesRead, delegation.FavoritesRead, delegation.VisitsRead:
		default:
			return errInvalid
		}
		if i > 0 && f.Scopes[i-1] == scope {
			return errInvalid
		}
	}
	return nil
}

func readForm(row *core.Record, field string) (*Form, error) {
	if row.GetString(field) == "" {
		return nil, nil
	}
	var form *Form
	if err := row.UnmarshalJSONField(field, &form); err != nil {
		return nil, err
	}
	if form == nil {
		return nil, nil
	}
	if form.validate() != nil {
		return nil, errUnavailable
	}
	return form, nil
}

// A reviewed version always wins. Only a first development registration can
// use its draft for testing, without marking it as reviewed or public.
func activeForm(row *core.Record) (*Form, bool, error) {
	status := row.GetString("status")
	if status == Suspended {
		return nil, false, nil
	}
	live, err := readForm(row, "approved_form")
	if err != nil || live != nil || (status != Draft && status != Submitted) {
		return live, false, err
	}
	draft, err := readForm(row, "form")
	if err != nil || draft == nil || !draft.Development {
		return nil, false, err
	}
	return draft, true, nil
}

func audience(row *core.Record) ([]string, error) {
	if row.GetString("testers") == "" {
		return nil, nil
	}
	var ids []string
	if err := row.UnmarshalJSONField("testers", &ids); err != nil {
		return nil, err
	}
	if len(ids) > maxTesters {
		return nil, errUnavailable
	}
	return ids, nil
}
