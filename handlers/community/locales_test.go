package community

import "testing"

func TestFeedLocales(t *testing.T) {
	for key, body := range map[string]string{"ko-KR": "게임", "en-US": "This game is fun!", "ja-JP": "楽しいです", "zh-CN": "这个游戏很好玩", "zh-TW": "這個遊戲很好玩", "vi-VN": "Trò chơi thú vị", "id-ID": "Saya suka game ini"} {
		if got := SourceLocale(SourceContent{Body: body}); got != key {
			t.Errorf("%s got %s", key, got)
		}
		targets := TranslationTargets(key)
		if len(targets) != 6 {
			t.Fatal(targets)
		}
		for _, target := range targets {
			if target == key {
				t.Fatal(key)
			}
		}
	}
}
