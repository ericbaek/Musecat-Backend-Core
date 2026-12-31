package connections

import (
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

func recordRow(app core.App, id, service string) (*core.Record, error) {
	r, err := app.FindFirstRecordByFilter(Records, "connection={:c} && service={:s}", dbx.Params{"c": id, "s": service})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return r, err
}

func consent(app core.App, id, service string) (*core.Record, error) {
	return app.FindFirstRecordByFilter(Services, "connection={:c} && service={:s}", dbx.Params{"c": id, "s": service})
}

func payloadPurpose(account *core.Record, service string) string {
	return cardPurpose(account.Id, account.GetString("generation"), service)
}

func cardPurpose(id, generation, service string) string {
	return "card:" + accountPurpose(id, generation) + ":" + service
}

func freshRecord(fetched time.Time) bool {
	age := time.Since(fetched)
	return !fetched.IsZero() && age >= 0 && age < recordFreshFor
}

func (m *Manager) viewOf(account, row *core.Record, service string) RecordView {
	v := RecordView{Status: RecordUnavailable}
	if row == nil {
		return v
	}
	v.Status, v.Error = row.GetString("status"), row.GetString("error")
	fetched := row.GetDateTime("fetched").Time().UTC()
	v.FetchedAt = &fetched
	if t := row.GetDateTime("retry_at").Time().UTC(); t.After(time.Now()) {
		v.RetryAt = &t
	}
	if v.Status != RecordOK {
		return v
	}
	var payload RecordEnvelope
	if !freshRecord(fetched) ||
		m.open(row.GetString("payload"), payloadPurpose(account, service), &payload) != nil ||
		payload.Spec != RecordSpec || payload.Service != service {
		v.Status = RecordUnavailable
		v.Error = "stale"
		return v
	}
	v.Payload = &payload
	v.UpdatedAt = &payload.UpdatedAt
	return v
}

// An explicit allowlist is applied again on every read. New fields and
// provider links, media URLs, omissions and account identifiers never inherit
// permission from a previous card version.
func publication(payload *RecordEnvelope, fields []string, name string) (RecordEnvelope, bool) {
	var empty RecordEnvelope
	if payload == nil || payload.Visibility != "public" || len(fields) == 0 || len(fields) > 30 {
		return empty, false
	}
	e := RecordEnvelope{Spec: RecordSpec, Service: payload.Service, GameSchema: payload.GameSchema,
		Visibility: "public", UpdatedAt: payload.UpdatedAt, Source: RecordSource{Name: name},
		Fields: []RecordField{}, Sections: []RecordSection{}}
	selected := map[string]bool{}
	for _, key := range fields {
		if selected[key] {
			return empty, false
		}
		selected[key] = true
	}
	if payload.Player != nil && selected["player"] {
		e.Player = payload.Player
		delete(selected, "player")
	}
	if payload.RecentPlays != nil && selected["recent_plays"] {
		plays := *payload.RecentPlays
		plays.MoreURL = ""
		plays.Plays = slices.Clone(plays.Plays)
		for i := range plays.Plays {
			plays.Plays[i].Song.ImageURL = ""
			plays.Plays[i].ID = ""
			plays.Plays[i].Chart.ID = ""
			plays.Plays[i].Song.ID = ""
		}
		e.RecentPlays = &plays
		delete(selected, "recent_plays")
	}
	for _, f := range payload.Fields {
		key := "fields." + f.Key
		if selected[key] {
			e.Fields = append(e.Fields, f)
			delete(selected, key)
		}
	}
	for _, s := range payload.Sections {
		key := "sections." + s.Key
		if selected[key] {
			s.MoreURL = ""
			e.Sections = append(e.Sections, s)
			delete(selected, key)
		}
	}
	if len(selected) > 0 {
		return empty, false
	}
	return e, true
}

func (m *Manager) SetVisibility(app core.App, actor Actor, id, version, service, visibility string, fields []string) error {
	if (visibility != "public" && visibility != "private") || fields == nil || (visibility == "private" && len(fields) != 0) {
		return ErrInvalid
	}
	return app.RunInTransaction(func(tx core.App) error {
		account, err := owned(tx, actor, id, version)
		if err != nil {
			return err
		}
		grant, err := consent(tx, id, service)
		if err != nil {
			return err
		}
		if visibility == "public" {
			p, ok := m.providerFor(account)
			if !ok || p.Development {
				return ErrInvalid
			}
			row, err := recordRow(tx, id, service)
			if err != nil {
				return err
			}
			if _, valid := publication(m.viewOf(account, row, service).Payload, fields, p.Name); !valid {
				return ErrInvalid
			}
		}
		grant.Set("visibility", visibility)
		grant.Set("fields", fields)
		if err = tx.Save(grant); err != nil {
			return err
		}
		account.Set("version", randomToken())
		return tx.Save(account)
	})
}

// PublicRecords only projects a local snapshot. A profile view never sends
// the viewer's IP to a provider or spends the player's synchronization budget.
func (m *Manager) PublicRecords(app core.App, uid string) ([]PublicRecord, error) {
	out := []PublicRecord{}
	rows, err := app.FindRecordsByFilter(Accounts, "user={:u}", "created,id", 0, 0, dbx.Params{"u": uid})
	if err != nil {
		return out, err
	}
	for _, r := range rows {
		p, ok := m.providerFor(r)
		if !ok || p.Development {
			continue
		}
		grants, err := app.FindRecordsByFilter(Services, "connection={:c} && visibility='public'", "service", 0, 0, dbx.Params{"c": r.Id})
		if err != nil {
			return nil, err
		}
		for _, g := range grants {
			service := g.GetString("service")
			i := slices.IndexFunc(p.Services, func(s Service) bool { return s.ID == service })
			if i == -1 {
				continue
			}
			var fields []string
			if err := g.UnmarshalJSONField("fields", &fields); err != nil {
				continue
			}
			row, err := recordRow(app, r.Id, service)
			if err != nil {
				return nil, err
			}
			view := m.viewOf(r, row, service)
			card, ok := publication(view.Payload, fields, p.Name)
			if !ok {
				continue
			}
			serviceName := p.Services[i].Name
			if p.Adapter == "maishift" && service == "maimai" {
				// The owner-facing service name contains the edition. Public
				// readers may only see the region through an explicit selection.
				serviceName = "maimai DX"
			}
			out = append(out, PublicRecord{Provider: p.ID, Attribution: p.Attribution, ProviderName: p.Name, Service: service, ServiceName: serviceName, FetchedAt: *view.FetchedAt, UpdatedAt: card.UpdatedAt, Payload: card})
		}
	}
	return out, nil
}
