package awards

import (
	"encoding/json"
	"slices"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

// PerkStatus is the current benefit, independent of whether a trophy is displayed.
type PerkStatus struct {
	Active  bool       `json:"active"`
	Until   *time.Time `json:"until,omitempty"`
	Sources []string   `json:"sources"`
}

func HasSupporterPerks(app core.App, user *core.Record, now time.Time) bool {
	return Perks(app, user, now).Active
}

func Perks(app core.App, user *core.Record, now time.Time) PerkStatus {
	if user == nil || user.GetBool("withdrawn") || user.Collection().Name != "user" {
		return PerkStatus{Sources: []string{}}
	}
	statuses, err := LoadPerks(app, []string{user.Id}, now)
	if err != nil {
		app.Logger().Error("load supporter perks", "error", err)
		return PerkStatus{Sources: []string{}}
	}
	return statuses[user.Id]
}

// LoadPerks supports both a single principal and batched legacy API projections.
// Revocation wins even before launch and during a pause of seasonal issuance.
func LoadPerks(app core.App, ids []string, now time.Time) (map[string]PerkStatus, error) {
	out := make(map[string]PerkStatus, len(ids))
	for _, id := range ids {
		out[id] = PerkStatus{Sources: []string{}}
	}
	if len(ids) == 0 {
		return out, nil
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		User       string `db:"user"`
		Award      string `db:"award"`
		Season     string `db:"season"`
		PerksUntil string `db:"perks_until"`
	}
	err = app.DB().NewQuery(`SELECT r.user, r.award, r.season, r.perks_until FROM user_award r
 JOIN user u ON u.id=r.user AND u.withdrawn=false
 WHERE r.user IN (SELECT value FROM json_each({:ids})) AND r.award IN ({:founding}, {:season}, {:veteran})
 AND (r.revoked_at = '' OR r.revoked_at IS NULL) ORDER BY r.award, r.season`).
		Bind(dbx.Params{"ids": string(raw), "founding": AwardFoundingSupporter, "season": AwardSeasonSupporter, "veteran": AwardVeteranSupporter}).
		All(&rows)
	if err != nil {
		return nil, err
	}
	launched := Launched(now)
	for _, r := range rows {
		if r.Award != AwardFoundingSupporter && !launched {
			continue
		}
		status := out[r.User]
		if r.Award == AwardVeteranSupporter {
			status.Until = nil
		} else {
			until, err := parseLedgerTime(r.PerksUntil)
			if err != nil || until.IsZero() {
				continue
			}
			end := FoundingPerksEnd
			if r.Award == AwardSeasonSupporter {
				var eligible bool
				end, eligible = seasonBenefitEnd(r.Season, now)
				if !eligible {
					continue
				}
			}
			if until.After(end) {
				until = end
			}
			if !now.Before(until) {
				continue
			}
			if !status.Active || (status.Until != nil && until.After(*status.Until)) {
				status.Until = &until
			}
		}
		status.Active = true
		if !slices.Contains(status.Sources, r.Award) {
			status.Sources = append(status.Sources, r.Award)
		}
		out[r.User] = status
	}
	return out, nil
}
