package connections

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"github.com/pocketbase/pocketbase/core"
	"io"
	"net/url"
	"slices"
	"strconv"
	"time"
)

// MaiFrame is deliberately separate from the generic partner envelope.
// Account handles, app-scoped identifiers and raw upstream objects stay out.
type MaiFrame struct {
	OwnerProfile *MaiOwnerProfile `json:"ownerProfile,omitempty"` // encrypted latest frame only
	SyncedAt     time.Time        `json:"syncedAt"`
	Version      int64            `json:"version"`
	Records      []MaiScore       `json:"records"`
	Best         struct {
		New []int64 `json:"new"`
		Old []int64 `json:"old"`
	} `json:"best"`
}
type MaiScore struct {
	ChartID        int64         `json:"chartId"`
	Title          string        `json:"title"`
	Type           string        `json:"type"`
	Difficulty     string        `json:"difficulty"`
	Level          string        `json:"level"`
	InternalLevel  int64         `json:"internalLevel"`
	Achievement    int64         `json:"achievement"`
	Combo          string        `json:"combo"`
	Sync           string        `json:"sync"`
	DXScore        int64         `json:"dxScore"`
	DXScoreMax     int64         `json:"dxScoreMax"`
	Rating         int64         `json:"rating"`
	RatingAccurate bool          `json:"ratingAccurate"`
	Info           *MaiChartInfo `json:"info,omitempty"`
}

func (r maishiftRecords) frame() *MaiFrame {
	f := &MaiFrame{SyncedAt: r.SyncedAt.UTC(), Version: r.Version.n, Records: make([]MaiScore, 0, len(r.Records))}
	f.Best.New = append([]int64{}, r.Best.New...)
	f.Best.Old = append([]int64{}, r.Best.Old...)
	for _, v := range r.Records {
		f.Records = append(f.Records, MaiScore{ChartID: v.ID.n, Title: v.Title, Type: v.Type, Difficulty: v.Difficulty, Level: v.Level,
			InternalLevel: v.InternalLevel.n, Achievement: v.Achievement.n, Combo: v.Combo, Sync: v.Sync, DXScore: v.DXScore.n,
			DXScoreMax: v.DXMax.n, Rating: v.Rating.n, RatingAccurate: v.Accuracy == maishiftAccurate})
	}
	slices.SortFunc(f.Records, func(a, b MaiScore) int { return int(a.ChartID - b.ChartID) })
	return f
}

func detailPurpose(account *core.Record, id int64) string {
	return "maimai:" + credentialPurpose(account) + ":" + strconv.FormatInt(id, 10)
}

// Compression limits storage for an entire game catalog. The uncompressed
// size is bounded separately, including on reads of historical data.
const maxFrameSize = 12 << 20

func (m *Manager) sealFrame(f *MaiFrame, purpose string) (string, error) {
	raw, err := json.Marshal(f)
	if err != nil || len(raw) > maxFrameSize {
		return "", errMaishiftData
	}
	var b bytes.Buffer
	writer, _ := gzip.NewWriterLevel(&b, gzip.BestSpeed)
	if _, err = writer.Write(raw); err != nil {
		return "", err
	}
	if err = writer.Close(); err != nil {
		return "", err
	}
	return m.seal(b.Bytes(), purpose)
}
func (m *Manager) openFrame(value, purpose string) (*MaiFrame, error) {
	var compressed []byte
	if m.open(value, purpose, &compressed) != nil {
		return nil, ErrUnavailable
	}
	z, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, ErrUnavailable
	}
	defer z.Close()
	raw, err := io.ReadAll(io.LimitReader(z, maxFrameSize+1))
	var f MaiFrame
	if err != nil || len(raw) > maxFrameSize || json.Unmarshal(raw, &f) != nil || f.SyncedAt.IsZero() || f.Records == nil {
		return nil, ErrUnavailable
	}
	return &f, nil
}

type MaiSnapshot struct {
	ID       int64     `json:"id"`
	SyncedAt time.Time `json:"syncedAt"`
	Rating   int64     `json:"rating"`
	Version  *int64    `json:"version"`
	Ready    bool      `json:"ready"`
}
type maiPage struct {
	Region    string        `json:"region"`
	Snapshots []MaiSnapshot `json:"snapshots"`
	Next      *int64        `json:"nextCursor"`
}

func (m *Manager) fetchPage(ctx context.Context, p Provider, c credentials, cursor int64) (*maiPage, error) {
	q := url.Values{"region": {p.Region}, "limit": {"200"}}
	if cursor > 0 {
		q.Set("cursor", strconv.FormatInt(cursor, 10))
	}
	var page struct {
		Region    string `json:"region"`
		Snapshots []struct {
			ID       int64     `json:"id"`
			SyncedAt time.Time `json:"syncedAt"`
			Rating   *int64    `json:"rating"`
			Version  *int64    `json:"version"`
		} `json:"snapshots"`
		Cursor json.RawMessage `json:"nextCursor"`
	}
	if err := maishiftQuery(ctx, m.client, p.ClientSecret, c.AccessToken, "/me/snapshots", q, &page); err != nil {
		return nil, err
	}
	result := &maiPage{Region: page.Region, Snapshots: []MaiSnapshot{}}
	if page.Region != p.Region || page.Snapshots == nil || len(page.Snapshots) > 200 || json.Unmarshal(page.Cursor, &result.Next) != nil ||
		result.Next != nil && (*result.Next < 1 || *result.Next > maiMaxChartID || *result.Next == cursor || len(page.Snapshots) == 0) {
		return nil, errMaishiftData
	}
	seen := map[int64]bool{}
	last := time.Now().Add(time.Hour)
	for _, s := range page.Snapshots {
		if seen[s.ID] || s.ID < 1 || s.ID > maiMaxChartID || s.Rating == nil || *s.Rating < 0 || *s.Rating > maxSafeNumber || s.Version != nil && (*s.Version < 0 || *s.Version > maxSafeNumber) || s.SyncedAt.After(last) || s.SyncedAt.IsZero() {
			return nil, errMaishiftData
		}
		seen[s.ID] = true
		last = s.SyncedAt
		result.Snapshots = append(result.Snapshots, MaiSnapshot{ID: s.ID, SyncedAt: s.SyncedAt.UTC(), Rating: *s.Rating, Version: s.Version})
	}
	return result, nil
}

func (m *Manager) fetchPast(ctx context.Context, p Provider, c credentials, s MaiSnapshot) (*MaiFrame, error) {
	var out struct {
		maishiftRecords
		ID int64 `json:"snapshotId"`
	}
	path := "/me/snapshots/" + strconv.FormatInt(s.ID, 10)
	if err := maishiftGet(ctx, m.client, p.ClientSecret, c.AccessToken, p.Region, path, &out); err != nil {
		return nil, err
	}
	// Handles can change. Authorization is bound to the account's app-specific
	// subject. Match the requested region, id and sync instant, never the handle.
	if out.ID != s.ID || out.Region != p.Region || !out.SyncedAt.Equal(s.SyncedAt) || s.Version != nil && out.Version.n != *s.Version ||
		out.PlayerID != "" && out.PlayerID != c.Subject || !out.validLists() {
		return nil, errMaishiftData
	}
	return out.frame(), nil
}

func (f *MaiFrame) metadata(entries map[int64]MaiChartInfo) {
	for i, s := range f.Records {
		if entry, ok := entries[s.ChartID]; ok {
			f.Records[i].Info = &entry
		}
	}
}

func (f *MaiFrame) public(card RecordEnvelope) {
	allowed := make(map[int64]bool)
	selected := func(key string) bool {
		return slices.ContainsFunc(card.Sections, func(s RecordSection) bool { return s.Key == key })
	}
	if !selected("best_new") {
		f.Best.New = []int64{}
	}
	if !selected("best_old") {
		f.Best.Old = []int64{}
	}
	for _, id := range f.Best.New {
		allowed[id] = true
	}
	for _, id := range f.Best.Old {
		allowed[id] = true
	}
	f.Records = slices.DeleteFunc(f.Records, func(s MaiScore) bool { return !allowed[s.ChartID] })
}

func hasChart(f *MaiFrame, id int64) bool {
	for _, s := range f.Records {
		if s.ChartID == id {
			return true
		}
		if s.Info != nil && slices.ContainsFunc(s.Info.Charts, func(chart MaiCatalogChart) bool { return chart.ChartID == id }) {
			return true
		}
	}
	return false
}
func historyIssue(err error) (string, time.Time) {
	var limit *maishiftRateLimitError
	if errors.As(err, &limit) {
		return "rate_limited", time.Now().UTC().Add(limit.RetryAfter)
	}
	return "unavailable", time.Now().UTC().Add(time.Minute)
}
