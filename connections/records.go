package connections

import (
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Records is the cache of validated game cards.
const Records = "external_service_record"

// RecordSpec is the only envelope version Musecat accepts.
const RecordSpec = "musecat-records/v1"

const (
	RecordOK          = "ok"          // envelope cached; partner visibility public or private is in the payload
	RecordPrivate     = "private"     // partner reported records_private; nothing is displayed
	RecordUnavailable = "unavailable" // fetch failed; discard cached scores and hide the card
	RecordUnsupported = "unsupported" // provider has no records_url
)

const (
	recordMaxBytes   = 256 << 10
	recordFreshFor   = 15 * time.Minute
	recordMinRefresh = time.Minute
)

var recordFieldTypes = []string{"integer", "decimal", "string", "percent", "datetime", "date", "rank"}

type RecordLabel struct {
	Ko string `json:"ko,omitempty"`
	En string `json:"en"`
	Ja string `json:"ja,omitempty"`
}
type RecordField struct {
	Key       string      `json:"key"`
	Label     RecordLabel `json:"label"`
	Type      string      `json:"type"`
	Value     any         `json:"value"`
	Precision *int        `json:"precision,omitempty"`
}
type RecordColumn struct {
	Key   string      `json:"key"`
	Label RecordLabel `json:"label"`
	Type  string      `json:"type"`
}
type RecordSection struct {
	Key     string         `json:"key"`
	Label   RecordLabel    `json:"label"`
	Columns []RecordColumn `json:"columns"`
	Rows    [][]any        `json:"rows"`
	Total   *int           `json:"total,omitempty"`
	MoreURL string         `json:"more_url,omitempty"`
}
type RecordPlayer struct {
	Name  string `json:"name,omitempty"`
	Title string `json:"title,omitempty"`
	Level *int   `json:"level,omitempty"`
	Team  string `json:"team,omitempty"`
}
type RecordSource struct {
	Name string `json:"name"`
	URL  string `json:"url,omitempty"`
}

// RecordPlay uses stable provider-local IDs; metrics retain their game-specific units.
type RecordPlay struct {
	ID       string        `json:"id,omitempty"`
	PlayedAt time.Time     `json:"played_at"`
	Song     RecordSong    `json:"song"`
	Chart    RecordChart   `json:"chart"`
	Fields   []RecordField `json:"fields"`
}
type RecordSong struct {
	ID       string `json:"id,omitempty"`
	Title    string `json:"title"`
	Artist   string `json:"artist,omitempty"`
	ImageURL string `json:"image_url,omitempty"`
}
type RecordChart struct {
	ID         string `json:"id,omitempty"`
	Difficulty string `json:"difficulty"`
	Level      string `json:"level,omitempty"`
	Mode       string `json:"mode,omitempty"`
}
type RecordRecentPlays struct {
	Plays   []RecordPlay `json:"plays"`
	Total   *int         `json:"total,omitempty"`
	MoreURL string       `json:"more_url,omitempty"`
}

// RecordSelection explains omitted groups or individual fields without implying zero.
type RecordSelection struct {
	Key    string `json:"key"`
	Status string `json:"status"`
}

// RecordEnvelope is the validated, size-bounded projection of a partner response.
type RecordEnvelope struct {
	latest      *MaiFrame          // First-party detail, never decoded from the partner SDK wire.
	Spec        string             `json:"spec"`
	GameSchema  string             `json:"game_schema,omitempty"`
	RecentPlays *RecordRecentPlays `json:"recent_plays,omitempty"`
	Selection   []RecordSelection  `json:"selection,omitempty"`
	Service     string             `json:"service"`
	Visibility  string             `json:"visibility"`
	UpdatedAt   time.Time          `json:"updated_at"`
	Source      RecordSource       `json:"source"`
	Player      *RecordPlayer      `json:"player,omitempty"`
	Fields      []RecordField      `json:"fields"`
	Sections    []RecordSection    `json:"sections"`
}

// RecordView is what owners and public readers receive. Sub is never included.
type RecordView struct {
	Status    string          `json:"status"`
	Error     string          `json:"error,omitempty"`
	FetchedAt *time.Time      `json:"fetched_at"`
	UpdatedAt *time.Time      `json:"updated_at"`
	RetryAt   *time.Time      `json:"retry_at,omitempty"`
	Payload   *RecordEnvelope `json:"payload"`
}

// PublicRecord is a record shown on a user's public profile.
type PublicRecord struct {
	Attribution  *RecordLabel   `json:"attribution,omitempty"`
	Provider     string         `json:"provider"`
	ProviderName string         `json:"provider_name"`
	Service      string         `json:"service"`
	ServiceName  string         `json:"service_name"`
	FetchedAt    time.Time      `json:"fetched_at"`
	UpdatedAt    time.Time      `json:"updated_at"`
	Payload      RecordEnvelope `json:"payload"`
}

var errEnvelope = errors.New("invalid record envelope")

const maxSafeNumber = 1<<53 - 1

var identifier = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
var dnsLabel = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
var numberLabel = regexp.MustCompile(`^(?:[0-9]+|0x[0-9a-f]*)$`)
var dateTime = regexp.MustCompile(`^\d{4}-\d\d-\d\dT(?:[01]\d|2[0-3]):[0-5]\d:[0-5]\d(?:\.\d{1,9})?(?:Z|[+-](?:[01]\d|2[0-3]):[0-5]\d)$`)

// Match the ASCII authority and RFC 3986 path in the original wire value.
var recordHTTPSURL = regexp.MustCompile(`^https://([A-Za-z0-9.-]{1,253})(?::443)?(?:/(?:[A-Za-z0-9._~!$&'()*+,;=:@/-]|%[A-Fa-f0-9]{2})*)?$`)

func httpsLink(raw string) bool {
	if raw == "" {
		return true
	}
	if len(raw) > 2048 {
		return false
	}
	match := recordHTTPSURL.FindStringSubmatch(raw)
	if match == nil {
		return false
	}
	labels := strings.Split(strings.ToLower(match[1]), ".")
	last := labels[len(labels)-1]
	if len(labels) < 2 || last == "localhost" || last == "local" || numberLabel.MatchString(last) {
		return false
	}
	for _, label := range labels {
		if !dnsLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func validLabel(l RecordLabel) bool {
	return l.En != "" && len(l.En) <= 64 && len(l.Ko) <= 64 && len(l.Ja) <= 64
}

func validKey(k string) bool {
	return identifier.MatchString(k)
}

func validValue(kind string, v any) bool {
	if v == nil {
		return true
	}
	switch kind {
	case "integer":
		n, ok := v.(json.Number)
		if !ok {
			return false
		}
		v, err := n.Int64()
		return err == nil && v >= -maxSafeNumber && v <= maxSafeNumber
	case "decimal", "percent":
		n, ok := v.(json.Number)
		if !ok {
			return false
		}
		v, err := n.Float64()
		return err == nil && v >= -maxSafeNumber && v <= maxSafeNumber
	case "string":
		s, ok := v.(string)
		return ok && len(s) <= 256
	case "datetime":
		s, ok := v.(string)
		if !ok {
			return false
		}
		_, err := time.Parse(time.RFC3339, s)
		return err == nil && dateTime.MatchString(s)
	case "date":
		s, ok := v.(string)
		if !ok {
			return false
		}
		_, err := time.Parse("2006-01-02", s)
		return err == nil
	case "rank":
		switch t := v.(type) {
		case string:
			return len(t) <= 32
		case json.Number:
			return validValue("integer", t)
		}
		return false
	}
	return false
}

func validRecordFields(fields []RecordField, limit int) bool {
	if len(fields) > limit {
		return false
	}
	keys := map[string]bool{}
	for _, f := range fields {
		if !validKey(f.Key) || keys[f.Key] || !validLabel(f.Label) || !slices.Contains(recordFieldTypes, f.Type) || !validValue(f.Type, f.Value) || (f.Precision != nil && (*f.Precision < 0 || *f.Precision > 6)) {
			return false
		}
		keys[f.Key] = true
	}
	return true
}

func validRecordExtensions(e RecordEnvelope) bool {
	if e.GameSchema != "" && e.GameSchema != "musecat-game/"+e.Service+"/v1" {
		return false
	}
	if r := e.RecentPlays; r != nil {
		if r.Plays == nil || len(r.Plays) > 50 || !httpsLink(r.MoreURL) || (r.Total != nil && (*r.Total < len(r.Plays) || *r.Total > maxSafeNumber)) {
			return false
		}
		seen := map[string]bool{}
		var previous time.Time
		for _, p := range r.Plays {
			if p.Fields == nil || len(p.ID) > 128 || (p.ID != "" && seen[p.ID]) || p.PlayedAt.IsZero() || p.PlayedAt.After(time.Now().Add(time.Hour)) || (!previous.IsZero() && p.PlayedAt.After(previous)) {
				return false
			}
			if p.ID != "" {
				seen[p.ID] = true
			}
			previous = p.PlayedAt
			if len(p.Song.ID) > 128 || p.Song.Title == "" || len(p.Song.Title) > 256 || len(p.Song.Artist) > 256 || !httpsLink(p.Song.ImageURL) || len(p.Chart.ID) > 128 || p.Chart.Difficulty == "" || len(p.Chart.Difficulty) > 64 || len(p.Chart.Level) > 32 || len(p.Chart.Mode) > 64 || !validRecordFields(p.Fields, 16) {
				return false
			}
		}
	}
	if len(e.Selection) > 64 {
		return false
	}
	seen := map[string]bool{}
	for _, item := range e.Selection {
		if seen[item.Key] || !slices.Contains([]string{"denied", "no_data", "unsupported"}, item.Status) {
			return false
		}
		seen[item.Key] = true
		switch item.Key {
		case "player":
			if e.Player != nil {
				return false
			}
		case "fields":
			if len(e.Fields) > 0 {
				return false
			}
		case "sections":
			if len(e.Sections) > 0 {
				return false
			}
		case "recent_plays":
			if e.RecentPlays != nil {
				return false
			}
		default:
			group, key, ok := strings.Cut(item.Key, ".")
			if !ok || !validKey(key) {
				return false
			}
			switch group {
			case "fields":
				for _, f := range e.Fields {
					if f.Key == key {
						return false
					}
				}
			case "sections":
				for _, section := range e.Sections {
					if section.Key == key {
						return false
					}
				}
			default:
				return false
			}
		}
	}
	return true
}

// ParseEnvelope validates a partner response against the spec. The service must match
// the requested one and sub must equal the connection's verified subject; sub is then
// dropped so it never reaches storage or clients.
func ParseEnvelope(data []byte, service, subject string) (RecordEnvelope, error) {
	if len(data) > recordMaxBytes || len(subject) > 256 || strings.TrimSpace(subject) == "" || !identifier.MatchString(service) || !validWire(data) {
		return RecordEnvelope{}, errEnvelope
	}
	var raw struct {
		RecordEnvelope
		Sub       string `json:"sub"`
		UpdatedAt string `json:"updated_at"`
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	decoder.UseNumber()
	if err := decoder.Decode(&raw); err != nil {
		return RecordEnvelope{}, errEnvelope
	}
	if decoder.Decode(new(any)) != io.EOF {
		return RecordEnvelope{}, errEnvelope
	}
	e := raw.RecordEnvelope
	if raw.Fields == nil || raw.Sections == nil || raw.Spec != RecordSpec || raw.Service != service || raw.Sub != subject || (raw.Visibility != "public" && raw.Visibility != "private") {
		return RecordEnvelope{}, errEnvelope
	}
	updated, err := time.Parse(time.RFC3339, raw.UpdatedAt)
	if err != nil || !dateTime.MatchString(raw.UpdatedAt) || updated.After(time.Now().Add(time.Hour)) {
		return RecordEnvelope{}, errEnvelope
	}
	e.UpdatedAt = updated.UTC()
	if e.Source.Name == "" || len(e.Source.Name) > 128 || !httpsLink(e.Source.URL) {
		return RecordEnvelope{}, errEnvelope
	}
	if e.Player != nil {
		if len(e.Player.Name) > 64 || len(e.Player.Title) > 128 || len(e.Player.Team) > 64 || (e.Player.Level != nil && (*e.Player.Level < 0 || *e.Player.Level > 1_000_000)) {
			return RecordEnvelope{}, errEnvelope
		}
	}
	if !validRecordFields(e.Fields, 24) || len(e.Sections) > 4 || !validRecordExtensions(e) {
		return RecordEnvelope{}, errEnvelope
	}
	sections := map[string]bool{}
	for _, s := range e.Sections {
		if !validKey(s.Key) || sections[s.Key] || !validLabel(s.Label) || len(s.Columns) == 0 || len(s.Columns) > 8 || s.Rows == nil || len(s.Rows) > 50 || !httpsLink(s.MoreURL) || (s.Total != nil && (*s.Total < len(s.Rows) || *s.Total > maxSafeNumber)) {
			return RecordEnvelope{}, errEnvelope
		}
		sections[s.Key] = true
		cols := map[string]bool{}
		for _, c := range s.Columns {
			if !validKey(c.Key) || cols[c.Key] || !validLabel(c.Label) || !slices.Contains(recordFieldTypes, c.Type) {
				return RecordEnvelope{}, errEnvelope
			}
			cols[c.Key] = true
		}
		for _, row := range s.Rows {
			if len(row) != len(s.Columns) {
				return RecordEnvelope{}, errEnvelope
			}
			for i, cell := range row {
				if !validValue(s.Columns[i].Type, cell) {
					return RecordEnvelope{}, errEnvelope
				}
			}
		}
	}
	return e, nil
}
