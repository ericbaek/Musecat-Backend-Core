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

// MaiCommand cannot specify a handle, foreign player or provider URL. Snapshots
// and chart IDs are capabilities only within the current user's saved data.
type MaiCommand struct {
	ID         string `json:"id"`
	Action     string `json:"action"`
	ChartID    *int64 `json:"chartId,omitempty"`
	SnapshotID *int64 `json:"snapshotId,omitempty"`
}

func (in MaiCommand) valid() bool {
	if len(in.ID) != 15 || (in.Action == "chart") != (in.ChartID != nil) || (in.Action == "frame") != (in.SnapshotID != nil) {
		return false
	}
	for _, id := range []*int64{in.ChartID, in.SnapshotID} {
		if id != nil && (*id <= 0 || *id > maiMaxChartID) {
			return false
		}
	}
	return slices.Contains([]string{"view", "frame", "chart", "stop", "resume", "more", "retry"}, in.Action)
}

type MaiData struct {
	OwnerProfile *MaiOwnerProfile `json:"ownerProfile,omitempty"`
	Region       string           `json:"region"`
	Fields       []RecordField    `json:"fields"`
	Latest       *MaiFrame        `json:"latest"`
	Snapshots    []MaiSnapshot    `json:"snapshots"`
	History      bool             `json:"history"`
	HasMore      bool             `json:"hasMore"`
	Running      bool             `json:"running"`
	RetryAt      *time.Time       `json:"retryAt,omitempty"`
	Problem      string           `json:"problem,omitempty"`
}
type MaiChartDetail struct {
	Points       []MaiPoint       `json:"points"`
	Distribution *MaiDistribution `json:"distribution,omitempty"`
}

type maiSource struct {
	account  *core.Record
	provider Provider
	grant    *core.Record
	row      *core.Record
	payload  *RecordEnvelope
}

func (m *Manager) source(app core.App, account *core.Record, public bool) (*maiSource, error) {
	p, ok := m.providerFor(account)
	if !ok || p.Adapter != "maishift" || public && p.Development {
		return nil, sql.ErrNoRows
	}
	grant, err := consent(app, account.Id, "maimai")
	if err != nil {
		return nil, err
	}
	if public && grant.GetString("visibility") != "public" {
		return nil, sql.ErrNoRows
	}
	row, err := recordRow(app, account.Id, "maimai")
	if err != nil {
		return nil, err
	}
	card := m.viewOf(account, row, "maimai").Payload
	if card == nil {
		return nil, sql.ErrNoRows
	}
	if public {
		var fields []string
		if grant.UnmarshalJSONField("fields", &fields) != nil {
			return nil, sql.ErrNoRows
		}
		projected, ok := publication(card, fields, p.Name)
		if !ok {
			return nil, sql.ErrNoRows
		}
		card = &projected
	}
	return &maiSource{account, p, grant, row, card}, nil
}

// Recheck after slow operations. In particular a previous OAuth grant cannot
// return a result after disconnect or after authorization of a new account.
func (s *maiSource) current(app core.App) error {
	a, err := app.FindRecordById(Accounts, s.account.Id)
	if err != nil || a.GetString("generation") != s.account.GetString("generation") ||
		a.GetString("version") != s.account.GetString("version") ||
		time.Since(s.row.GetDateTime("fetched").Time()) >= recordFreshFor {
		return sql.ErrNoRows
	}
	return nil
}

func (m *Manager) readMai(ctx context.Context, app core.App, s *maiSource, owner bool, chart *int64) (any, error) {
	f, err := m.openFrame(s.row.GetString("detail"), detailPurpose(s.account, 0))
	if err != nil || !f.SyncedAt.Equal(s.payload.UpdatedAt) {
		return nil, ErrUnavailable
	}
	v := &MaiData{Fields: s.payload.Fields, Latest: f, Snapshots: []MaiSnapshot{}, History: owner && grantedHistory(s.account)}
	if owner || slices.ContainsFunc(v.Fields, func(field RecordField) bool { return field.Key == "region" }) {
		v.Region = s.provider.Region
	}
	if owner {
		v.OwnerProfile = f.OwnerProfile
	} else {
		f.public(*s.payload)
	}
	f.OwnerProfile = nil
	if v.History {
		a, err := m.archive(app, s.account)
		if err != nil {
			return nil, err
		}
		v.Snapshots = a.Items
		v.HasMore = a.Cursor > 0
		v.Problem = a.Problem
		if a.RetryAt != nil && a.RetryAt.After(time.Now()) {
			v.RetryAt = a.RetryAt
		}
		v.Running = a.Running
	}
	// Missing metadata must not hide an otherwise valid score. No partner
	// requests are initiated by public page views or their chart dialogs.
	if len(f.Records) > 0 {
		entries, _ := m.maishiftMetadata(ctx, s.provider, owner)
		f.metadata(entries)
	}
	if chart == nil {
		return v, nil
	}
	if !hasChart(f, *chart) {
		return nil, sql.ErrNoRows
	}
	detail := &MaiChartDetail{Points: []MaiPoint{}}
	if v.History {
		detail.Points, err = m.points(app, s.account, v.Snapshots, *chart)
		if err != nil {
			return nil, err
		}
	}
	detail.Distribution, _ = m.maishiftDistribution(ctx, s.provider, *chart, owner)
	return detail, nil
}

func (m *Manager) PublicMaishift(ctx context.Context, app core.App, uid string, chart *int64) (any, error) {
	account, err := app.FindFirstRecordByFilter(Accounts, "user={:uid} && provider='maishift'", dbx.Params{"uid": uid})
	if err != nil {
		return nil, err
	}
	s, err := m.source(app, account, true)
	if err != nil {
		return nil, err
	}
	response, err := m.readMai(ctx, app, s, false, chart)
	if err != nil {
		return nil, err
	}
	if err = s.current(app); err != nil {
		return nil, err
	}
	return response, nil
}

func (m *Manager) Maishift(ctx context.Context, app core.App, actor Actor, in MaiCommand) (any, error) {
	if !in.valid() {
		return nil, ErrInvalid
	}
	if err := actor.check(app); err != nil {
		return nil, err
	}
	account, err := app.FindRecordById(Accounts, in.ID)
	if err != nil || account.GetString("user") != actor.UserID || account.GetString("provider") != "maishift" {
		return nil, sql.ErrNoRows
	}
	// Stopping must work even if the latest card expired mid-import.
	if in.Action == "stop" {
		if err = m.controlArchive(app, account, actor.check, false); err != nil {
			return nil, err
		}
	}
	s, err := m.source(app, account, false)
	if in.Action == "stop" && errors.Is(err, sql.ErrNoRows) {
		return map[string]bool{"stopped": true}, nil
	}
	if err != nil {
		return nil, err
	}
	var result any
	switch in.Action {
	case "view", "chart", "stop":
	case "resume":
		if err = m.controlArchive(app, account, actor.check, true); err != nil {
			return nil, err
		}
	case "frame", "more", "retry":
		result, err = m.importOne(ctx, app, s, actor.check, in)
		if err != nil {
			return nil, err
		}
	}
	if in.Action != "frame" {
		result, err = m.readMai(ctx, app, s, true, in.ChartID)
		if err != nil {
			return nil, err
		}
	}
	if err = actor.check(app); err != nil {
		return nil, err
	}
	if err = s.current(app); err != nil {
		return nil, err
	}
	return result, nil
}
