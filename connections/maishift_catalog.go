package connections

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Only the song of an authorized chart is projected. The catalogue itself is
// never an API response. Constants keep maishift's integer tenths.
type MaiChartInfo struct {
	Artist      string            `json:"artist,omitempty"`
	VersionName string            `json:"versionName,omitempty"`
	JacketURL   string            `json:"jacketUrl,omitempty"`
	SongID      int64             `json:"songId"`
	Charts      []MaiCatalogChart `json:"charts"`
}

type MaiCatalogChart struct {
	ChartID       int64  `json:"chartId"`
	Difficulty    string `json:"difficulty"`
	Level         string `json:"level"`
	InternalLevel int64  `json:"internalLevel"`
	Estimated     bool   `json:"estimated"`
}

type MaiDistribution struct {
	ComputedAt string                `json:"computedAt"`
	Bands      []MaiDistributionBand `json:"bands"`
}

type MaiDistributionBand struct {
	From       int64            `json:"from"`
	To         int64            `json:"to"`
	Players    *int64           `json:"players"`
	Suppressed bool             `json:"suppressed"`
	Counts     map[string]int64 `json:"counts"`
}

const (
	maiCatalogueTTL         = 6 * time.Hour
	maiDistributionTTL      = time.Hour
	maiDistributionCapacity = 512
	maiMaxChartID           = 1<<31 - 1
	maiSongResponseLimit    = 12 << 20
	maiSmallResponseLimit   = 128 << 10
)

type maiCatalogKey struct {
	region  string
	chartID int64 // Zero denotes the entire region's shared song metadata.
}

type maiCatalogEntry struct {
	done         chan struct{}
	expires      time.Time
	charts       map[int64]MaiChartInfo
	distribution *MaiDistribution
	err          error
}

// One manager owns a single maishift app. Regions and both endpoint groups
// share its budget and Retry-After lockout. No raw payload, key or player data
// is stored. Completed entries are immutable and can be read concurrently.
type maishiftCatalogCache struct {
	mu                 sync.Mutex
	entries            map[maiCatalogKey]*maiCatalogEntry
	last, blockedUntil time.Time
	credit             time.Duration
	now                func() time.Time
}

func (c *maishiftCatalogCache) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// Reserve half the published app budget for authentication and public-record
// verification. At 1 unit/s, a second of local credit is one unit.
func (c *maishiftCatalogCache) reserve(now time.Time, cost time.Duration) error {
	const burst = 60 * time.Second
	if now.Before(c.blockedUntil) {
		return &maishiftRateLimitError{RetryAfter: c.blockedUntil.Sub(now)}
	}
	if c.last.IsZero() {
		c.credit = burst
	} else if now.After(c.last) {
		c.credit = min(burst, c.credit+now.Sub(c.last))
	}
	c.last = now
	if cost > c.credit {
		return &maishiftRateLimitError{RetryAfter: cost - c.credit}
	}
	c.credit -= cost
	return nil
}

// Expire lazily and evict the oldest completed distribution first. Never
// evict a running fetch or a region's catalogue to make room for another ID.
func (c *maishiftCatalogCache) makeRoom(now time.Time) bool {
	var oldest maiCatalogKey
	num := 0
	for k, v := range c.entries {
		if k.chartID == 0 {
			continue
		}
		if !v.expires.IsZero() {
			if !v.expires.After(now) {
				delete(c.entries, k)
				continue
			}
			if oldest.chartID == 0 || v.expires.Before(c.entries[oldest].expires) {
				oldest = k
			}
		}
		num++
	}
	if num < maiDistributionCapacity {
		return true
	}
	if oldest.chartID == 0 {
		return false
	}
	delete(c.entries, oldest)
	return true
}

func (m *Manager) maishiftMetadata(ctx context.Context, p Provider, allowFetch bool) (map[int64]MaiChartInfo, error) {
	entry, err := m.maiCatalogLoad(ctx, p, 0, allowFetch)
	if entry == nil || err != nil {
		return nil, err
	}
	return entry.charts, nil
}

func (m *Manager) maishiftDistribution(ctx context.Context, p Provider, chartID int64, allowFetch bool) (*MaiDistribution, error) {
	if chartID < 1 || chartID > maiMaxChartID {
		return nil, errMaishiftData
	}
	entry, err := m.maiCatalogLoad(ctx, p, chartID, allowFetch)
	if entry == nil || err != nil {
		return nil, err
	}
	return entry.distribution, nil
}

func (m *Manager) maiCatalogLoad(ctx context.Context, p Provider, chartID int64, allowFetch bool) (*maiCatalogEntry, error) {
	if m == nil || !slices.Contains([]string{"intl", "jp", "na"}, p.Region) {
		return nil, errMaishiftData
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if allowFetch && (m.client == nil || p.ID != "maishift" || p.Adapter != "maishift" ||
		len(p.ClientSecret) == 0 || len(p.ClientSecret) > 4096 ||
		strings.IndexFunc(p.ClientSecret, func(r rune) bool { return r < '!' || r > '~' }) >= 0) {
		return nil, errMaishiftData
	}
	key := maiCatalogKey{p.Region, chartID}
	c := &m.maiCatalog
	c.mu.Lock()
	now := c.clock()
	if found := c.entries[key]; found != nil {
		if now.Before(found.expires) {
			c.mu.Unlock()
			if !allowFetch && found.err != nil {
				return nil, nil
			}
			return found, found.err
		}
		if found.expires.IsZero() && allowFetch {
			c.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-found.done:
				return found, found.err
			}
		}
	}
	// A public page never waits for an in-progress fetch or starts one.
	if !allowFetch {
		c.mu.Unlock()
		return nil, nil
	}
	ttl, cost := maiDistributionTTL, 6*time.Second
	if chartID == 0 {
		ttl, cost = maiCatalogueTTL, 11*time.Second // songs 10, versions 1
	}
	if err := c.reserve(now, cost); err != nil {
		c.mu.Unlock()
		return nil, err
	}
	if chartID != 0 && !c.makeRoom(now) {
		c.mu.Unlock()
		return nil, errMaishiftData
	}
	if c.entries == nil {
		c.entries = make(map[maiCatalogKey]*maiCatalogEntry)
	}
	entry := &maiCatalogEntry{done: make(chan struct{})}
	c.entries[key] = entry
	c.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if chartID == 0 {
		entry.charts, entry.err = m.maiFetchSongs(ctx, p)
	} else {
		entry.distribution, entry.err = m.maiFetchDistribution(ctx, p, chartID)
	}
	c.mu.Lock()
	if entry.err != nil {
		var limited *maishiftRateLimitError
		if ctx.Err() != nil || errors.As(entry.err, &limited) {
			delete(c.entries, key)
		} else {
			// Avoid repeated requests for an uncomputed or malformed chart.
			ttl = 30 * time.Second
		}
	}
	entry.expires = c.clock().Add(ttl)
	close(entry.done)
	c.mu.Unlock()
	return entry, entry.err
}

// Only fixed public data paths are used, without player credentials. The
// distribution endpoint takes a path ID only, never a region query parameter.
func (m *Manager) maiCatalogGet(ctx context.Context, p Provider, path string, limit int64, out any) error {
	c := &m.maiCatalog
	c.mu.Lock()
	remaining := c.blockedUntil.Sub(c.clock())
	c.mu.Unlock()
	if remaining > 0 {
		return &maishiftRateLimitError{RetryAfter: remaining}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, maishiftOrigin+"/api/v1"+path, nil)
	if err != nil {
		return errMaishiftData
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("X-API-Key", p.ClientSecret)
	client := *m.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	client.Jar = nil
	resp, err := client.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errMaishiftData
	}
	defer resp.Body.Close()
	// The app's other endpoints may have consumed more than their share.
	// A late response can lower the local budget but must never top it up.
	if units, err := strconv.ParseUint(resp.Header.Get("X-RateLimit-Remaining"), 10, 16); err == nil {
		c.mu.Lock()
		now := c.clock()
		if ceiling := time.Duration(units) * time.Second / 2; ceiling < c.credit {
			c.credit, c.last = ceiling, now
		}
		if units == 0 && c.blockedUntil.Before(now.Add(time.Second)) {
			c.blockedUntil = now.Add(time.Second)
		}
		c.mu.Unlock()
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		wait := maishiftRetryAfter(resp.Header.Get("Retry-After"))
		c.mu.Lock()
		now := c.clock()
		if until := now.Add(wait); until.After(c.blockedUntil) {
			c.blockedUntil = until
		}
		wait = c.blockedUntil.Sub(now)
		c.mu.Unlock()
		return &maishiftRateLimitError{RetryAfter: wait}
	}
	// A rejected app key here says nothing about any player's authorization.
	if resp.StatusCode != http.StatusOK || resp.ContentLength > limit {
		return errMaishiftData
	}
	media, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		return errMaishiftData
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || int64(len(data)) > limit || !utf8.Valid(data) || !pairedSurrogates(data) || json.Unmarshal(data, out) != nil {
		return errMaishiftData
	}
	return nil
}

// Decode one item at a time. Byte limits alone would still allow very large
// arrays of empty objects to allocate unbounded typed slices.
func maiCatalogList[T any](raw json.RawMessage, limit int, accept func(T) bool) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := d.Token(); err != nil || tok != json.Delim('[') {
		return false
	}
	for d.More() {
		var value T
		if limit <= 0 || d.Decode(&value) != nil || !accept(value) {
			return false
		}
		limit--
	}
	tok, err := d.Token()
	return err == nil && tok == json.Delim(']')
}

// Never fetch or rewrite jacket URLs. Only an exact HTTPS origin, expected
// jacket path and single plain image filename can be passed to the renderer.
var maiJacketURL = regexp.MustCompile(`^https://(?:maimai\.sega\.(?:jp|com)/storage/images/maimai/jacket/[A-Za-z0-9_-]{1,180}\.(?:png|jpg|jpeg|webp)|maimaidx-eng\.com/maimai-mobile/img/Music/[A-Za-z0-9_-]{16}\.png)$`)

type maiCatalogSong struct {
	ID            maishiftNumber  `json:"id"`
	Artist        string          `json:"artist"`
	Version       maishiftNumber  `json:"version"`
	JacketURL     string          `json:"jacketUrl"`
	NAUnavailable *bool           `json:"naUnavailable"`
	Charts        json.RawMessage `json:"charts"`
}
type maiCatalogChartWire struct {
	ID            maishiftNumber `json:"id"`
	Difficulty    string         `json:"difficulty"`
	Level         string         `json:"level"`
	InternalLevel maishiftNumber `json:"internalLevel"`
	Source        string         `json:"internalLevelSource"`
}
type maiCatalogVersion struct {
	ID   maishiftNumber `json:"id"`
	Name string         `json:"name"`
}

func (m *Manager) maiFetchSongs(ctx context.Context, p Provider) (map[int64]MaiChartInfo, error) {
	var songs struct {
		Region  string          `json:"region"`
		Version maishiftNumber  `json:"version"`
		Songs   json.RawMessage `json:"songs"`
	}
	var versions struct {
		Region   string          `json:"region"`
		Latest   maishiftNumber  `json:"latestVersion"`
		Versions json.RawMessage `json:"versions"`
	}
	if err := m.maiCatalogGet(ctx, p, "/songs?region="+p.Region, maiSongResponseLimit, &songs); err != nil {
		return nil, err
	}
	if songs.Region != p.Region || !songs.Version.set || songs.Songs == nil {
		return nil, errMaishiftData
	}
	if err := m.maiCatalogGet(ctx, p, "/versions?region="+p.Region, maiSmallResponseLimit, &versions); err != nil {
		return nil, err
	}
	if versions.Region != p.Region || songs.Version != versions.Latest {
		return nil, errMaishiftData
	}
	names := map[int64]string{}
	if !maiCatalogList(versions.Versions, 256, func(v maiCatalogVersion) bool {
		if !v.ID.set || names[v.ID.n] != "" || strings.TrimSpace(v.Name) == "" || len(v.Name) > 128 || strings.IndexFunc(v.Name, unicode.IsControl) >= 0 {
			return false
		}
		names[v.ID.n] = v.Name
		return true
	}) || names[versions.Latest.n] == "" {
		return nil, errMaishiftData
	}

	charts := map[int64]MaiChartInfo{}
	seen := map[int64]bool{}
	difficulties := []string{"BASIC", "ADVANCED", "EXPERT", "MASTER", "RE_MASTER"}
	ok := maiCatalogList(songs.Songs, 10000, func(song maiCatalogSong) bool {
		if !song.ID.set || seen[song.ID.n] || !song.Version.set || names[song.Version.n] == "" {
			return false
		}
		seen[song.ID.n] = true
		if p.Region == "na" && (song.NAUnavailable == nil || *song.NAUnavailable) {
			return true
		}
		info := MaiChartInfo{SongID: song.ID.n, VersionName: names[song.Version.n]}
		if len(song.Artist) <= 256 && strings.IndexFunc(song.Artist, unicode.IsControl) < 0 {
			info.Artist = song.Artist
		}
		if maiJacketURL.MatchString(song.JacketURL) {
			info.JacketURL = song.JacketURL
		}
		if !maiCatalogList(song.Charts, len(difficulties), func(chart maiCatalogChartWire) bool {
			if !chart.ID.set || chart.ID.n < 1 || chart.ID.n > maiMaxChartID || !chart.InternalLevel.set ||
				!slices.Contains(difficulties, chart.Difficulty) || !maishiftLevel.MatchString(chart.Level) ||
				!slices.Contains([]string{"community", "maishift", "estimated"}, chart.Source) {
				return false
			}
			for _, existing := range info.Charts {
				if existing.Difficulty == chart.Difficulty || existing.ChartID == chart.ID.n {
					return false
				}
			}
			info.Charts = append(info.Charts, MaiCatalogChart{ChartID: chart.ID.n, Difficulty: chart.Difficulty, Level: chart.Level, InternalLevel: chart.InternalLevel.n, Estimated: chart.Source == "estimated"})
			return true
		}) {
			return false
		}
		slices.SortFunc(info.Charts, func(a, b MaiCatalogChart) int {
			return slices.Index(difficulties, a.Difficulty) - slices.Index(difficulties, b.Difficulty)
		})
		for _, chart := range info.Charts {
			if _, duplicate := charts[chart.ChartID]; duplicate || len(charts) >= 25000 {
				return false
			}
			charts[chart.ChartID] = info
		}
		return true
	})
	if !ok {
		return nil, errMaishiftData
	}
	return charts, nil
}

// The three combo bands are exact, not cumulative. A 100.5%+ AP can be
// absent from the achievement bands. Return the original buckets and do
// not invent a residual band, combine fine buckets, or reconstruct players.
var maiScoreBands = []string{"LT_94", "AAA", "S", "S_PLUS", "SS", "SS_PLUS", "SSS", "SSS_PLUS_WITHOUT_AP", "ALL_PERFECT_PLUS"}
var maiComboBands = []string{"FULL_COMBO", "FULL_COMBO_PLUS", "ALL_PERFECT"}

type maiBandWire struct {
	From       maishiftNumber  `json:"from"`
	To         maishiftNumber  `json:"to"`
	Players    *maishiftNumber `json:"players"`
	Suppressed *bool           `json:"suppressed"`
	Counts     json.RawMessage `json:"counts"`
}

func (w maiBandWire) normalized() (MaiDistributionBand, bool) {
	b := MaiDistributionBand{From: w.From.n, To: w.To.n, Suppressed: true}
	width := int64(250)
	if b.From < 14000 {
		width = 500
	}
	if !w.From.set || !w.To.set || b.From < 13000 || b.To > 17000 || b.From%width != 0 || b.To != b.From+width || w.Suppressed == nil {
		return b, false
	}
	if *w.Suppressed || w.Players == nil || w.Players.n < 5 {
		return b, true
	}
	var raw map[string]maishiftNumber
	if len(w.Counts) > 2048 || json.Unmarshal(w.Counts, &raw) != nil || len(raw) != len(maiScoreBands)+len(maiComboBands) {
		return b, false
	}
	players := w.Players.n
	counts := make(map[string]int64, len(raw))
	for index, group := range [][]string{maiScoreBands, maiComboBands} {
		var total int64
		for _, key := range group {
			n := raw[key]
			if !n.set {
				return b, false
			}
			total += n.n
			counts[key] = n.n
		}
		if index == 1 {
			total += counts["ALL_PERFECT_PLUS"]
		}
		if total > players {
			return b, false
		}
	}
	b.Players, b.Counts, b.Suppressed = &players, counts, false
	return b, true
}

// encoding/json accepts repeated and differently cased keys. A second
// "suppressed" or "coarse" must not override an earlier privacy decision.
func maiUniqueStats(d *json.Decoder, depth int) bool {
	if depth > 6 {
		return false
	}
	token, err := d.Token()
	if err != nil {
		return false
	}
	if token != json.Delim('{') && token != json.Delim('[') {
		return true
	}
	seen := make(map[string]bool)
	for d.More() {
		if token == json.Delim('{') {
			name, err := d.Token()
			key, ok := name.(string)
			key = strings.ToUpper(key)
			if err != nil || !ok || seen[key] {
				return false
			}
			seen[key] = true
		}
		if !maiUniqueStats(d, depth+1) {
			return false
		}
	}
	_, err = d.Token()
	return err == nil
}

func (m *Manager) maiFetchDistribution(ctx context.Context, p Provider, chartID int64) (*MaiDistribution, error) {
	var body struct {
		ChartID    maishiftNumber  `json:"chartId"`
		Region     string          `json:"region"`
		ComputedAt time.Time       `json:"computedAt"`
		Coarse     json.RawMessage `json:"coarse"`
	}
	path := "/charts/" + strconv.FormatInt(chartID, 10) + "/distribution"
	var raw json.RawMessage
	if err := m.maiCatalogGet(ctx, p, path, maiSmallResponseLimit, &raw); err != nil {
		return nil, err
	}
	if !maiUniqueStats(json.NewDecoder(bytes.NewReader(raw)), 0) || json.Unmarshal(raw, &body) != nil {
		return nil, errMaishiftData
	}
	if body.ChartID.n != chartID || body.Region != p.Region || body.ComputedAt.IsZero() || body.ComputedAt.After(m.maiCatalog.clock().Add(time.Hour)) {
		return nil, errMaishiftData
	}
	out := &MaiDistribution{ComputedAt: body.ComputedAt.UTC().Format(time.RFC3339Nano), Bands: []MaiDistributionBand{}}
	if !maiCatalogList(body.Coarse, 14, func(raw maiBandWire) bool {
		band, ok := raw.normalized()
		if !ok || (len(out.Bands) > 0 && out.Bands[len(out.Bands)-1].To > band.From) {
			return false
		}
		out.Bands = append(out.Bands, band)
		return true
	}) {
		return nil, errMaishiftData
	}
	return out, nil
}
