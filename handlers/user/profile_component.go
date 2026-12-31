package user

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"

	"github.com/ericbaek/musecat-backend-core/service/access"
	"github.com/ericbaek/musecat-backend-core/service/awards"
	"github.com/ericbaek/musecat-backend-core/service/displayname"
)

type ProfileSeries struct {
	ID           string `json:"id"`
	SeriesNumber any    `json:"seriesNumber"`
	En           string `json:"en"`
	Kr           string `json:"kr"`
	Jp           string `json:"jp"`
	Cn           string `json:"cn"`
	Tw           string `json:"tw"`
	Vi           string `json:"vi"`
	Idn          string `json:"idn"`
	EnShort      string `json:"en_short"`
	KrShort      string `json:"kr_short"`
	JpShort      string `json:"jp_short"`
	CnShort      string `json:"cn_short"`
	TwShort      string `json:"tw_short"`
	ViShort      string `json:"vi_short"`
	IdnShort     string `json:"idn_short"`
	Manufacturer any    `json:"manufacturer"`
}

type ProfileSNSItem struct {
	Type string `json:"type"`
	Link string `json:"link"`
	Name string `json:"name,omitempty"`
}

type ProfileSNS struct {
	Items []ProfileSNSItem `json:"items"`
}

type OwnedArcade struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Address string `json:"address"`
	Country string `json:"country"`
	Closed  bool   `json:"closed"`
}

type FavoriteArcade struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Address string `json:"address"`
	Country string `json:"country"`
	Closed  bool   `json:"closed"`
}

type BackgroundPosition struct {
	X        float64 `json:"x"`
	Y        float64 `json:"y"`
	Zoom     float64 `json:"zoom"`
	Rotation int     `json:"rotation"`
}

type Profile struct {
	ID                  string               `json:"id"`
	Created             string               `json:"created"`
	Username            string               `json:"username"`
	Nickname            string               `json:"nickname"`
	Level               int                  `json:"level"`
	Countries           []string             `json:"countries"`
	CountryMode         string               `json:"country_mode"`
	PrimaryCountry      string               `json:"primary_country"`
	Bio                 string               `json:"bio"`
	Avatar              string               `json:"avatar"`
	Background          string               `json:"background"`
	BackgroundPosition  BackgroundPosition   `json:"background_position"`
	Capabilities        *access.Capabilities `json:"capabilities,omitempty"`
	Tag                 []string             `json:"tag"`
	NameBadges          []awards.NameBadge   `json:"name_badges"`
	BadgeCount          int                  `json:"badge_count"`
	Owns                *[]string            `json:"owns,omitempty"`
	OwnedArcades        *[]OwnedArcade       `json:"owned_arcades,omitempty"`
	FavoriteArcades     *[]FavoriteArcade    `json:"favorite_arcades,omitempty"`
	SNS                 ProfileSNS           `json:"sns"`
	Withdrawn           bool                 `json:"withdrawn"`
	SeriesPublic        bool                 `json:"series_public"`
	Warp                *bool                `json:"warp,omitempty"`
	Series              []ProfileSeries      `json:"series,omitempty"`
	VisitTimelineHidden bool                 `json:"visit_timeline_hidden"`
	VisitVisibility     string               `json:"visit_visibility,omitempty"`
	FavoriteVisibility  string               `json:"favorite_visibility,omitempty"`
	VisitStats          *VisitStats          `json:"visit_stats,omitempty"`
}

type profileAudience int

const (
	publicProfile profileAudience = iota
	staffProfile
	selfProfile
)

func FetchMergedProfile(app core.App, userID string) (*Profile, error) {
	return fetchMergedProfile(app, userID, publicProfile)
}

func fetchMergedProfile(app core.App, userID string, audience profileAudience) (*Profile, error) {
	userRec, err := app.FindRecordById(CollectionUser, userID)
	if err != nil {
		return nil, err
	}

	return mergeProfileFromRecords(app, userRec, findUserInfoRecord(app, userID), audience)
}

func FetchMergedProfileByUsername(app core.App, username string) (*Profile, error) {
	return fetchMergedProfileByUsername(app, username, publicProfile)
}

func fetchMergedProfileByUsername(app core.App, username string, audience profileAudience) (*Profile, error) {
	userRec, err := app.FindFirstRecordByFilter(
		CollectionUser,
		"username = {:username}",
		map[string]any{"username": strings.TrimSpace(username)},
	)
	if err != nil {
		return nil, err
	}

	return mergeProfileFromRecords(app, userRec, findUserInfoRecord(app, userRec.Id), audience)
}

func BuildProfileFromAuth(app core.App, auth *core.Record) (*Profile, error) {
	if auth == nil {
		return nil, nil
	}

	return fetchMergedProfile(app, auth.Id, selfProfile)
}

func mergeProfileFromRecords(app core.App, userRec *core.Record, userInfoRec *core.Record, audience profileAudience) (*Profile, error) {
	includePrivateSeries := audience != publicProfile

	out := &Profile{
		ID:          userRec.Id,
		Created:     userRec.GetString("created"),
		Tag:         []string{},
		NameBadges:  []awards.NameBadge{},
		Countries:   []string{},
		CountryMode: countryModeAuto,
		SNS:         ProfileSNS{Items: []ProfileSNSItem{}},
		Withdrawn:   userRec.GetBool("withdrawn"),
	}
	if exp, err := LoadCurrentExp(app, userRec.Id); err == nil {
		out.Level = LevelFromExp(exp)
	}
	if includePrivateSeries {
		warp := false
		if userInfoRec != nil {
			warp = userInfoRec.GetBool("warp")
		}
		out.Warp = &warp
	}

	identity := displayname.FromProfile(userRec, userInfoRec)
	out.Username = identity.Username
	out.Nickname = identity.Nickname
	if out.Withdrawn {
		out.Bio = ""
		out.Avatar = ""
		out.Background = ""
		out.BackgroundPosition = BackgroundPosition{X: 50, Y: 50, Zoom: 1}
		return out, nil
	}

	bio := ""
	avatar := ""
	background := ""
	backgroundPosition := BackgroundPosition{X: 50, Y: 50, Zoom: 1}
	now := awards.Now()
	principal, err := access.ForProfile(app, userRec, out.Level, now)
	if err != nil {
		return nil, err
	}
	if audience == selfProfile {
		restricted, err := AccountRestricted(app, userRec)
		if err != nil {
			return nil, err
		}
		if restricted {
			principal = access.Principal{}
		} else {
			caps := principal.Capabilities(now, identity.Username != "")
			out.Capabilities = &caps
		}
	}
	countryMode := ProfileCountryMode(userInfoRec)
	profileCountries := []string{}

	if userInfoRec != nil {
		bio = strings.TrimSpace(userInfoRec.GetString("bio"))
		avatar = firstFileFilename(userInfoRec, "avatar")
		background = firstFileFilename(userInfoRec, "background")
		backgroundPosition = parseBackgroundPosition(userInfoRec.GetString("background_position"))
		out.SNS = parseProfileSNS(userInfoRec)
		out.SeriesPublic = userInfoRec.GetBool("series_public")
		out.VisitTimelineHidden = userInfoRec.GetBool("visit_timeline_hidden")
		out.VisitVisibility = visitVisibility(userInfoRec.GetString("visit_visibility"))
		out.FavoriteVisibility = FavoriteVisibility(userInfoRec.GetString("favorite_visibility"))
		profileCountries = publicProfileCountries(app, userRec, userInfoRec, includePrivateSeries)
	}

	out.Bio = bio
	out.Avatar = avatar
	out.Background = background
	out.BackgroundPosition = backgroundPosition
	out.Tag = principal.CompatibilityTags()
	out.NameBadges = awards.StoredNameBadges(userRec)
	out.BadgeCount = awards.BadgeCount(app, userRec.Id, now)
	if audience == selfProfile {
		owns := append([]string{}, principal.OwnedArcades...)
		out.Owns = &owns
	}
	if principal.Official() {
		ownedArcades := loadPublicOwnedArcades(app, principal.OwnedArcades)
		out.OwnedArcades = &ownedArcades
	}
	if includePrivateSeries || out.FavoriteVisibility == "public" {
		favoriteArcades, _ := LoadFavoriteArcades(app, userRec.Id)
		out.FavoriteArcades = &favoriteArcades
	}
	if userInfoRec != nil && (userInfoRec.GetBool("series_public") || includePrivateSeries) {
		out.Series, _ = LoadProfileSeries(app, userInfoRec)
	}
	out.Countries, out.PrimaryCountry = ResolveStoredProfileCountries(profileCountries, countryMode, AutoPrimaryProfileCountry(userInfoRec))
	// Pending members have not answered the new notice yet: only the owner
	// and staff see their visits until they choose public.
	if !out.Withdrawn && (includePrivateSeries || out.VisitVisibility == VisitVisibilityPublic) {
		if stats, err := LoadVisitStats(app, userRec.Id, true); err == nil {
			out.VisitStats = &stats
		}
	}
	out.CountryMode = countryMode

	return out, nil
}

func parseBackgroundPosition(raw string) BackgroundPosition {
	position := BackgroundPosition{X: 50, Y: 50, Zoom: 1}
	if err := json.Unmarshal([]byte(raw), &position); err != nil {
		return BackgroundPosition{X: 50, Y: 50, Zoom: 1}
	}
	if position.X < 0 || position.X > 100 || position.Y < 0 || position.Y > 100 || position.Zoom < 1 || position.Zoom > 4 || (position.Rotation != 0 && position.Rotation != 90 && position.Rotation != 180 && position.Rotation != 270) {
		return BackgroundPosition{X: 50, Y: 50, Zoom: 1}
	}
	return position
}

func parseProfileSNS(userInfoRec *core.Record) ProfileSNS {
	if userInfoRec == nil {
		return ProfileSNS{Items: []ProfileSNSItem{}}
	}

	raw := strings.TrimSpace(userInfoRec.GetString("sns"))
	if raw == "" {
		return ProfileSNS{Items: []ProfileSNSItem{}}
	}

	var parsed struct {
		Items []ProfileSNSItem `json:"items"`
	}
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return ProfileSNS{Items: []ProfileSNSItem{}}
	}

	items := make([]ProfileSNSItem, 0, len(parsed.Items))
	for _, item := range parsed.Items {
		snsType := strings.TrimSpace(item.Type)
		link := strings.TrimSpace(item.Link)
		if snsType == "" || link == "" {
			continue
		}

		next := ProfileSNSItem{
			Type: snsType,
			Link: link,
		}
		if name := strings.TrimSpace(item.Name); name != "" {
			next.Name = name
		}
		items = append(items, next)
	}

	return ProfileSNS{Items: items}
}

func findUserInfoRecord(app core.App, userID string) *core.Record {
	rec, err := app.FindRecordById(CollectionUserInfo, userID)
	if err != nil {
		return nil
	}

	return rec
}

func firstFileFilename(rec *core.Record, field string) string {
	if rec == nil {
		return ""
	}

	files := rec.GetStringSlice(field)
	for _, f := range files {
		if trimmed := strings.TrimSpace(f); trimmed != "" {
			return trimmed
		}
	}

	raw := strings.TrimSpace(rec.GetString(field))
	if raw == "" {
		return ""
	}

	parts := strings.Split(raw, ",")
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			return trimmed
		}
	}

	return ""
}

func loadPublicOwnedArcades(app core.App, uniqueIDs []string) []OwnedArcade {
	if len(uniqueIDs) == 0 {
		return []OwnedArcade{}
	}
	params := make(dbx.Params, len(uniqueIDs))
	placeholders := make([]string, len(uniqueIDs))
	for i, id := range uniqueIDs {
		key := fmt.Sprintf("id%d", i)
		placeholders[i] = "{:" + key + "}"
		params[key] = id
	}

	rows, err := app.DB().NewQuery(`
SELECT
  a.id,
  COALESCE(a.country, '') AS country,
  a.closed,
  COALESCE(b.name, '') AS name,
  COALESCE(b.address, '') AS address
FROM arcade a
LEFT JOIN arcade_basic b ON b.id = a.basic
WHERE a.id IN (` + strings.Join(placeholders, ", ") + `) AND a.public = true
`).Bind(params).Rows()
	if err != nil {
		return []OwnedArcade{}
	}
	defer rows.Close()

	byID := make(map[string]OwnedArcade, len(uniqueIDs))
	for rows.Next() {
		var item OwnedArcade
		if err := rows.Scan(&item.ID, &item.Country, &item.Closed, &item.Name, &item.Address); err != nil {
			return []OwnedArcade{}
		}
		item.ID = strings.TrimSpace(item.ID)
		item.Country = strings.TrimSpace(item.Country)
		item.Name = strings.TrimSpace(item.Name)
		item.Address = strings.TrimSpace(item.Address)
		byID[item.ID] = item
	}

	out := make([]OwnedArcade, 0, len(uniqueIDs))
	for _, id := range uniqueIDs {
		if item, exists := byID[id]; exists {
			out = append(out, item)
		}
	}
	return out
}

// LoadFavoriteArcades returns a user's saved public venues in the stored order.
// The caller must establish ownership, visibility or delegated consent.
func LoadFavoriteArcades(app core.App, userID string) ([]FavoriteArcade, error) {
	if app == nil || strings.TrimSpace(userID) == "" {
		return []FavoriteArcade{}, nil
	}

	rows, err := app.DB().NewQuery(`
SELECT
  a.id,
  COALESCE(a.country, '') AS country,
  a.closed,
  COALESCE(b.name, '') AS name,
  COALESCE(b.address, '') AS address
FROM arcade_favorite f
INNER JOIN arcade a ON a.id = f.arcade AND a.public = true
LEFT JOIN arcade_basic b ON b.id = a.basic
WHERE f.user = {:user}
ORDER BY f.sort_order ASC, f.created DESC
LIMIT 100
`).Bind(dbx.Params{"user": strings.TrimSpace(userID)}).Rows()
	if err != nil {
		return []FavoriteArcade{}, err
	}
	defer rows.Close()

	out := make([]FavoriteArcade, 0)
	for rows.Next() {
		var item FavoriteArcade
		if err := rows.Scan(&item.ID, &item.Country, &item.Closed, &item.Name, &item.Address); err != nil {
			return []FavoriteArcade{}, err
		}
		item.ID = strings.TrimSpace(item.ID)
		item.Country = strings.TrimSpace(item.Country)
		item.Name = strings.TrimSpace(item.Name)
		item.Address = strings.TrimSpace(item.Address)
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return []FavoriteArcade{}, err
	}
	return out, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}

	return ""
}

// LoadProfileSeries fetches selected games in one read and preserves the
// profile's order. Its caller decides whether the viewer may read the list.
func LoadProfileSeries(app core.App, info *core.Record) ([]ProfileSeries, error) {
	if info == nil {
		return []ProfileSeries{}, nil
	}
	ids := relationIDs(info, "series")
	out := make([]ProfileSeries, 0, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := app.FindRecordsByIds(CollectionGameSeries, ids)
	if err != nil {
		return []ProfileSeries{}, err
	}
	byID := make(map[string]*core.Record, len(rows))
	for _, row := range rows {
		byID[row.Id] = row
	}
	for _, id := range ids {
		if row := byID[id]; row != nil {
			out = append(out, exportProfileSeries(row))
		}
	}
	return out, nil
}

func exportProfileSeries(rec *core.Record) ProfileSeries {
	return ProfileSeries{
		ID:           rec.Id,
		SeriesNumber: rec.Get("seriesNumber"),
		En:           rec.GetString("en"),
		Kr:           rec.GetString("kr"),
		Jp:           rec.GetString("jp"),
		Cn:           rec.GetString("cn"),
		Tw:           rec.GetString("tw"),
		Vi:           rec.GetString("vi"),
		Idn:          rec.GetString("idn"),
		EnShort:      rec.GetString("en_short"),
		KrShort:      rec.GetString("kr_short"),
		JpShort:      rec.GetString("jp_short"),
		CnShort:      rec.GetString("cn_short"),
		TwShort:      rec.GetString("tw_short"),
		ViShort:      rec.GetString("vi_short"),
		IdnShort:     rec.GetString("idn_short"),
		Manufacturer: rec.Get("manufacturer"),
	}
}

func relationIDs(rec *core.Record, field string) []string {
	if rec == nil {
		return nil
	}

	values := rec.GetStringSlice(field)
	if len(values) > 0 {
		out := make([]string, 0, len(values))
		for _, value := range values {
			if trimmed := strings.TrimSpace(value); trimmed != "" {
				out = append(out, trimmed)
			}
		}
		return out
	}

	raw := strings.TrimSpace(rec.GetString(field))
	if raw == "" {
		return nil
	}

	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}

	return out
}
