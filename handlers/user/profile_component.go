package user

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"

	"github.com/ericbaek/musecat-backend-core/service/awards"
)

type ProfileSeries struct {
	ID           string `json:"id"`
	SeriesNumber any    `json:"seriesNumber"`
	En           string `json:"en"`
	Kr           string `json:"kr"`
	Jp           string `json:"jp"`
	EnShort      string `json:"en_short"`
	KrShort      string `json:"kr_short"`
	JpShort      string `json:"jp_short"`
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
	ID                  string             `json:"id"`
	Created             string             `json:"created"`
	Username            string             `json:"username"`
	Nickname            string             `json:"nickname"`
	Level               int                `json:"level"`
	Countries           []string           `json:"countries"`
	CountryMode         string             `json:"country_mode"`
	PrimaryCountry      string             `json:"primary_country"`
	Bio                 string             `json:"bio"`
	Avatar              string             `json:"avatar"`
	Background          string             `json:"background"`
	BackgroundPosition  BackgroundPosition `json:"background_position"`
	Tag                 []string           `json:"tag"`
	NameBadges          []awards.NameBadge `json:"name_badges"`
	BadgeCount          int                `json:"badge_count"`
	Owns                *[]string          `json:"owns,omitempty"`
	OwnedArcades        *[]OwnedArcade     `json:"owned_arcades,omitempty"`
	FavoriteArcades     *[]FavoriteArcade  `json:"favorite_arcades,omitempty"`
	SNS                 ProfileSNS         `json:"sns"`
	Withdrawn           bool               `json:"withdrawn"`
	SeriesPublic        bool               `json:"series_public"`
	Warp                *bool              `json:"warp,omitempty"`
	Series              []ProfileSeries    `json:"series,omitempty"`
	VisitTimelineHidden bool               `json:"visit_timeline_hidden"`
	VisitVisibility     string             `json:"visit_visibility,omitempty"`
	FavoriteVisibility  string             `json:"favorite_visibility,omitempty"`
	VisitStats          *VisitStats        `json:"visit_stats,omitempty"`
}

func FetchMergedProfile(app core.App, userID string) (*Profile, error) {
	return fetchMergedProfile(app, userID, false)
}

func fetchMergedProfile(app core.App, userID string, includePrivateSeries bool) (*Profile, error) {
	userRec, err := app.FindRecordById(CollectionUser, userID)
	if err != nil {
		return nil, err
	}

	return mergeProfileFromRecords(app, userRec, findUserInfoRecord(app, userID), includePrivateSeries), nil
}

func FetchMergedProfileByUsername(app core.App, username string) (*Profile, error) {
	return fetchMergedProfileByUsername(app, username, false)
}

func fetchMergedProfileByUsername(app core.App, username string, includePrivateSeries bool) (*Profile, error) {
	userRec, err := app.FindFirstRecordByFilter(
		CollectionUser,
		"username = {:username}",
		map[string]any{"username": strings.TrimSpace(username)},
	)
	if err != nil {
		return nil, err
	}

	return mergeProfileFromRecords(app, userRec, findUserInfoRecord(app, userRec.Id), includePrivateSeries), nil
}

func BuildProfileFromAuth(app core.App, auth *core.Record) (*Profile, error) {
	if auth == nil {
		return nil, nil
	}

	return fetchMergedProfile(app, auth.Id, true)
}

func mergeProfileFromRecords(app core.App, userRec *core.Record, userInfoRec *core.Record, includePrivateSeries bool) *Profile {
	if userRec == nil {
		return nil
	}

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

	if out.Withdrawn {
		out.Username = WithdrawnDisplayName()
		out.Nickname = WithdrawnDisplayName()
		out.Bio = ""
		out.Avatar = ""
		out.Background = ""
		out.BackgroundPosition = BackgroundPosition{X: 50, Y: 50, Zoom: 1}
		out.Tag = []string{}
		return out
	}

	username := strings.TrimSpace(userRec.GetString("username"))
	nickname := ""
	bio := ""
	avatar := ""
	background := ""
	backgroundPosition := BackgroundPosition{X: 50, Y: 50, Zoom: 1}
	tag := parseUserTag(userRec)
	countryMode := ProfileCountryMode(userInfoRec)
	profileCountries := []string{}

	if userInfoRec != nil {
		nickname = strings.TrimSpace(userInfoRec.GetString("nickname"))
		bio = strings.TrimSpace(userInfoRec.GetString("bio"))
		avatar = firstFileFilename(userInfoRec, "avatar")
		background = firstFileFilename(userInfoRec, "background")
		backgroundPosition = parseBackgroundPosition(userInfoRec.GetString("background_position"))
		out.SNS = parseProfileSNS(userInfoRec)
		out.SeriesPublic = userInfoRec.GetBool("series_public")
		out.VisitTimelineHidden = userInfoRec.GetBool("visit_timeline_hidden")
		out.VisitVisibility = visitVisibility(userInfoRec.GetString("visit_visibility"))
		out.FavoriteVisibility = favoriteVisibility(userInfoRec.GetString("favorite_visibility"))
		profileCountries = publicProfileCountries(app, userRec, userInfoRec, includePrivateSeries)
	}

	out.Username = username
	out.Nickname = firstNonEmpty(nickname, username)
	out.Bio = bio
	out.Avatar = avatar
	out.Background = background
	out.BackgroundPosition = backgroundPosition
	out.Tag = tag
	out.NameBadges = awards.StoredNameBadges(userRec)
	out.BadgeCount = awards.BadgeCount(app, userRec.Id, awards.Now())
	if includePrivateSeries {
		owns := userRec.GetStringSlice("owns")
		out.Owns = &owns
	}
	if hasProfileTag(tag, "arcade_owner") {
		ownedArcades := loadPublicOwnedArcades(app, userRec)
		out.OwnedArcades = &ownedArcades
	}
	if includePrivateSeries || out.FavoriteVisibility == "public" {
		favoriteArcades := loadFavoriteArcades(app, userRec.Id)
		out.FavoriteArcades = &favoriteArcades
	}
	if userInfoRec != nil && (userInfoRec.GetBool("series_public") || includePrivateSeries) {
		out.Series = loadProfileSeries(app, userInfoRec)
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

	return out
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

func parseUserTag(userRec *core.Record) []string {
	if userRec == nil {
		return []string{}
	}

	tags := trimmedStringSlice(userRec.GetStringSlice("tag"))
	if len(tags) > 0 {
		return tags
	}

	// Backward/forward compatibility for potential schema name drift.
	tags = trimmedStringSlice(userRec.GetStringSlice("tags"))
	if len(tags) > 0 {
		return tags
	}

	tags = parseCSVList(userRec.GetString("tag"))
	if len(tags) > 0 {
		return tags
	}

	return parseCSVList(userRec.GetString("tags"))
}

func hasProfileTag(tags []string, target string) bool {
	normalizedTarget := strings.TrimSpace(target)
	for _, tag := range tags {
		if strings.EqualFold(strings.TrimSpace(tag), normalizedTarget) {
			return true
		}
	}
	return false
}

func loadPublicOwnedArcades(app core.App, userRec *core.Record) []OwnedArcade {
	if app == nil || userRec == nil {
		return []OwnedArcade{}
	}

	ownedIDs := relationIDs(userRec, "owns")
	if len(ownedIDs) == 0 {
		return []OwnedArcade{}
	}

	uniqueIDs := make([]string, 0, len(ownedIDs))
	seen := make(map[string]struct{}, len(ownedIDs))
	for _, raw := range ownedIDs {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		uniqueIDs = append(uniqueIDs, id)
	}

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

func loadFavoriteArcades(app core.App, userID string) []FavoriteArcade {
	if app == nil || strings.TrimSpace(userID) == "" {
		return []FavoriteArcade{}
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
		return []FavoriteArcade{}
	}
	defer rows.Close()

	out := make([]FavoriteArcade, 0)
	for rows.Next() {
		var item FavoriteArcade
		if err := rows.Scan(&item.ID, &item.Country, &item.Closed, &item.Name, &item.Address); err != nil {
			return []FavoriteArcade{}
		}
		item.ID = strings.TrimSpace(item.ID)
		item.Country = strings.TrimSpace(item.Country)
		item.Name = strings.TrimSpace(item.Name)
		item.Address = strings.TrimSpace(item.Address)
		out = append(out, item)
	}
	return out
}

func trimmedStringSlice(values []string) []string {
	if len(values) == 0 {
		return []string{}
	}

	out := make([]string, 0, len(values))
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			out = append(out, trimmed)
		}
	}

	if len(out) == 0 {
		return []string{}
	}

	return out
}

func parseCSVList(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return []string{}
	}

	parts := strings.Split(trimmed, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if value := strings.TrimSpace(p); value != "" {
			out = append(out, value)
		}
	}

	if len(out) == 0 {
		return []string{}
	}

	return out
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}

	return ""
}

func loadProfileSeries(app core.App, userInfoRec *core.Record) []ProfileSeries {
	if app == nil || userInfoRec == nil {
		return nil
	}

	ids := relationIDs(userInfoRec, "series")
	if len(ids) == 0 {
		return []ProfileSeries{}
	}

	out := make([]ProfileSeries, 0, len(ids))
	for _, id := range ids {
		if strings.TrimSpace(id) == "" {
			continue
		}

		rec, err := app.FindRecordById(CollectionGameSeries, id)
		if err != nil || rec == nil {
			continue
		}

		out = append(out, exportProfileSeries(rec))
	}

	if len(out) == 0 {
		return []ProfileSeries{}
	}

	return out
}

func exportProfileSeries(rec *core.Record) ProfileSeries {
	return ProfileSeries{
		ID:           rec.Id,
		SeriesNumber: rec.Get("seriesNumber"),
		En:           rec.GetString("en"),
		Kr:           rec.GetString("kr"),
		Jp:           rec.GetString("jp"),
		EnShort:      rec.GetString("en_short"),
		KrShort:      rec.GetString("kr_short"),
		JpShort:      rec.GetString("jp_short"),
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
