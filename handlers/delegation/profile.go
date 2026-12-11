package delegation

import (
	"net/url"
	"strings"

	"github.com/ericbaek/musecat-backend-core/delegation"
	"github.com/ericbaek/musecat-backend-core/handlers/user"
	"github.com/pocketbase/pocketbase/core"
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

// ownProfile loads the account's full merged profile. Withdrawn accounts never reach
// here: an active grant requires an active account.
func ownProfile(app core.App, u *core.Record) (*user.Profile, error) {
	return user.BuildProfileFromAuth(app, u)
}

func projectProfile(app core.App, m *delegation.Manager, u *core.Record, p *user.Profile) profileClaims {
	out := profileClaims{Username: p.Username, Nickname: p.Nickname, Level: p.Level, Country: p.PrimaryCountry}
	if info, err := app.FindRecordById("user_info", u.Id); err == nil {
		out.Picture = m.ProfilePicture(info, p.Username)
	}
	if origin := m.ConsentOrigin(); origin != "" && strings.TrimSpace(p.Username) != "" {
		out.Profile = origin + "/p/" + url.PathEscape(p.Username)
	}
	return out
}

func projectGames(p *user.Profile) []game {
	out := []game{}
	for _, s := range p.Series {
		out = append(out, game{ID: s.ID, Name: firstNonEmpty(s.En, s.Kr, s.Jp), Short: firstNonEmpty(s.EnShort, s.KrShort, s.JpShort)})
	}
	return out
}

func projectFavorites(p *user.Profile) []favorite {
	out := []favorite{}
	if p.FavoriteArcades == nil {
		return out
	}
	for _, f := range *p.FavoriteArcades {
		out = append(out, favorite{ID: f.ID, Name: f.Name, Address: f.Address, Country: f.Country, Closed: f.Closed})
	}
	return out
}

// projectVisits returns per-arcade counts and the latest visit day only; individual
// visit days and timestamps stay owner-only (decision 3).
func projectVisits(p *user.Profile) visits {
	out := visits{Countries: []visitCountry{}, Arcades: []visitedArcade{}}
	if p.VisitStats == nil {
		return out
	}
	s := p.VisitStats
	out.TotalVisits, out.DistinctArcades = s.TotalVisits, s.DistinctArcades
	for _, c := range s.Countries {
		out.Countries = append(out.Countries, visitCountry{Country: c.Country, ArcadeCount: c.ArcadeCount, VisitCount: c.VisitCount})
	}
	for _, a := range s.Arcades {
		out.Arcades = append(out.Arcades, visitedArcade{ID: a.Arcade, Name: a.Name, Country: a.Country, VisitCount: a.VisitCount, LastVisitDay: a.LastVisitDay})
	}
	return out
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
	p, err := ownProfile(app, u)
	if err != nil {
		return out, err
	}
	has := func(s string) bool {
		for _, v := range scopes {
			if v == s {
				return true
			}
		}
		return false
	}
	names := func(values []string) []string {
		if len(values) > 3 {
			return values[:3]
		}
		return values
	}
	if has(delegation.Profile) {
		claims := projectProfile(app, m, u, p)
		out.Profile = &claims
	}
	if has(delegation.GamesRead) {
		list := []string{}
		for _, g := range projectGames(p) {
			list = append(list, firstNonEmpty(g.Short, g.Name))
		}
		out.Games = &previewList{Count: len(list), Names: names(list), Private: !p.SeriesPublic}
	}
	if has(delegation.FavoritesRead) {
		list := []string{}
		for _, f := range projectFavorites(p) {
			list = append(list, f.Name)
		}
		out.Favorites = &previewList{Count: len(list), Names: names(list), Private: p.FavoriteVisibility != "public"}
	}
	if has(delegation.VisitsRead) {
		v := projectVisits(p)
		out.Visits = &previewVisits{DistinctArcades: v.DistinctArcades, TotalVisits: v.TotalVisits, Private: p.VisitVisibility == "private"}
	}
	return out, nil
}
