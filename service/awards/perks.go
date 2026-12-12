package awards

import (
	"strings"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

// PerkStatus is the supporter perk state shown to the user.
type PerkStatus struct {
	Active bool `json:"active"`
	// Until is when perks end; nil with Active means no end (veteran).
	Until   *time.Time `json:"until,omitempty"`
	Sources []string   `json:"sources"`
}

func hasLegacySupporterTag(user *core.Record) bool {
	if user == nil {
		return false
	}
	for _, field := range []string{"tag", "tags"} {
		for _, tag := range user.GetStringSlice(field) {
			switch strings.ToLower(strings.TrimSpace(tag)) {
			case "supporter", "founding_supporter":
				return true
			}
		}
	}
	return false
}

// HasSupporterPerks reports whether user currently has supporter perks: the
// 300 m check-in radius, game tools and notices (with their level gates), and
// bot keys. Before launch it is the legacy supporter tag check.
func HasSupporterPerks(app core.App, user *core.Record, now time.Time) bool {
	return Perks(app, user, now).Active
}

// Perks returns the full supporter perk status.
func Perks(app core.App, user *core.Record, now time.Time) PerkStatus {
	status := PerkStatus{Sources: []string{}}
	if user == nil {
		return status
	}
	legacy := hasLegacySupporterTag(user)
	if !Launched(now) {
		if legacy {
			status.Active = true
			status.Sources = append(status.Sources, AwardFoundingSupporter)
		}
		return status
	}
	if legacy && now.Before(FoundingPerksEnd) {
		until := FoundingPerksEnd
		status.Active, status.Until = true, &until
		status.Sources = append(status.Sources, AwardFoundingSupporter)
	}
	if _, err := app.FindCollectionByNameOrId(CollectionUserAward); err != nil {
		return status
	}
	var rows []struct {
		Award      string `db:"award"`
		PerksUntil string `db:"perks_until"`
	}
	err := app.DB().NewQuery("SELECT award, perks_until FROM " + CollectionUserAward +
		" WHERE user = {:user} AND award IN ({:founding}, {:season}, {:veteran}) AND (revoked_at = '' OR revoked_at IS NULL)").
		Bind(dbx.Params{"user": user.Id, "founding": AwardFoundingSupporter, "season": AwardSeasonSupporter, "veteran": AwardVeteranSupporter}).
		All(&rows)
	if err != nil {
		return status
	}
	for _, r := range rows {
		if r.Award == AwardVeteranSupporter {
			status.Active, status.Until = true, nil
			status.Sources = appendUnique(status.Sources, r.Award)
			continue
		}
		until, err := parseLedgerTime(r.PerksUntil)
		if err != nil || until.IsZero() || !now.Before(until) {
			continue
		}
		status.Sources = appendUnique(status.Sources, r.Award)
		if !status.Active {
			status.Active, status.Until = true, &until
		} else if status.Until != nil && until.After(*status.Until) {
			status.Until = &until
		}
	}
	return status
}

func appendUnique(list []string, v string) []string {
	for _, x := range list {
		if x == v {
			return list
		}
	}
	return append(list, v)
}
