package usernotification

import (
	"strings"
	"testing"
)

func TestNewLanguages(t *testing.T) {
	for tag, prefix := range map[string]string{"zh-Hans": "/cn", "zh-Hant": "/tw", "vi": "/vi", "id": "/id"} {
		title, text := communityText("question", CommunityReply, "Tester", tag, 3)
		if Prefix(tag) != prefix || !ValidLanguage(tag) || title == "" || !strings.Contains(text, "Tester") || !strings.Contains(text, "3") {
			t.Fatal(tag, title, text)
		}
	}
	if ValidLanguage("unknown") {
		t.Fatal("unknown language")
	}
}
