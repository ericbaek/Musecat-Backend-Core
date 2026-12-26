package xp

import (
	"sort"
	"strings"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

// SourceStats separates payouts from reversals so a cancelled action is
// visible without overstating the balance.
type SourceStats struct {
	Source  string `json:"source"`
	Grants  int    `json:"grants"`
	Earned  int    `json:"earned"`
	Revoked int    `json:"revoked"`
}

type Breakdown struct {
	Total   int           `json:"total"`
	Level   int           `json:"level"`
	Sources []SourceStats `json:"sources"`
	// Only direct arcade contributions carry an arcade association in this view.
	// Never resolve a visit, community action or flag to identify a venue.
	ArcadeContributions map[string]int `json:"-"`
}

// LoadBreakdown reads the balance and ledger from one SQLite snapshot. A
// missing balance or a legacy starting balance need not match the ledger sum.
func LoadBreakdown(app core.App, userID string) (Breakdown, error) {
	rows, err := app.DB().NewQuery(`
 SELECT COALESCE(l.exp, 0), COALESCE(g.kind, ''), COALESCE(g.diff_exp, 0)
 FROM user u
 LEFT JOIN user_level l ON l.id=u.id
 LEFT JOIN user_level_log g ON g.user=u.id
 WHERE u.id={:user}`).Bind(dbx.Params{"user": userID}).Rows()
	if err != nil {
		return Breakdown{}, err
	}
	defer rows.Close()

	result := Breakdown{Sources: []SourceStats{}, ArcadeContributions: map[string]int{}}
	bySource := make(map[string]SourceStats)
	for rows.Next() {
		var kind string
		var delta int
		if err := rows.Scan(&result.Total, &kind, &delta); err != nil {
			return Breakdown{}, err
		}
		if delta == 0 {
			continue
		}
		source, arcade := contributionSource(strings.TrimSpace(kind))
		stats := bySource[source]
		stats.Source = source
		if delta > 0 {
			stats.Grants++
			stats.Earned += delta
		} else {
			stats.Revoked -= delta
		}
		bySource[source] = stats
		if arcade != "" {
			result.ArcadeContributions[arcade] += delta
		}
	}
	if err := rows.Err(); err != nil {
		return Breakdown{}, err
	}
	result.Level = LevelFromExp(result.Total)
	for _, stats := range bySource {
		result.Sources = append(result.Sources, stats)
	}
	sort.Slice(result.Sources, func(i, j int) bool {
		a, b := result.Sources[i], result.Sources[j]
		if a.Earned != b.Earned {
			return a.Earned > b.Earned
		}
		return a.Source < b.Source
	})
	return result, nil
}

// Use a fixed vocabulary. Raw grant keys can contain private target IDs.
func contributionSource(kind string) (string, string) {
	if arcade, _, ok := ParseArcadePhotoGrant(kind); ok {
		return "photo", arcade
	}
	if arcade, ok := strings.CutPrefix(kind, "xp:arcade-public:"); ok {
		return "public", arcade
	}
	if rest, ok := strings.CutPrefix(kind, "xp:arcade-edit:"); ok {
		part, key, _ := strings.Cut(rest, ":")
		arcade, _, _ := strings.Cut(key, ":")
		switch part {
		case "basic", "game", "hour", "sns", "gtk", "photo", "memo":
			return part, arcade
		}
	}
	switch {
	case strings.HasPrefix(kind, "xp:attendance:service:"):
		return "attendance", ""
	case strings.HasPrefix(kind, "xp:arcade-visit:"):
		return "visit", ""
	case strings.HasPrefix(kind, "xp:passport-reset:"), strings.HasPrefix(kind, "xp:passport-merge:"), strings.HasPrefix(kind, "xp:passport-restore:"):
		return "passport_adjustment", ""
	case strings.HasPrefix(kind, "xp:flag:"), strings.HasPrefix(kind, "xp:flag-delete:"):
		return "flag", ""
	case strings.HasPrefix(kind, "xp:flag-reaction:"), strings.HasPrefix(kind, "xp:flag-reaction-delete:"):
		return "flag_reaction", ""
	case strings.HasPrefix(kind, "xp:campaign:"), strings.HasPrefix(kind, "xp:campaign-still-old:"):
		return "campaign", ""
	case strings.HasPrefix(kind, "xp:community:post:"), strings.HasPrefix(kind, "xp:community-revoke:post:"):
		return "post", ""
	case strings.HasPrefix(kind, "xp:community:reaction:comment:"), strings.HasPrefix(kind, "xp:community-revoke:reaction:comment:"):
		return "comment", ""
	case strings.HasPrefix(kind, "xp:community:reaction:like-"), strings.HasPrefix(kind, "xp:community-revoke:reaction:like-"):
		return "like", ""
	}
	return "other", ""
}
