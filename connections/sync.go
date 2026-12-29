package connections

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/url"
	"slices"
	"sync"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

func (m *Manager) accountLock(id string) *sync.Mutex {
	return &m.refresh[int(sha256.Sum256([]byte(id))[0])%len(m.refresh)]
}

// Refresh is owner-initiated. Providers are never contacted by public reads.
func (m *Manager) Refresh(ctx context.Context, app core.App, actor Actor, id, version, service string) error {
	account, err := owned(app, actor, id, version)
	if err != nil {
		return err
	}
	return m.refreshCard(ctx, app, account, service, actor.check)
}

func (m *Manager) refreshCard(ctx context.Context, app core.App, account *core.Record, service string, check func(core.App) error) error {
	return m.syncCard(ctx, app, account, service, check, nil)
}

func (m *Manager) syncCard(ctx context.Context, app core.App, account *core.Record, service string, check func(core.App) error, initial *initialPublication) error {
	id := account.Id
	p, ok := m.providerFor(account)
	if !ok || !identifier.MatchString(service) {
		return ErrInvalid
	}
	lock := m.accountLock(id)
	if !lock.TryLock() {
		return ErrRate
	}
	defer lock.Unlock()
	grant, err := consent(app, id, service)
	if err != nil {
		return err
	}
	existing, err := recordRow(app, id, service)
	if err != nil {
		return err
	}
	if initial != nil && (existing != nil || !initial.matches(p, account, grant)) {
		return ErrConflict
	}
	if existing != nil && (existing.GetDateTime("retry_at").Time().After(time.Now()) ||
		time.Since(existing.GetDateTime("fetched").Time()) < recordMinRefresh) {
		return ErrRate
	}
	var c credentials
	if err = m.open(account.GetString("credentials"), credentialPurpose(account), &c); err != nil ||
		digest(p.ClientID+"\x00"+c.Subject) != account.GetString("subject") {
		return ErrUnavailable
	}

	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if !c.Expiry.After(time.Now().Add(30 * time.Second)) {
		c, err = m.renew(ctx, app, account, p, c)
	}
	var card RecordEnvelope
	if err == nil {
		if p.Adapter == "maishift" {
			card, err = fetchMaishift(ctx, m.client, p.ClientSecret, c.AccessToken, c.Subject, p.Region)
		} else if p.RecordsURL == "" {
			err = errUnsupported
		} else {
			var raw []byte
			raw, err = m.get(ctx, p.RecordsURL+"/services/"+service+"/records", c.AccessToken, recordMaxBytes)
			if err == nil {
				card, err = ParseEnvelope(raw, service, c.Subject)
			}
		}
	}

	var detail string
	var head *maiPage
	var headErr error
	if err == nil && card.latest != nil {
		detail, err = m.sealFrame(card.latest, detailPurpose(account, 0))
		if err == nil && grantedHistory(account) {
			head, headErr = m.fetchPage(ctx, p, c, 0)
			if errors.Is(headErr, errMaishiftUnauthorized) {
				err = headErr
			}
		}
	}
	// A denied request, privacy change or interrupted refresh must never show
	// the old public snapshot. A revoked grant erases the whole local link.
	var limit *maishiftRateLimitError
	status, problem := RecordOK, ""
	var retryAt time.Time
	result := error(nil)
	switch {
	case errors.Is(err, errAuthorization):
		status, problem, result = RecordUnavailable, "authorization", ErrProvider
	case errors.As(err, &limit):
		retryAt = time.Now().Add(max(recordMinRefresh, limit.RetryAfter))
		status, problem, result = RecordUnavailable, "rate_limited", ErrRate
	case errors.Is(err, errPrivate):
		status = RecordPrivate
	case errors.Is(err, errUnsupported):
		status = RecordUnsupported
	case err != nil:
		status, problem, result = RecordUnavailable, "fetch_failed", ErrProvider
	}
	if parent.Err() != nil && problem != "authorization" {
		return parent.Err()
	}
	err = app.RunInTransaction(func(tx core.App) error {
		if err := check(tx); err != nil {
			return err
		}
		latest, err := tx.FindRecordById(Accounts, id)
		if err != nil || latest.GetString("generation") != account.GetString("generation") {
			return ErrConflict
		}
		if initial != nil && latest.GetString("credentials") != account.GetString("credentials") {
			return ErrConflict
		}
		if problem == "authorization" {
			return tx.Delete(latest)
		}
		g, err := consent(tx, id, service)
		if err != nil || g.Id != grant.Id {
			return ErrConflict
		}
		row, err := recordRow(tx, id, service)
		if err != nil {
			return err
		}
		if initial != nil {
			provider, ok := m.providerFor(latest)
			if !ok || row != nil || !initial.matches(provider, latest, g) {
				return ErrConflict
			}
		}
		if row == nil {
			coll, err := tx.FindCollectionByNameOrId(Records)
			if err != nil {
				return err
			}
			row = core.NewRecord(coll)
			row.Set("connection", id)
			row.Set("service", service)
		}
		row.Set("status", status)
		row.Set("error", problem)
		row.Set("fetched", time.Now().UTC())
		row.Set("retry_at", retryAt)
		row.Set("source_updated", "")
		row.Set("payload", "")
		row.Set("detail", "")
		if status == RecordOK {
			encrypted, err := m.seal(card, payloadPurpose(latest, service))
			if err != nil {
				return err
			}
			row.Set("source_updated", card.UpdatedAt)
			if card.latest != nil {
				row.Set("detail", detail)
				if grantedHistory(latest) {
					if err := m.saveHead(tx, latest, head, headErr, card.latest); err != nil {
						return err
					}
				}
			}
			row.Set("payload", encrypted)
		}
		if err = tx.Save(row); err != nil {
			return err
		}
		if initial != nil && status == RecordOK {
			payload := m.viewOf(latest, row, service).Payload
			fields := initialSelectors(payload)
			if _, allowed := publication(payload, fields, p.Name); allowed {
				g.Set("visibility", "public")
				g.Set("fields", fields)
				if err := tx.Save(g); err != nil {
					return err
				}
			}
		} else if g.GetString("visibility") == "public" {
			var fields []string
			if err = g.UnmarshalJSONField("fields", &fields); err != nil {
				return err
			}
			_, allowed := publication(&card, fields, p.Name)
			// Confirmed privacy changes require fresh consent. Transient failures
			// hide the card while the scheduler retries within the provider budget.
			if status != RecordUnavailable && !allowed {
				g.Set("fields", []string{})
				g.Set("visibility", "private")
				if err = tx.Save(g); err != nil {
					return err
				}
			}
		}
		latest.Set("version", randomToken())
		return tx.Save(latest)
	})
	if err != nil {
		return err
	}
	return result
}

func grantedHistory(r *core.Record) bool {
	var scopes []string
	return r.GetString("provider") == "maishift" && r.UnmarshalJSONField("scopes", &scopes) == nil && slices.Contains(scopes, "history")
}

// Claim the single-use refresh token before calling the provider. A crash or
// lost response must not cause a second exchange of the same credential.
func (m *Manager) renew(ctx context.Context, app core.App, account *core.Record, p Provider, c credentials) (credentials, error) {
	if !validCredential(c.RefreshToken) {
		// A missing refresh token can mean the result of a rotation was
		// lost. It proves neither revocation nor permission to reuse it.
		if p.Adapter == "maishift" {
			return credentials{}, ErrProvider
		}
		return credentials{}, errAuthorization
	}
	var scopes []string
	if err := account.UnmarshalJSONField("scopes", &scopes); err != nil {
		return credentials{}, err
	}
	replace := func(value credentials) error {
		next, err := m.seal(value, credentialPurpose(account))
		if err != nil {
			return err
		}
		err = app.RunInTransaction(func(tx core.App) error {
			current, err := tx.FindRecordById(Accounts, account.Id)
			if err != nil || current.GetString("generation") != account.GetString("generation") ||
				current.GetString("credentials") != account.GetString("credentials") {
				return ErrConflict
			}
			current.Set("credentials", next)
			return tx.Save(current)
		})
		if err == nil {
			account.Set("credentials", next)
		}
		return err
	}
	pending := c
	pending.RefreshToken = ""
	if err := replace(pending); err != nil {
		return credentials{}, err
	}
	updated, err := m.token(ctx, p, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {c.RefreshToken}}, scopes)
	if err != nil {
		var limit *maishiftRateLimitError
		// A definitive client-auth rejection or rate limit precedes rotation.
		// Never retry the old token on an ambiguous or lost response.
		if errors.As(err, &limit) || errors.Is(err, errClientRejected) {
			if saveErr := replace(c); saveErr != nil {
				return credentials{}, saveErr
			}
		}
		return credentials{}, err
	}
	updated.Subject = c.Subject
	if updated.RefreshToken == "" {
		updated.RefreshToken = c.RefreshToken
	}
	if err = replace(updated); err != nil {
		m.revoke(p, updated)
		return credentials{}, err
	}
	return updated, nil
}

// Keep a bounded cursor across cron ticks. A fixed upper bound lets each
// sweep finish even when other records become due while it is in progress.
type publicRefreshQueue struct {
	mu                  sync.Mutex
	cutoff, fetched, id string
}

// Refresh only opted-in public services. A bounded queue is independent of
// profile traffic and never serves an expired snapshot if a job falls behind.
func (m *Manager) refreshPublic(ctx context.Context, app core.App, active func(core.App, *core.Record) error) error {
	q := &m.publicRefresh
	if ctx.Err() != nil || !q.mu.TryLock() {
		return nil
	}
	defer q.mu.Unlock()
	const pageSize = 64
	const layout = "2006-01-02 15:04:05.000Z"
	now := time.Now().UTC()
	if q.cutoff == "" {
		q.cutoff = now.Add(-10 * time.Minute).Format(layout)
	}
	remaining := 4
	for page := 0; page < 2 && remaining > 0 && ctx.Err() == nil; page++ {
		var due []struct {
			ID         string `db:"id"`
			Fetched    string `db:"fetched"`
			Connection string `db:"connection"`
			Service    string `db:"service"`
		}
		err := app.DB().NewQuery(`SELECT r.id,r.fetched,s.connection,s.service
 FROM external_service_connection s JOIN external_service_record r ON s.connection=r.connection AND s.service=r.service
 WHERE s.visibility='public' AND r.fetched<={:cutoff} AND (r.retry_at='' OR r.retry_at<={:now})
 AND (r.fetched,r.id)>({:fetched},{:id})
 ORDER BY r.fetched,r.id LIMIT {:limit}`).WithContext(ctx).Bind(dbx.Params{
			"cutoff": q.cutoff, "now": now.Format(layout), "fetched": q.fetched, "id": q.id, "limit": pageSize + 1,
		}).All(&due)
		if err != nil {
			return err
		}
		for _, g := range due[:min(len(due), pageSize)] {
			if ctx.Err() != nil || remaining == 0 {
				return nil
			}
			// Advance even for disabled providers, inactive users and busy
			// accounts, without modifying the saved card or its freshness.
			q.fetched, q.id = g.Fetched, g.ID
			r, err := app.FindRecordById(Accounts, g.Connection)
			if err != nil {
				continue
			}
			if p, ok := m.providerFor(r); !ok || p.Development {
				continue
			}
			check := func(tx core.App) error {
				user, err := tx.FindRecordById("user", r.GetString("user"))
				if err != nil {
					return err
				}
				return active(tx, user)
			}
			if check(app) != nil {
				continue
			}
			remaining--
			if err = m.refreshCard(ctx, app, r, g.Service, check); errors.Is(err, ErrRate) {
				return nil
			}
		}
		if len(due) <= pageSize {
			q.cutoff, q.fetched, q.id = "", "", ""
			return nil
		}
	}
	return nil
}
