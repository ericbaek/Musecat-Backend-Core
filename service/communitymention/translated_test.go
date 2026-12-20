package communitymention

import (
	"strings"
	"testing"
)

func TestTranslatedDocument(t *testing.T) {
	original := []Mention{{Kind: "user", ID: "123456789012345", Label: "abc", Start: 0, End: 4}, {Kind: "arcade", ID: "abcdefghijklmno", Label: "오락실", Start: 5, End: 9}}
	_, links, ok := TranslatedDocument("🎮 @오락실\nHi @abc!", original)
	if !ok || len(links) != 2 || links[0].Start != 3 || links[1].Start != 11 || links[1].ID != original[0].ID {
		t.Fatal(links)
	}
	_, links, ok = TranslatedDocument("@abc @abc @fake", original)
	if !ok || len(links) != 0 {
		t.Fatal(links)
	}
	if _, _, ok = TranslatedDocument(strings.Repeat("a", 10001), nil); ok {
		t.Fatal("oversize document accepted")
	}
}
