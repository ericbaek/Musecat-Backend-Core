package connections

import (
	"encoding/json"
	"math"
	"slices"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/types"
)

// PublicMaimaiRatings projects only local cards for already-visible authors.
// Callers must apply profile visibility and block rules before passing IDs.
func (m *Manager) PublicMaimaiRatings(app core.App, ids []string) (map[string]int, error) {
	out := make(map[string]int)
	p, ok := m.lookup("maishift")
	if len(ids) == 0 || !ok || p.Development || p.Adapter != "maishift" {
		return out, nil
	}

	users, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		User       string         `db:"user"`
		ID         string         `db:"id"`
		Generation string         `db:"generation"`
		Fields     string         `db:"fields"`
		Fetched    types.DateTime `db:"fetched"`
		Payload    string         `db:"payload"`
	}
	// One consistent view of grant, account generation and encrypted card.
	// Never fetch the detail frame, credentials, archive or song catalog.
	err = app.DB().NewQuery(`SELECT a.user, a.id, a.generation, g.fields, r.fetched, r.payload
        FROM external_account_connection a
        JOIN external_service_connection g ON g.connection=a.id AND g.service='maimai'
        JOIN external_service_record r ON r.connection=a.id AND r.service=g.service
        WHERE a.user IN (SELECT value FROM json_each({:users}))
          AND a.provider='maishift' AND a.issuer={:issuer} AND a.config_hash={:binding}
          AND g.visibility='public' AND r.status={:ok}`).Bind(dbx.Params{
		"users": string(users), "issuer": p.Issuer, "binding": p.binding(), "ok": RecordOK,
	}).All(&rows)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		var fields []string
		if !p.AllowsUser(row.User) || !freshRecord(row.Fetched.Time()) ||
			json.Unmarshal([]byte(row.Fields), &fields) != nil || !slices.Contains(fields, "fields.rating") {
			continue
		}
		// Keep section keys for publication's complete selector check, but
		// skip decoding all the Best 50 rows.
		var card struct {
			RecordEnvelope
			Sections []struct {
				Key string `json:"key"`
			} `json:"sections"`
		}
		if m.open(row.Payload, cardPurpose(row.ID, row.Generation, "maimai"), &card) != nil ||
			card.Spec != RecordSpec || card.Service != "maimai" {
			continue
		}
		for _, section := range card.Sections {
			card.RecordEnvelope.Sections = append(card.RecordEnvelope.Sections, RecordSection{Key: section.Key})
		}
		projected, valid := publication(&card.RecordEnvelope, fields, p.Name)
		if !valid {
			continue
		}
		for _, field := range projected.Fields {
			score, numeric := field.Value.(float64)
			if field.Key == "rating" && field.Type == "integer" && numeric &&
				score >= 0 && score <= 99999 && score == math.Trunc(score) {
				out[row.User] = int(score)
			}
		}
	}
	return out, nil
}
