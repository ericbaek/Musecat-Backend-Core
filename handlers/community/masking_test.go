package community

import (
	"strings"
	"testing"

	"github.com/ericbaek/musecat-backend-core/service/communitymention"
)

func TestMaskContactsAndKeepGameNotation(t *testing.T) {
	const prefix = "SSS+ 100.5100% 14+ BT-C D24 BP 12 #maimai "
	for _, value := range []string{
		"p.l+music@example.org", "유저@example.kr", "@player_1", "@한글닉네임", "＠player", "www.example.org/p?q=abc", "example.org/a", "https://example.org/item?who=@player&phone=010-1234-5678",
		"01012345678", "010-1234-5678", "02 123 4567", "+82 (0)10 1234 5678", "+1 (202) 555-0123", "192.0.2.15", "900101-1234567", "1111 2222 3333 4444", "카톡: abc123", "주소: 테스트로 99", "이름: 홍길동", "[[MCB0]]",
	} {
		masked, err := maskField("B", prefix+value, nil)
		if err != nil || masked.text != prefix+"[[MCB0]]" {
			t.Errorf("mask failed for %q: %q", value, masked.text)
		}
		if got, err := masked.restore(masked.text); err != nil || got != prefix+value {
			t.Errorf("round trip failed for %q", value)
		}
	}
}
func TestMaskStructuredMentionAndRejectAlteredTokens(t *testing.T) {
	input := "🎮 @테스트 게임장\n@player @player"
	field, err := maskField("B", input, []communitymention.Mention{{Start: 3, End: 11, Label: "테스트 게임장", ID: "abcdefghijklmno", Kind: "arcade"}})
	if err != nil || field.text != "🎮 [[MCB0]]\n[[MCB1]] [[MCB2]]" {
		t.Fatal(field.text, err)
	}
	for _, bad := range []string{"", "[[MCB1]][[MCB0]][[MCB2]]", field.text + "[[MCB3]]", field.text + field.text, strings.Replace(field.text, "MCB", "MCT", 1)} {
		if got, err := field.restore(bad); err == nil || got != "" {
			t.Fatal("restored malformed placeholders")
		}
	}
	if _, err := maskField("B", input, []communitymention.Mention{{Label: "wrong"}}); err == nil {
		t.Fatal("accepted invalid source range")
	}
}

func TestSourceExcludesMultiwordArcade(t *testing.T) {
	s := SourceContent{Body: "Great place @테스트 게임장"}
	s.locale = detectOriginal(s, []communitymention.Mention{{Start: 12, End: 20, Label: "테스트 게임장", ID: "abcdefghijklmno", Kind: "arcade"}})
	if SourceLocale(s) != "en-US" {
		t.Fatal(s.locale)
	}
}
