package connections

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

func (a *maiArchive) unfinished() bool {
	return !a.Initialized || a.Cursor > 0 || slices.ContainsFunc(a.Items, func(s MaiSnapshot) bool { return !s.Ready })
}

func (m *Manager) controlArchive(app core.App, account *core.Record, check func(core.App) error, start bool) error {
	return app.RunInTransaction(func(tx core.App) error {
		if err := check(tx); err != nil {
			return err
		}
		current, err := tx.FindRecordById(Accounts, account.Id)
		if err != nil || current.GetString("generation") != account.GetString("generation") {
			return ErrConflict
		}
		if !grantedHistory(current) {
			return ErrInvalid
		}
		if _, err = consent(tx, current.Id, "maimai"); err != nil {
			return err
		}
		a, err := m.archive(tx, current)
		if err != nil {
			return err
		}
		if start && a.RetryAt != nil && a.RetryAt.After(time.Now()) {
			return ErrRate
		}
		a.Running = start && a.unfinished()
		return m.saveArchive(tx, current, a)
	})
}

// An immediate owner request, a comparison and the background worker use the
// same grant, saved page cursor and provider backoff. IDs supplied by a client
// are never used as arbitrary upstream selectors.
func (m *Manager) importOne(ctx context.Context, app core.App, s *maiSource, check func(core.App) error, in MaiCommand) (*MaiFrame, error) {
	if !grantedHistory(s.account) {
		return nil, ErrInvalid
	}
	a, err := m.archive(app, s.account)
	if err != nil {
		return nil, err
	}
	var snapshot *MaiSnapshot
	cursor := a.Cursor
	switch in.Action {
	case "frame":
		if in.SnapshotID == nil {
			return nil, ErrInvalid
		}
		for i, item := range a.Items {
			if item.ID == *in.SnapshotID {
				snapshot = &a.Items[i]
				break
			}
		}
		if snapshot == nil {
			return nil, sql.ErrNoRows
		}
		if snapshot.Ready {
			return m.past(app, s.account, snapshot.ID)
		}
	case "more":
		if cursor == 0 || a.Running {
			return nil, ErrInvalid
		}
	case "import":
		if !a.Running {
			return nil, nil
		}
		for i, item := range a.Items {
			if !item.Ready {
				snapshot = &a.Items[i]
				break
			}
		}
	case "retry":
		if a.Running {
			return nil, ErrInvalid
		}
		if a.FailedID != 0 {
			for i, item := range a.Items {
				if !item.Ready && item.ID == a.FailedID {
					snapshot = &a.Items[i]
					break
				}
			}
		}
		if a.FailedHead || a.Problem == "" {
			cursor = 0
		}
	default:
		return nil, ErrInvalid
	}
	if a.RetryAt != nil && a.RetryAt.After(time.Now()) {
		return nil, ErrRate
	}
	var previous string
	if a.record != nil {
		previous = a.record.GetString("summary")
	}
	lock := m.accountLock(s.account.Id)
	if !lock.TryLock() {
		return nil, ErrRate
	}
	defer lock.Unlock()
	if err = check(app); err != nil {
		return nil, err
	}
	if err = s.current(app); err != nil {
		return nil, err
	}
	// A parallel synchronous read may already have finished between validation
	// and acquisition. Check the encrypted version before spending the budget.
	if err = archiveVersion(app, s.account, previous); err != nil {
		return nil, err
	}
	var c credentials
	if m.open(s.account.GetString("credentials"), credentialPurpose(s.account), &c) != nil ||
		digest(s.provider.ClientID+"\x00"+c.Subject) != s.account.GetString("subject") {
		return nil, ErrUnavailable
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if !c.Expiry.After(time.Now().Add(30 * time.Second)) {
		c, err = m.renew(ctx, app, s.account, s.provider, c)
	}
	var frame *MaiFrame
	if err == nil {
		if snapshot == nil {
			var page *maiPage
			page, err = m.fetchPage(ctx, s.provider, c, cursor)
			if err == nil {
				err = a.merge(page, cursor == 0)
			}
		} else {
			frame, err = m.fetchPast(ctx, s.provider, c, *snapshot)
			if err == nil {
				snapshot.Ready = true
			}
		}
	}
	authorization := errors.Is(err, errAuthorization)
	if parent.Err() != nil && !authorization {
		return nil, parent.Err()
	}
	a.Problem, a.RetryAt, a.FailedID, a.FailedHead = "", nil, 0, false
	if err != nil && !authorization {
		problem, at := historyIssue(err)
		a.Problem, a.RetryAt = problem, &at
		if snapshot != nil {
			a.FailedID = snapshot.ID
		} else {
			a.FailedHead = cursor == 0
		}
		if problem != "rate_limited" {
			a.Running = false
		}
	} else if !a.unfinished() {
		a.Running = false
	}
	saved := app.RunInTransaction(func(tx core.App) error {
		if e := check(tx); e != nil {
			return e
		}
		current, e := tx.FindRecordById(Accounts, s.account.Id)
		if e != nil || current.GetString("generation") != s.account.GetString("generation") {
			return ErrConflict
		}
		if authorization {
			return tx.Delete(current)
		}
		g, e := consent(tx, current.Id, "maimai")
		if e != nil || g.Id != s.grant.Id || !grantedHistory(current) {
			return ErrConflict
		}
		// A stop or a new grant wins, even while the HTTP response is in flight.
		if e = archiveVersion(tx, current, previous); e != nil {
			return e
		}
		if err == nil && frame != nil {
			if e = m.storePast(tx, current, snapshot.ID, frame); e != nil {
				return e
			}
		}
		return m.saveArchive(tx, current, a)
	})
	if saved != nil {
		return nil, saved
	}
	if authorization {
		return nil, ErrProvider
	}
	if err != nil && in.Action == "frame" {
		if a.Problem == "rate_limited" {
			return nil, ErrRate
		}
		return nil, ErrProvider
	}
	return frame, nil
}

func archiveVersion(tx core.App, account *core.Record, expected string) error {
	r, err := tx.FindFirstRecordByFilter(Archives, "connection={:c}", dbx.Params{"c": account.Id})
	if errors.Is(err, sql.ErrNoRows) && expected == "" {
		return nil
	}
	if err != nil || r.GetString("summary") != expected {
		return ErrConflict
	}
	return nil
}

// Four independent players at most per tick. One 10-unit detail every seven
// seconds per player leaves headroom for updates under the 120/minute budget.
// Progress lives in SQLite, so a restart does not lose a user's pause or cursor.
func (m *Manager) importDue(ctx context.Context, app core.App, active func(core.App, *core.Record) error) error {
	due, err := app.FindRecordsByFilter(Archives, "running=true && (next_attempt='' || next_attempt<={:now})", "updated,id", 4, 0, dbx.Params{"now": time.Now().UTC().Format("2006-01-02 15:04:05.000Z")})
	if err != nil {
		return err
	}
	for _, row := range due {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		account, err := app.FindRecordById(Accounts, row.GetString("connection"))
		if err != nil {
			continue
		}
		check := func(tx core.App) error {
			u, err := tx.FindRecordById("user", account.GetString("user"))
			if err != nil {
				return err
			}
			return active(tx, u)
		}
		if _, ok := m.providerFor(account); !ok || !grantedHistory(account) || check(app) != nil {
			_ = m.controlArchive(app, account, func(core.App) error { return nil }, false)
			continue
		}
		card, err := recordRow(app, account.Id, "maimai")
		if err != nil {
			continue
		}
		if card == nil || time.Since(card.GetDateTime("fetched").Time()) >= 10*time.Minute || card.GetString("status") != RecordOK {
			if err = m.refreshCard(ctx, app, account, "maimai", check); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if !errors.Is(err, ErrRate) {
					_ = m.controlArchive(app, account, check, false)
				}
				continue
			}
			account, err = app.FindRecordById(Accounts, account.Id)
			if err != nil {
				continue
			}
		}
		s, err := m.source(app, account, false)
		if err != nil {
			_ = m.controlArchive(app, account, check, false)
			continue
		}
		_, _ = m.importOne(ctx, app, s, check, MaiCommand{Action: "import"})
	}
	return nil
}

func (m *Manager) registerImporter(app core.App, active func(core.App, *core.Record) error) {
	if _, ok := m.lookup("maishift"); !ok {
		return
	}
	app.OnServe().BindFunc(func(se *core.ServeEvent) error {
		if se.Server == nil {
			return se.Next()
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		se.App.OnTerminate().BindFunc(func(e *core.TerminateEvent) error {
			cancel()
			<-done
			return e.Next()
		})
		go func() {
			defer close(done)
			tick := time.NewTicker(7 * time.Second)
			defer tick.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-tick.C:
					if err := m.importDue(ctx, se.App, active); err != nil && ctx.Err() == nil {
						se.App.Logger().Warn("Could not update external record history")
					}
				}
			}
		}()
		return se.Next()
	})
}
