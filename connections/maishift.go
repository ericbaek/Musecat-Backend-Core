package connections

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var (
	errMaishiftUnauthorized = errors.New("maishift authorization required")
	errMaishiftData         = errors.New("maishift data unavailable")
	maishiftLevel           = regexp.MustCompile(`^(?:[1-6]|(?:[7-9]|1[0-5])\+?)$`)
	maishiftClass           = regexp.MustCompile(`^(?:[AB][1-5]|S{1,3}[1-5]|LEGEND)$`)
	maishiftCourse          = regexp.MustCompile(`^(?:NONE|(?:SHIN_)?DAN_(?:[1-9]|10)|(?:SHIN|URA)_KAIDEN)$`)
)

type maishiftRateLimitError struct{ RetryAfter time.Duration }

func (*maishiftRateLimitError) Error() string { return "maishift rate limited" }

func maishiftRetryAfter(raw string) time.Duration {
	raw = strings.TrimSpace(raw)
	if seconds, err := strconv.ParseUint(raw, 10, 32); err == nil {
		return max(time.Second, time.Duration(seconds)*time.Second)
	}
	if date, err := http.ParseTime(raw); err == nil {
		return max(time.Second, time.Until(date))
	}
	return time.Minute
}

// Never return a transport or JSON error containing the request URL, credentials
// or upstream payload. Public profile requests are intentionally unauthenticated
// as a player, even though they still need the application key.
func maishiftGet(ctx context.Context, client *http.Client, apiKey, token, region, path string, out any) error {
	return maishiftQuery(ctx, client, apiKey, token, path, url.Values{"region": {region}}, out)
}

func maishiftQuery(ctx context.Context, client *http.Client, apiKey, token, path string, q url.Values, out any) error {
	const origin = "https://maimai.shiftpsh.com/api/v1"
	endpoint := origin + path
	if len(q) > 0 {
		endpoint += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return errMaishiftData
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Cache-Control", "no-cache")
	req.Header.Set("X-API-Key", apiKey)
	if path == "/me" || path == "/me/records" || path == "/me/snapshots" || strings.HasPrefix(path, "/me/snapshots/") {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errMaishiftData
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		// A rejected app key also returns 401, even on public routes.
		// Only an explicit player-token rejection can invalidate a link.
		if req.Header.Get("Authorization") != "" {
			var failure struct {
				Error struct{ Code string }
			}
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4097))
			if readErr == nil && len(body) <= 4096 && json.Unmarshal(body, &failure) == nil && failure.Error.Code == "invalid_token" {
				return errors.Join(errMaishiftUnauthorized, errAuthorization)
			}
		}
		return errMaishiftUnauthorized
	case http.StatusTooManyRequests:
		return &maishiftRateLimitError{RetryAfter: maishiftRetryAfter(resp.Header.Get("Retry-After"))}
	case http.StatusOK:
	default:
		return errMaishiftData
	}
	if header := resp.Header.Get("Content-Type"); header != "" {
		if typ, _, err := mime.ParseMediaType(header); err != nil || typ != "application/json" {
			return errMaishiftData
		}
	}
	limit := int64(64 << 10)
	if strings.HasSuffix(path, "/records") || strings.HasPrefix(path, "/me/snapshots/") {
		limit = 8 << 20
	}
	if resp.ContentLength > limit {
		return errMaishiftData
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || int64(len(data)) > limit || !utf8.Valid(data) || json.Unmarshal(data, out) != nil {
		return errMaishiftData
	}
	return nil
}

// JSON numbers are mandatory. Missing, null or unsafe values must not turn
// into real-looking zero scores in a public card.
type maishiftNumber struct {
	n   int64
	set bool
}

func (v *maishiftNumber) UnmarshalJSON(raw []byte) error {
	n, err := strconv.ParseUint(string(raw), 10, 53)
	if err != nil {
		return errMaishiftData
	}
	v.n, v.set = int64(n), true
	return nil
}

// A null playCount means the provider does not have this information.
// An explicitly reported zero is useful and must survive the projection.
type maishiftPlayCount struct {
	Total   maishiftNumber `json:"total"`
	Current maishiftNumber `json:"current"`
}

func (v *maishiftPlayCount) UnmarshalJSON(raw []byte) error {
	type wire maishiftPlayCount
	var counts *wire
	if json.Unmarshal(raw, &counts) != nil {
		return errMaishiftData
	}
	if counts == nil {
		*v = maishiftPlayCount{}
		return nil
	}
	if !counts.Total.set || !counts.Current.set || counts.Current.n > counts.Total.n {
		return errMaishiftData
	}
	*v = maishiftPlayCount(*counts)
	return nil
}

type maishiftProfile struct {
	PlayerID string   `json:"playerId"`
	Handle   string   `json:"handle"`
	Regions  []string `json:"regions"`
	Region   string   `json:"region"`
	Profile  struct {
		Title struct {
			Text string `json:"text"`
			Tier string `json:"tier"`
		} `json:"title"`
		Name       string            `json:"name"`
		Rating     maishiftNumber    `json:"rating"`
		ClassRank  string            `json:"classRank"`
		CourseRank string            `json:"courseRank"`
		Stars      maishiftNumber    `json:"stars"`
		PlayCount  maishiftPlayCount `json:"playCount"`
		SyncedAt   time.Time         `json:"syncedAt"`
	} `json:"profile"`
}

// MaiOwnerProfile is private even if the player publishes every score.
// Only retain short, displayable fields from the authorized /me response.
type MaiOwnerProfile struct {
	Name    string   `json:"name,omitempty"`
	Title   string   `json:"title,omitempty"`
	Tier    string   `json:"tier,omitempty"`
	Regions []string `json:"regions,omitempty"`
}

func (p maishiftProfile) ownerProfile() *MaiOwnerProfile {
	clean := func(s string, limit int) string {
		s = strings.TrimSpace(s)
		if !utf8.ValidString(s) || utf8.RuneCountInString(s) > limit || strings.IndexFunc(s, func(r rune) bool {
			return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) || r == utf8.RuneError
		}) >= 0 {
			return ""
		}
		return s
	}
	v := &MaiOwnerProfile{Name: clean(p.Profile.Name, 64), Title: clean(p.Profile.Title.Text, 128)}
	if v.Title != "" {
		switch p.Profile.Title.Tier {
		case "NORMAL", "BRONZE", "SILVER", "GOLD", "RAINBOW":
			v.Tier = p.Profile.Title.Tier
		}
	}
	for _, r := range p.Regions {
		switch r {
		case "intl", "jp", "na":
			if !slices.Contains(v.Regions, r) {
				v.Regions = append(v.Regions, r)
			}
		}
	}
	if v.Name == "" && v.Title == "" && len(v.Regions) == 0 {
		return nil
	}
	return v
}

func (p maishiftProfile) validFor(subject, region string) bool {
	t := p.Profile.SyncedAt
	return p.PlayerID == subject && p.Region == region && p.Profile.Rating.set &&
		(p.Profile.ClassRank == "" || maishiftClass.MatchString(p.Profile.ClassRank)) &&
		(p.Profile.CourseRank == "" || maishiftCourse.MatchString(p.Profile.CourseRank)) &&
		!t.IsZero() && !t.After(time.Now().Add(time.Hour))
}

func (p maishiftProfile) sameSnapshot(other maishiftProfile) bool {
	return p.Handle == other.Handle && p.Region == other.Region &&
		p.Profile.Name == other.Profile.Name && p.Profile.Rating == other.Profile.Rating &&
		p.Profile.ClassRank == other.Profile.ClassRank && p.Profile.CourseRank == other.Profile.CourseRank &&
		p.Profile.Stars == other.Profile.Stars && p.Profile.PlayCount == other.Profile.PlayCount &&
		p.Profile.SyncedAt.Equal(other.Profile.SyncedAt)
}

// A missing or unusable handle still permits an owner-only preview.
func maishiftPublicHandle(s string) bool {
	return strings.TrimSpace(s) != "" && utf8.RuneCountInString(s) <= 32 && s != "." && s != ".." &&
		!strings.ContainsAny(s, "/\\%?#") && strings.IndexFunc(s, unicode.IsControl) < 0
}

// Keep maishiftChart comparable so the public copy, including the certainty
// of every rating, can be checked against the authorized player's records.
type maishiftAccuracy uint8

const (
	maishiftEstimated maishiftAccuracy = iota + 1
	maishiftAccurate
)

func (v *maishiftAccuracy) UnmarshalJSON(raw []byte) error {
	switch string(raw) {
	case "true":
		*v = maishiftAccurate
	case "false":
		*v = maishiftEstimated
	default:
		return errMaishiftData
	}
	return nil
}

type maishiftChart struct {
	ID            maishiftNumber   `json:"chartId"`
	Title         string           `json:"title"`
	Type          string           `json:"type"`
	Difficulty    string           `json:"difficulty"`
	Level         string           `json:"level"`
	InternalLevel maishiftNumber   `json:"internalLevel"`
	Achievement   maishiftNumber   `json:"achievement"`
	Combo         string           `json:"combo"`
	Sync          string           `json:"sync"`
	DXScore       maishiftNumber   `json:"dxScore"`
	DXMax         maishiftNumber   `json:"dxScoreMax"`
	Rating        maishiftNumber   `json:"rating"`
	Accuracy      maishiftAccuracy `json:"ratingAccurate"`
}

func (c maishiftChart) valid() bool {
	return c.ID.set && c.ID.n > 0 && c.ID.n <= maiMaxChartID && c.Rating.set && c.Achievement.set && c.Achievement.n <= 1010000 &&
		c.InternalLevel.set && c.Accuracy != 0 && maishiftCombos.index(c.Combo) >= 0 && maishiftSyncs.index(c.Sync) >= 0 &&
		c.DXScore.set && c.DXMax.set && c.DXScore.n <= c.DXMax.n &&
		strings.TrimSpace(c.Title) != "" && len(c.Title) <= 256 && strings.IndexFunc(c.Title, unicode.IsControl) < 0 &&
		(c.Type == "DX" || c.Type == "STANDARD") && maishiftLevel.MatchString(c.Level) &&
		slices.Contains([]string{"BASIC", "ADVANCED", "EXPERT", "MASTER", "RE_MASTER"}, c.Difficulty)
}

// The endpoint returns an entire region's played charts in one response.
// Bound object count as well as response bytes before allocating the full list.
type maishiftCharts map[int64]maishiftChart

func (rows *maishiftCharts) UnmarshalJSON(data []byte) error {
	d := json.NewDecoder(bytes.NewReader(data))
	if token, err := d.Token(); err != nil || token != json.Delim('[') {
		return errMaishiftData
	}
	items := make(maishiftCharts)
	for d.More() {
		// Some playable charts in the international API have an explicitly
		// empty title. Keep their score, but never accept a missing/null key.
		var row struct {
			maishiftChart
			Title *string `json:"title"`
		}
		if len(items) >= 20000 || d.Decode(&row) != nil || row.Title == nil {
			return errMaishiftData
		}
		chart := row.maishiftChart
		chart.Title = *row.Title
		if chart.Title == "" {
			chart.Title = fmt.Sprintf("#%d", chart.ID.n)
		}
		if !chart.valid() {
			return errMaishiftData
		}
		if _, duplicate := items[chart.ID.n]; duplicate {
			return errMaishiftData
		}
		items[chart.ID.n] = chart
	}
	if token, err := d.Token(); err != nil || token != json.Delim(']') {
		return errMaishiftData
	}
	*rows = items
	return nil
}

// The API has at most 35 entries per best list. Cap the encoded size before
// decoding and reject null IDs, which encoding/json would otherwise read as 0.
type maishiftIDs []int64

func (ids *maishiftIDs) UnmarshalJSON(raw []byte) error {
	var input []maishiftNumber
	if len(raw) > 4096 || json.Unmarshal(raw, &input) != nil || input == nil || len(input) > 35 {
		return errMaishiftData
	}
	out := make(maishiftIDs, len(input))
	for i, v := range input {
		out[i] = v.n
	}
	*ids = out
	return nil
}

type maishiftRecords struct {
	PlayerID string         `json:"playerId"` // Optional. Only /me currently returns an app-specific ID.
	Handle   string         `json:"handle"`
	Region   string         `json:"region"`
	SyncedAt time.Time      `json:"syncedAt"`
	Version  maishiftNumber `json:"version"`
	Records  maishiftCharts `json:"records"`
	Best     struct {
		New maishiftIDs `json:"new"`
		Old maishiftIDs `json:"old"`
	} `json:"best"`
}

func (r maishiftRecords) matches(p maishiftProfile) bool {
	if r.PlayerID != "" && r.PlayerID != p.PlayerID || r.Handle != p.Handle || r.Region != p.Region ||
		!r.SyncedAt.Equal(p.Profile.SyncedAt) {
		return false
	}
	return r.validLists()
}
func (r maishiftRecords) validLists() bool {
	if !r.Version.set || r.Records == nil ||
		r.Best.New == nil || r.Best.Old == nil || len(r.Best.New) > 15 || len(r.Best.Old) > 35 {
		return false
	}
	seen := map[int64]bool{}
	for _, id := range slices.Concat(r.Best.New, r.Best.Old) {
		if _, ok := r.Records[id]; !ok || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

func (r maishiftRecords) sameScores(other maishiftRecords) bool {
	return r.Version == other.Version && maps.Equal(r.Records, other.Records) &&
		slices.Equal(r.Best.New, other.Best.New) && slices.Equal(r.Best.Old, other.Best.Old)
}

// The grade thresholds use the integer units in /me/records, matching
// /charts/{chartId}/distribution in https://maimai.shiftpsh.com/api/v1/openapi.json.
// These are cumulative personal goals, so SSS+ also includes qualifying APs.
var maishiftGrades = []struct {
	minimum    int64
	key, badge string
}{
	{940000, "aaa_or_better", "AAA"},
	{970000, "s_or_better", "S"},
	{980000, "s_plus_or_better", "S+"},
	{990000, "ss_or_better", "SS"},
	{995000, "ss_plus_or_better", "SS+"},
	{1000000, "sss_or_better", "SSS"},
	{1005000, "sss_plus", "SSS+"},
}

type maishiftLamps []struct {
	code, key, badge string
}

func (l maishiftLamps) index(code string) int {
	for i := range l {
		if l[i].code == code {
			return i
		}
	}
	return -1
}

// PLAYED has no lamp. SYNC_PLAY alone does not qualify for a full sync.
var maishiftCombos = maishiftLamps{
	{"PLAYED", "", ""},
	{"FULL_COMBO", "fc_or_better", "FC"},
	{"FULL_COMBO_PLUS", "fc_plus_or_better", "FC+"},
	{"ALL_PERFECT", "ap_or_better", "AP"},
	{"ALL_PERFECT_PLUS", "ap_plus", "AP+"},
}

var maishiftSyncs = maishiftLamps{
	{"PLAYED", "", ""},
	{"SYNC_PLAY", "", "SYNC PLAY"},
	{"FULL_SYNC", "fs_or_better", "FS"},
	{"FULL_SYNC_PLUS", "fs_plus_or_better", "FS+"},
	{"FULL_SYNC_DX", "fsd_or_better", "FDX"},
	{"FULL_SYNC_DX_PLUS", "fsd_plus", "FDX+"},
}

func (c maishiftChart) gradeIndex() int {
	for i := len(maishiftGrades) - 1; i >= 0; i-- {
		if c.Achievement.n >= maishiftGrades[i].minimum {
			return i
		}
	}
	return -1
}

func (c maishiftChart) awards() any {
	var badges []string
	if i := c.gradeIndex(); i >= 0 {
		badges = append(badges, maishiftGrades[i].badge)
	}
	if i := maishiftCombos.index(c.Combo); i > 0 {
		badges = append(badges, maishiftCombos[i].badge)
	}
	if i := maishiftSyncs.index(c.Sync); i > 0 {
		badges = append(badges, maishiftSyncs[i].badge)
	}
	if len(badges) == 0 {
		return nil
	}
	return strings.Join(badges, " · ")
}

func (r maishiftRecords) totals() []RecordField {
	grade := make([]int, len(maishiftGrades))
	combo := make([]int, len(maishiftCombos))
	sync := make([]int, len(maishiftSyncs))
	// Every chart in the snapshot counts once, including those outside Best 50.
	for _, c := range r.Records {
		for i := c.gradeIndex(); i >= 0; i-- {
			grade[i]++
		}
		for i := maishiftCombos.index(c.Combo); i > 0; i-- {
			combo[i]++
		}
		for i := maishiftSyncs.index(c.Sync); i > 0; i-- {
			sync[i]++
		}
	}
	var fields []RecordField
	add := func(key, badge string, n int) {
		label := RecordLabel{Ko: badge + " 채보", En: badge + " charts", Ja: badge + " の譜面"}
		if strings.HasSuffix(key, "_or_better") {
			label = RecordLabel{Ko: badge + " 이상 채보", En: "Charts ≥ " + badge, Ja: badge + " 以上の譜面"}
		}
		fields = append(fields, RecordField{Key: key, Label: label, Type: "integer", Value: n})
	}
	for i, g := range maishiftGrades {
		add(g.key, g.badge, grade[i])
	}
	for i, lamp := range maishiftCombos {
		if lamp.key != "" {
			add(lamp.key, lamp.badge, combo[i])
		}
	}
	for i, lamp := range maishiftSyncs {
		if lamp.key != "" {
			add(lamp.key, lamp.badge, sync[i])
		}
	}
	return fields
}

func (r maishiftRecords) bestSection(key string, label RecordLabel, ids maishiftIDs) RecordSection {
	// The provider already supplies the counted charts in descending order.
	// A slot left empty in one pool must never be filled from the other pool.
	n := len(ids)
	s := RecordSection{
		Key: key, Label: label, Total: &n,
		Columns: []RecordColumn{
			{Key: "title", Label: RecordLabel{Ko: "곡", En: "Song", Ja: "楽曲"}, Type: "string"},
			{Key: "difficulty", Label: RecordLabel{Ko: "난이도 (상수)", En: "Difficulty (constant)", Ja: "難易度（定数）"}, Type: "string"},
			{Key: "achievement", Label: RecordLabel{Ko: "달성률", En: "Achievement", Ja: "達成率"}, Type: "percent"},
			{Key: "rating", Label: RecordLabel{Ko: "레이팅", En: "Rating", Ja: "レーティング"}, Type: "integer"},
			{Key: "rating_accuracy", Label: RecordLabel{Ko: "✓ 확정 · ≈ 추정", En: "✓ Known · ≈ Estimated", Ja: "✓ 確定 · ≈ 推定"}, Type: "string"},
			{Key: "dx_score", Label: RecordLabel{Ko: "DX 점수", En: "DX score", Ja: "でらっくスコア"}, Type: "integer"},
			{Key: "dx_score_max", Label: RecordLabel{Ko: "DX 만점", En: "Max DX score", Ja: "最大でらっくスコア"}, Type: "integer"},
			{Key: "awards", Label: RecordLabel{Ko: "성과", En: "Awards", Ja: "達成状況"}, Type: "string"},
		},
		Rows: make([][]any, 0, n),
	}
	for _, id := range ids {
		c := r.Records[id]
		mark := "✓"
		if c.Accuracy == maishiftEstimated {
			mark = "≈"
		}
		difficulty := fmt.Sprintf("%s %s %s (%d.%d)", c.Type, strings.ReplaceAll(c.Difficulty, "RE_MASTER", "Re:MASTER"), c.Level, c.InternalLevel.n/10, c.InternalLevel.n%10)
		s.Rows = append(s.Rows, []any{c.Title, difficulty, float64(c.Achievement.n) / 10000, c.Rating.n, mark, c.DXScore.n, c.DXMax.n, c.awards()})
	}
	return s
}

func maishiftEnvelope(subject, visibility string, p maishiftProfile, r maishiftRecords) (RecordEnvelope, error) {
	e := RecordEnvelope{
		Spec: RecordSpec, GameSchema: "musecat-game/maimai/v1", Service: "maimai",
		Visibility: visibility, UpdatedAt: p.Profile.SyncedAt.UTC(),
		Source: RecordSource{Name: "maishift"},
		Fields: []RecordField{
			{Key: "region", Label: RecordLabel{Ko: "지역", En: "Region", Ja: "地域"}, Type: "string", Value: p.Region},
			{Key: "rating", Label: RecordLabel{Ko: "레이팅", En: "Rating", Ja: "レーティング"}, Type: "integer", Value: p.Profile.Rating.n},
			{Key: "played_charts", Label: RecordLabel{Ko: "플레이한 채보", En: "Charts played", Ja: "プレイした譜面"}, Type: "integer", Value: len(r.Records)},
		},
		Sections:  []RecordSection{},
		Selection: []RecordSelection{{Key: "recent_plays", Status: "unsupported"}},
	}
	if counts := p.Profile.PlayCount; counts.Total.set {
		e.Fields = append(e.Fields,
			RecordField{Key: "play_count_total", Label: RecordLabel{Ko: "누적 플레이", En: "Total plays", Ja: "総プレイ回数"}, Type: "integer", Value: counts.Total.n},
			RecordField{Key: "play_count_current", Label: RecordLabel{Ko: "현 버전 플레이", En: "Current version plays", Ja: "現バージョンのプレイ回数"}, Type: "integer", Value: counts.Current.n})
	} else {
		e.Selection = append(e.Selection, RecordSelection{Key: "fields.play_count_total", Status: "no_data"}, RecordSelection{Key: "fields.play_count_current", Status: "no_data"})
	}
	if class := p.Profile.ClassRank; class != "" {
		e.Fields = append(e.Fields, RecordField{Key: "class_rank", Label: RecordLabel{Ko: "클래스", En: "Class", Ja: "クラス"}, Type: "rank", Value: class})
	}
	if course := p.Profile.CourseRank; course != "" && course != "NONE" {
		e.Fields = append(e.Fields, RecordField{Key: "course_rank", Label: RecordLabel{Ko: "단위", En: "Dan rank", Ja: "段位"}, Type: "rank", Value: strings.ReplaceAll(course, "_", " ")})
	}
	if stars := p.Profile.Stars; stars.set {
		e.Fields = append(e.Fields, RecordField{Key: "stars", Label: RecordLabel{Ko: "별", En: "Stars", Ja: "星"}, Type: "integer", Value: stars.n})
	}
	estimated := 0
	for _, pool := range []struct {
		key   string
		label RecordLabel
		ids   maishiftIDs
	}{
		{"best_new", RecordLabel{Ko: "신곡 Best 15", En: "New songs · Best 15", Ja: "新曲ベスト15"}, r.Best.New},
		{"best_old", RecordLabel{Ko: "구곡 Best 35", En: "Older songs · Best 35", Ja: "旧曲ベスト35"}, r.Best.Old},
	} {
		if len(pool.ids) == 0 {
			e.Selection = append(e.Selection, RecordSelection{Key: "sections." + pool.key, Status: "no_data"})
			continue
		}
		e.Sections = append(e.Sections, r.bestSection(pool.key, pool.label, pool.ids))
		for _, id := range pool.ids {
			if r.Records[id].Accuracy == maishiftEstimated {
				estimated++
			}
		}
	}
	e.Fields = append(e.Fields, RecordField{Key: "best_estimated", Label: RecordLabel{Ko: "Best 추정 채보", En: "Best charts with estimated ratings", Ja: "ベスト内の推定譜面"}, Type: "integer", Value: estimated})
	e.Fields = append(e.Fields, r.totals()...)
	// syncedAt describes a snapshot. No play time is inferable from these endpoints.
	wire, err := json.Marshal(struct {
		RecordEnvelope
		Sub string `json:"sub"`
	}{e, subject})
	if err != nil {
		return RecordEnvelope{}, errMaishiftData
	}
	envelope, err := ParseEnvelope(wire, "maimai", subject)
	if err == nil {
		envelope.latest = r.frame()
	}
	return envelope, err
}

// fetchMaishift receives the stable app-scoped player ID from OAuth onboarding.
// A public card is built exclusively from a second, player-token-free projection
// and only after rechecking the original account against the same snapshot.
func fetchMaishift(ctx context.Context, client *http.Client, apiKey, accessToken, subject, region string) (RecordEnvelope, error) {
	var empty RecordEnvelope
	if client == nil || !slices.Contains([]string{"intl", "jp", "na"}, region) ||
		subject == "" || len(subject) > 256 || !utf8.ValidString(subject) ||
		apiKey == "" || len(apiKey) > 4096 || accessToken == "" || len(accessToken) > 4096 ||
		strings.IndexFunc(apiKey+accessToken, func(c rune) bool { return c < '!' || c > '~' }) >= 0 {
		return empty, errMaishiftData
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	httpClient := *client
	httpClient.Jar = nil
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	get := func(path string, dst any) error {
		return maishiftGet(ctx, &httpClient, apiKey, accessToken, region, path, dst)
	}
	var me maishiftProfile
	if err := get("/me", &me); err != nil {
		return empty, err
	}
	if !me.validFor(subject, region) {
		return empty, errMaishiftData
	}
	var mine maishiftRecords
	if err := get("/me/records", &mine); err != nil {
		return empty, err
	}
	if !mine.matches(me) {
		return empty, errMaishiftData
	}
	result := func(visibility string, source maishiftProfile, scores maishiftRecords) (RecordEnvelope, error) {
		envelope, err := maishiftEnvelope(subject, visibility, source, scores)
		if err == nil {
			envelope.latest.OwnerProfile = me.ownerProfile()
		}
		return envelope, err
	}
	private := func() (RecordEnvelope, error) {
		return result("private", me, mine)
	}
	if !maishiftPublicHandle(me.Handle) {
		return private()
	}
	path := "/profiles/" + url.PathEscape(me.Handle)
	var public maishiftProfile
	var records maishiftRecords
	if err := get(path, &public); err != nil {
		if err == errMaishiftData && ctx.Err() == nil {
			return private()
		}
		return empty, err
	}
	if public.PlayerID != "" && public.PlayerID != subject || !me.sameSnapshot(public) {
		return private()
	}
	if err := get(path+"/records", &records); err != nil {
		if err == errMaishiftData && ctx.Err() == nil {
			return private()
		}
		return empty, err
	}
	if !records.matches(me) || !mine.sameScores(records) {
		return private()
	}
	var confirmed maishiftProfile
	if err := get("/me", &confirmed); err != nil {
		return empty, err
	}
	if !confirmed.validFor(subject, region) {
		return empty, errMaishiftData
	}
	if !me.sameSnapshot(confirmed) {
		return private()
	}
	return result("public", public, records)
}
