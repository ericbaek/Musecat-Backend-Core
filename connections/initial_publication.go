package connections

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"

	"github.com/pocketbase/pocketbase/core"
)

// An opt-in must be an unambiguous, literal boolean under its exact wire key.
// encoding/json normally accepts duplicate keys, mixed casing and null.
func (in *StartInput) UnmarshalJSON(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	if token, err := dec.Token(); err != nil || token != json.Delim('{') {
		return ErrInvalid
	}
	var out StartInput
	seen := map[string]bool{}
	for dec.More() {
		token, err := dec.Token()
		key, ok := token.(string)
		if err != nil || !ok || seen[key] {
			return ErrInvalid
		}
		seen[key] = true
		switch key {
		case "provider":
			err = dec.Decode(&out.Provider)
		case "services":
			err = dec.Decode(&out.Services)
		case "history", "publish_current":
			value, tokenErr := dec.Token()
			flag, ok := value.(bool)
			if tokenErr != nil || !ok {
				return ErrInvalid
			}
			if key == "history" {
				out.History = flag
			} else {
				out.PublishCurrent = flag
			}
		default:
			return ErrInvalid
		}
		if err != nil {
			return ErrInvalid
		}
	}
	if token, err := dec.Token(); err != nil || token != json.Delim('}') {
		return ErrInvalid
	}
	*in = out
	return nil
}

func canPublishCurrent(p Provider, services []string) bool {
	return !p.Development && p.ID == "maishift" && p.Adapter == "maishift" &&
		len(services) == 1 && services[0] == "maimai"
}

// The encrypted verifier slot is erased at claim time. The callback cannot
// supply or upgrade a choice. Older scalar verifiers always mean private.
type pendingAuthorization struct {
	Verifier       string `json:"verifier"`
	PublishCurrent bool   `json:"publish_current"`
	Binding        string `json:"binding"`
}

func authorizationBinding(actor Actor, p Provider, state string, scopes, services []string) string {
	return fingerprint([]any{actor.UserID, digest(actor.Session), fingerprint(p), digest(state), scopes, services})
}

func (m *Manager) openAuthorization(r *core.Record) (pendingAuthorization, error) {
	var raw json.RawMessage
	var out pendingAuthorization
	if m.open(r.GetString("verifier"), "request:"+r.Id, &raw) != nil || len(raw) == 0 {
		return out, ErrUnavailable
	}
	if raw[0] == '"' {
		if json.Unmarshal(raw, &out.Verifier) != nil {
			return out, ErrUnavailable
		}
	} else if json.Unmarshal(raw, &out) != nil || !out.PublishCurrent || out.Binding == "" {
		return out, ErrUnavailable
	}
	if len(out.Verifier) != 43 {
		return out, ErrUnavailable
	}
	return out, nil
}

// Exists only on the stack of a successful first link. Never persist a
// pending permission that a scheduler or a later refresh could apply.
type initialPublication struct {
	user, id, generation, version, subject, grant, config string
	scopes                                                []string
}

func (s *initialPublication) matches(p Provider, a, g *core.Record) bool {
	var scopes, fields []string
	return canPublishCurrent(p, []string{g.GetString("service")}) && fingerprint(p) == s.config &&
		a.Id == s.id && a.GetString("user") == s.user && a.GetString("generation") == s.generation &&
		a.GetString("version") == s.version && a.GetString("subject") == s.subject &&
		a.UnmarshalJSONField("scopes", &scopes) == nil && slices.Equal(scopes, s.scopes) &&
		g.Id == s.grant && g.GetString("connection") == s.id && g.GetString("visibility") == "private" &&
		g.UnmarshalJSONField("fields", &fields) == nil && len(fields) == 0
}

func (m *Manager) publishInitial(ctx context.Context, app core.App, actor Actor, intent *initialPublication, result *Connection) {
	account, err := owned(app, actor, intent.id, intent.version)
	if err != nil {
		return
	}
	// The link is already committed. An interrupted or unavailable sync
	// cannot make a later refresh opt in. Revocation still removes the link.
	_ = m.syncCard(ctx, app, account, "maimai", actor.check, intent)
	if actor.check(app) == nil {
		current, err := app.FindRecordById(Accounts, intent.id)
		if err == nil && current.GetString("generation") == intent.generation && current.GetString("user") == actor.UserID {
			if fresh, err := m.project(app, current); err == nil {
				*result = fresh
			}
		}
	}
}

// This list is the precise disclosure made at start. A provider update,
// future metric or private snapshot must never broaden that disclosure.
func initialSelectors(card *RecordEnvelope) []string {
	if card == nil || card.Visibility != "public" || card.Service != "maimai" ||
		card.GameSchema != "musecat-game/maimai/v1" {
		return nil
	}
	var fields []string
	for _, f := range card.Fields {
		switch f.Key {
		case "region", "rating", "played_charts", "play_count_total", "play_count_current",
			"class_rank", "course_rank", "stars", "best_estimated",
			"aaa_or_better", "s_or_better", "s_plus_or_better", "ss_or_better",
			"ss_plus_or_better", "sss_or_better", "sss_plus",
			"fc_or_better", "fc_plus_or_better", "ap_or_better", "ap_plus",
			"fs_or_better", "fs_plus_or_better", "fsd_or_better", "fsd_plus":
			fields = append(fields, "fields."+f.Key)
		}
	}
	for _, s := range card.Sections {
		if s.Key == "best_new" || s.Key == "best_old" {
			fields = append(fields, "sections."+s.Key)
		}
	}
	return fields
}
