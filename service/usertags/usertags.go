// Package usertags reads the legacy role tags on a user record. Users carry
// them in two fields, "tag" (older) and "tags"; both count, compared trimmed
// and case-insensitively.
package usertags

import (
	"slices"
	"strings"

	"github.com/pocketbase/pocketbase/core"
)

// Staff tags: the Musecat team ("developer") and moderators.
var Staff = []string{"developer", "moderator"}

// Normalized returns the user's tags from both fields, lowercased, trimmed
// and without duplicates.
func Normalized(user *core.Record) []string {
	if user == nil {
		return nil
	}
	var out []string
	for _, field := range []string{"tag", "tags"} {
		for _, tag := range user.GetStringSlice(field) {
			if t := strings.ToLower(strings.TrimSpace(tag)); t != "" && !slices.Contains(out, t) {
				out = append(out, t)
			}
		}
	}
	return out
}

// Has reports whether user carries any of tags (compared case-insensitively).
func Has(user *core.Record, tags ...string) bool {
	for _, t := range Normalized(user) {
		for _, want := range tags {
			if strings.EqualFold(t, strings.TrimSpace(want)) {
				return true
			}
		}
	}
	return false
}

// HasAny reports whether user carries a tag in the set.
func HasAny(user *core.Record, set map[string]struct{}) bool {
	for _, t := range Normalized(user) {
		if _, ok := set[t]; ok {
			return true
		}
	}
	return false
}

// IsStaff reports the developer or moderator tag.
func IsStaff(user *core.Record) bool { return Has(user, Staff...) }
