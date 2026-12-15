// Package recap builds a user's year-end recap ("연말정산") from records that
// already exist: attendance and XP ledger, passport visits, contributions,
// community activity and awards. Nothing here writes user data except the
// owner's opt-in share link.
package recap

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"

	userhandler "github.com/ericbaek/musecat-backend-core/handlers/user"
	"github.com/ericbaek/musecat-backend-core/service/awards"
	"github.com/ericbaek/musecat-backend-core/service/xp"
)

// Years that have a recap. The year runs on Korea time.
var (
	Years    = map[int]bool{2026: true}
	location = time.FixedZone("KST", 9*60*60)
	// The owner's recap opens and closes on these days; share links open
	// with it and stay viewable afterwards.
	opensAt  = time.Date(2026, 12, 15, 0, 0, 0, 0, location)
	closesAt = time.Date(2027, 2, 1, 0, 0, 0, 0, location)
	// Now is the clock the window reads; tests move it.
	Now = time.Now
)

// preview opens the recap early on local and dev servers only.
func preview() bool { return os.Getenv("MUSECAT_RECAP_PREVIEW") == "1" }

// Open reports whether the owner's recap can be read or shared now.
func Open() bool {
	now := Now()
	return preview() || (!now.Before(opensAt) && now.Before(closesAt))
}

// SharesOpen reports whether share links can be viewed now.
func SharesOpen() bool { return preview() || !Now().Before(opensAt) }

// DataSince is when each source started recording, so screens can say
// "visits since July" instead of implying a full year.
var DataSince = map[string]string{
	"xp":        "2026-06-30",
	"visits":    "2026-07-15",
	"views":     "2026-09-30",
	"community": "2026-10-21",
}

// Domains in display order; the top one names the user's type.
var Domains = []string{"explorer", "archive", "pioneer", "catalog", "photo", "maintenance", "community"}

type Attendance struct {
	Days          int      `json:"days"`
	LongestStreak int      `json:"longest_streak"`
	Dates         []string `json:"dates"`
}

type Level struct {
	From       int     `json:"from"`
	To         int     `json:"to"`
	ExpGained  int     `json:"exp_gained"`
	TopPercent float64 `json:"top_percent"`
}

type Place struct {
	Arcade   string `json:"arcade"`
	Name     string `json:"name"`
	Count    int    `json:"count,omitempty"`
	Day      string `json:"day,omitempty"`
	PhotoURL string `json:"photo_url,omitempty"`
}

type City struct {
	ID    string            `json:"id"`
	Name  string            `json:"name"`
	Names map[string]string `json:"names,omitempty"`
	Count int               `json:"count"`
	Lat   float64           `json:"lat,omitempty"`
	Lon   float64           `json:"lon,omitempty"`
}

type RoutePoint struct {
	Arcade string  `json:"arcade"`
	Name   string  `json:"name"`
	Day    string  `json:"day"`
	Lat    float64 `json:"lat"`
	Lon    float64 `json:"lon"`
}

type Busiest struct {
	Day     string `json:"day"`
	Arcades int    `json:"arcades"`
}

type Visits struct {
	Count     int          `json:"count"`
	Arcades   int          `json:"arcades"`
	Cities    int          `json:"cities"`
	Countries int          `json:"countries"`
	Top       *Place       `json:"top"`
	First     *Place       `json:"first"`
	Busiest   *Busiest     `json:"busiest"`
	CityList  []City       `json:"city_list"`
	Route     []RoutePoint `json:"route"`
}

type Contributions struct {
	Edits         int `json:"edits"`
	EditedArcades int `json:"edited_arcades"`
	GameEdits     int `json:"game_edits"`
	Photos        int `json:"photos"`
	Flags         int `json:"flags"`
	Reactions     int `json:"reactions"`
	Views         int `json:"views"`
	// OwnPhotos are the newest public photos this user uploaded this year.
	OwnPhotos []Photo `json:"own_photos"`
}

// Photo is one public photo atom; the file is served by /arcade/photo/file.
type Photo struct {
	Arcade string `json:"arcade" db:"arcade"`
	ID     string `json:"id" db:"id"`
}

type TopPost struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Likes int    `json:"likes"`
}

type Community struct {
	Posts    int      `json:"posts"`
	Comments int      `json:"comments"`
	Likes    int      `json:"likes"`
	TopPost  *TopPost `json:"top_post"`
}

type Badge struct {
	Award    string            `json:"award"`
	Tier     int               `json:"tier"`
	EarnedAt time.Time         `json:"earned_at"`
	Hidden   bool              `json:"hidden"`
	Badge    *awards.NameBadge `json:"badge"`
}

type Service struct {
	NewUsers      int `json:"new_users"`
	ActiveUsers   int `json:"active_users"`
	PublicArcades int `json:"public_arcades"`
	Edits         int `json:"edits"`
	GameEdits     int `json:"game_edits"`
	Visits        int `json:"visits"`
	Photos        int `json:"photos"`
	Flags         int `json:"flags"`
}

type Share struct {
	ID        string `json:"id"`
	WithPlace bool   `json:"with_place"`
}

// Recap is the owner's full recap.
type Recap struct {
	Year               int               `json:"year"`
	Nickname           string            `json:"nickname"`
	Username           string            `json:"username"`
	Joined             string            `json:"joined"`
	Attendance         Attendance        `json:"attendance"`
	Level              Level             `json:"level"`
	Visits             Visits            `json:"visits"`
	Contributions      Contributions     `json:"contributions"`
	Community          Community         `json:"community"`
	Domains            map[string]int    `json:"domains"`
	Type               string            `json:"type"`
	Badges             []Badge           `json:"badges"`
	PassportVisibility string            `json:"passport_visibility"`
	Share              *Share            `json:"share"`
	Service            Service           `json:"service"`
	DataSince          map[string]string `json:"data_since"`
}

func yearRange(year int) (time.Time, time.Time) {
	start := time.Date(year, 1, 1, 0, 0, 0, 0, location)
	return start, start.AddDate(1, 0, 0)
}

// stored renders a time the way PocketBase stores dates, for string compares.
func stored(t time.Time) string { return t.UTC().Format("2006-01-02 15:04:05.000Z") }

func rangeParams(year int, extra dbx.Params) dbx.Params {
	start, end := yearRange(year)
	p := dbx.Params{"start": stored(start), "end": stored(end)}
	for k, v := range extra {
		p[k] = v
	}
	return p
}

func count(app core.App, sql string, params dbx.Params) (int, error) {
	var n int
	err := app.DB().NewQuery(sql).Bind(params).Row(&n)
	return n, err
}

// Load builds one user's recap for year.
func Load(app core.App, userID string, year int) (Recap, error) { return load(app, userID, year, true) }

// load skips what a share card never shows unless full: page views, own
// photos, community, service totals and the owner's share state.
func load(app core.App, userID string, year int, full bool) (Recap, error) {
	out := Recap{Year: year, Domains: map[string]int{}, Badges: []Badge{}, DataSince: DataSince}
	user, err := app.FindRecordById("user", userID)
	if err != nil {
		return out, err
	}
	out.Username = user.GetString("username")
	out.Joined = user.GetDateTime("created").Time().In(location).Format("2006-01-02")
	if info, err := app.FindRecordById("user_info", userID); err == nil {
		out.Nickname = info.GetString("nickname")
		out.PassportVisibility = userhandler.VisitVisibility(info.GetString("visit_visibility"))
	}
	if out.Nickname == "" {
		out.Nickname = out.Username
	}
	if err := loadLedger(app, userID, year, &out); err != nil {
		return out, fmt.Errorf("ledger: %w", err)
	}
	if err := loadVisits(app, userID, year, &out); err != nil {
		return out, fmt.Errorf("visits: %w", err)
	}
	if err := loadContributions(app, userID, year, &out, full); err != nil {
		return out, fmt.Errorf("contributions: %w", err)
	}
	if err := loadBadges(app, userID, year, &out); err != nil {
		return out, fmt.Errorf("badges: %w", err)
	}
	if !full {
		return out, nil
	}
	if err := loadCommunity(app, userID, year, &out); err != nil {
		return out, fmt.Errorf("community: %w", err)
	}
	svc, ranks, err := shared(app, year)
	if err != nil {
		return out, fmt.Errorf("service: %w", err)
	}
	out.Service = svc
	if out.Level.ExpGained > 0 && len(ranks) > 0 {
		above := sort.Search(len(ranks), func(i int) bool { return ranks[i] <= out.Level.ExpGained })
		out.Level.TopPercent = min(100, float64(int(float64(above+1)/float64(len(ranks))*1000+0.5))/10)
	}
	share, err := FindShare(app, userID, year)
	if err == nil && share != nil {
		out.Share = &Share{ID: share.Id, WithPlace: share.GetBool("with_place")}
	}
	return out, nil
}

type ledgerRow struct {
	Kind     string `db:"kind"`
	Diff     int    `db:"diff_exp"`
	Previous int    `db:"previous_exp"`
	New      int    `db:"new_exp"`
}

func loadLedger(app core.App, userID string, year int, out *Recap) error {
	var rows []ledgerRow
	err := app.DB().NewQuery("SELECT kind, diff_exp, previous_exp, new_exp FROM " + xp.CollectionUserLevelLog +
		" WHERE user = {:user} AND created >= {:start} AND created < {:end} ORDER BY created, id").
		Bind(rangeParams(year, dbx.Params{"user": userID})).All(&rows)
	if err != nil {
		return err
	}
	prefix := strings.TrimSuffix(xp.CheckInKind("x"), "x")
	days := map[string]bool{}
	for _, r := range rows {
		out.Level.ExpGained += r.Diff
		if d := string(awards.ClassifyKind(r.Kind)); d != "" {
			out.Domains[d] += r.Diff
		}
		if day, ok := strings.CutPrefix(r.Kind, prefix); ok && strings.HasPrefix(day, fmt.Sprint(year)) {
			days[day] = true
		}
	}
	out.Attendance.Dates = make([]string, 0, len(days))
	for d := range days {
		out.Attendance.Dates = append(out.Attendance.Dates, d)
	}
	sort.Strings(out.Attendance.Dates)
	out.Attendance.Days = len(out.Attendance.Dates)
	out.Attendance.LongestStreak = longestStreak(out.Attendance.Dates)

	// Levels as of the year's last ledger row, so later XP never leaks in.
	if len(rows) > 0 {
		out.Level.From = xp.LevelFromExp(rows[0].Previous)
		out.Level.To = xp.LevelFromExp(rows[len(rows)-1].New)
	}
	best := 0
	for _, d := range Domains {
		if out.Domains[d] > best {
			best, out.Type = out.Domains[d], d
		}
	}
	return nil
}

func longestStreak(sorted []string) int {
	best, run := 0, 0
	var prev time.Time
	for i, s := range sorted {
		day, err := time.Parse("2006-01-02", s)
		if err != nil {
			continue
		}
		if i > 0 && day.Sub(prev) == 24*time.Hour {
			run++
		} else {
			run = 1
		}
		best = max(best, run)
		prev = day
	}
	return best
}

func loadVisits(app core.App, userID string, year int, out *Recap) error {
	out.Visits = Visits{CityList: []City{}, Route: []RoutePoint{}}
	p, err := userhandler.LoadPassport(app, userID, fmt.Sprint(year))
	if err != nil {
		return err
	}
	v := &out.Visits
	v.Count, v.Arcades, v.Cities, v.Countries = p.TotalVisits, p.DistinctArcades, p.DistinctCities, p.DistinctCountries
	for _, c := range p.Cities {
		city := City{ID: c.ID, Name: c.Name, Names: c.Names, Count: c.ArcadeCount}
		if loc, ok := c.Location.(map[string]float64); ok {
			city.Lat, city.Lon = loc["lat"], loc["lon"]
		}
		v.CityList = append(v.CityList, city)
	}
	stamps := map[string]userhandler.PassportStamp{}
	for _, s := range p.Stamps {
		stamps[s.Arcade] = s
	}
	if len(p.TopArcades) > 0 {
		t := p.TopArcades[0]
		v.Top = &Place{Arcade: t.Arcade, Name: t.Name, Count: t.VisitCount, PhotoURL: t.PhotoURL}
	}
	perDay := map[string]map[string]bool{}
	for _, s := range p.VisitSequence {
		stamp := stamps[s.Arcade]
		if v.First == nil {
			v.First = &Place{Arcade: s.Arcade, Name: stamp.Name, Day: s.Day, PhotoURL: stamp.PhotoURL}
		}
		if perDay[s.Day] == nil {
			perDay[s.Day] = map[string]bool{}
		}
		perDay[s.Day][s.Arcade] = true
		if loc, ok := stamp.Location.(map[string]float64); ok {
			v.Route = append(v.Route, RoutePoint{Arcade: s.Arcade, Name: stamp.Name, Day: s.Day, Lat: loc["lat"], Lon: loc["lon"]})
		}
	}
	for day, arcades := range perDay {
		if v.Busiest == nil || len(arcades) > v.Busiest.Arcades || (len(arcades) == v.Busiest.Arcades && day < v.Busiest.Day) {
			v.Busiest = &Busiest{Day: day, Arcades: len(arcades)}
		}
	}
	return nil
}

func loadContributions(app core.App, userID string, year int, out *Recap, full bool) error {
	p := rangeParams(year, dbx.Params{"user": userID})
	c := &out.Contributions
	if err := app.DB().NewQuery(`SELECT COUNT(*), COUNT(DISTINCT arcade) FROM arcade_changelog
 WHERE "by" = {:user} AND created >= {:start} AND created < {:end}`).Bind(p).Row(&c.Edits, &c.EditedArcades); err != nil {
		return err
	}
	queries := []struct {
		dest *int
		sql  string
	}{
		{&c.GameEdits, "SELECT COUNT(DISTINCT batch) FROM arcade_game_history WHERE last_modified_by = {:user} AND legacy_imported = false AND created >= {:start} AND created < {:end}"},
		// Count uploaded photo atoms; arcade_photo rows are gallery revisions
		// (reorders create them too), not individual photos.
		{&c.Photos, "SELECT COUNT(*) FROM arcade_photo_atoms WHERE createdBy = {:user} AND public = true AND created >= {:start} AND created < {:end}"},
		{&c.Flags, "SELECT COUNT(*) FROM arcade_flag WHERE createdBy = {:user} AND created >= {:start} AND created < {:end}"},
		{&c.Reactions, "SELECT COUNT(*) FROM arcade_flag_reaction WHERE createdBy = {:user} AND created >= {:start} AND created < {:end}"},
		// Page views of arcades this user improved this year.
		{&c.Views, `SELECT COUNT(*) FROM arcade_analytics_event WHERE event_type = 'page_view'
 AND created >= {:start} AND created < {:end} AND arcade IN (
 SELECT arcade FROM arcade_changelog WHERE "by" = {:user} AND created >= {:start} AND created < {:end}
 UNION SELECT arcade FROM arcade_photo_atoms WHERE createdBy = {:user} AND created >= {:start} AND created < {:end}
 UNION SELECT arcade FROM arcade_flag WHERE createdBy = {:user} AND created >= {:start} AND created < {:end})`},
	}
	if !full {
		queries = queries[:len(queries)-1] // page views
	}
	for _, q := range queries {
		n, err := count(app, q.sql, p)
		if err != nil {
			return err
		}
		*q.dest = n
	}
	c.OwnPhotos = []Photo{}
	if !full {
		return nil
	}
	if err := app.DB().NewQuery(`SELECT arcade, id FROM arcade_photo_atoms WHERE createdBy = {:user} AND public = true
 AND photo != '' AND created >= {:start} AND created < {:end} ORDER BY created DESC LIMIT 6`).Bind(p).All(&c.OwnPhotos); err != nil {
		return err
	}
	return nil
}

func loadCommunity(app core.App, userID string, year int, out *Recap) error {
	p := rangeParams(year, dbx.Params{"user": userID})
	c := &out.Community
	var err error
	if c.Posts, err = count(app, "SELECT COUNT(*) FROM community_post WHERE author = {:user} AND status = 'active' AND created >= {:start} AND created < {:end}", p); err != nil {
		return err
	}
	if c.Comments, err = count(app, "SELECT COUNT(*) FROM community_comment WHERE author = {:user} AND status = 'active' AND created >= {:start} AND created < {:end}", p); err != nil {
		return err
	}
	var rows []struct {
		ID    string `db:"id"`
		Title string `db:"title"`
		Likes int    `db:"likes"`
	}
	if err := app.DB().NewQuery(`SELECT p.id, p.title, COUNT(l.id) AS likes FROM community_post p
 LEFT JOIN community_post_like l ON l.post = p.id
 WHERE p.author = {:user} AND p.status = 'active' AND p.created >= {:start} AND p.created < {:end}
 GROUP BY p.id ORDER BY likes DESC, p.created ASC`).Bind(p).All(&rows); err != nil {
		return err
	}
	for _, r := range rows {
		c.Likes += r.Likes
	}
	if len(rows) > 0 && rows[0].Likes > 0 {
		c.TopPost = &TopPost{ID: rows[0].ID, Title: rows[0].Title, Likes: rows[0].Likes}
	}
	return nil
}

func loadBadges(app core.App, userID string, year int, out *Recap) error {
	start, end := yearRange(year)
	views, err := awards.EarnedBetween(app, userID, start, end)
	if err != nil {
		return err
	}
	for _, v := range views {
		out.Badges = append(out.Badges, Badge{Award: v.Award, Tier: v.Tier, EarnedAt: v.EarnedAt, Hidden: awards.IsHiddenFeat(v.Award), Badge: v.Badge})
	}
	sort.SliceStable(out.Badges, func(i, j int) bool { return out.Badges[i].EarnedAt.Before(out.Badges[j].EarnedAt) })
	return nil
}

// Service totals and the XP distribution are the same for everyone, so they
// are computed at most once an hour.
var cache struct {
	sync.Mutex
	at    map[int]time.Time
	svc   map[int]Service
	ranks map[int][]int
}

func shared(app core.App, year int) (Service, []int, error) {
	cache.Lock()
	defer cache.Unlock()
	if cache.at == nil {
		cache.at, cache.svc, cache.ranks = map[int]time.Time{}, map[int]Service{}, map[int][]int{}
	}
	if at, ok := cache.at[year]; ok && time.Since(at) < time.Hour {
		return cache.svc[year], cache.ranks[year], nil
	}
	p := rangeParams(year, nil)
	var s Service
	queries := []struct {
		dest *int
		sql  string
	}{
		{&s.NewUsers, "SELECT COUNT(*) FROM user WHERE created >= {:start} AND created < {:end}"},
		{&s.ActiveUsers, "SELECT COUNT(DISTINCT user) FROM " + xp.CollectionUserLevelLog + " WHERE created >= {:start} AND created < {:end}"},
		{&s.PublicArcades, "SELECT COUNT(*) FROM arcade WHERE public = true"},
		{&s.Edits, "SELECT COUNT(*) FROM arcade_changelog WHERE created >= {:start} AND created < {:end}"},
		{&s.GameEdits, "SELECT COUNT(DISTINCT batch) FROM arcade_game_history WHERE legacy_imported = false AND created >= {:start} AND created < {:end}"},
		{&s.Visits, "SELECT COUNT(*) FROM arcade_visit WHERE visited_at >= {:start} AND visited_at < {:end}"},
		{&s.Photos, "SELECT COUNT(*) FROM arcade_photo_atoms WHERE public = true AND created >= {:start} AND created < {:end}"},
		{&s.Flags, "SELECT COUNT(*) FROM arcade_flag WHERE created >= {:start} AND created < {:end}"},
	}
	for _, q := range queries {
		n, err := count(app, q.sql, p)
		if err != nil {
			return s, nil, err
		}
		*q.dest = n
	}
	var ranks []int
	if err := app.DB().NewQuery("SELECT SUM(diff_exp) AS total FROM " + xp.CollectionUserLevelLog +
		" WHERE created >= {:start} AND created < {:end} GROUP BY user HAVING total > 0 ORDER BY total DESC").
		Bind(p).Column(&ranks); err != nil {
		return s, nil, err
	}
	cache.at[year], cache.svc[year], cache.ranks[year] = time.Now(), s, ranks
	return s, ranks, nil
}
