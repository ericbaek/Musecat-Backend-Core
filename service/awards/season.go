// Package awards runs the seasonal supporter program and the profile award
// collection. The collection (milestones, feats, name badges) opens as soon as
// it is deployed; seasons, and with them the automatic supporter program, start on 2027-01-01 KST.
//
// Seasons are calendar half-years in KST. Domain points are the net XP a user
// earned in one season, grouped by the user_level_log kind prefix, so a season
// can always be recomputed from the ledger: a late deploy or a missed hook
// never loses data, the daily reconcile catches up.
package awards

import (
	"fmt"
	"os"
	"strings"
	"time"
)

var kst = time.FixedZone("KST", 9*60*60)

// LaunchAt is when the first season (2027 S1) starts and automatic
// supporter qualification begins. Founders already have their award.
var LaunchAt = time.Date(2027, time.January, 1, 0, 0, 0, 0, kst)

// FoundingPerksEnd is when founding supporters' perks end; their badge stays.
var FoundingPerksEnd = time.Date(2027, time.July, 1, 0, 0, 0, 0, kst)

// Now is the clock used by evaluation and perks. Tests replace it.
var Now = time.Now

// rehearsalOffset shifts Now in launch rehearsal builds only, set with
// -ldflags "-X github.com/ericbaek/musecat-backend-core/service/awards.rehearsalOffset=<duration>".
// Release builds leave it empty.
var rehearsalOffset string

func init() {
	if rehearsalOffset == "" {
		return
	}
	d, err := time.ParseDuration(rehearsalOffset)
	if err != nil {
		panic("awards: bad rehearsalOffset: " + err.Error())
	}
	Now = func() time.Time { return time.Now().Add(d) }
}

// PreviewEnv starts seasons before LaunchAt for local review. Never set it in
// production: it would issue season medals and switch perks early.
const PreviewEnv = "MUSECAT_SEASON_AWARDS_PREVIEW"

// DisableEnv pauses seasonal awards. Founders keep their original expiry.
const DisableEnv = "MUSECAT_SEASON_AWARDS"

// Open reports whether the award collection is on: milestones, feats and name
// badges are issued and shown from the first deploy, ahead of the seasons.
func Open() bool {
	return !strings.EqualFold(strings.TrimSpace(os.Getenv(DisableEnv)), "off")
}

// Launched reports whether seasons have started at t: season medals, the
// season supporter award and award-based perks.
func Launched(t time.Time) bool {
	if !Open() {
		return false
	}
	if os.Getenv(PreviewEnv) == "1" {
		return true
	}
	return !t.Before(LaunchAt)
}

// Season is a calendar half-year in KST. End is exclusive.
type Season struct {
	ID    string    `json:"id"`
	Year  int       `json:"year"`
	Half  int       `json:"half"`
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

// SeasonAt returns the half-year season containing t.
func SeasonAt(t time.Time) Season {
	local := t.In(kst)
	half := 1
	if local.Month() >= time.July {
		half = 2
	}
	return seasonOf(local.Year(), half)
}

func seasonOf(year, half int) Season {
	startMonth := time.January
	if half == 2 {
		startMonth = time.July
	}
	start := time.Date(year, startMonth, 1, 0, 0, 0, 0, kst)
	return Season{
		ID:    fmt.Sprintf("%d-s%d", year, half),
		Year:  year,
		Half:  half,
		Start: start,
		End:   start.AddDate(0, 6, 0),
	}
}

// Next returns the season after s.
func (s Season) Next() Season { return SeasonAt(s.End) }

// ParseSeason reads an id such as "2027-s1".
func ParseSeason(id string) (Season, bool) {
	var year, half int
	if _, err := fmt.Sscanf(strings.TrimSpace(id), "%d-s%d", &year, &half); err != nil || (half != 1 && half != 2) || year < 2026 {
		return Season{}, false
	}
	return seasonOf(year, half), true
}

// SupporterPerksUntil is when perks from a season supporter award end: the end
// of the season after the one it was earned in.
func SupporterPerksUntil(s Season) time.Time { return s.Next().End }

// seasonBenefitEnd bounds both the displayed trophy and live permissions.
// An award can expire earlier, but never extend or predate its season window.
func seasonBenefitEnd(id string, now time.Time) (time.Time, bool) {
	s, ok := ParseSeason(id)
	if !ok || id != s.ID || now.Before(s.Start) {
		return time.Time{}, false
	}
	end := SupporterPerksUntil(s)
	return end, now.Before(end)
}

// ledgerTime formats t the way PocketBase stores date and autodate fields
// (user_level_log.created and arcade_visit.visited_at alike).
func ledgerTime(t time.Time) string { return t.UTC().Format("2006-01-02 15:04:05.000Z") }

// FoundingApplicationsOpen closes permanently at the first season boundary,
// even if seasonal issuance is temporarily paused.
func FoundingApplicationsOpen(t time.Time) bool {
	return t.Before(LaunchAt) && !Launched(t)
}
