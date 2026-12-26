package xp

import (
	"testing"
	"time"
)

func TestProfileContributionSource(t *testing.T) {
	const arcade = "arcade"
	for _, tc := range []struct{ kind, source, venue string }{
		{CheckInKind("2026-05-01"), "attendance", ""},
		{ArcadePublicKind(arcade), "public", arcade},
		{ArcadePublicBackfillKind(arcade, "basic"), "basic", arcade},
		{ArcadeGameEditGrantKind(arcade, time.Now(), []string{"game-id"}), "game", arcade},
		{ArcadeEditGrantKind(arcade, "sns", time.Now()), "sns", arcade},
		{ArcadePhotoSubmissionKind(arcade), "photo", arcade},
		{ArcadePhotoGrantKind(arcade, "image"), "photo", arcade},
		{ArcadeVisitKind("private"), "visit", ""},
		{"xp:passport-reset:case", "passport_adjustment", ""},
		{"xp:passport-merge:case:duplicate", "passport_adjustment", ""},
		{"xp:passport-restore:case", "passport_adjustment", ""},
		{FlagKind("hidden"), "flag", ""},
		{"xp:flag-delete:hidden", "flag", ""},
		{FlagReactionKind("hidden"), "flag_reaction", ""},
		{"xp:flag-reaction-delete:hidden", "flag_reaction", ""},
		{"xp:campaign:campaign-id:game-id", "campaign", ""},
		{"xp:campaign-still-old:campaign-id:game-id", "campaign", ""},
		{"xp:community:post:post-id", "post", ""},
		{"xp:community-revoke:post:post-id", "post", ""},
		{"xp:community:reaction:comment:comment-id", "comment", ""},
		{"xp:community-revoke:reaction:comment:comment-id", "comment", ""},
		{"xp:community:reaction:like-comment:comment-id", "like", ""},
		{"xp:community-revoke:reaction:like-post:post-id", "like", ""},
		{"xp:arcade-edit:future-type:private", "other", ""},
		{"unknown:private", "other", ""},
	} {
		if source, venue := contributionSource(tc.kind); source != tc.source || venue != tc.venue {
			t.Errorf("source(%q) = (%q, %q), want (%q, %q)", tc.kind, source, venue, tc.source, tc.venue)
		}
	}
}
