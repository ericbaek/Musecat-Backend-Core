package connections

import (
	"cmp"
	"database/sql"
	"encoding/binary"
	"errors"
	"slices"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

// Neither collection has a public or a partner route. Both cascade on
// disconnect. Grants of a new generation always start with an empty archive.
const (
	Archives  = "external_record_archive"
	Snapshots = "external_record_snapshot"
)

func ensureArchiveSchema(tx core.App, accounts string) error {
	relation := func() *core.RelationField {
		return &core.RelationField{Name: "connection", CollectionId: accounts, Required: true, MaxSelect: 1, CascadeDelete: true}
	}
	index := core.NewBaseCollection(Archives)
	index.Fields.Add(relation(),
		&core.TextField{Name: "summary", Hidden: true, Required: true, Max: 16 << 20},
		&core.BoolField{Name: "running", Hidden: true},
		&core.DateField{Name: "next_attempt", Hidden: true},
		&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true})
	index.AddIndex("idx_archive_connection", true, "connection", "")
	index.AddIndex("idx_archive_due", false, "running, next_attempt", "")
	if err := EnsureLockedCollection(tx, index); err != nil {
		return err
	}
	frames := core.NewBaseCollection(Snapshots)
	frames.Fields.Add(relation(),
		&core.TextField{Name: "slot", Required: true, Hidden: true, Max: 64},
		&core.TextField{Name: "frame", Required: true, Hidden: true, Max: 16 << 20},
		&core.TextField{Name: "trend", Required: true, Hidden: true, Max: 2 << 20})
	frames.AddIndex("idx_archive_frame", true, "connection, slot", "")
	return EnsureLockedCollection(tx, frames)
}
func eraseArchive(tx core.App, connection string) error {
	for _, name := range []string{Snapshots, Archives} {
		if _, err := tx.DB().Delete(name, dbx.HashExp{"connection": connection}).Execute(); err != nil {
			return err
		}
	}
	return nil
}

type maiArchive struct {
	Items       []MaiSnapshot
	Cursor      int64
	Visited     []int64
	Initialized bool
	Running     bool
	RetryAt     *time.Time
	Problem     string
	FailedID    int64
	FailedHead  bool
	record      *core.Record
}

func (m *Manager) archive(app core.App, account *core.Record) (*maiArchive, error) {
	a := &maiArchive{Items: []MaiSnapshot{}}
	r, err := app.FindFirstRecordByFilter(Archives, "connection={:c}", dbx.Params{"c": account.Id})
	if errors.Is(err, sql.ErrNoRows) {
		return a, nil
	}
	if err != nil {
		return nil, err
	}
	if m.open(r.GetString("summary"), "index:"+credentialPurpose(account), a) != nil {
		return nil, ErrUnavailable
	}
	a.record = r
	return a, nil
}
func (m *Manager) saveArchive(tx core.App, account *core.Record, a *maiArchive) error {
	if a.record == nil {
		col, err := tx.FindCollectionByNameOrId(Archives)
		if err != nil {
			return err
		}
		a.record = core.NewRecord(col)
		a.record.Set("connection", account.Id)
	}
	summary, err := m.seal(a, "index:"+credentialPurpose(account))
	if err != nil {
		return err
	}
	a.record.Set("summary", summary)
	a.record.Set("running", a.Running)
	a.record.Set("next_attempt", "")
	if a.RetryAt != nil {
		a.record.Set("next_attempt", *a.RetryAt)
	}
	return tx.Save(a.record)
}

func (a *maiArchive) merge(page *maiPage, head bool) error {
	// Catch-up requests can overlap a previous page. Confirm stable IDs before
	// preserving previously loaded data. A new, non-overlapping head must fill
	// the gap before continuing down the older cursor.
	existing := make(map[int64]int, len(a.Items))
	for i, s := range a.Items {
		existing[s.ID] = i
	}
	overlap := false
	for _, s := range page.Snapshots {
		if i, ok := existing[s.ID]; ok {
			old := a.Items[i]
			if !old.SyncedAt.Equal(s.SyncedAt) {
				return ErrProvider
			}
			overlap = true
		}
	}
	next := int64(0)
	if page.Next != nil {
		next = *page.Next
	}
	if !head && next > 0 && slices.Contains(a.Visited, next) {
		return ErrProvider
	}
	if !head || !overlap || !a.Initialized {
		if head {
			a.Visited = nil
		}
		if next > 0 {
			a.Visited = append(a.Visited, next)
		}
		a.Cursor = next
	}
	a.Initialized = true
	for _, s := range page.Snapshots {
		if i, ok := existing[s.ID]; ok {
			s.Ready = a.Items[i].Ready
			a.Items[i] = s
		} else {
			a.Items = append(a.Items, s)
		}
	}
	slices.SortStableFunc(a.Items, func(x, y MaiSnapshot) int { return cmp.Or(y.SyncedAt.Compare(x.SyncedAt), cmp.Compare(y.ID, x.ID)) })
	a.RetryAt = nil
	a.Problem = ""
	a.FailedHead = false
	a.FailedID = 0
	return nil
}

func (m *Manager) saveHead(tx core.App, account *core.Record, page *maiPage, problem error, f *MaiFrame) error {
	a, err := m.archive(tx, account)
	if err != nil {
		return err
	}
	if problem == nil {
		problem = a.merge(page, true)
	}
	if problem != nil {
		name, at := historyIssue(problem)
		a.Problem, a.RetryAt = name, &at
		a.FailedHead = true
		a.FailedID = 0
	} else if len(a.Items) > 0 {
		latest := &a.Items[0]
		if !latest.Ready && latest.SyncedAt.Equal(f.SyncedAt) && latest.Version != nil && *latest.Version == f.Version {
			if err = m.storePast(tx, account, latest.ID, f); err != nil {
				return err
			}
			latest.Ready = true
		}
	}
	// Only the first refresh for a new history grant starts the queue.
	// Never restart a stopped or completed import on a later refresh.
	if a.record == nil && grantedHistory(account) {
		a.Running = a.unfinished()
	}
	return m.saveArchive(tx, account, a)
}
func slotFor(account *core.Record, id int64) string {
	return digest(detailPurpose(account, id))
}
func (m *Manager) past(app core.App, account *core.Record, id int64) (*MaiFrame, error) {
	r, err := app.FindFirstRecordByFilter(Snapshots, "connection={:c} && slot={:slot}", dbx.Params{"c": account.Id, "slot": slotFor(account, id)})
	if err != nil {
		return nil, err
	}
	return m.openFrame(r.GetString("frame"), detailPurpose(account, id))
}
func (m *Manager) storePast(tx core.App, account *core.Record, id int64, f *MaiFrame) error {
	purpose := detailPurpose(account, id)
	past := *f
	past.OwnerProfile = nil
	stamp, err := m.sealFrame(&past, purpose)
	if err != nil {
		return err
	}
	trend, err := m.seal(trendIndex(f), "trend:"+purpose)
	if err != nil {
		return err
	}
	col, err := tx.FindCollectionByNameOrId(Snapshots)
	if err != nil {
		return err
	}
	r := core.NewRecord(col)
	r.Set("connection", account.Id)
	r.Set("slot", slotFor(account, id))
	r.Set("frame", stamp)
	r.Set("trend", trend)
	return tx.Save(r)
}

type MaiPoint struct {
	SyncedAt       time.Time `json:"syncedAt"`
	Achievement    int64     `json:"achievement"`
	DXScore        int64     `json:"dxScore"`
	DXScoreMax     int64     `json:"dxScoreMax"`
	Combo          string    `json:"combo"`
	Sync           string    `json:"sync"`
	Rating         int64     `json:"rating"`
	InternalLevel  int64     `json:"internalLevel"`
	RatingAccurate bool      `json:"ratingAccurate"`
}

// Sorted fixed-width scores let one chart be read without decoding thousands
// of copies of titles, chart metadata and other players' unrelated data.
const trendBytes = 6*8 + 3

func trendIndex(f *MaiFrame) []byte {
	b := make([]byte, 0, len(f.Records)*trendBytes)
	for _, s := range f.Records {
		for _, v := range []int64{s.ChartID, s.Achievement, s.DXScore, s.DXScoreMax, s.Rating, s.InternalLevel} {
			b = binary.BigEndian.AppendUint64(b, uint64(v))
		}
		accurate := byte(0)
		if s.RatingAccurate {
			accurate = 1
		}
		b = append(b, byte(maishiftCombos.index(s.Combo)), byte(maishiftSyncs.index(s.Sync)), accurate)
	}
	return b
}
func readPoint(data []byte, chart int64, at time.Time) (MaiPoint, bool) {
	if len(data)%trendBytes != 0 {
		return MaiPoint{}, false
	}
	lo, hi := 0, len(data)/trendBytes
	for lo < hi {
		mid := (lo + hi) / 2
		row := data[mid*trendBytes : (mid+1)*trendBytes]
		v := func(i int) int64 { return int64(binary.BigEndian.Uint64(row[i*8:])) }
		if v(0) < chart {
			lo = mid + 1
			continue
		}
		if v(0) > chart {
			hi = mid
			continue
		}
		if int(row[48]) >= len(maishiftCombos) || int(row[49]) >= len(maishiftSyncs) {
			return MaiPoint{}, false
		}
		return MaiPoint{SyncedAt: at, Achievement: v(1), DXScore: v(2), DXScoreMax: v(3), Rating: v(4), InternalLevel: v(5),
			Combo: maishiftCombos[row[48]].code, Sync: maishiftSyncs[row[49]].code, RatingAccurate: row[50] == 1}, true
	}
	return MaiPoint{}, false
}

func (m *Manager) points(app core.App, account *core.Record, snapshots []MaiSnapshot, chart int64) ([]MaiPoint, error) {
	out := []MaiPoint{}
	bySlot := map[string]MaiSnapshot{}
	for _, s := range snapshots {
		if s.Ready {
			bySlot[slotFor(account, s.ID)] = s
		}
	}
	if len(bySlot) == 0 {
		return out, nil
	}
	rows, err := app.DB().NewQuery("SELECT slot,trend FROM external_record_snapshot WHERE connection={:id}").Bind(dbx.Params{"id": account.Id}).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var slot, trend string
		if err := rows.Scan(&slot, &trend); err != nil {
			return nil, err
		}
		s, ok := bySlot[slot]
		if !ok {
			continue
		}
		var raw []byte
		if m.open(trend, "trend:"+detailPurpose(account, s.ID), &raw) != nil {
			return nil, ErrUnavailable
		}
		if p, ok := readPoint(raw, chart, s.SyncedAt); ok {
			out = append(out, p)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.SortFunc(out, func(a, b MaiPoint) int { return a.SyncedAt.Compare(b.SyncedAt) })
	return out, nil
}
