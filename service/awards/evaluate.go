package awards

import (
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/types"

	"github.com/ericbaek/musecat-backend-core/service/xp"
)

// Options carries checks that live in packages awards may not import.
type Options struct {
	// IsActive reports whether the account is not withdrawn or banned.
	IsActive func(app core.App, user *core.Record) bool
	// Countries lists the countries a user shows publicly, primary first.
	// They are offered as country badges; nil offers none.
	Countries func(app core.App, user *core.Record) []string
}

var options Options

// Configure installs the account check used before supporter awards.
func Configure(o Options) { options = o }

// TierChange is one award row whose tier rose during an evaluation.
type TierChange struct {
	Award  string `json:"award"`
	Season string `json:"season"`
	Tier   Tier   `json:"tier"`
}

// Evaluate brings one user's awards up to date: lifetime milestones and feats
// once the collection is open, and the season containing now once seasons
// have started.
// Tiers only rise: points later lost (a deleted report, a revoked reaction) do
// not take back an award. Revoked rows are never re-issued. quiet marks awards
// found by the bulk reconcile, which the app summarizes instead of celebrating.
func Evaluate(app core.App, userID string, now time.Time, quiet bool) ([]TierChange, error) {
	if !Open() {
		return nil, nil
	}
	if _, err := app.FindCollectionByNameOrId(CollectionUserAward); err != nil {
		return nil, nil
	}
	user, err := app.FindRecordById("user", userID)
	if err != nil {
		return nil, err
	}
	if user.GetBool("withdrawn") {
		return nil, nil
	}
	season := SeasonAt(now)
	var changes []TierChange
	var errs []error
	// One failing award must not hold back the others: keep going, report all.
	record := func(award, seasonID string, tier Tier, meta map[string]any, perksUntil time.Time) {
		changed, err := raiseTier(app, userID, award, seasonID, tier, meta, perksUntil, now, quiet)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", award, err))
			return
		}
		if changed {
			changes = append(changes, TierChange{Award: award, Season: seasonID, Tier: tier})
		}
	}

	var sum Summary
	if Launched(now) {
		sum, err = evaluateSeason(app, user, season, now, record)
	} else {
		// Before the first season only the lifetime totals matter.
		sum, err = LoadSummary(app, user.Id, season)
	}
	if err != nil {
		return changes, err
	}
	// A ledger row from the last seconds of a season, or a hook that failed
	// then, is picked up for a few days after the season ends: the closing
	// season is judged on its own ledger, criteria and account-age cut-off.
	if prev := SeasonAt(season.Start.Add(-time.Nanosecond)); now.Sub(season.Start) < SeasonGrace && !prev.End.Before(LaunchAt.Add(time.Nanosecond)) {
		if _, err := evaluateSeason(app, user, prev, prev.End.Add(-time.Nanosecond), record); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", prev.ID, err))
		}
	}

	for _, m := range Milestones {
		value := sum.Lifetime[m.Metric]
		if tier := m.TierFor(value); tier > TierNone {
			record(m.Key, "", tier, map[string]any{"value": value}, time.Time{})
		}
	}
	if err := evaluateFeats(app, userID, &sum, func(award string, tier Tier, value int) {
		record(award, "", tier, map[string]any{"value": value}, time.Time{})
	}); err != nil {
		errs = append(errs, err)
	}
	return changes, errors.Join(errs...)
}

// SeasonGrace is how long after a season ends it is still evaluated.
const SeasonGrace = 3 * 24 * time.Hour

// evaluateSeason issues one season's medals and supporter award, judged as of
// at, and returns the user's summary for that season.
func evaluateSeason(app core.App, user *core.Record, season Season, at time.Time, record func(award, seasonID string, tier Tier, meta map[string]any, perksUntil time.Time)) (Summary, error) {
	criteria := CriteriaFor(season)
	sum, err := LoadSummary(app, user.Id, season)
	if err != nil {
		return sum, err
	}
	progress := sum.Progress(criteria)
	for _, p := range progress {
		if p.Tier > TierNone {
			record(SeasonDomainAward(p.Domain), season.ID, p.Tier, map[string]any{"points": p.Points, "distinct": p.Distinct}, time.Time{})
		}
	}
	if eligibleAccount(app, user, at, criteria) && QualifiesSupporter(criteria, progress) {
		snapshot := map[string]any{"criteria": criteria.Version, "progress": progress, "exp": sum.Exp}
		record(AwardSeasonSupporter, season.ID, TierBronze, snapshot, SupporterPerksUntil(season))
	}
	return sum, nil
}

func eligibleAccount(app core.App, user *core.Record, now time.Time, c Criteria) bool {
	if strings.TrimSpace(user.GetString("username")) == "" || user.GetBool("withdrawn") {
		return false
	}
	if created := user.GetDateTime("created").Time(); !created.IsZero() && now.Sub(created) < time.Duration(c.MinAccountAgeDays)*24*time.Hour {
		return false
	}
	if options.IsActive != nil && !options.IsActive(app, user) {
		return false
	}
	return true
}

// raiseTier creates the award row or raises its tier; it reports whether the
// tier changed.
func raiseTier(app core.App, userID, award, season string, tier Tier, meta map[string]any, perksUntil, now time.Time, quiet bool) (bool, error) {
	rec, err := findAward(app, userID, award, season)
	if err != nil {
		return false, err
	}
	if rec != nil && (!rec.GetDateTime("revoked_at").IsZero() || Tier(rec.GetInt("tier")) >= tier) {
		return false, nil
	}
	history := []map[string]any{}
	if rec == nil {
		col, err := app.FindCollectionByNameOrId(CollectionUserAward)
		if err != nil {
			return false, err
		}
		rec = core.NewRecord(col)
		rec.Set("user", userID)
		rec.Set("award", award)
		rec.Set("season", season)
		rec.Set("source", SourceAuto)
		rec.Set("earned_at", now)
		if !perksUntil.IsZero() {
			rec.Set("perks_until", perksUntil)
		}
	} else {
		var old struct {
			History []map[string]any `json:"tier_history"`
		}
		_ = rec.UnmarshalJSONField("meta", &old)
		history = old.History
	}
	history = append(history, map[string]any{"tier": tier, "at": now.UTC().Format(time.RFC3339)})
	meta["tier_history"] = history
	rec.Set("tier", int(tier))
	rec.Set("meta", meta)
	// A quiet raise must not swallow a celebration still waiting.
	waiting := !rec.IsNew() && rec.GetDateTime("seen_at").IsZero()
	rec.Set("quiet", quiet && !waiting)
	if quiet && !waiting {
		rec.Set("seen_at", now)
	} else {
		rec.Set("seen_at", "")
	}
	return true, app.Save(rec)
}

// findAward uses plain SQL: PocketBase filters do not match an empty season
// the way the unique (user, award, season) index does.
func findAward(app core.App, userID, award, season string) (*core.Record, error) {
	var id string
	err := app.DB().NewQuery("SELECT id FROM " + CollectionUserAward + " WHERE user = {:user} AND award = {:award} AND season = {:season} LIMIT 1").
		Bind(dbx.Params{"user": userID, "award": award, "season": season}).Row(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return app.FindRecordById(CollectionUserAward, id)
}

func parseLedgerTime(s string) (time.Time, error) {
	dt, err := types.ParseDateTime(s)
	return dt.Time(), err
}

// ReconcileAll re-evaluates every user with ledger activity. It runs daily and
// once when the collection first opens, so a missed hook or a late deploy only
// delays awards instead of losing them. The daily run is quiet (marked seen);
// the first pass is not, so existing users find what their past records earned
// waiting for them on the level page.
func ReconcileAll(app core.App, now time.Time, quiet bool) (int, error) {
	if !Open() {
		return 0, nil
	}
	var ids []string
	if err := app.DB().NewQuery("SELECT DISTINCT user FROM " + xp.CollectionUserLevelLog).Column(&ids); err != nil {
		return 0, err
	}
	issued := 0
	for _, id := range ids {
		// No wrapping transaction: reads run outside the writer and each award
		// is its own short write, so the pass never holds SQLite's writer for
		// a whole user and a partial failure keeps what did succeed.
		changes, err := Evaluate(app, id, now, quiet)
		issued += len(changes)
		if err != nil {
			app.Logger().Error("award reconcile failed", slog.String("user", id), slog.String("error", err.Error()))
		}
	}
	return issued, nil
}
