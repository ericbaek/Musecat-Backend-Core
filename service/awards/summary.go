package awards

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"

	"github.com/ericbaek/musecat-backend-core/service/xp"
)

const collectionArcadeVisit = "arcade_visit"

// Summary is everything evaluation needs about one user, read from the ledger.
type Summary struct {
	Season         Season
	Points         map[Domain]int
	SeasonDistinct int
	Lifetime       map[string]int
	Exp            int
	yeppiVisit     bool
}

type ledgerRow struct {
	Kind    string `db:"kind"`
	Diff    int    `db:"diff_exp"`
	Created string `db:"created"`
}

type visitRow struct {
	Arcade    string `db:"arcade"`
	VisitedAt string `db:"visited_at"`
}

// LoadSummary reads one user's ledger and visits for season s.
func LoadSummary(app core.App, userID string, s Season) (Summary, error) {
	sum := Summary{Season: s, Points: map[Domain]int{}, Lifetime: map[string]int{}}
	var rows []ledgerRow
	if err := app.DB().NewQuery("SELECT kind, diff_exp, created FROM " + xp.CollectionUserLevelLog + " WHERE user = {:user}").
		Bind(dbx.Params{"user": userID}).All(&rows); err != nil {
		return sum, fmt.Errorf("load ledger: %w", err)
	}
	start, end := ledgerTime(s.Start), ledgerTime(s.End)
	attendance := map[string]bool{}
	for _, r := range rows {
		inSeason := r.Created >= start && r.Created < end
		d := ClassifyKind(r.Kind)
		if inSeason && d != "" {
			sum.Points[d] += r.Diff
		}
		countLifetime(sum.Lifetime, r, d, attendance)
		// Service check-ins encode the KST day, even when evaluated later.
		if r.Diff > 0 && strings.HasPrefix(r.Kind, xp.CheckInKind("")) && strings.HasSuffix(r.Kind, "-12-18") {
			day := strings.TrimPrefix(r.Kind, xp.CheckInKind(""))
			if _, err := time.Parse(time.DateOnly, day); err == nil {
				sum.yeppiVisit = true
			}
		}
	}
	sum.Lifetime["attendance_streak"] = longestStreak(attendance)

	var visits []visitRow
	if err := app.DB().NewQuery("SELECT arcade, visited_at FROM " + collectionArcadeVisit + " WHERE user = {:user}").
		Bind(dbx.Params{"user": userID}).All(&visits); err != nil {
		return sum, fmt.Errorf("load visits: %w", err)
	}
	all, season := map[string]bool{}, map[string]bool{}
	for _, v := range visits {
		all[v.Arcade] = true
		if v.VisitedAt >= start && v.VisitedAt < end {
			season[v.Arcade] = true
		}
	}
	sum.SeasonDistinct = len(season)
	sum.Lifetime["distinct_arcades"] = len(all)

	if rec, err := app.FindRecordById(xp.CollectionUserLevel, userID); err == nil {
		sum.Exp = rec.GetInt("exp")
	}
	return sum, nil
}

func countLifetime(m map[string]int, r ledgerRow, d Domain, attendance map[string]bool) {
	parts := strings.Split(r.Kind, ":")
	if len(parts) < 2 {
		return
	}
	switch parts[1] {
	case "arcade-public":
		if r.Diff > 0 {
			m["arcades_published"]++
		}
	case "arcade-edit":
		if d == DomainArchive && r.Diff > 0 {
			m["arcade_edits"]++
		}
		if d == DomainPhoto && r.Diff > 0 {
			m["photos"]++
		}
	case "arcade-photo", "arcade-photo-submission":
		if r.Diff > 0 {
			m["photos"]++
		}
	case "flag":
		if r.Diff > 0 {
			m["reports"]++
		}
	case "flag-delete":
		m["reports"]--
	case "attendance":
		if len(parts) >= 4 && r.Diff > 0 {
			attendance[parts[3]] = true
		}
	}
	if d == DomainCatalog {
		m["catalog_points"] += r.Diff
	}
}

// longestStreak returns the longest run of consecutive KST days.
func longestStreak(days map[string]bool) int {
	list := make([]time.Time, 0, len(days))
	for day := range days {
		if t, err := time.ParseInLocation("2006-01-02", day, kst); err == nil {
			list = append(list, t)
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Before(list[j]) })
	best, run := 0, 0
	for i, t := range list {
		if i > 0 && t.Sub(list[i-1]) == 24*time.Hour {
			run++
		} else {
			run = 1
		}
		if run > best {
			best = run
		}
	}
	return best
}

// DomainProgress is one domain's standing in a season.
type DomainProgress struct {
	Domain       Domain `json:"domain"`
	Points       int    `json:"points"`
	Distinct     int    `json:"distinct,omitempty"`
	Tier         Tier   `json:"tier"`
	NextPoints   int    `json:"next_points,omitempty"`
	NextDistinct int    `json:"next_distinct,omitempty"`
	// Percent toward the next tier, or 100 at gold.
	Percent int `json:"percent"`
}

// Progress ranks the summary's season against its criteria.
func (s Summary) Progress(c Criteria) []DomainProgress {
	out := make([]DomainProgress, 0, len(c.Domains))
	for _, dc := range c.Domains {
		distinct := 0
		if dc.Distinct != [3]int{} {
			distinct = s.SeasonDistinct
		}
		p := DomainProgress{Domain: dc.Domain, Points: max(0, s.Points[dc.Domain]), Distinct: distinct}
		p.Tier = dc.TierFor(p.Points, distinct)
		if p.Tier == TierGold {
			p.Percent = 100
		} else {
			p.NextPoints = dc.Points[p.Tier]
			p.NextDistinct = dc.Distinct[p.Tier]
			p.Percent = percent(p.Points, p.NextPoints)
			if p.NextDistinct > 0 {
				p.Percent = min(p.Percent, percent(distinct, p.NextDistinct))
			}
		}
		out = append(out, p)
	}
	return out
}

func percent(have, want int) int {
	if want <= 0 {
		return 100
	}
	return min(100, max(0, have*100/want))
}

// QualifiesSupporter applies the season supporter rule to domain progress.
func QualifiesSupporter(c Criteria, progress []DomainProgress) bool {
	silvers := 0
	for _, p := range progress {
		if p.Tier >= TierSilver {
			silvers++
		}
		if p.Tier == TierGold {
			if dc, ok := c.domain(p.Domain); ok && dc.GoldQualifies {
				return true
			}
		}
	}
	return silvers >= c.SupporterSilvers
}
