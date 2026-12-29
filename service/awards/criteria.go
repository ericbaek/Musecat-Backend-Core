package awards

import (
	"strings"

	"github.com/ericbaek/musecat-backend-core/service/xp"
)

// Domain is one contribution area a season ranks separately.
type Domain string

const (
	DomainArchive     Domain = "archive"     // updating existing arcade info
	DomainPioneer     Domain = "pioneer"     // publishing new arcades
	DomainCatalog     Domain = "catalog"     // game inventory curation
	DomainPhoto       Domain = "photo"       // facility photos
	DomainMaintenance Domain = "maintenance" // broken-machine reports and confirmations
	DomainExplorer    Domain = "explorer"    // visits, gated by distinct arcades
	DomainCommunity   Domain = "community"   // achievement posts and reactions
)

// Domains lists the season domains in display order.
var Domains = []Domain{DomainArchive, DomainPioneer, DomainCatalog, DomainPhoto, DomainMaintenance, DomainExplorer, DomainCommunity}

// Tier is a season domain or milestone level. Zero means not reached.
type Tier int

const (
	TierNone   Tier = 0
	TierBronze Tier = 1
	TierSilver Tier = 2
	TierGold   Tier = 3
)

// ClassifyKind maps a user_level_log kind to its season domain. Attendance,
// campaign, admin and ranking kinds belong to no domain and return "".
func ClassifyKind(kind string) Domain {
	if _, _, ok := xp.ParseArcadePhotoGrant(kind); ok {
		return DomainPhoto
	}
	parts := strings.Split(strings.TrimSpace(kind), ":")
	if len(parts) < 2 || parts[0] != "xp" {
		return ""
	}
	sub := ""
	if len(parts) > 2 {
		sub = parts[2]
	}
	switch parts[1] {
	case "arcade-edit":
		switch sub {
		case "game":
			return DomainCatalog
		case "photo":
			return DomainPhoto
		default:
			return DomainArchive
		}
	case "arcade-public":
		return DomainPioneer
	case "flag", "flag-reaction", "flag-delete", "flag-reaction-delete":
		return DomainMaintenance
	case "arcade-visit":
		return DomainExplorer
	case "community", "community-revoke":
		return DomainCommunity
	}
	return ""
}

// DomainCriteria holds the bronze/silver/gold net-point thresholds. Explorer
// also needs that many distinct arcades visited in the season.
type DomainCriteria struct {
	Domain   Domain `json:"domain"`
	Points   [3]int `json:"points"`
	Distinct [3]int `json:"distinct,omitempty"`
	// GoldQualifies says whether gold here alone makes a season supporter.
	GoldQualifies bool `json:"gold_qualifies"`
}

// Criteria is one fixed rule set. A season keeps the version it started with;
// thresholds are never changed mid-season.
type Criteria struct {
	Version           string           `json:"version"`
	Domains           []DomainCriteria `json:"domains"`
	SupporterSilvers  int              `json:"supporter_silvers"`
	MinAccountAgeDays int              `json:"min_account_age_days"`
}

// CriteriaV1 was set on 2026-12-12 from a read-only simulation of the 2026 H2
// ledger, projected to the full season: about 55 season supporters (2 silvers,
// or a gold in archive, pioneer, catalog or photo). Gold is set so about ten
// people reach it in each domain.
var CriteriaV1 = Criteria{
	Version: "v1",
	Domains: []DomainCriteria{
		{Domain: DomainArchive, Points: [3]int{10, 45, 165}, GoldQualifies: true},
		{Domain: DomainPioneer, Points: [3]int{5, 30, 160}, GoldQualifies: true},
		{Domain: DomainCatalog, Points: [3]int{15, 60, 120}, GoldQualifies: true},
		{Domain: DomainPhoto, Points: [3]int{15, 60, 105}, GoldQualifies: true},
		// Maintenance, explorer and community gold reward volume more than
		// contribution: they count toward two silvers but are not a gold path
		// on their own.
		{Domain: DomainMaintenance, Points: [3]int{15, 60, 120}, GoldQualifies: false},
		{Domain: DomainExplorer, Points: [3]int{20, 90, 300}, Distinct: [3]int{3, 12, 25}, GoldQualifies: false},
		{Domain: DomainCommunity, Points: [3]int{10, 45, 60}, GoldQualifies: false},
	},
	SupporterSilvers:  2,
	MinAccountAgeDays: 14,
}

// CriteriaFor returns the rule set of a season.
func CriteriaFor(Season) Criteria { return CriteriaV1 }

func (c Criteria) domain(d Domain) (DomainCriteria, bool) {
	for _, dc := range c.Domains {
		if dc.Domain == d {
			return dc, true
		}
	}
	return DomainCriteria{}, false
}

// TierFor returns the tier reached with points and distinct arcades.
func (dc DomainCriteria) TierFor(points, distinct int) Tier {
	tier := TierNone
	for i := 2; i >= 0; i-- {
		if points >= dc.Points[i] && (dc.Distinct[i] == 0 || distinct >= dc.Distinct[i]) {
			tier = Tier(i + 1)
			break
		}
	}
	return tier
}

// Milestone is a lifetime award whose tier rises with a counter.
type Milestone struct {
	Key    string `json:"key"`
	Metric string `json:"metric"`
	Steps  []int  `json:"steps"`
}

// Milestones are lifetime counters, kept once reached.
var Milestones = []Milestone{
	{Key: "milestone_explorer", Metric: "distinct_arcades", Steps: []int{10, 50, 100}},
	{Key: "milestone_pioneer", Metric: "arcades_published", Steps: []int{10, 50}},
	{Key: "milestone_archive", Metric: "arcade_edits", Steps: []int{50, 250}},
	{Key: "milestone_photo", Metric: "photos", Steps: []int{50, 200}},
	{Key: "milestone_maintenance", Metric: "reports", Steps: []int{25, 100}},
	{Key: "milestone_catalog", Metric: "catalog_points", Steps: []int{200, 1000}},
	{Key: "streak_attendance", Metric: "attendance_streak", Steps: []int{7, 30, 100}},
}

// TierFor returns how many steps value has passed.
func (m Milestone) TierFor(value int) Tier {
	tier := TierNone
	for i, step := range m.Steps {
		if value >= step {
			tier = Tier(i + 1)
		}
	}
	return tier
}

// Award keys stored in user_award.award.
const (
	AwardFoundingSupporter = "founding_supporter"
	AwardSeasonSupporter   = "season_supporter"
	AwardVeteranSupporter  = "veteran_supporter"
	// AwardDeveloper marks a Developer Program member, named by staff. It
	// marks eligibility for the owner console, never staff access. The legacy
	// "developer" user tag meant the Musecat team and is unrelated.
	AwardDeveloper     = "developer_program"
	seasonDomainPrefix = "season_"
)

// SeasonDomainAward is the award key of a season domain badge.
func SeasonDomainAward(d Domain) string { return seasonDomainPrefix + string(d) }
