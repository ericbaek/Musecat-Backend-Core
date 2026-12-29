package connections

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

// Check consent independently of card visibility, archive jobs or profile views.
// Keep a bounded cursor, not a second persistent list of player identifiers.
type maishiftRechecks struct {
	mu    sync.Mutex
	after string
	next  time.Time
}

const recheckBatch = 8

func (q *maishiftRechecks) run(ctx context.Context, app core.App, m *Manager) error {
	if !q.mu.TryLock() {
		return nil
	}
	defer q.mu.Unlock()
	p, ok := m.lookup("maishift")
	if !ok || p.Adapter != "maishift" || time.Now().Before(q.next) {
		return nil
	}
	var queue []struct {
		ID string `db:"id"`
	}
	err := app.DB().NewQuery(`SELECT a.id FROM external_account_connection a
		WHERE a.provider='maishift' AND a.issuer={:issuer} AND a.config_hash={:binding} AND a.id>{:after}
		AND NOT EXISTS (SELECT 1 FROM external_service_record r WHERE r.connection=a.id AND r.retry_at>{:now})
		AND NOT EXISTS (SELECT 1 FROM external_record_archive h WHERE h.connection=a.id AND h.next_attempt>{:now})
		ORDER BY a.id LIMIT {:count}`).Bind(dbx.Params{
		"issuer": p.Issuer, "binding": p.binding(), "after": q.after, "count": recheckBatch + 1,
		"now": time.Now().UTC().Format("2006-01-02 15:04:05.000Z"),
	}).All(&queue)
	if err != nil {
		return err
	}
	for index, item := range queue {
		if index == recheckBatch || ctx.Err() != nil {
			return nil
		}
		q.after = item.ID
		call, cancel := context.WithTimeout(ctx, 6*time.Second)
		err := m.recheckMaishift(call, app, item.ID)
		cancel()
		var limited *maishiftRateLimitError
		if errors.As(err, &limited) {
			q.next = time.Now().Add(limited.RetryAfter)
			return nil
		}
		if err != nil && !errors.Is(err, ErrConflict) && !errors.Is(err, sql.ErrNoRows) {
			// Stop this batch on a provider outage, a client error or an
			// ambiguous response. Do not hammer the service or log its reply.
			return err
		}
	}
	q.after = ""
	q.next = time.Now().Add(15 * time.Minute)
	return nil
}

func (m *Manager) recheckMaishift(ctx context.Context, app core.App, id string) error {
	lock := m.accountLock(id)
	if !lock.TryLock() {
		return nil
	}
	defer lock.Unlock()
	account, err := app.FindRecordById(Accounts, id)
	if err != nil {
		return err
	}
	p, ok := m.providerFor(account)
	if !ok || p.Adapter != "maishift" || p.ID != "maishift" {
		return nil
	}
	var c credentials
	var scopes []string
	if account.UnmarshalJSONField("scopes", &scopes) != nil || !slices.Contains(scopes, "profile") ||
		m.open(account.GetString("credentials"), credentialPurpose(account), &c) != nil ||
		c.Subject == "" || !validCredential(c.AccessToken) || c.Expiry.IsZero() ||
		digest(p.ClientID+"\x00"+c.Subject) != account.GetString("subject") {
		return ErrUnavailable
	}
	if !c.Expiry.After(time.Now().Add(30 * time.Second)) {
		// Legacy profile-only accounts need renewed consent. A local expiry
		// or missing one-time credential is never proof of a disconnect.
		if !slices.Contains(scopes, "offline.access") || !validCredential(c.RefreshToken) {
			return nil
		}
		_, err = m.renew(ctx, app, account, p, c)
	} else {
		// /me costs five units of the user's budget. Decode only playerId,
		// without fetching scores, private history, a handle or public data.
		var subject string
		subject, err = m.identity(ctx, p, c.AccessToken)
		if err == nil && subject != c.Subject {
			return ErrProvider
		}
	}
	if !errors.Is(err, errAuthorization) {
		return err
	}
	return app.RunInTransaction(func(tx core.App) error {
		current, err := tx.FindRecordById(Accounts, id)
		if err != nil {
			return err
		}
		live, ok := m.providerFor(current)
		if !ok || fingerprint(live) != fingerprint(p) {
			return ErrConflict
		}
		for _, key := range []string{"user", "subject", "generation", "version", "credentials", "scopes"} {
			if current.GetString(key) != account.GetString(key) {
				return ErrConflict
			}
		}
		// Same cascading delete and post-commit revocation as owner disconnect.
		// Never cancel a newer, pending OAuth attempt.
		return tx.Delete(current)
	})
}
