package awards

import (
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"

	"github.com/ericbaek/musecat-backend-core/service/usertags"
	"github.com/pocketbase/pocketbase/tools/types"
)

// Name badges are the up to three icons shown next to a nickname. The user
// picks them (name_badge_picks); staff and designer roles are pinned first.
// The resolved list is stored on the user (name_badges) so every listing can
// read it without joining awards.
const (
	FieldNameBadges     = "name_badges"
	FieldNameBadgePicks = "name_badge_picks"
	MaxNameBadges       = 3
)

// Badge kinds. Role kinds have no award row; their id is "role:<kind>".
const (
	BadgeStaff       = "staff"     // admin or moderator: the Musecat team
	BadgeDesigner    = "designer"  // pinned like staff
	BadgeDeveloper   = "developer" // Developer Program participants
	BadgeArcadeOwner = "arcade_owner"
	BadgeFounding    = AwardFoundingSupporter
	BadgeVeteran     = AwardVeteranSupporter
	BadgeSeasonSup   = AwardSeasonSupporter
	BadgeSeason      = "season"
	BadgeMilestone   = "milestone"
	BadgeCountry     = "country" // a profile country, drawn as its flag
)

// Metals name a badge's colour. They follow the art, not the tier number: a
// two-step milestone is silver then gold.
const (
	MetalBronze = "bronze"
	MetalSilver = "silver"
	MetalGold   = "gold"
)

// NameBadge is one badge a client can draw without any other data.
type NameBadge struct {
	// ID is the user_award id, "role:<kind>" for roles or "country:<CC>".
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Domain string `json:"domain,omitempty"`
	Metal  string `json:"metal,omitempty"`
	Season string `json:"season,omitempty"`
	// Country is the ISO 3166-1 alpha-2 code of a country badge.
	Country string `json:"country,omitempty"`
	// Step is the threshold a tiered feat's tier stands for, e.g. 3 countries.
	Step int `json:"step,omitempty"`
	// Pinned badges always come first and cannot be hidden.
	Pinned bool `json:"pinned,omitempty"`

	rank       int
	points     int
	earnedAt   time.Time
	perksUntil time.Time
}

// ErrUnknownNameBadge means a pick is not one of the user's badges or is pinned.
var ErrUnknownNameBadge = errors.New("badge not owned")

// ErrTooManyNameBadges means the picks do not fit next to the pinned badges.
var ErrTooManyNameBadges = errors.New("too many name badges")

func roleBadge(kind string) NameBadge {
	b := NameBadge{ID: "role:" + kind, Kind: kind, rank: rankRole}
	b.Pinned = kind == BadgeStaff || kind == BadgeDesigner
	return b
}

func countryBadge(code string) NameBadge {
	return NameBadge{ID: "country:" + code, Kind: BadgeCountry, Country: code, rank: rankCountry}
}

func metalForTier(t Tier) string {
	switch t {
	case TierGold:
		return MetalGold
	case TierSilver:
		return MetalSilver
	default:
		return MetalBronze
	}
}

// milestoneMetal maps a milestone tier to its art: the last step is gold.
func milestoneMetal(steps int, t Tier) string {
	return metalForTier(Tier(3 - steps + int(t)))
}

func milestoneDomain(key string) string {
	key = strings.TrimPrefix(key, "milestone_")
	return strings.TrimPrefix(key, "streak_")
}

func (b NameBadge) supporter() bool {
	return b.Kind == BadgeFounding || b.Kind == BadgeVeteran || b.Kind == BadgeSeasonSup
}

func (b NameBadge) nicknameKind() bool {
	switch b.Kind {
	case BadgeStaff, BadgeDesigner, BadgeDeveloper, BadgeArcadeOwner, BadgeCountry, BadgeMilestone, BadgeSeason, BadgeFeat:
		return true
	default:
		return b.supporter()
	}
}

// Stored badges omit perksUntil. The season boundary also applies before
// the daily refresh rewrites the cached nickname.
func (b NameBadge) inSeasonWindow(now time.Time) bool {
	if b.Kind != BadgeSeasonSup {
		return true
	}
	season, ok := ParseSeason(b.Season)
	return ok && !now.Before(season.Start) && now.Before(SupporterPerksUntil(season))
}

func (b NameBadge) wearable(now time.Time) bool {
	return b.nicknameKind() && (b.Kind != BadgeSeasonSup || (now.Before(b.perksUntil) && b.inSeasonWindow(now)))
}

// candidateBadges lists currently wearable badges in display order.
func candidateBadges(app core.App, user *core.Record, now time.Time) ([]NameBadge, error) {
	var out []NameBadge
	roles := userRoles(app, user)
	for _, kind := range []string{BadgeStaff, BadgeDesigner, BadgeDeveloper, BadgeArcadeOwner} {
		if roles[kind] {
			out = append(out, roleBadge(kind))
		}
	}
	if options.Countries != nil {
		for _, code := range options.Countries(app, user) {
			out = append(out, countryBadge(code))
		}
	}
	if _, err := app.FindCollectionByNameOrId(CollectionUserAward); err != nil {
		return out, nil
	}
	recs, err := listAwards(app, user.Id, false)
	if err != nil {
		return nil, err
	}
	for _, v := range awardViews(recs) {
		if v.Badge != nil && v.Badge.wearable(now) {
			b := *v.Badge
			out = append(out, b)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].rank != out[j].rank {
			return out[i].rank > out[j].rank
		}
		return out[i].earnedAt.After(out[j].earnedAt)
	})
	return out, nil
}

// Ranks order badges: roles, supporters, then medals and milestones by metal.
const (
	rankRole      = 1000
	rankCountry   = 950
	rankVeteran   = 900
	rankSeasonSup = 800
	rankFounding  = 700
)

func metalRank(metal string) int {
	switch metal {
	case MetalGold:
		return 30
	case MetalSilver:
		return 20
	default:
		return 10
	}
}

func awardBadge(rec *core.Record, seasonMedals []*core.Record) (NameBadge, bool) {
	award := rec.GetString("award")
	b := NameBadge{ID: rec.Id, Season: rec.GetString("season"), earnedAt: rec.GetDateTime("earned_at").Time()}
	if until := rec.GetDateTime("perks_until"); !until.IsZero() {
		b.perksUntil = until.Time()
	}
	switch {
	case award == AwardFoundingSupporter:
		b.Kind, b.rank = BadgeFounding, rankFounding
	case award == AwardVeteranSupporter:
		b.Kind, b.rank = BadgeVeteran, rankVeteran
	case award == AwardSeasonSupporter:
		b.Kind, b.rank = BadgeSeasonSup, rankSeasonSup
		criteria := CriteriaV1
		if season, ok := ParseSeason(b.Season); ok {
			criteria = CriteriaFor(season)
		}
		b.Domain, b.Metal = trophyOf(criteria, seasonMedals)
	case strings.HasPrefix(award, seasonDomainPrefix):
		b.Kind = BadgeSeason
		b.Domain = strings.TrimPrefix(award, seasonDomainPrefix)
		b.Metal = metalForTier(Tier(rec.GetInt("tier")))
		b.rank = 100 + metalRank(b.Metal)
		b.points = metaInt(rec, "points")
	case strings.HasPrefix(award, featPrefix):
		f, ok := featByKey(award)
		if !ok {
			return b, false
		}
		b.Kind = BadgeFeat
		b.Domain = strings.TrimPrefix(award, featPrefix)
		b.rank = 60
		if tier := rec.GetInt("tier"); f.Tiered() && tier >= 1 && tier <= len(f.Steps) {
			b.Metal = metalForTier(Tier(tier))
			// Earned, so its step is no secret: the summary names it.
			b.Step = f.Steps[tier-1]
			b.rank += metalRank(b.Metal)
		}
		b.Season = ""
	default:
		m, ok := milestoneByKey(award)
		if !ok {
			return b, false
		}
		b.Kind = BadgeMilestone
		b.Domain = milestoneDomain(m.Key)
		b.Metal = milestoneMetal(len(m.Steps), Tier(rec.GetInt("tier")))
		b.rank = 50 + metalRank(b.Metal)
		// Season fields describe season badges only.
		b.Season = ""
	}
	return b, true
}

func milestoneByKey(key string) (Milestone, bool) {
	for _, m := range Milestones {
		if m.Key == key {
			return m, true
		}
	}
	return Milestone{}, false
}

func metaInt(rec *core.Record, key string) int {
	var meta map[string]any
	if err := rec.UnmarshalJSONField("meta", &meta); err != nil {
		return 0
	}
	if v, ok := meta[key].(float64); ok {
		return int(v)
	}
	return 0
}

// trophyOf picks the season supporter trophy's domain and colour from that
// season's medals: gold for the best gold in a domain where gold alone
// qualifies, otherwise silver for the best silver or better.
func trophyOf(criteria Criteria, medals []*core.Record) (string, string) {
	type medal struct {
		domain string
		tier   int
		points int
		order  int
		golds  bool
	}
	var list []medal
	for _, rec := range medals {
		d := Domain(strings.TrimPrefix(rec.GetString("award"), seasonDomainPrefix))
		dc, _ := criteria.domain(d)
		list = append(list, medal{string(d), rec.GetInt("tier"), metaInt(rec, "points"), slices.Index(Domains, d), dc.GoldQualifies})
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].tier != list[j].tier {
			return list[i].tier > list[j].tier
		}
		if list[i].points != list[j].points {
			return list[i].points > list[j].points
		}
		return list[i].order < list[j].order
	})
	for _, m := range list {
		if m.tier == int(TierGold) && m.golds {
			return m.domain, MetalGold
		}
	}
	for _, m := range list {
		if m.tier >= int(TierSilver) {
			return m.domain, MetalSilver
		}
	}
	if len(list) > 0 {
		return list[0].domain, MetalSilver
	}
	return string(DomainArchive), MetalSilver
}

// userRoles reads roles from the role tables and, during the transition, the
// legacy tags. The old "developer" tag meant the Musecat team.
func userRoles(app core.App, user *core.Record) map[string]bool {
	roles := map[string]bool{}
	for _, tag := range LegacyTags(user) {
		switch tag {
		case "developer", "moderator":
			roles[BadgeStaff] = true
		case "designer":
			roles[BadgeDesigner] = true
		case "arcade_owner":
			roles[BadgeArcadeOwner] = true
		}
	}
	var staff []string
	_ = app.DB().NewQuery("SELECT role FROM " + CollectionStaffRole + " WHERE user = {:user} AND (revoked_at = '' OR revoked_at IS NULL)").
		Bind(dbx.Params{"user": user.Id}).Column(&staff)
	for _, role := range staff {
		switch role {
		case "admin", "moderator":
			roles[BadgeStaff] = true
		case "designer":
			roles[BadgeDesigner] = true
		}
	}
	var developers int
	_ = app.DB().NewQuery("SELECT COUNT(*) FROM " + CollectionUserAward + " WHERE user = {:user} AND award = {:award} AND (revoked_at = '' OR revoked_at IS NULL)").
		Bind(dbx.Params{"user": user.Id, "award": AwardDeveloper}).Row(&developers)
	if developers > 0 {
		roles[BadgeDeveloper] = true
	}
	var owners int
	_ = app.DB().NewQuery("SELECT COUNT(*) FROM " + CollectionArcadeMember + " WHERE user = {:user} AND role = 'owner' AND (revoked_at = '' OR revoked_at IS NULL)").
		Bind(dbx.Params{"user": user.Id}).Row(&owners)
	if owners > 0 {
		roles[BadgeArcadeOwner] = true
	}
	return roles
}

// LegacyTags returns the user's normalized legacy tags.
func LegacyTags(user *core.Record) []string { return usertags.Normalized(user) }

// HasLegacyTag reports whether user carries any of tags.
func HasLegacyTag(user *core.Record, tags ...string) bool { return usertags.Has(user, tags...) }

// NamePicks returns the user's picks; ok is false when they never chose, so
// the badges are picked automatically.
func NamePicks(user *core.Record) (picks []string, ok bool) {
	raw := rawJSON(user, FieldNameBadgePicks)
	if raw == "" || raw == "null" {
		return nil, false
	}
	if err := json.Unmarshal([]byte(raw), &picks); err != nil {
		return nil, false
	}
	return picks, true
}

// ResolveNameBadges returns the badges shown next to user's nickname.
func ResolveNameBadges(candidates []NameBadge, picks []string, picked bool, now time.Time) []NameBadge {
	var out []NameBadge
	for _, b := range candidates {
		if b.Pinned {
			out = append(out, b)
			break // one pinned slot: staff before designer
		}
	}
	add := func(b NameBadge) {
		if len(out) >= MaxNameBadges || b.Pinned || !b.wearable(now) {
			return
		}
		for _, x := range out {
			if x.ID == b.ID || (b.supporter() && x.supporter()) {
				return
			}
		}
		out = append(out, b)
	}
	if picked {
		for _, id := range picks {
			for _, b := range candidates {
				if b.ID == id {
					add(b)
				}
			}
		}
		return clean(out)
	}
	// The primary country first, as the flag always sat next to the name.
	for _, b := range candidates {
		if b.Kind == BadgeCountry {
			add(b)
			break
		}
	}
	if b, ok := autoSupporterBadge(candidates, now); ok {
		add(b)
	}
	for _, b := range candidates {
		if b.Kind == BadgeDeveloper || b.Kind == BadgeArcadeOwner {
			add(b)
		}
	}
	return clean(out)
}

// autoSupporterBadge picks the supporter badge shown by default: veteran, then
// a season trophy with live perks, then founding.
func autoSupporterBadge(candidates []NameBadge, now time.Time) (NameBadge, bool) {
	var founding, liveTrophy *NameBadge
	for i := range candidates {
		b := &candidates[i]
		switch b.Kind {
		case BadgeVeteran:
			return *b, true
		case BadgeFounding:
			founding = b
		case BadgeSeasonSup:
			if b.wearable(now) && (liveTrophy == nil || b.Season > liveTrophy.Season) {
				liveTrophy = b
			}
		}
	}
	for _, b := range []*NameBadge{liveTrophy, founding} {
		if b != nil {
			return *b, true
		}
	}
	return NameBadge{}, false
}

func clean(list []NameBadge) []NameBadge {
	if list == nil {
		return []NameBadge{}
	}
	return list
}

// ValidatePicks checks picks against the user's badges.
func ValidatePicks(candidates []NameBadge, picks []string) error {
	pinned := 0
	for _, b := range candidates {
		if b.Pinned {
			pinned = 1
			break
		}
	}
	if len(picks) > MaxNameBadges-pinned {
		return ErrTooManyNameBadges
	}
	supporter := false
	for i, id := range picks {
		if slices.Contains(picks[:i], id) {
			return ErrUnknownNameBadge
		}
		found := false
		for _, b := range candidates {
			if b.ID == id && !b.Pinned && b.nicknameKind() {
				if b.supporter() {
					if supporter {
						return ErrTooManyNameBadges
					}
					supporter = true
				}
				found = true
				break
			}
		}
		if !found {
			return ErrUnknownNameBadge
		}
	}
	return nil
}

// RefreshNameBadges recomputes and stores user's name badges. Before launch
// it stores an empty list, so clients keep drawing the legacy tag badge.
func RefreshNameBadges(app core.App, userID string, now time.Time) error {
	user, err := app.FindRecordById("user", userID)
	if err != nil {
		return err
	}
	return refreshRecord(app, user, now, true)
}

func refreshRecord(app core.App, user *core.Record, now time.Time, save bool) error {
	if user.Collection().Fields.GetByName(FieldNameBadges) == nil {
		return nil
	}
	badges := []NameBadge{}
	if Open() && !user.GetBool("withdrawn") {
		candidates, err := candidateBadges(app, user, now)
		if err != nil {
			return err
		}
		picks, picked := NamePicks(user)
		badges = ResolveNameBadges(candidates, picks, picked, now)
	}
	next, _ := json.Marshal(badges)
	if string(next) == rawJSON(user, FieldNameBadges) {
		return nil
	}
	user.Set(FieldNameBadges, badges)
	if !save {
		return nil
	}
	return app.SaveNoValidate(user)
}

// rawJSON returns a JSON field's stored text.
func rawJSON(rec *core.Record, field string) string {
	switch v := rec.Get(field).(type) {
	case types.JSONRaw:
		return strings.TrimSpace(string(v))
	case string:
		return strings.TrimSpace(v)
	case nil:
		return ""
	default:
		raw, _ := json.Marshal(v)
		return string(raw)
	}
}

// RefreshAllNameBadges recomputes every user who has a role, an award or a
// profile country, and anyone with stored badges that may need clearing.
func RefreshAllNameBadges(app core.App, now time.Time) (int, error) {
	col, err := app.FindCollectionByNameOrId("user")
	if err != nil || col.Fields.GetByName(FieldNameBadges) == nil {
		return 0, err
	}
	var ids []string
	q := "SELECT id FROM user WHERE (tags != '' AND tags != '[]' AND tags IS NOT NULL) OR (" + FieldNameBadges + " != '' AND " + FieldNameBadges + " != '[]' AND " + FieldNameBadges + " IS NOT NULL)"
	if _, err := app.FindCollectionByNameOrId(CollectionUserAward); err == nil {
		q += " OR id IN (SELECT user FROM " + CollectionUserAward + ") OR id IN (SELECT user FROM " + CollectionStaffRole + ") OR id IN (SELECT user FROM " + CollectionArcadeMember + ")"
	}
	if info, err := app.FindCollectionByNameOrId("user_info"); err == nil && info.Fields.GetByName("countries") != nil && info.Fields.GetByName("country_mode") != nil && info.Fields.GetByName("auto_primary_country") != nil {
		q += " OR id IN (SELECT id FROM user_info WHERE COALESCE(country_mode, '') != 'off' AND ((countries != '' AND countries != '[]' AND countries IS NOT NULL) OR COALESCE(auto_primary_country, '') != ''))"
	}
	if err := app.DB().NewQuery(q).Column(&ids); err != nil {
		return 0, err
	}
	failed := 0
	for _, id := range ids {
		if err := RefreshNameBadges(app, id, now); err != nil {
			failed++
		}
	}
	if failed > 0 {
		return len(ids) - failed, errors.New("some name badges failed to refresh")
	}
	return len(ids), nil
}

// NameBadgeState is what the badge editor needs.
type NameBadgeState struct {
	Candidates []NameBadge `json:"candidates"`
	Picks      []string    `json:"picks"`
	Auto       bool        `json:"auto"`
	Current    []NameBadge `json:"current"`
	Max        int         `json:"max"`
	// Open tells clients to edit countries here rather than separately.
	Open bool `json:"open"`
}

// LoadNameBadgeState returns user's badges, picks and current list.
func LoadNameBadgeState(app core.App, user *core.Record, now time.Time) (NameBadgeState, error) {
	state := NameBadgeState{Candidates: []NameBadge{}, Picks: []string{}, Current: []NameBadge{}, Max: MaxNameBadges}
	if !Open() {
		return state, nil
	}
	candidates, err := candidateBadges(app, user, now)
	if err != nil {
		return state, err
	}
	picks, picked := NamePicks(user)
	state.Open = true
	state.Candidates = clean(candidates)
	state.Current = ResolveNameBadges(candidates, picks, picked, now)
	if picked {
		for _, b := range state.Current {
			if !b.Pinned {
				state.Picks = append(state.Picks, b.ID)
			}
		}
	}
	state.Auto = !picked
	return state, nil
}

// SaveNamePicks stores picks (nil switches back to automatic) and refreshes.
func SaveNamePicks(app core.App, user *core.Record, picks []string, now time.Time) error {
	candidates, err := candidateBadges(app, user, now)
	if err != nil {
		return err
	}
	if picks != nil {
		if err := ValidatePicks(candidates, picks); err != nil {
			return err
		}
		user.Set(FieldNameBadgePicks, picks)
	} else {
		user.Set(FieldNameBadgePicks, nil)
	}
	if err := refreshRecord(app, user, now, false); err != nil {
		return err
	}
	return app.SaveNoValidate(user)
}

// StoredNameBadges reads user.name_badges; never nil.
func StoredNameBadges(user *core.Record) []NameBadge {
	if user == nil {
		return []NameBadge{}
	}
	return ParseStoredNameBadges(rawJSON(user, FieldNameBadges))
}

// ParseStoredNameBadges parses the stored JSON (as selected by SQL); never nil.
func ParseStoredNameBadges(raw string) []NameBadge {
	var out []NameBadge
	if json.Unmarshal([]byte(raw), &out) != nil || out == nil {
		return []NameBadge{}
	}
	now := Now()
	supporter := false
	out = slices.DeleteFunc(out, func(b NameBadge) bool {
		if !b.nicknameKind() || !b.inSeasonWindow(now) || (supporter && b.supporter()) {
			return true
		}
		supporter = supporter || b.supporter()
		return false
	})
	if len(out) > MaxNameBadges {
		out = out[:MaxNameBadges]
	}
	return out
}

// NameBadgesSQL is the select expression for alias.name_badges, or an empty
// array when the field does not exist yet.
func NameBadgesSQL(app core.App, alias string) string {
	if col, err := app.FindCollectionByNameOrId("user"); err == nil && col.Fields.GetByName(FieldNameBadges) != nil {
		return "COALESCE(" + alias + "." + FieldNameBadges + ", '[]')"
	}
	return "'[]'"
}

// BadgeCount is how many badges a user has earned (unrevoked awards with
// artwork), as the profile collection counts them. Zero while closed.
func BadgeCount(app core.App, userID string, now time.Time) int {
	if !Open() {
		return 0
	}
	recs, err := listAwards(app, userID, false)
	if err != nil {
		return 0
	}
	n := 0
	for _, v := range awardViews(recs) {
		if v.Badge != nil {
			n++
		}
	}
	return n
}
