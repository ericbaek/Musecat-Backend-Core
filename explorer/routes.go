package explorer

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/url"
	"regexp"
	"time"

	"github.com/ericbaek/musecat-backend-core/developerapp"
	apidocs "github.com/ericbaek/musecat-backend-core/docs"
	"github.com/ericbaek/musecat-backend-core/service/readpolicy"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
)

var (
	opaque     = regexp.MustCompile("^[a-zA-Z0-9_-]{43}$")
	stateValue = regexp.MustCompile("^[a-zA-Z0-9._~-]{22,128}$")
	verifier   = regexp.MustCompile("^[a-zA-Z0-9._~-]{43,128}$")
	recordID   = regexp.MustCompile("^[a-zA-Z0-9_-]{1,128}$")
)

type launch struct {
	Callback  string `json:"redirect_uri"`
	State     string `json:"state"`
	Challenge string `json:"code_challenge"`
	Method    string `json:"code_challenge_method"`
}
type browser struct {
	Request string `json:"request"`
	Session string `json:"session"`
}
type decision struct {
	browser
	Arcade string `json:"arcade"`
	Cancel bool   `json:"cancel"`
}
type redeem struct {
	Callback string `json:"redirect_uri"`
	Code     string `json:"code"`
	Verifier string `json:"code_verifier"`
}

const maxBody = 4096

func RegisterRoutes(se *core.ServeEvent) {
	se.Router.GET("/developer/explorer.md", func(e *core.RequestEvent) error {
		return e.Blob(200, "text/markdown; charset=utf-8", apidocs.ExplorerGuide())
	})
	group := se.Router.Group("/explorer").Bind(apis.BodyLimit(maxBody)).BindFunc(func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "private, no-store")
		e.Response.Header().Set("Referrer-Policy", "no-referrer")
		return e.Next()
	})
	group.POST("/requests", create)
	group.POST("/exchange", exchange)
	// Only Musecat's authenticated, attributed BFF can use these endpoints.
	web := group.Group("").BindFunc(func(e *core.RequestEvent) error {
		if !readpolicy.IsExplorer(e) {
			return denied(e)
		}
		return e.Next()
	})
	web.POST("/bind", bind)
	web.POST("/context", preview)
	web.POST("/decision", decide)
}
func decode(e *core.RequestEvent, out any) bool {
	mt, _, err := mime.ParseMediaType(e.Request.Header.Get("Content-Type"))
	if err != nil || mt != "application/json" || e.Request.URL.RawQuery != "" {
		return false
	}
	// PocketBase rewinds the HTTP body on EOF. Read a single bounded copy
	// before checking for trailing JSON so a final (n, EOF) read is safe.
	raw, err := io.ReadAll(io.LimitReader(e.Request.Body, maxBody+1))
	if err != nil || len(raw) > maxBody {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(out) == nil && dec.Decode(new(any)) == io.EOF
}
func denied(e *core.RequestEvent) error {
	return e.JSON(400, map[string]string{"error": "invalid_request"})
}
func unavailable(e *core.RequestEvent) error {
	return e.JSON(503, map[string]string{"error": "temporarily_unavailable"})
}
func client(e *core.RequestEvent, callback string) (developerapp.PickerClient, error) {
	id, secret, ok := e.Request.BasicAuth()
	if !ok || len(e.Request.Header.Values("Authorization")) != 1 {
		return developerapp.PickerClient{}, errDenied
	}
	return developerapp.AuthenticatePicker(e.App, id, secret, callback)
}
func create(e *core.RequestEvent) error {
	var in launch
	if !decode(e, &in) || in.Method != "S256" || !opaque.MatchString(in.Challenge) || !stateValue.MatchString(in.State) {
		return denied(e)
	}
	c, err := client(e, in.Callback)
	if err != nil {
		return denied(e)
	}
	h, err := issue(e.App, c, in)
	if errors.Is(err, errDenied) {
		return denied(e)
	}
	if errors.Is(err, errCapacity) {
		return e.JSON(429, map[string]string{"error": "rate_limited"})
	}
	if err != nil {
		return unavailable(e)
	}
	return e.JSON(200, map[string]any{"request": h, "expires_in": int(lifetime.Seconds())})
}

// Atomically replace the partner-visible launch handle with a browser-only
// handle. The second independent secret is held in an HttpOnly cookie.
func bind(e *core.RequestEvent) error {
	var in browser
	if !decode(e, &in) || !opaque.MatchString(in.Session) {
		return denied(e)
	}
	bound := nonce()
	err := e.App.RunInTransaction(func(tx core.App) error {
		r, err := lookup(tx, in.Request)
		if err != nil || r.GetString("session") != "" || r.GetString("venue") != "" {
			return errDenied
		}
		if _, err = developerapp.ResolvePicker(tx, r.GetString("client"), r.GetString("epoch"), ""); err != nil {
			return errDenied
		}
		r.Set("session", digest(in.Session))
		r.Set("handle", digest(bound))
		return tx.Save(r)
	})
	if err != nil {
		return denied(e)
	}
	return e.JSON(200, map[string]string{"request": bound})
}
func preview(e *core.RequestEvent) error {
	var in browser
	if !decode(e, &in) {
		return denied(e)
	}
	uid := ""
	if e.Auth != nil && e.Auth.Collection().Name == "user" {
		uid = e.Auth.Id
	}
	r, c, err := resolve(e.App, in, uid)
	if err != nil {
		return denied(e)
	}
	// Bind on the first authenticated preview, including a return from login.
	// A later account switch, sign-out or key revocation invalidates this launch.
	if uid != "" && r.GetString("account") == "" {
		err = e.App.RunInTransaction(func(tx core.App) error {
			row, _, err := resolve(tx, in, uid)
			if err != nil {
				return err
			}
			if row.GetString("account") != "" {
				if !matchesAccount(row, e.Auth) {
					return errDenied
				}
				return nil
			}
			row.Set("account", uid)
			row.Set("account_key", digest(e.Auth.TokenKey()))
			return tx.Save(row)
		})
		if err != nil {
			return denied(e)
		}
	} else if !matchesAccount(r, e.Auth) {
		return denied(e)
	}
	cb, err := url.Parse(r.GetString("callback"))
	if err != nil {
		return denied(e)
	}
	return e.JSON(200, map[string]any{"name": c.Name, "host": cb.Host, "development": c.Development})
}
func matchesAccount(r *core.Record, auth *core.Record) bool {
	if auth == nil {
		return r.GetString("account") == ""
	}
	return auth.Collection().Name == "user" && r.GetString("account") == auth.Id && r.GetString("account_key") == digest(auth.TokenKey())
}

func decide(e *core.RequestEvent) error {
	var in decision
	if !decode(e, &in) || in.Cancel != (in.Arcade == "") {
		return denied(e)
	}
	uid := ""
	if e.Auth != nil && e.Auth.Collection().Name == "user" {
		uid = e.Auth.Id
	}
	if !in.Cancel && uid == "" {
		return e.UnauthorizedError("Login required.", nil)
	}
	current, client, err := resolve(e.App, in.browser, uid)
	if err != nil || !matchesAccount(current, e.Auth) {
		return denied(e)
	}
	if !in.Cancel {
		if _, err = available(e.App, in.Arcade); err != nil {
			return denied(e)
		}
		// Never hold the primary writer while consulting the read-access store.
		if err = readpolicy.CheckSelection(e, client.ID, client.OwnerID, in.Arcade); err != nil {
			return err
		}
	}
	var redirect string
	err = e.App.RunInTransaction(func(tx core.App) error {
		row, c, err := resolve(tx, in.browser, uid)
		if err != nil || c.OwnerID != client.OwnerID || !matchesAccount(row, e.Auth) {
			return errDenied
		}
		dest, err := url.Parse(row.GetString("callback"))
		if err != nil {
			return errDenied
		}
		q := url.Values{"state": {row.GetString("state")}}
		if in.Cancel {
			q.Set("error", "access_denied")
			err = tx.Delete(row)
		} else {
			if _, err = available(tx, in.Arcade); err != nil {
				return errDenied
			}
			code := nonce()
			q.Set("code", code)
			row.Set("venue", in.Arcade)
			row.Set("handle", digest(code))
			row.Set("session", "")
			row.Set("expires", time.Now().Add(exchangeTTL))
			err = tx.Save(row)
		}
		dest.RawQuery = q.Encode()
		redirect = dest.String()
		return err
	})
	if errors.Is(err, errDenied) {
		return denied(e)
	}
	if err != nil {
		return unavailable(e)
	}
	return e.JSON(200, map[string]string{"redirect_uri": redirect})
}
func exchange(e *core.RequestEvent) error {
	var in redeem
	if !decode(e, &in) || !verifier.MatchString(in.Verifier) {
		return denied(e)
	}
	c, err := client(e, in.Callback)
	if err != nil {
		return denied(e)
	}
	var result venue
	err = e.App.RunInTransaction(func(tx core.App) error {
		row, err := lookup(tx, in.Code)
		if err != nil || row.GetString("venue") == "" || row.GetString("account") == "" || row.GetString("client") != c.ID || row.GetString("epoch") != c.Epoch || row.GetString("callback") != in.Callback || subtle.ConstantTimeCompare([]byte(row.GetString("challenge")), []byte(digest(in.Verifier))) != 1 {
			return errDenied
		}
		uid := row.GetString("account")
		if _, err = developerapp.ResolvePicker(tx, c.ID, c.Epoch, uid); err != nil {
			return errDenied
		}
		account, err := tx.FindRecordById("user", uid)
		if err != nil || digest(account.TokenKey()) != row.GetString("account_key") {
			return errDenied
		}
		result, err = available(tx, row.GetString("venue"))
		if err != nil {
			return errDenied
		}
		if err := recordUsage(tx, c.ID, false); err != nil {
			return err
		}
		return tx.Delete(row)
	})
	if errors.Is(err, errDenied) {
		return denied(e)
	}
	if err != nil {
		return unavailable(e)
	}
	return e.JSON(200, result)
}
