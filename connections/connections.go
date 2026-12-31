package connections

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/security"
	"golang.org/x/oauth2"
)

var (
	ErrInvalid     = errors.New("invalid or expired connection request")
	ErrConflict    = errors.New("external account is already connected")
	ErrUnavailable = errors.New("external provider is unavailable")
	ErrProvider    = errors.New("external provider could not verify this account")
)

// Actor is created by the authenticated HTTP boundary, never decoded from a body.
// Check revalidates the live session and account restrictions inside each transaction.
type Actor struct {
	UserID, Session string
	Check           func(core.App) error
}

func (a Actor) check(app core.App) error {
	if a.UserID == "" || a.Session == "" || a.Check == nil {
		return ErrInvalid
	}
	return a.Check(app)
}

type StartInput struct {
	PublishCurrent bool     `json:"publish_current,omitempty"`
	History        bool     `json:"history,omitempty"`
	Provider       string   `json:"provider"`
	Services       []string `json:"services"`
}
type StartResult struct {
	AuthorizationURL string    `json:"authorization_url"`
	ExpiresAt        time.Time `json:"expires_at"`
}
type CompleteInput struct {
	Provider string `json:"provider"`
	State    string `json:"state"`
	Code     string `json:"code"`
	Issuer   string `json:"iss,omitempty"`
	Error    string `json:"error,omitempty"`
}
type ServiceConnection struct {
	Service    string     `json:"service"`
	Visibility string     `json:"visibility"`
	Record     RecordView `json:"record"`
	Fields     []string   `json:"fields"`
}
type Connection struct {
	ID       string              `json:"id"`
	Provider string              `json:"provider"`
	Version  string              `json:"version"`
	Scopes   []string            `json:"scopes"`
	Services []ServiceConnection `json:"services"`
	Created  time.Time           `json:"created"`
	Updated  time.Time           `json:"updated"`
}

func (m *Manager) Start(app core.App, actor Actor, input StartInput) (StartResult, error) {
	if m == nil {
		return StartResult{}, ErrUnavailable
	}
	p, ok := m.lookup(input.Provider)
	if !ok || !p.AllowsUser(actor.UserID) {
		return StartResult{}, ErrUnavailable
	}
	if input.Services == nil || len(input.Services) > 16 || (input.PublishCurrent && !canPublishCurrent(p, input.Services)) {
		return StartResult{}, ErrInvalid
	}
	scopes := slices.Clone(p.Scopes)
	seen := map[string]bool{}
	for _, id := range input.Services {
		if seen[id] {
			return StartResult{}, ErrInvalid
		}
		seen[id] = true
		found := false
		for _, service := range p.Services {
			if service.ID == id {
				scopes = append(scopes, service.Scopes...)
				found = true
			}
		}
		if !found {
			return StartResult{}, ErrInvalid
		}
	}
	if input.History {
		if p.Adapter != "maishift" || !seen["maimai"] {
			return StartResult{}, ErrInvalid
		}
		scopes = append(scopes, "history")
	}
	slices.Sort(scopes)
	scopes = slices.Compact(scopes)
	state, verifier := randomToken(), oauth2.GenerateVerifier()
	expiry := time.Now().UTC().Add(5 * time.Minute)
	err := app.RunInTransaction(func(tx core.App) error {
		if err := actor.check(tx); err != nil {
			return err
		}
		if input.PublishCurrent {
			_, err := tx.FindFirstRecordByFilter(Accounts, "user = {:user} && issuer = {:issuer}", dbx.Params{"user": actor.UserID, "issuer": p.Issuer})
			if err == nil {
				return ErrConflict
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		// A newer attempt replaces pending or in-flight work for the same issuer.
		if err := deleteRequests(tx, actor.UserID, p.Issuer); err != nil {
			return err
		}
		collection, err := tx.FindCollectionByNameOrId(Requests)
		if err != nil {
			return err
		}
		request := core.NewRecord(collection)
		request.Id = security.RandomStringWithAlphabet(15, "abcdefghijklmnopqrstuvwxyz0123456789")
		var proof any = verifier
		if input.PublishCurrent {
			proof = pendingAuthorization{Verifier: verifier, PublishCurrent: true,
				Binding: authorizationBinding(actor, p, state, scopes, input.Services)}
		}
		encrypted, err := m.seal(proof, "request:"+request.Id)
		if err != nil {
			return err
		}
		request.Set("user", actor.UserID)
		request.Set("provider", p.ID)
		request.Set("issuer", p.Issuer)
		request.Set("state_hash", digest(state))
		request.Set("session_hash", digest(actor.Session))
		request.Set("config_hash", fingerprint(p))
		request.Set("verifier", encrypted)
		request.Set("scopes", scopes)
		request.Set("services", input.Services)
		request.Set("expires", expiry)
		request.Set("status", "pending")
		return tx.Save(request)
	})
	if err != nil {
		return StartResult{}, err
	}
	return StartResult{p.oauth(scopes).AuthCodeURL(state, oauth2.S256ChallengeOption(verifier)), expiry}, nil
}

func (m *Manager) Complete(ctx context.Context, app core.App, actor Actor, input CompleteInput) (Connection, error) {

	if m == nil {
		return Connection{}, ErrUnavailable
	}
	p, ok := m.lookup(input.Provider)
	if !ok || !p.AllowsUser(actor.UserID) {
		return Connection{}, ErrUnavailable
	}
	if len(input.State) != 43 || len(input.Code) > 4096 || len(input.Error) > 256 || ((input.Code == "") == (input.Error == "")) {
		return Connection{}, ErrInvalid
	}
	if (input.Issuer != "" || p.RequireIssuer) && input.Issuer != p.Issuer {
		return Connection{}, ErrInvalid
	}
	var pending *core.Record
	var authorization pendingAuthorization
	var requested, serviceIDs []string
	err := app.RunInTransaction(func(tx core.App) error {
		if err := actor.check(tx); err != nil {
			return err
		}
		r, err := tx.FindFirstRecordByFilter(Requests, "state_hash = {:state} && user = {:user}", dbx.Params{"state": digest(input.State), "user": actor.UserID})
		if errors.Is(err, sql.ErrNoRows) {
			return ErrInvalid
		}
		if err != nil {
			return err
		}
		if r.GetString("provider") != p.ID || r.GetString("issuer") != p.Issuer || r.GetString("session_hash") != digest(actor.Session) || r.GetString("config_hash") != fingerprint(p) || r.GetString("status") != "pending" || !r.GetDateTime("expires").Time().After(time.Now().UTC()) {
			return ErrInvalid
		}
		pending = r
		if input.Error != "" {
			return tx.Delete(r)
		}
		authorization, err = m.openAuthorization(r)
		if err != nil {
			return err
		}
		if err := r.UnmarshalJSONField("scopes", &requested); err != nil {
			return err
		}
		if err := r.UnmarshalJSONField("services", &serviceIDs); err != nil {
			return err
		}
		if authorization.PublishCurrent && (!canPublishCurrent(p, serviceIDs) ||
			authorization.Binding != authorizationBinding(actor, p, input.State, requested, serviceIDs)) {
			return ErrInvalid
		}
		r.Set("status", "exchanging")
		r.Set("verifier", "")
		return tx.Save(r)
	})
	if err != nil {
		return Connection{}, err
	}
	if input.Error != "" {
		return Connection{}, ErrInvalid
	}
	// Every claimed attempt is terminal, including network failures. A fresh start is required.
	defer func() {
		_ = app.RunInTransaction(func(tx core.App) error {
			r, err := tx.FindRecordById(Requests, pending.Id)
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			return tx.Delete(r)
		})
	}()
	tokens, err := m.exchange(ctx, p, input.Code, authorization.Verifier, requested)
	if err != nil {
		var limit *maishiftRateLimitError
		if errors.As(err, &limit) {
			return Connection{}, ErrRate
		}
		return Connection{}, ErrProvider
	}
	subject := digest(p.ClientID + "\x00" + tokens.Subject)
	var previous credentials
	var result Connection
	var initial *initialPublication
	err = app.RunInTransaction(func(tx core.App) error {
		if err := actor.check(tx); err != nil {
			return err
		}
		currentProvider, current := m.lookup(p.ID)
		if !current || !currentProvider.AllowsUser(actor.UserID) || fingerprint(currentProvider) != fingerprint(p) {
			return ErrUnavailable
		}
		r, err := tx.FindRecordById(Requests, pending.Id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrInvalid
		}
		if err != nil {
			return err
		}
		if r.GetString("status") != "exchanging" || !r.GetDateTime("expires").Time().After(time.Now().UTC()) {
			return ErrInvalid
		}
		owner, err := tx.FindFirstRecordByFilter(Accounts, "issuer = {:issuer} && subject = {:subject}", dbx.Params{"issuer": p.Issuer, "subject": subject})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if owner != nil && owner.GetString("user") != actor.UserID {
			return ErrConflict
		}
		existing, err := tx.FindFirstRecordByFilter(Accounts, "user = {:user} && issuer = {:issuer}", dbx.Params{"user": actor.UserID, "issuer": p.Issuer})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if existing != nil && (authorization.PublishCurrent || existing.GetString("subject") != subject) {
			return ErrConflict
		}
		account := existing
		if account == nil {
			collection, err := tx.FindCollectionByNameOrId(Accounts)
			if err != nil {
				return err
			}
			account = core.NewRecord(collection)
			account.Id = security.RandomStringWithAlphabet(15, "abcdefghijklmnopqrstuvwxyz0123456789")
		}
		if existing != nil && existing.GetString("config_hash") == p.binding() {
			_ = m.open(existing.GetString("credentials"), credentialPurpose(existing), &previous)
		}
		account.Set("generation", randomToken())
		account.Set("version", randomToken())
		account.Set("config_hash", p.binding())
		encrypted, err := m.seal(tokens, credentialPurpose(account))
		if err != nil {
			return err
		}
		account.Set("user", actor.UserID)
		account.Set("provider", p.ID)
		account.Set("issuer", p.Issuer)
		account.Set("subject", subject)
		account.Set("scopes", requested)
		account.Set("credentials", encrypted)

		if err := tx.Save(account); err != nil {
			return err
		}
		// Reauthorization replaces game grants with exactly the requested, actually granted set.
		if err := eraseArchive(tx, account.Id); err != nil {
			return err
		}
		if _, err := tx.DB().Delete(Records, dbx.HashExp{"connection": account.Id}).Execute(); err != nil {
			return err
		}
		old, err := tx.FindRecordsByFilter(Services, "connection = {:id}", "", 0, 0, dbx.Params{"id": account.Id})
		if err != nil {
			return err
		}
		for _, service := range old {
			if err := tx.Delete(service); err != nil {
				return err
			}
		}
		collection, err := tx.FindCollectionByNameOrId(Services)
		if err != nil {
			return err
		}
		for _, service := range p.Services {
			if !slices.Contains(serviceIDs, service.ID) {
				continue
			}
			record := core.NewRecord(collection)
			record.Set("connection", account.Id)
			record.Set("service", service.ID)
			record.Set("visibility", "private")
			record.Set("fields", []string{})
			if err := tx.Save(record); err != nil {
				return err
			}
			if authorization.PublishCurrent {
				initial = &initialPublication{user: actor.UserID, id: account.Id, generation: account.GetString("generation"),
					version: account.GetString("version"), subject: subject, grant: record.Id, config: fingerprint(p), scopes: requested}
			}
		}
		if err := tx.Delete(r); err != nil {
			return err
		}
		result, err = m.project(tx, account)
		return err
	})
	if err != nil {
		m.revoke(p, tokens)
		return Connection{}, err
	}
	if previous.AccessToken != "" && previous.AccessToken != tokens.AccessToken && (previous.RefreshToken == "" || previous.RefreshToken != tokens.RefreshToken) {
		m.revoke(p, previous)
	}
	if initial != nil {
		m.publishInitial(ctx, app, actor, initial, &result)
	}
	return result, nil
}

func credentialPurpose(r *core.Record) string {
	return accountPurpose(r.Id, r.GetString("generation"))
}

func accountPurpose(id, generation string) string {
	return "account:" + id + ":" + generation
}

type ConnectionList struct {
	Providers   []ProviderInfo `json:"providers"`
	Connections []Connection   `json:"connections"`
}

func (m *Manager) List(app core.App, actor Actor) (ConnectionList, error) {
	out := ConnectionList{Providers: m.ProvidersFor(actor.UserID), Connections: []Connection{}}
	if err := actor.check(app); err != nil {
		return out, err
	}
	rows, err := app.FindRecordsByFilter(Accounts, "user={:uid}", "created,id", 0, 0, dbx.Params{"uid": actor.UserID})
	if err != nil {
		return out, err
	}
	for _, row := range rows {
		connection, err := m.project(app, row)
		if err != nil {
			return out, err
		}
		out.Connections = append(out.Connections, connection)
	}
	return out, nil
}

func (m *Manager) project(app core.App, r *core.Record) (Connection, error) {
	result := Connection{ID: r.Id, Provider: r.GetString("provider"), Version: r.GetString("version"), Scopes: []string{}, Services: []ServiceConnection{}, Created: r.GetDateTime("created").Time(), Updated: r.GetDateTime("updated").Time()}
	if _, ok := m.providerFor(r); !ok {
		return result, nil
	}
	if err := r.UnmarshalJSONField("scopes", &result.Scopes); err != nil {
		return result, err
	}
	services, err := app.FindRecordsByFilter(Services, "connection = {:id}", "service", 0, 0, dbx.Params{"id": r.Id})
	if err != nil {
		return result, err
	}
	for _, grant := range services {
		item := ServiceConnection{Service: grant.GetString("service"), Visibility: grant.GetString("visibility"), Fields: []string{}}
		if err := grant.UnmarshalJSONField("fields", &item.Fields); err != nil {
			return result, err
		}
		row, err := recordRow(app, r.Id, item.Service)
		if err != nil {
			return result, err
		}
		item.Record = m.viewOf(r, row, item.Service)
		result.Services = append(result.Services, item)
	}
	return result, nil
}

// Disconnect must also work for a disabled or reconfigured provider.
func (m *Manager) Disconnect(app core.App, actor Actor, id, version string) error {
	return app.RunInTransaction(func(tx core.App) error {
		account, err := owned(tx, actor, id, version)
		if err != nil {
			return err
		}
		if err := deleteRequests(tx, actor.UserID, account.GetString("issuer")); err != nil {
			return err
		}
		return tx.Delete(account)
	})
}

func owned(app core.App, actor Actor, id, version string) (*core.Record, error) {
	if err := actor.check(app); err != nil {
		return nil, err
	}
	account, err := app.FindRecordById(Accounts, id)
	if err != nil || account.GetString("user") != actor.UserID {
		return nil, sql.ErrNoRows
	}
	if version == "" || account.GetString("version") != version {
		return nil, ErrConflict
	}
	return account, nil
}

func (m *Manager) providerFor(r *core.Record) (Provider, bool) {
	p, ok := m.lookup(r.GetString("provider"))
	return p, ok && p.Issuer == r.GetString("issuer") && p.AllowsUser(r.GetString("user")) && p.binding() == r.GetString("config_hash")
}

func deleteRequests(app core.App, userID, issuer string) error {
	rows, err := app.FindRecordsByFilter(Requests, "user = {:user} && issuer = {:issuer}", "", 0, 0, dbx.Params{"user": userID, "issuer": issuer})
	if err != nil {
		return err
	}
	for _, row := range rows {
		if err := app.Delete(row); err != nil {
			return err
		}
	}
	return nil
}
