package awards

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

// AwardView is one award row as clients see it.
type AwardView struct {
	ID         string     `json:"id"`
	Award      string     `json:"award"`
	Season     string     `json:"season,omitempty"`
	Tier       int        `json:"tier"`
	EarnedAt   time.Time  `json:"earned_at"`
	PerksUntil *time.Time `json:"perks_until,omitempty"`
	Quiet      bool       `json:"quiet,omitempty"`
	Seen       bool       `json:"seen"`
	Revoked    bool       `json:"revoked,omitempty"`
	Meta       any        `json:"meta,omitempty"`
	// Badge says how to draw the award; nil for awards without artwork.
	Badge *NameBadge `json:"badge,omitempty"`
}

func viewOf(rec *core.Record, withMeta bool) AwardView {
	v := AwardView{
		ID:       rec.Id,
		Award:    rec.GetString("award"),
		Season:   rec.GetString("season"),
		Tier:     rec.GetInt("tier"),
		EarnedAt: rec.GetDateTime("earned_at").Time(),
		Quiet:    rec.GetBool("quiet"),
		Seen:     !rec.GetDateTime("seen_at").IsZero(),
		Revoked:  !rec.GetDateTime("revoked_at").IsZero(),
	}
	if until := rec.GetDateTime("perks_until"); !until.IsZero() {
		t := until.Time()
		v.PerksUntil = &t
	}
	if withMeta {
		v.Meta = rec.Get("meta")
	}
	return v
}

// awardViews renders a user's awards with their badges. Season supporter
// trophies take their art from the same season's medals, so the whole list is
// needed.
func awardViews(recs []*core.Record) []AwardView {
	medals := map[string][]*core.Record{}
	for _, rec := range recs {
		if strings.HasPrefix(rec.GetString("award"), seasonDomainPrefix) && rec.GetDateTime("revoked_at").IsZero() {
			medals[rec.GetString("season")] = append(medals[rec.GetString("season")], rec)
		}
	}
	out := make([]AwardView, 0, len(recs))
	for _, rec := range recs {
		v := viewOf(rec, false)
		if b, ok := awardBadge(rec, medals[rec.GetString("season")]); ok {
			v.Badge = &b
		}
		out = append(out, v)
	}
	return out
}

// awardIDs selects user_award ids with plain SQL, since PocketBase filters do
// not match empty date values reliably.
func awardIDs(app core.App, where string, params dbx.Params) ([]string, error) {
	var ids []string
	err := app.DB().NewQuery("SELECT id FROM " + CollectionUserAward + " WHERE " + where + " ORDER BY earned_at DESC LIMIT 500").
		Bind(params).Column(&ids)
	return ids, err
}

func listAwards(app core.App, userID string, includeRevoked bool) ([]*core.Record, error) {
	where := "user = {:user}"
	if !includeRevoked {
		where += " AND (revoked_at = '' OR revoked_at IS NULL)"
	}
	ids, err := awardIDs(app, where, dbx.Params{"user": userID})
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	recs, err := app.FindRecordsByIds(CollectionUserAward, ids)
	if err != nil {
		return nil, err
	}
	sort.Slice(recs, func(i, j int) bool {
		return recs[i].GetDateTime("earned_at").Time().After(recs[j].GetDateTime("earned_at").Time())
	})
	return recs, nil
}

// GetCatalog serves the season, criteria and award definitions. Clients render
// from this instead of hard-coding thresholds.
func GetCatalog(re *core.RequestEvent) error {
	now := Now()
	season := SeasonAt(now)
	return re.JSON(http.StatusOK, map[string]any{
		"launch_at":          LaunchAt,
		"launched":           Launched(now),
		"open":               Open(),
		"season":             season,
		"next_season":        season.Next(),
		"criteria":           CriteriaFor(season),
		"milestones":         Milestones,
		"feats":              Feats,
		"discovered":         DiscoveredFeats(re.App),
		"founding_perks_end": FoundingPerksEnd,
		"supporter_awards":   []string{AwardFoundingSupporter, AwardSeasonSupporter, AwardVeteranSupporter},
	})
}

// DiscoveredFeats lists the hidden feats someone holds. Clients get a hidden
// feat's name and condition only once it is listed here: until then the text
// stays out of every page.
func DiscoveredFeats(app core.App) []string {
	keys := []any{}
	for _, f := range Feats {
		if f.Hidden {
			keys = append(keys, f.Key)
		}
	}
	out := []string{}
	if len(keys) == 0 {
		return out
	}
	rows := []struct {
		Award string `db:"award"`
	}{}
	err := app.DB().Select("award").Distinct(true).From(CollectionUserAward).
		Where(dbx.In("award", keys...)).
		AndWhere(dbx.NewExp("(revoked_at = '' OR revoked_at IS NULL)")).
		All(&rows)
	if err != nil {
		slog.Warn("awards: discovered feats", "error", err)
		return out
	}
	for _, r := range rows {
		out = append(out, r.Award)
	}
	sort.Strings(out)
	return out
}

// GetUserAwards serves another user's unrevoked awards for their profile.
func GetUserAwards(re *core.RequestEvent) error {
	userID := strings.TrimSpace(re.Request.URL.Query().Get("id"))
	if userID == "" {
		return re.JSON(http.StatusBadRequest, map[string]any{"error": "id is required"})
	}
	user, err := re.App.FindRecordById("user", userID)
	if err != nil || user.GetBool("withdrawn") {
		return re.JSON(http.StatusNotFound, map[string]any{"error": "user not found"})
	}
	out := []AwardView{}
	if Open() || hasLegacySupporterTag(user) {
		recs, err := listAwards(re.App, userID, false)
		if err != nil {
			return re.InternalServerError("Failed to load awards.", err)
		}
		out = awardViews(recs)
	}
	return re.JSON(http.StatusOK, map[string]any{"awards": out})
}

// GetMyAwards serves the signed-in user's season progress, supporter paths,
// perks and awards, including unseen ones to celebrate.
func GetMyAwards(re *core.RequestEvent) error {
	if re.Auth == nil {
		return re.JSON(http.StatusUnauthorized, map[string]any{"error": "authentication required"})
	}
	now := Now()
	season := SeasonAt(now)
	criteria := CriteriaFor(season)
	resp := map[string]any{
		"launched": Launched(now),
		"open":     Open(),
		"season":   season,
		"perks":    Perks(re.App, re.Auth, now),
		"awards":   []AwardView{},
	}
	sum, err := LoadSummary(re.App, re.Auth.Id, season)
	if err != nil {
		return re.InternalServerError("Failed to load season progress.", err)
	}
	progress := sum.Progress(criteria)
	silvers, bestGold := 0, 0
	for _, p := range progress {
		if p.Tier >= TierSilver {
			silvers++
		}
		dc, _ := criteria.domain(p.Domain)
		if dc.GoldQualifies {
			gold := percent(p.Points, dc.Points[2])
			if dc.Distinct[2] > 0 {
				gold = min(gold, percent(p.Distinct, dc.Distinct[2]))
			}
			bestGold = max(bestGold, gold)
		}
	}
	resp["progress"] = progress
	resp["lifetime"] = sum.Lifetime
	resp["feat_values"] = FeatValues(re.App, re.Auth.Id, &sum)
	resp["supporter"] = map[string]any{
		"qualified":         QualifiesSupporter(criteria, progress),
		"silvers":           silvers,
		"silvers_needed":    criteria.SupporterSilvers,
		"best_gold_percent": bestGold,
		"account_eligible":  eligibleAccount(re.App, re.Auth, now, criteria),
	}
	if _, err := re.App.FindCollectionByNameOrId(CollectionUserAward); err == nil {
		recs, err := listAwards(re.App, re.Auth.Id, true)
		if err != nil {
			return re.InternalServerError("Failed to load awards.", err)
		}
		resp["awards"] = awardViews(recs)
	}
	return re.JSON(http.StatusOK, resp)
}

// MarkAwardsSeen clears the celebration flag on the given awards (or all).
func MarkAwardsSeen(re *core.RequestEvent) error {
	if re.Auth == nil {
		return re.JSON(http.StatusUnauthorized, map[string]any{"error": "authentication required"})
	}
	var body struct {
		IDs []string `json:"ids"`
	}
	_ = json.NewDecoder(re.Request.Body).Decode(&body)
	ids, err := awardIDs(re.App, "user = {:user} AND (seen_at = '' OR seen_at IS NULL)", dbx.Params{"user": re.Auth.Id})
	if err != nil {
		return re.InternalServerError("Failed to load awards.", err)
	}
	recs, err := re.App.FindRecordsByIds(CollectionUserAward, ids)
	if err != nil {
		return re.InternalServerError("Failed to load awards.", err)
	}
	want := map[string]bool{}
	for _, id := range body.IDs {
		want[strings.TrimSpace(id)] = true
	}
	now := Now()
	marked := 0
	for _, rec := range recs {
		if len(want) > 0 && !want[rec.Id] {
			continue
		}
		rec.Set("seen_at", now)
		if err := re.App.Save(rec); err != nil {
			return re.InternalServerError("Failed to update award.", err)
		}
		marked++
	}
	return re.JSON(http.StatusOK, map[string]any{"marked": marked})
}

// ListRecentSupporterAwards serves supporter issuances and staff-granted
// badges for staff audit, with simple abuse signals.
func ListRecentSupporterAwards(re *core.RequestEvent) error {
	recs, err := re.App.FindRecordsByFilter(CollectionUserAward, "award = {:season} || award = {:veteran} || award = {:developer}", "-earned_at", 200, 0,
		dbx.Params{"season": AwardSeasonSupporter, "veteran": AwardVeteranSupporter, "developer": AwardDeveloper})
	if err != nil {
		return re.InternalServerError("Failed to load awards.", err)
	}
	items := make([]map[string]any, 0, len(recs))
	for _, rec := range recs {
		userID := rec.GetString("user")
		item := map[string]any{"award": viewOf(rec, true), "user": map[string]any{"id": userID}}
		if user, err := re.App.FindRecordById("user", userID); err == nil {
			item["user"] = map[string]any{"id": userID, "username": user.GetString("username"), "name": user.GetString("name"), "created": user.GetDateTime("created").Time()}
		}
		if s, ok := ParseSeason(rec.GetString("season")); ok {
			item["signals"] = auditSignals(re.App, userID, s)
		}
		item["revoked_by"] = rec.GetString("revoked_by")
		item["revoke_reason"] = rec.GetString("revoke_reason")
		items = append(items, item)
	}
	return re.JSON(http.StatusOK, map[string]any{"items": items})
}

// auditSignals summarizes how a season's points were earned: the share later
// reversed, and the share earned on the single busiest KST day.
func auditSignals(app core.App, userID string, s Season) map[string]any {
	var rows []ledgerRow
	_ = app.DB().NewQuery("SELECT kind, diff_exp, created FROM user_level_log WHERE user = {:user} AND created >= {:start} AND created < {:end}").
		Bind(dbx.Params{"user": userID, "start": ledgerTime(s.Start), "end": ledgerTime(s.End)}).All(&rows)
	gained, reversed := 0, 0
	byDay := map[string]int{}
	for _, r := range rows {
		if ClassifyKind(r.Kind) == "" {
			continue
		}
		if r.Diff < 0 {
			reversed -= r.Diff
			continue
		}
		gained += r.Diff
		if t, err := parseLedgerTime(r.Created); err == nil {
			byDay[t.In(kst).Format("2006-01-02")] += r.Diff
		}
	}
	busiest := 0
	for _, v := range byDay {
		busiest = max(busiest, v)
	}
	return map[string]any{
		"points_gained":       gained,
		"reversed_percent":    percent(reversed, max(1, gained)),
		"busiest_day_percent": percent(busiest, max(1, gained)),
		"active_days":         len(byDay),
	}
}

// RevokeAward lets staff take back an award with a reason. The row stays for
// audit and is never re-issued by evaluation.
func RevokeAward(re *core.RequestEvent) error {
	var body struct {
		ID     string `json:"id"`
		Reason string `json:"reason"`
	}
	if err := json.NewDecoder(re.Request.Body).Decode(&body); err != nil {
		return re.JSON(http.StatusBadRequest, map[string]any{"error": "invalid JSON body"})
	}
	body.Reason = strings.TrimSpace(body.Reason)
	if strings.TrimSpace(body.ID) == "" || body.Reason == "" {
		return re.JSON(http.StatusBadRequest, map[string]any{"error": "id and reason are required"})
	}
	rec, err := re.App.FindRecordById(CollectionUserAward, strings.TrimSpace(body.ID))
	if err != nil {
		return re.JSON(http.StatusNotFound, map[string]any{"error": "award not found"})
	}
	if !rec.GetDateTime("revoked_at").IsZero() {
		return re.JSON(http.StatusConflict, map[string]any{"error": "award already revoked"})
	}
	rec.Set("revoked_at", Now())
	rec.Set("revoked_by", re.Auth.Id)
	rec.Set("revoke_reason", body.Reason)
	if err := re.App.Save(rec); err != nil {
		return re.InternalServerError("Failed to revoke award.", err)
	}
	return re.JSON(http.StatusOK, map[string]any{"award": viewOf(rec, true)})
}

// GrantAward issues a staff-picked badge: the invite-only veteran supporter
// trophy (the crown) or the developer badge. Staff pick recipients by internal
// criteria; the note stays in meta, which only staff views include. user is an
// id or a username.
func GrantAward(re *core.RequestEvent) error {
	var body struct {
		User  string `json:"user"`
		Award string `json:"award"`
		Note  string `json:"note"`
	}
	if err := json.NewDecoder(re.Request.Body).Decode(&body); err != nil {
		return re.JSON(http.StatusBadRequest, map[string]any{"error": "invalid JSON body"})
	}
	body.User = strings.TrimPrefix(strings.TrimSpace(body.User), "@")
	body.Note = strings.TrimSpace(body.Note)
	award := strings.TrimSpace(body.Award)
	if award == "" {
		award = AwardVeteranSupporter
	}
	if body.User == "" || body.Note == "" {
		return re.JSON(http.StatusBadRequest, map[string]any{"error": "user and note are required"})
	}
	rec, err := GrantManual(re.App, body.User, award, re.Auth.Id, body.Note)
	switch {
	case errors.Is(err, ErrNotGrantable):
		return re.JSON(http.StatusBadRequest, map[string]any{"error": "award cannot be granted by staff"})
	case errors.Is(err, ErrUserNotFound):
		return re.JSON(http.StatusNotFound, map[string]any{"error": "user not found"})
	case errors.Is(err, ErrAlreadyGranted):
		return re.JSON(http.StatusConflict, map[string]any{"error": "already granted"})
	case err != nil:
		return re.InternalServerError("Failed to grant award.", err)
	}
	return re.JSON(http.StatusOK, map[string]any{"award": viewOf(rec, true)})
}

var (
	ErrUserNotFound   = errors.New("user not found")
	ErrAlreadyGranted = errors.New("award already granted")
	ErrNotGrantable   = errors.New("award cannot be granted by staff")
	// ErrAlreadyVeteran is kept for callers of GrantVeteran.
	ErrAlreadyVeteran = ErrAlreadyGranted
)

// ManualAwards are the awards only staff grant.
var ManualAwards = []string{AwardVeteranSupporter, AwardDeveloper}

// GrantVeteran records an invitation to the veteran supporter award.
func GrantVeteran(app core.App, userID, staffID, note string) (*core.Record, error) {
	return GrantManual(app, userID, AwardVeteranSupporter, staffID, note)
}

// GrantManual records a staff grant of one of ManualAwards. A revoked grant
// can be made again; an active one cannot. userRef is an id or a username.
func GrantManual(app core.App, userRef, award, staffID, note string) (*core.Record, error) {
	if !slices.Contains(ManualAwards, award) {
		return nil, ErrNotGrantable
	}
	user, err := app.FindRecordById("user", userRef)
	if err != nil {
		user, err = app.FindFirstRecordByData("user", "username", userRef)
	}
	if err != nil || user.GetBool("withdrawn") {
		return nil, ErrUserNotFound
	}
	rec, err := findAward(app, user.Id, award, "")
	if err != nil {
		return nil, err
	}
	if rec != nil && rec.GetDateTime("revoked_at").IsZero() {
		return nil, ErrAlreadyGranted
	}
	if rec == nil {
		col, err := app.FindCollectionByNameOrId(CollectionUserAward)
		if err != nil {
			return nil, err
		}
		rec = core.NewRecord(col)
		rec.Set("user", user.Id)
		rec.Set("award", award)
		rec.Set("season", "")
	}
	now := Now()
	rec.Set("source", SourceManual)
	rec.Set("tier", int(TierBronze))
	rec.Set("earned_at", now)
	rec.Set("perks_until", "")
	rec.Set("revoked_at", "")
	rec.Set("revoked_by", "")
	rec.Set("revoke_reason", "")
	rec.Set("quiet", false)
	rec.Set("seen_at", "")
	if award == AwardDeveloper {
		// A role badge: it shows next to the nickname with no unlock stage.
		rec.Set("seen_at", now)
	}
	rec.Set("meta", map[string]any{"invited_by": staffID, "note": note})
	if err := app.Save(rec); err != nil {
		return nil, err
	}
	return rec, nil
}

// GetNameBadges serves the signed-in user's badge editor state.
func GetNameBadges(re *core.RequestEvent) error {
	state, err := LoadNameBadgeState(re.App, re.Auth, Now())
	if err != nil {
		return re.InternalServerError("Failed to load name badges.", err)
	}
	return re.JSON(http.StatusOK, state)
}

// SaveNameBadges stores the badges shown next to the nickname. A null picks
// value returns to the automatic choice.
func SaveNameBadges(re *core.RequestEvent) error {
	if !Open() {
		return re.JSON(http.StatusConflict, map[string]any{"error": "badges are not open yet"})
	}
	var body struct {
		Picks []string `json:"picks"`
	}
	if err := json.NewDecoder(re.Request.Body).Decode(&body); err != nil {
		return re.JSON(http.StatusBadRequest, map[string]any{"error": "invalid JSON body"})
	}
	err := SaveNamePicks(re.App, re.Auth, body.Picks, Now())
	switch {
	case errors.Is(err, ErrUnknownNameBadge), errors.Is(err, ErrTooManyNameBadges):
		return re.JSON(http.StatusBadRequest, map[string]any{"error": err.Error()})
	case err != nil:
		return re.InternalServerError("Failed to save name badges.", err)
	}
	return GetNameBadges(re)
}

// ClaimPoster issues the poster feat to a user who opened a public, open
// arcade from its poster QR (`?source=poster`). Page analytics keep no user
// identity, so the web app calls this once the signed-in visitor lands. It
// is idempotent and reports whether the badge was new.
func ClaimPoster(app core.App, userID, arcadeID string, now time.Time) (bool, error) {
	if !Open() {
		return false, nil
	}
	arcade, err := app.FindRecordById("arcade", strings.TrimSpace(arcadeID))
	if err != nil || !arcade.GetBool("public") || arcade.GetBool("closed") {
		return false, errPosterArcade
	}
	return raiseTier(app, userID, FeatPoster, "", TierBronze, map[string]any{"value": 1, "arcade": arcade.Id}, time.Time{}, now, false)
}

var errPosterArcade = errors.New("arcade not found")

// ClaimPosterFeat is the HTTP side of ClaimPoster.
func ClaimPosterFeat(re *core.RequestEvent) error {
	if re.Auth == nil {
		return re.JSON(http.StatusUnauthorized, map[string]any{"error": "authentication required"})
	}
	var body struct {
		Arcade string `json:"arcade"`
	}
	_ = json.NewDecoder(re.Request.Body).Decode(&body)
	issued, err := ClaimPoster(re.App, re.Auth.Id, body.Arcade, Now())
	if errors.Is(err, errPosterArcade) {
		return re.JSON(http.StatusNotFound, map[string]any{"error": "arcade not found"})
	}
	if err != nil {
		return re.InternalServerError("Failed to issue award.", err)
	}
	return re.JSON(http.StatusOK, map[string]any{"issued": issued})
}
