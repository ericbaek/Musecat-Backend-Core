package usernotification

import "testing"

func TestCommunityTextUnknownFlairUsesFeedTitle(t *testing.T) {
	for _, flair := range []string{"", "info", "future-flair"} {
		for locale, want := range map[string]string{"ko": "피드", "en": "Feed", "ja": "フィード"} {
			for _, kind := range []string{CommunityComment, CommunityReply, CommunityMention} {
				title, _ := communityText(flair, kind, "actor", locale, 2)
				if title != want {
					t.Errorf("%q %s %s title = %q, want %q", flair, locale, kind, title, want)
				}
			}
		}
	}
}
