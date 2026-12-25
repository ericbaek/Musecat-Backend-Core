package delegation

import (
	"database/sql"
	"errors"
	"net/url"
	"slices"
	"sort"
	"strings"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"

	"github.com/ericbaek/musecat-backend-core/delegation"
	"github.com/ericbaek/musecat-backend-core/handlers/user"
	"github.com/ericbaek/musecat-backend-core/service/displayname"
)

// Connected apps read the account's own data after explicit consent, regardless of
// its public visibility settings (OIDC-SCOPES.md decision 2). The consent page marks
// items the user keeps private. Owner-only fields (owned IDs, warp, visit days and
// timelines) are never projected.

type profileClaims struct {
	Username string `json:"preferred_username,omitempty"`
	Nickname string `json:"nickname,omitempty"`
	Picture  string `json:"picture,omitempty"`
	Profile  string `json:"profile,omitempty"`
	Level    int    `json:"musecat_level"`
	Country  string `json:"musecat_country,omitempty"`
}

type game struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Short string `json:"short_name,omitempty"`
}

type favorite struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Address string `json:"address,omitempty"`
	Country string `json:"country,omitempty"`
	Closed  bool   `json:"closed"`
}

type visitedArcade struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Country      string `json:"country,omitempty"`
	VisitCount   int    `json:"visit_count"`
	LastVisitDay string `json:"last_visit_day,omitempty"`
}

type visitCountry struct {
	Country     string `json:"country"`
	ArcadeCount int    `json:"arcade_count"`
	VisitCount  int    `json:"visit_count"`
}

type visits struct {
	TotalVisits     int             `json:"total_visits"`
	DistinctArcades int             `json:"distinct_arcades"`
	Countries       []visitCountry  `json:"countries"`
	Arcades         []visitedArcade `json:"arcades"`
}

// Consent previews and resource reads use the same allow-listed projections.
// A resource passes only its own scope even when a token carries several.
type sharedData struct {
	profile         profileClaims
	games           []game
	favorites       []favorite
	visits          visits
	gamesPublic     bool
	favoritesPublic bool
	visitsPublic    bool
}

func projectAccount(app core.App, m *delegation.Manager, u *core.Record, scopes []string, preview bool) (sharedData, error) {
	var data sharedData
	has := func(scope string) bool { return slices.Contains(scopes, scope) }
	var info *core.Record
	previewVisibility := preview && (has(delegation.FavoritesRead) || has(delegation.VisitsRead))
	if has(delegation.Profile) || has(delegation.GamesRead) || previewVisibility {
		row, err := app.FindRecordById("user_info", u.Id)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return data, err
		}
		if err == nil {
			info = row
			data.gamesPublic = info.GetBool("series_public")
			data.favoritesPublic = user.FavoriteVisibility(info.GetString("favorite_visibility")) == "public"
			data.visitsPublic = user.VisitVisibility(info.GetString("visit_visibility")) == user.VisitVisibilityPublic
		}
	}
	if has(delegation.Profile) {
		exp, err := user.LoadCurrentExp(app, u.Id)
		if err != nil {
			return data, err
		}
		name := displayname.FromProfile(u, info)
		data.profile = profileClaims{
			Username: name.Username, Nickname: name.Nickname,
			Level: user.LevelFromExp(exp), Country: user.SelfPrimaryCountry(info),
			Picture: m.ProfilePicture(info, name.Username),
		}
		if origin := m.ConsentOrigin(); origin != "" && name.Username != "" {
			data.profile.Profile = origin + "/p/" + url.PathEscape(name.Username)
		}
	}
	if has(delegation.GamesRead) {
		series, err := user.LoadProfileSeries(app, info)
		if err != nil {
			return data, err
		}
		data.games = make([]game, 0, len(series))
		for _, s := range series {
			data.games = append(data.games, game{ID: s.ID, Name: firstNonEmpty(s.En, s.Kr, s.Jp), Short: firstNonEmpty(s.EnShort, s.KrShort, s.JpShort)})
		}
	}
	if has(delegation.FavoritesRead) {
		items, err := user.LoadFavoriteArcades(app, u.Id)
		if err != nil {
			return data, err
		}
		data.favorites = make([]favorite, 0, len(items))
		for _, f := range items {
			data.favorites = append(data.favorites, favorite{ID: f.ID, Name: f.Name, Address: f.Address, Country: f.Country, Closed: f.Closed})
		}
	}
	if has(delegation.VisitsRead) {
		v, err := readVisitCounts(app, u.Id)
		if err != nil {
			return data, err
		}
		data.visits = v
	}
	return data, nil
}

// Mirror the all-time public-arcade totals and tie breaks of the passport.
// Aggregate in SQLite so this scope never reads a visit timeline or photos.
func readVisitCounts(app core.App, userID string) (visits, error) {
	out := visits{Countries: []visitCountry{}, Arcades: []visitedArcade{}}
	rows, err := app.DB().NewQuery(`SELECT a.id,COALESCE(b.name,''),a.country,COUNT(*),MAX(v.visit_day)
		FROM arcade_visit v JOIN arcade a ON a.id=v.arcade
		LEFT JOIN arcade_basic b ON b.id=a.basic
		WHERE v.user={:user} AND a.public=true
		GROUP BY a.id
		ORDER BY COUNT(*) DESC, MAX(v.visited_at) DESC, a.id ASC`).Bind(dbx.Params{"user": userID}).Rows()
	if err != nil {
		return out, err
	}
	defer rows.Close()
	countries := map[string]*visitCountry{}
	for rows.Next() {
		var a visitedArcade
		if err := rows.Scan(&a.ID, &a.Name, &a.Country, &a.VisitCount, &a.LastVisitDay); err != nil {
			return visits{}, err
		}
		out.TotalVisits += a.VisitCount
		out.Arcades = append(out.Arcades, a)
		if a.Country != "" {
			if countries[a.Country] == nil {
				countries[a.Country] = &visitCountry{Country: a.Country}
			}
			countries[a.Country].ArcadeCount++
			countries[a.Country].VisitCount += a.VisitCount
		}
	}
	if err := rows.Err(); err != nil {
		return visits{}, err
	}
	out.DistinctArcades = len(out.Arcades)
	for _, c := range countries {
		out.Countries = append(out.Countries, *c)
	}
	sort.Slice(out.Countries, func(i, j int) bool {
		a, b := out.Countries[i], out.Countries[j]
		if a.ArcadeCount != b.ArcadeCount {
			return a.ArcadeCount > b.ArcadeCount
		}
		return a.Country < b.Country
	})
	return out, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}

// consentPreview shows the user the actual values a consent would share, keyed by
// scope, plus whether each item is private on the user's own profile.
type consentPreview struct {
	Profile   *profileClaims `json:"profile,omitempty"`
	Games     *previewList   `json:"games,omitempty"`
	Favorites *previewList   `json:"favorites,omitempty"`
	Visits    *previewVisits `json:"visits,omitempty"`
}
type previewList struct {
	Count   int      `json:"count"`
	Names   []string `json:"names"`
	Private bool     `json:"private"`
}
type previewVisits struct {
	DistinctArcades int  `json:"distinct_arcades"`
	TotalVisits     int  `json:"total_visits"`
	Private         bool `json:"private"`
}

func buildPreview(app core.App, m *delegation.Manager, u *core.Record, scopes []string) (consentPreview, error) {
	out := consentPreview{}
	p, err := projectAccount(app, m, u, scopes, true)
	if err != nil {
		return out, err
	}
	has := func(s string) bool { return slices.Contains(scopes, s) }
	names := func(values []string) []string {
		if len(values) > 3 {
			return values[:3]
		}
		return values
	}
	if has(delegation.Profile) {
		out.Profile = &p.profile
	}
	if has(delegation.GamesRead) {
		list := []string{}
		for _, g := range p.games {
			list = append(list, firstNonEmpty(g.Short, g.Name))
		}
		out.Games = &previewList{Count: len(list), Names: names(list), Private: !p.gamesPublic}
	}
	if has(delegation.FavoritesRead) {
		list := []string{}
		for _, f := range p.favorites {
			list = append(list, f.Name)
		}
		out.Favorites = &previewList{Count: len(list), Names: names(list), Private: !p.favoritesPublic}
	}
	if has(delegation.VisitsRead) {
		v := p.visits
		out.Visits = &previewVisits{DistinctArcades: v.DistinctArcades, TotalVisits: v.TotalVisits, Private: !p.visitsPublic}
	}
	return out, nil
}
