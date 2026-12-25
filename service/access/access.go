// Package access evaluates private permissions from live assignments and
// unrevoked supporter benefits. Supply the current transaction for writes.
// Account restrictions are enforced by RequireActiveUser or the calling worker.
package access

import (
	"slices"
	"time"

	"github.com/pocketbase/pocketbase/core"

	"github.com/ericbaek/musecat-backend-core/service/access/roles"
	"github.com/ericbaek/musecat-backend-core/service/awards"
	"github.com/ericbaek/musecat-backend-core/service/xp"
)

const (
	SupporterToolsLevel       = 30
	AnalyticsLevel            = 15
	DefaultVisitRadiusMeters  = 100
	ExtendedVisitRadiusMeters = 300
)

type Principal struct {
	roles.Assignments
	Perks awards.PerkStatus
	Level int
}

// Capabilities is private to the signed-in account. The owner scope is
// independent of the legacy profile projection used by older clients.
type Capabilities struct {
	// These individual audiences are used by support articles and the admin-only
	// subway shortcut. They never come from the account's public badge choices.
	OfficialAccount          bool       `json:"official_account"`
	OfficialArcadeIDs        []string   `json:"official_arcade_ids"`
	Admin                    bool       `json:"admin"`
	Moderator                bool       `json:"moderator"`
	Designer                 bool       `json:"designer"`
	FoundingSupporter        bool       `json:"founding_supporter"`
	ViewArcadeAnalytics      bool       `json:"view_arcade_analytics"`
	Moderate                 bool       `json:"moderate"`
	CreateArcadeAccount      bool       `json:"create_arcade_account"`
	GameTools                bool       `json:"game_tools"`
	IssueBotKey              bool       `json:"issue_bot_key"`
	InspectBotKeys           bool       `json:"inspect_bot_keys"`
	VisitRadiusMeters        int        `json:"visit_radius_meters"`
	Supporter                bool       `json:"supporter"`
	SupporterUntil           *time.Time `json:"supporter_until,omitempty"`
	FoundingApplicationsOpen bool       `json:"founding_applications_open"`
}

func (p Principal) CanUseGameTools() bool { return p.Staff() || p.supporterTools() }
func (p Principal) supporterTools() bool  { return p.Perks.Active && p.Level >= SupporterToolsLevel }
func (p Principal) CanIssueBotKey() bool {
	return p.Staff() || p.Designer || p.Official() || p.Perks.Active
}
func (p Principal) VisitRadiusMeters() int {
	if p.Staff() || p.Perks.Active {
		return ExtendedVisitRadiusMeters
	}
	return DefaultVisitRadiusMeters
}
func (p Principal) FoundingSupporter() bool {
	return p.Perks.Active && slices.Contains(p.Perks.Sources, awards.AwardFoundingSupporter)
}
func (p Principal) Capabilities(now time.Time, hasUsername bool) Capabilities {
	return Capabilities{
		OfficialAccount:          p.Official(),
		OfficialArcadeIDs:        append([]string{}, p.OwnedArcades...),
		Admin:                    p.Admin,
		Moderator:                p.Moderator,
		Designer:                 p.Designer,
		FoundingSupporter:        p.FoundingSupporter(),
		ViewArcadeAnalytics:      p.Staff() || p.Level >= AnalyticsLevel,
		Moderate:                 p.Staff(),
		CreateArcadeAccount:      p.CanCreateArcadeAccount(),
		GameTools:                p.CanUseGameTools(),
		IssueBotKey:              hasUsername && p.CanIssueBotKey(),
		InspectBotKeys:           p.Admin,
		VisitRadiusMeters:        p.VisitRadiusMeters(),
		Supporter:                p.Perks.Active,
		SupporterUntil:           p.Perks.Until,
		FoundingApplicationsOpen: awards.FoundingApplicationsOpen(now),
	}
}

// CanPostNotice also governs limited arcade status changes. Only new notices
// are blocked by another official account; authorship alone never suffices.
func (p Principal) CanPostNotice(arcadeID string, managed bool) bool {
	return arcadeID != "" && (p.CanManage(arcadeID) || (!managed && p.supporterTools()))
}

// CanManageStatus controls status corrections independently of author access.
// Only reviewers can access private drafts, undo closures or change location.
func (p Principal) CanManageStatus(arcade *core.Record, canPostNotice bool) bool {
	return arcade != nil && (p.Staff() || (canPostNotice && arcade.GetBool("public") && !arcade.GetBool("closed")))
}

func (p Principal) CanEditNotice(arcadeID, authorID, userID string) bool {
	if p.Staff() {
		return true
	}
	if authorID == "" {
		return p.Owns(arcadeID)
	}
	return authorID == userID && (p.Owns(arcadeID) || p.supporterTools())
}

// Load evaluates actions that may depend on supporter level. The self-profile
// supplies the account level separately, including for non-supporters.
func Load(app core.App, user *core.Record) (Principal, error) {
	p, err := load(app, user, awards.Now())
	if err != nil {
		return Principal{}, err
	}
	if p.Perks.Active && !p.Staff() {
		exp, err := xp.LoadCurrentExp(app, user.Id)
		if err != nil {
			return Principal{}, err
		}
		p.Level = xp.LevelFromExp(exp)
	}
	return p, nil
}

// Bot key and distance policies need no XP read. They are also evaluated
// inside the transaction that consumes a key or records a visit.
func CanIssueBotKey(app core.App, user *core.Record) bool {
	p, err := load(app, user, awards.Now())
	return err == nil && p.CanIssueBotKey()
}

func VisitRadiusMeters(app core.App, user *core.Record) (int, error) {
	p, err := load(app, user, awards.Now())
	return p.VisitRadiusMeters(), err
}

// ForProfile reuses the server-computed level that the profile already loaded.
func ForProfile(app core.App, user *core.Record, level int, now time.Time) (Principal, error) {
	p, err := load(app, user, now)
	p.Level = level
	return p, err
}

func load(app core.App, user *core.Record, now time.Time) (Principal, error) {
	if user == nil || user.Id == "" || user.Collection().Name != "user" || user.GetBool("withdrawn") {
		return Principal{}, nil
	}
	a, err := roles.Load(app, user)
	if err != nil {
		return Principal{}, err
	}
	perks, err := awards.LoadPerks(app, []string{user.Id}, now)
	if err != nil {
		return Principal{}, err
	}
	return Principal{Assignments: a, Perks: perks[user.Id]}, nil
}

// The convenience checks deny privileged access if the database is unavailable.
func Assignments(app core.App, user *core.Record) roles.Assignments {
	a, err := roles.Load(app, user)
	if err != nil {
		app.Logger().Error("load access assignments", "error", err)
		return roles.Assignments{}
	}
	return a
}

func IsStaff(app core.App, user *core.Record) bool { return Assignments(app, user).Staff() }

func CanManageArcade(app core.App, user, arcade *core.Record) bool {
	return arcade != nil && Assignments(app, user).CanManage(arcade.Id)
}

// Analytics returns the full owner view and traffic breakdown separately.
func Analytics(app core.App, viewer *core.Record, arcadeID string, pageViews int64) (full, breakdown bool, err error) {
	a, err := roles.Load(app, viewer)
	if err != nil || viewer == nil || viewer.Collection().Name != "user" || viewer.GetBool("withdrawn") {
		return false, false, err
	}
	if a.CanManage(arcadeID) {
		return true, true, nil
	}
	if pageViews <= 1000 {
		return false, false, nil
	}
	exp, err := xp.LoadCurrentExp(app, viewer.Id)
	return false, err == nil && xp.LevelFromExp(exp) >= AnalyticsLevel, err
}

// NoticeAccess must fail closed on owner lookup errors. A failed lookup
// cannot turn an officially managed arcade into a supporter-managed arcade.
func NoticeAccess(app core.App, user *core.Record, arcadeID string) (Principal, bool, error) {
	p, err := Load(app, user)
	if err != nil {
		return Principal{}, false, err
	}
	if p.CanManage(arcadeID) || !p.supporterTools() {
		return p, p.CanManage(arcadeID), nil
	}
	owners, err := roles.Responders(app, arcadeID, false, 1)
	return p, err == nil && p.CanPostNotice(arcadeID, len(owners) > 0), err
}

// CompatibilityTags is a one-way wire/audit projection. Never use this output
// as policy input. In particular, the developer award never implies admin.
func (p Principal) CompatibilityTags() []string {
	tags := []string{}
	if p.Admin {
		tags = append(tags, "developer")
	}
	if p.Moderator {
		tags = append(tags, "moderator")
	}
	if p.Designer {
		tags = append(tags, "designer")
	}
	if p.Official() {
		tags = append(tags, "arcade_owner")
	}
	if p.Perks.Active {
		if p.FoundingSupporter() {
			tags = append(tags, "founding_supporter")
		} else {
			tags = append(tags, "supporter")
		}
	}
	return tags
}

// DisplayRoles keeps compatibility fields out of authorization paths.
type DisplayRoles struct {
	Tags  []string
	Staff bool
}

func DisplayRolesForUsers(app core.App, ids []string) (map[string]DisplayRoles, error) {
	assignments, err := roles.LoadMany(app, ids)
	if err != nil {
		return nil, err
	}
	perks, err := awards.LoadPerks(app, ids, awards.Now())
	if err != nil {
		return nil, err
	}
	result := make(map[string]DisplayRoles, len(ids))
	for _, id := range ids {
		p := Principal{Assignments: assignments[id], Perks: perks[id]}
		result[id] = DisplayRoles{Tags: p.CompatibilityTags(), Staff: p.Staff()}
	}
	return result, nil
}
