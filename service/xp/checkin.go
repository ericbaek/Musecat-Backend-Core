package xp

import (
	"time"

	"github.com/ericbaek/musecat-backend-core/service/contribution"
	"github.com/pocketbase/pocketbase/core"
)

type CheckInResult struct {
	Outcome          string      `json:"outcome"`
	CheckedIn        bool        `json:"checked_in"`
	AlreadyCheckedIn bool        `json:"already_checked_in"`
	GainedExp        int         `json:"gained_exp"`
	Exp              int         `json:"exp"`
	Level            int         `json:"level"`
	Day              string      `json:"day"`
	Feedback         ExpFeedback `json:"xp_feedback"`
}

// CheckInTx shares the caller's transaction with profile creation or a daily visit.
func CheckInTx(app core.App, userID string, now time.Time) (CheckInResult, error) {
	result := CheckInResult{Day: KSTDay(now)}
	eligible, err := IsExpEligible(app, userID)
	if err != nil {
		return CheckInResult{}, err
	}
	if !eligible {
		result.Outcome = "profile_incomplete"
		if contribution.IsExternal(app) {
			result.Outcome = "disabled"
		}
		result.Exp, err = LoadCurrentExp(app, userID)
	} else {
		const reward = 1
		result.Exp, result.CheckedIn, err = awardEligibleExpTx(app, userID, CheckInKind(result.Day), reward, 0)
		if result.CheckedIn {
			result.Outcome = "granted"
			result.GainedExp = reward
		} else {
			result.Outcome = "already_checked_in"
			result.AlreadyCheckedIn = true
		}
	}
	if err != nil {
		return CheckInResult{}, err
	}
	result.Level = LevelFromExp(result.Exp)
	result.Feedback = BuildExpFeedback(result.Exp-result.GainedExp, result.Exp)
	return result, nil
}
