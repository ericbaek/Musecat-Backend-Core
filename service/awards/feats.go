package awards

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/types"

	"github.com/ericbaek/musecat-backend-core/service/xp"
)

// Feats are permanent fun badges for how people play, apart from the season
// race: they never count toward supporter status. A feat with three steps is
// bronze, silver and gold; one with a single step is earned once. Hidden
// feats keep their condition secret: the catalog sends neither their steps
// nor their progress, and clients show them only once earned. Visit feats
// read verified visits, so none can be claimed without being there.
//
// Steps were set on 2026-12-12 from a read-only count of the production
// ledger so that bronze is common, silver uncommon and gold rare or not yet
// reached.
type Feat struct {
	Key    string
	Hidden bool
	Steps  []int
	value  func(c *featContext) int
}

const featPrefix = "feat_"

// FeatPoster is earned by opening an arcade page from a poster QR code.
const FeatPoster = featPrefix + "poster"

// BadgeFeat is the name badge kind of a feat; its domain is the feat name.
const BadgeFeat = "feat"

func single(check func(c *featContext) bool) func(c *featContext) int {
	return func(c *featContext) int {
		if check(c) {
			return 1
		}
		return 0
	}
}

var once = []int{1}

// Feats lists every feat in display order: public ones first.
var Feats = []Feat{
	// First steps: one each, so a newcomer's first contribution is celebrated.
	{Key: featPrefix + "first_record", Steps: once, value: single(func(c *featContext) bool { return c.ledger("xp:arcade-edit:%") > 0 })},
	{Key: featPrefix + "first_pioneer", Steps: once, value: single(func(c *featContext) bool { return c.ledger("xp:arcade-public:%") > 0 })},
	{Key: featPrefix + "first_report", Steps: once, value: single(func(c *featContext) bool { return c.ledger("xp:flag:%") > 0 })},
	{Key: featPrefix + "first_mission", Steps: once, value: single(func(c *featContext) bool { return c.ledger("xp:campaign:%") > 0 })},
	{Key: featPrefix + "first_post", Steps: once, value: single(func(c *featContext) bool { return c.ledger("xp:community:post:%") > 0 })},
	{Key: featPrefix + "first_week", Steps: once, value: single((*featContext).firstWeek)},
	// Issued by ClaimPoster when a signed-in user opens an arcade from a
	// poster QR; there is nothing in the ledger to evaluate.
	{Key: FeatPoster, Steps: once, value: func(*featContext) int { return 0 }},
	{Key: featPrefix + "night_owl", Steps: once, value: single((*featContext).nightOwl)},
	{Key: featPrefix + "regular", Steps: []int{20, 50, 100}, value: (*featContext).regularDays},
	{Key: featPrefix + "border", Steps: []int{2, 3, 5}, value: (*featContext).countries},
	{Key: featPrefix + "triple", Steps: []int{3, 5, 7}, value: (*featContext).arcadesInADay},
	{Key: featPrefix + "nationwide", Steps: []int{3, 6, 10}, value: (*featContext).regions},
	{Key: featPrefix + "neighborhood", Steps: []int{1, 3, 5}, value: (*featContext).completedDistricts},
	{Key: featPrefix + "expedition", Steps: []int{200, 500, 1000}, value: (*featContext).farthestKm},
	{Key: featPrefix + "collector", Steps: []int{20, 30, 40}, value: (*featContext).seriesSeen},
	{Key: featPrefix + "first_shutter", Steps: []int{1, 10, 30}, value: (*featContext).firstPhotos},
	{Key: featPrefix + "detective", Steps: []int{3, 10, 30}, value: (*featContext).confirmations},
	{Key: featPrefix + "perfect_attendance", Steps: once, value: single((*featContext).yearStreak)},
	{Key: featPrefix + "countdown", Hidden: true, Steps: once, value: single((*featContext).countdown)},
	{Key: featPrefix + "first_step", Hidden: true, Steps: []int{1, 10, 30}, value: (*featContext).firstVisits},
	{Key: featPrefix + "last_witness", Hidden: true, Steps: once, value: single((*featContext).lastWitness)},
	{Key: featPrefix + "week_seven", Hidden: true, Steps: once, value: single((*featContext).weekOfSeven)},
	{Key: featPrefix + "half_globe", Hidden: true, Steps: once, value: single((*featContext).halfGlobe)},
	{Key: featPrefix + "opening", Hidden: true, Steps: once, value: single((*featContext).openingWeek)},
	{Key: featPrefix + "xmas", Hidden: true, Steps: once, value: single((*featContext).christmas)},
	{Key: featPrefix + "friday13", Hidden: true, Steps: once, value: single((*featContext).fridayThe13th)},
	{Key: featPrefix + "leap", Hidden: true, Steps: once, value: single((*featContext).leapDay)},
	{Key: featPrefix + "april_fools", Hidden: true, Steps: once, value: single((*featContext).aprilFoolsEdit)},
	{Key: featPrefix + "jackpot", Hidden: true, Steps: once, value: single((*featContext).jackpot)},
	{Key: featPrefix + "yeppi_spirit", Hidden: true, Steps: once, value: single((*featContext).yeppiSpirit)},
	{Key: featPrefix + "sdvx_knob", Hidden: true, Steps: once, value: single(func(c *featContext) bool { return c.breakdownOn("sound voltex") })},
	{Key: featPrefix + "maimai_washer", Hidden: true, Steps: once, value: single(func(c *featContext) bool { return c.breakdownOn("maimai") })},
	{Key: featPrefix + "taiko_drum", Hidden: true, Steps: once, value: single(func(c *featContext) bool { return c.breakdownOn("taiko") })},
	{Key: featPrefix + "piu_panel", Hidden: true, Steps: once, value: single(func(c *featContext) bool { return c.breakdownOn("pump it up") })},
	{Key: featPrefix + "ez2_turntable", Hidden: true, Steps: once, value: single(func(c *featContext) bool { return c.breakdownOn("ez2") })},
	{Key: featPrefix + "chunithm_air", Hidden: true, Steps: once, value: single(func(c *featContext) bool { return c.breakdownOn("chunithm") })},
	{Key: featPrefix + "iidx_keys", Hidden: true, Steps: once, value: single(func(c *featContext) bool { return c.breakdownOn("beatmania iidx") })},
}

// Feat conditions that are not steps.
const (
	featNightFrom, featNightTo = 0, 4 // local hours [from, to)
	featWitnessWindow          = 30 * 24 * time.Hour
	featOpeningWindow          = 7 * 24 * time.Hour
	featDistrictMin            = 3 // arcades a district needs to count
	featStreakDays             = 100
	featHalfGlobeKm            = 20000
	featJackpotLevel           = 77
	featFirstWeekWindow        = 7 * 24 * time.Hour
	featFirstWeekKinds         = 3 // different first steps within the window
)

// featFirstSteps are the activities first_week counts, by ledger kind.
var featFirstSteps = []string{
	"xp:arcade-edit:%", "xp:arcade-public:%", "xp:arcade-photo%", "xp:flag:%",
	"xp:campaign:%", "xp:arcade-visit:%", "xp:community:post:%",
}

// TierFor is the tier value reaches.
func (f Feat) TierFor(value int) Tier {
	tier := TierNone
	for i, step := range f.Steps {
		if value >= step {
			tier = Tier(i + 1)
		}
	}
	return tier
}

// Tiered reports whether the feat has bronze, silver and gold.
func (f Feat) Tiered() bool { return len(f.Steps) > 1 }

// MarshalJSON keeps a hidden feat's steps out of the catalog.
func (f Feat) MarshalJSON() ([]byte, error) {
	out := map[string]any{"key": f.Key, "hidden": f.Hidden}
	if !f.Hidden {
		out["steps"] = f.Steps
	}
	return json.Marshal(out)
}

func featByKey(key string) (Feat, bool) {
	for _, f := range Feats {
		if f.Key == key {
			return f, true
		}
	}
	return Feat{}, false
}

// featVisit is one verified visit with what the feats need of its arcade.
type featVisit struct {
	arcade, day               string
	at, local                 time.Time
	country, region, district string
	lat, lon                  float64
	located, publicAndOpen    bool
}

// featContext loads one user's data once per evaluation.
type featContext struct {
	app    core.App
	userID string
	sum    *Summary
	visits []featVisit
	loaded bool

	series       []string
	seriesLoaded bool
}

func (c *featContext) all() []featVisit {
	if c.loaded {
		return c.visits
	}
	c.loaded = true
	var rows []struct {
		Arcade    string `db:"arcade"`
		Day       string `db:"visit_day"`
		VisitedAt string `db:"visited_at"`
		Timezone  string `db:"timezone"`
		Country   string `db:"country"`
		Region    string `db:"admin1"`
		District  string `db:"admin2"`
		Closed    bool   `db:"closed"`
		Public    bool   `db:"public"`
		Location  string `db:"location"`
	}
	c.logErr(c.app.DB().NewQuery(`SELECT v.arcade, v.visit_day, v.visited_at, a.timezone, a.country, a.admin1, a.admin2, a.closed, a.public, COALESCE(b.location, '') AS location
		FROM arcade_visit v JOIN arcade a ON a.id = v.arcade LEFT JOIN arcade_basic b ON b.id = a.basic
		WHERE v.user = {:user} ORDER BY v.visited_at`).
		Bind(dbx.Params{"user": c.userID}).All(&rows))
	for _, r := range rows {
		at, err := types.ParseDateTime(r.VisitedAt)
		if err != nil || at.IsZero() {
			continue
		}
		v := featVisit{
			arcade: r.Arcade, day: r.Day, at: at.Time(), local: at.Time().In(featLocation(r.Timezone)),
			country: r.Country, region: r.Region, district: r.District,
			publicAndOpen: r.Public && !r.Closed,
		}
		var loc struct {
			Lat *float64 `json:"lat"`
			Lon *float64 `json:"lon"`
		}
		if json.Unmarshal([]byte(r.Location), &loc) == nil && loc.Lat != nil && loc.Lon != nil {
			v.lat, v.lon, v.located = *loc.Lat, *loc.Lon, true
		}
		c.visits = append(c.visits, v)
	}
	return c.visits
}

func (c *featContext) anyLocal(match func(t time.Time) bool) bool {
	for _, v := range c.all() {
		if match(v.local) {
			return true
		}
	}
	return false
}

// logErr reports a failed feat query: a feat that silently never fires is
// worse than a log line.
func (c *featContext) logErr(err error) {
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		c.app.Logger().Warn("feat query failed", slog.String("user", c.userID), slog.String("error", err.Error()))
	}
}

func (c *featContext) count(query string) int {
	var n int
	c.logErr(c.app.DB().NewQuery(query).Bind(dbx.Params{"user": c.userID}).Row(&n))
	return n
}

func (c *featContext) nightOwl() bool {
	return c.anyLocal(func(t time.Time) bool { return t.Hour() >= featNightFrom && t.Hour() < featNightTo })
}

// countdown: at an arcade as the year turns, 23:00 to 01:00 local.
func (c *featContext) countdown() bool {
	return c.anyLocal(func(t time.Time) bool {
		return (t.Month() == time.December && t.Day() == 31 && t.Hour() == 23) ||
			(t.Month() == time.January && t.Day() == 1 && t.Hour() == 0)
	})
}

func (c *featContext) christmas() bool {
	return c.anyLocal(func(t time.Time) bool { return t.Month() == time.December && (t.Day() == 24 || t.Day() == 25) })
}

func (c *featContext) fridayThe13th() bool {
	return c.anyLocal(func(t time.Time) bool { return t.Day() == 13 && t.Weekday() == time.Friday })
}

func (c *featContext) leapDay() bool {
	return c.anyLocal(func(t time.Time) bool { return t.Month() == time.February && t.Day() == 29 })
}

// regularDays: the most days spent at one arcade.
func (c *featContext) regularDays() int {
	days := map[string]map[string]bool{}
	best := 0
	for _, v := range c.all() {
		if days[v.arcade] == nil {
			days[v.arcade] = map[string]bool{}
		}
		days[v.arcade][v.day] = true
		best = max(best, len(days[v.arcade]))
	}
	return best
}

func (c *featContext) distinct(key func(v featVisit) string) int {
	seen := map[string]bool{}
	for _, v := range c.all() {
		if k := key(v); k != "" {
			seen[k] = true
		}
	}
	return len(seen)
}

func (c *featContext) countries() int {
	return c.distinct(func(v featVisit) string { return v.country })
}

func (c *featContext) regions() int {
	return c.distinct(func(v featVisit) string { return v.region })
}

// arcadesInADay: the most arcades checked in on one day.
func (c *featContext) arcadesInADay() int {
	perDay := map[string]map[string]bool{}
	best := 0
	for _, v := range c.all() {
		if perDay[v.day] == nil {
			perDay[v.day] = map[string]bool{}
		}
		perDay[v.day][v.arcade] = true
		best = max(best, len(perDay[v.day]))
	}
	return best
}

// completedDistricts: districts of at least three open arcades where the
// user has visited every one.
func (c *featContext) completedDistricts() int {
	mine := map[string]map[string]bool{}
	for _, v := range c.all() {
		if v.district == "" || !v.publicAndOpen {
			continue
		}
		if mine[v.district] == nil {
			mine[v.district] = map[string]bool{}
		}
		mine[v.district][v.arcade] = true
	}
	if len(mine) == 0 {
		return 0
	}
	districts := make([]any, 0, len(mine))
	for d := range mine {
		districts = append(districts, d)
	}
	var sizes []struct {
		District string `db:"admin2"`
		N        int    `db:"n"`
	}
	c.logErr(c.app.DB().Select("admin2", "COUNT(*) AS n").From("arcade").
		Where(dbx.In("admin2", districts...)).AndWhere(dbx.NewExp("public = 1 AND closed = 0")).
		GroupBy("admin2").All(&sizes))
	done := 0
	for _, s := range sizes {
		if s.N >= featDistrictMin && len(mine[s.District]) >= s.N {
			done++
		}
	}
	return done
}

// farthestKm: the farthest visited arcade from the one visited on most days.
func (c *featContext) farthestKm() int {
	days := map[string]map[string]bool{}
	where := map[string]featVisit{}
	for _, v := range c.all() {
		if days[v.arcade] == nil {
			days[v.arcade] = map[string]bool{}
		}
		days[v.arcade][v.day] = true
		where[v.arcade] = v
	}
	arcades := make([]string, 0, len(days))
	for a := range days {
		arcades = append(arcades, a)
	}
	sort.Strings(arcades)
	home := ""
	for _, a := range arcades {
		if home == "" || len(days[a]) > len(days[home]) {
			home = a
		}
	}
	h, ok := where[home]
	if !ok || !h.located {
		return 0
	}
	best := 0.0
	for _, v := range where {
		if v.located {
			best = math.Max(best, haversineKm(h, v))
		}
	}
	return int(best)
}

// halfGlobe: 20,000 km summed between consecutive visits, arcade to arcade.
func (c *featContext) halfGlobe() bool {
	var prev *featVisit
	total := 0.0
	for _, v := range c.all() {
		if !v.located {
			continue
		}
		if prev != nil {
			total += haversineKm(*prev, v)
		}
		p := v
		prev = &p
	}
	return total >= featHalfGlobeKm
}

func haversineKm(a, b featVisit) float64 {
	const r = 6371.0
	la1, la2 := a.lat*math.Pi/180, b.lat*math.Pi/180
	dLat, dLon := la2-la1, (b.lon-a.lon)*math.Pi/180
	h := math.Sin(dLat/2)*math.Sin(dLat/2) + math.Cos(la1)*math.Cos(la2)*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * r * math.Asin(math.Sqrt(h))
}

// weekOfSeven: seven days in a row with visits, seven arcades among them.
func (c *featContext) weekOfSeven() bool {
	perDay := map[string]map[string]bool{}
	for _, v := range c.all() {
		key := v.day[:min(10, len(v.day))]
		if perDay[key] == nil {
			perDay[key] = map[string]bool{}
		}
		perDay[key][v.arcade] = true
	}
	var days []time.Time
	for d := range perDay {
		if t, err := time.Parse("2006-01-02", d); err == nil {
			days = append(days, t)
		}
	}
	sort.Slice(days, func(i, j int) bool { return days[i].Before(days[j]) })
	for i := 0; i+6 < len(days); i++ {
		if days[i+6].Sub(days[i]) != 6*24*time.Hour {
			continue
		}
		arcades := map[string]bool{}
		for j := i; j <= i+6; j++ {
			for a := range perDay[days[j].Format("2006-01-02")] {
				arcades[a] = true
			}
		}
		if len(arcades) >= 7 {
			return true
		}
	}
	return false
}

// seriesSeen: distinct game series in the current line-ups of visited arcades.
func (c *featContext) seriesSeen() int {
	return c.count(`SELECT COUNT(DISTINCT g.series) FROM arcade a
		JOIN arcade_game_history h ON h.batch = a.game_v2
		JOIN arcade_game_id g ON g.id = h.entry
		WHERE a.id IN (SELECT DISTINCT arcade FROM arcade_visit WHERE user = {:user}) AND g.series != ''`)
}

// ledger counts the user's XP grants of a kind pattern. A capped or reversed
// action leaves no positive row, so only real contributions count.
func (c *featContext) ledger(pattern string) int {
	var n int
	c.logErr(c.app.DB().NewQuery(`SELECT COUNT(*) FROM ` + xp.CollectionUserLevelLog + ` WHERE user = {:user} AND kind LIKE {:kind} AND diff_exp > 0`).
		Bind(dbx.Params{"user": c.userID, "kind": pattern}).Row(&n))
	return n
}

// firstWeek: three different first steps within seven days of signing up.
func (c *featContext) firstWeek() bool {
	user, err := c.app.FindRecordById("user", c.userID)
	if err != nil {
		c.logErr(err)
		return false
	}
	joined := user.GetDateTime("created")
	if joined.IsZero() {
		return false
	}
	from, until := ledgerTime(joined.Time()), ledgerTime(joined.Time().Add(featFirstWeekWindow))
	kinds := 0
	for _, pattern := range featFirstSteps {
		var n int
		c.logErr(c.app.DB().NewQuery(`SELECT COUNT(*) FROM ` + xp.CollectionUserLevelLog + ` WHERE user = {:user} AND kind LIKE {:kind} AND diff_exp > 0 AND created >= {:from} AND created < {:until}`).
			Bind(dbx.Params{"user": c.userID, "kind": pattern, "from": from, "until": until}).Row(&n))
		if n > 0 {
			kinds++
		}
	}
	return kinds >= featFirstWeekKinds
}

// firstVisits: arcades where the user was the first verified visitor.
func (c *featContext) firstVisits() int {
	return c.count(`SELECT COUNT(DISTINCT v.arcade) FROM arcade_visit v WHERE v.user = {:user}
		AND v.visited_at = (SELECT MIN(visited_at) FROM arcade_visit WHERE arcade = v.arcade)`)
}

// firstPhotos: arcades whose first photo the user took.
func (c *featContext) firstPhotos() int {
	return c.count(`SELECT COUNT(DISTINCT p.arcade) FROM arcade_photo p WHERE p.createdBy = {:user}
		AND p.created = (SELECT MIN(created) FROM arcade_photo WHERE arcade = p.arcade)`)
}

// confirmations: other people confirming the user's breakdown reports.
func (c *featContext) confirmations() int {
	return c.count(`SELECT COUNT(*) FROM arcade_flag f JOIN arcade_flag_reaction r ON r.flag = f.id
		WHERE f.createdBy = {:user} AND r.reaction = 'issue_persist' AND r.createdBy != f.createdBy`)
}

// lastWitness: among the last visitors of an arcade that has since closed,
// within 30 days of its final verified visit.
func (c *featContext) lastWitness() bool {
	var rows []struct {
		Mine string `db:"mine"`
		Last string `db:"last"`
	}
	c.logErr(c.app.DB().NewQuery(`SELECT MAX(v.visited_at) AS mine, (SELECT MAX(visited_at) FROM arcade_visit WHERE arcade = v.arcade) AS last
		FROM arcade_visit v JOIN arcade a ON a.id = v.arcade WHERE v.user = {:user} AND a.closed = 1 GROUP BY v.arcade`).
		Bind(dbx.Params{"user": c.userID}).All(&rows))
	for _, r := range rows {
		mine, err1 := types.ParseDateTime(r.Mine)
		last, err2 := types.ParseDateTime(r.Last)
		if err1 == nil && err2 == nil && !mine.IsZero() && last.Time().Sub(mine.Time()) <= featWitnessWindow {
			return true
		}
	}
	return false
}

// openingWeek: a visit within seven days of the arcade going public.
func (c *featContext) openingWeek() bool {
	opened := map[string]time.Time{}
	for _, v := range c.all() {
		opened[v.arcade] = time.Time{}
	}
	if len(opened) == 0 {
		return false
	}
	kinds := make([]any, 0, len(opened))
	for a := range opened {
		kinds = append(kinds, "xp:arcade-public:"+a)
	}
	var rows []struct {
		Kind    string `db:"kind"`
		Created string `db:"created"`
	}
	c.logErr(c.app.DB().Select("kind", "MIN(created) AS created").From(xp.CollectionUserLevelLog).
		Where(dbx.In("kind", kinds...)).GroupBy("kind").All(&rows))
	for _, r := range rows {
		if t, err := types.ParseDateTime(r.Created); err == nil {
			opened[strings.TrimPrefix(r.Kind, "xp:arcade-public:")] = t.Time()
		}
	}
	for _, v := range c.all() {
		if at := opened[v.arcade]; !at.IsZero() && !v.at.Before(at) && v.at.Sub(at) <= featOpeningWindow {
			return true
		}
	}
	return false
}

// aprilFoolsEdit: an arcade edit that earned XP on April 1, Korea time.
func (c *featContext) aprilFoolsEdit() bool {
	var created []string
	c.logErr(c.app.DB().NewQuery(`SELECT created FROM ` + xp.CollectionUserLevelLog + ` WHERE user = {:user} AND kind LIKE 'xp:arcade-edit:%' AND diff_exp > 0`).
		Bind(dbx.Params{"user": c.userID}).Column(&created))
	for _, s := range created {
		if t, err := types.ParseDateTime(s); err == nil {
			k := t.Time().In(featDefault)
			if k.Month() == time.April && k.Day() == 1 {
				return true
			}
		}
	}
	return false
}

// breakdownOn: the user reported a breakdown of a cabinet in one game family,
// or confirmed or disputed someone's report of one ("wrong" does not count).
// A family is an English series-name prefix, so every version counts: "maimai"
// covers maimai DX, "chunithm" CHUNITHM NEW, "ez2" both EZ2AC and EZ2DJ. Names
// are the same in every environment, unlike ids.
func (c *featContext) breakdownOn(family string) bool {
	for _, name := range c.reportedSeries() {
		if strings.HasPrefix(name, family) {
			return true
		}
	}
	return false
}

// reportedSeries lists, once per evaluation, the lower-cased English names of
// the series the user reported or reacted to, starting from the user's own
// rows so the createdBy indexes apply.
func (c *featContext) reportedSeries() []string {
	if c.seriesLoaded {
		return c.series
	}
	c.seriesLoaded = true
	c.logErr(c.app.DB().NewQuery(`SELECT DISTINCT LOWER(TRIM(s.en)) FROM (
			SELECT game_id FROM arcade_flag WHERE createdBy = {:user}
			UNION SELECT f.game_id FROM arcade_flag_reaction r JOIN arcade_flag f ON f.id = r.flag
				WHERE r.createdBy = {:user} AND r.reaction != 'wrong'
		) x
		JOIN arcade_game_id g ON g.id = x.game_id
		JOIN game_series s ON s.id = g.series`).
		Bind(dbx.Params{"user": c.userID}).Column(&c.series))
	return c.series
}

func (c *featContext) yearStreak() bool {
	return c.sum != nil && c.sum.Lifetime["attendance_streak"] >= featStreakDays
}

func (c *featContext) yeppiSpirit() bool {
	return c.sum != nil && c.sum.yeppiVisit
}

func (c *featContext) jackpot() bool {
	return c.sum != nil && xp.LevelFromExp(c.sum.Exp) >= featJackpotLevel
}

var (
	featZones   sync.Map
	featDefault = time.FixedZone("KST", 9*60*60)
)

// featLocation resolves an arcade's IANA zone; Korea when unknown.
func featLocation(name string) *time.Location {
	name = strings.TrimSpace(name)
	if name == "" {
		return featDefault
	}
	if loc, ok := featZones.Load(name); ok {
		return loc.(*time.Location)
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		loc = featDefault
	}
	featZones.Store(name, loc)
	return loc
}

// evaluateFeats issues or raises feats. Feats already at their top step are
// skipped before any check runs.
func evaluateFeats(app core.App, userID string, sum *Summary, record func(award string, tier Tier, value int)) error {
	ctx := &featContext{app: app, userID: userID, sum: sum}
	for _, f := range Feats {
		existing, err := findAward(app, userID, f.Key, "")
		if err != nil {
			return err
		}
		if existing != nil && Tier(existing.GetInt("tier")) >= Tier(len(f.Steps)) {
			continue
		}
		value := f.value(ctx)
		if tier := f.TierFor(value); tier > TierNone {
			record(f.Key, tier, value)
		}
	}
	return nil
}

// FeatValues is the owner's progress on public tiered feats.
func FeatValues(app core.App, userID string, sum *Summary) map[string]int {
	ctx := &featContext{app: app, userID: userID, sum: sum}
	out := map[string]int{}
	for _, f := range Feats {
		if !f.Hidden && f.Tiered() {
			out[f.Key] = f.value(ctx)
		}
	}
	return out
}
