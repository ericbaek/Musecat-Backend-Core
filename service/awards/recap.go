package awards

import (
	"time"

	"github.com/pocketbase/pocketbase/core"
)

// EarnedBetween lists a user's unrevoked awards earned in [start, end), drawn
// the same way as on their profile. Hidden feats are included and flagged by
// IsHiddenFeat; callers decide whether the viewer may see them.
func EarnedBetween(app core.App, userID string, start, end time.Time) ([]AwardView, error) {
	out := []AwardView{}
	if _, err := app.FindCollectionByNameOrId(CollectionUserAward); err != nil {
		return out, nil
	}
	recs, err := listAwards(app, userID, false)
	if err != nil {
		return nil, err
	}
	for _, v := range awardViews(recs) {
		if v.Badge == nil || v.EarnedAt.Before(start) || !v.EarnedAt.Before(end) {
			continue
		}
		out = append(out, v)
	}
	return out, nil
}

// IsHiddenFeat reports whether an award is a feat whose condition stays secret.
func IsHiddenFeat(award string) bool {
	f, ok := featByKey(award)
	return ok && f.Hidden
}
