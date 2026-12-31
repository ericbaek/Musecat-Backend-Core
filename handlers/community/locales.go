package community

import (
	"github.com/ericbaek/musecat-backend-core/service/communitymention"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/pocketbase/pocketbase/core"
)

var protectedText = regexp.MustCompile(`\[\[MC[TB][0-9]+\]\]|https?://\S+|[@＠#][\pL\pN_.-]+`)

// Classify the prose, not arcade mentions or the parent's language. Latin game
// names and scores are common in both Korean and Japanese captions.
func SourceLocale(s SourceContent) string {
	if s.locale != "" {
		return s.locale
	}
	var ko, kana, han, latin int
	prose := protectedText.ReplaceAllString(s.Title+" "+s.Body, "")
	for _, r := range prose {
		switch {
		case unicode.Is(unicode.Hangul, r):
			ko++
		case unicode.In(r, unicode.Hiragana, unicode.Katakana):
			kana++
		case unicode.Is(unicode.Han, r):
			han++
		case unicode.Is(unicode.Latin, r):
			latin++
		}
	}
	switch {
	case kana > ko:
		return "ja-JP"
	case ko > 0:
		return "ko-KR"
	case han > 0:
		if strings.ContainsAny(prose, "這個們來臺灣體遊戲機廳歡嗎還發現練習實績錄邊點開過裡請幫謝為時國與說寫樂難麼學買場數") {
			return "zh-TW"
		}
		return "zh-CN"
	case latin > 0:
		prose = strings.ToLower(prose)
		if strings.ContainsAny(prose, "ăâđêôơưạảấầẩẫậắằẳẵặẹẻẽếềểễệỉịọỏốồổỗộớờởỡợụủứừửữựỳỵỷỹ") {
			return "vi-VN"
		}
		for _, word := range strings.Fields(prose) {
			switch strings.Trim(word, ".!?,") {
			case "saya", "aku", "kamu", "yang", "tidak", "bisa", "banget", "sudah", "belum", "terima", "kasih", "dengan", "ini", "untuk", "gimana", "akhirnya":
				return "id-ID"
			}
		}

		return "en-US"
	default:
		return OriginalLocale
	}
}

var feedLocales = []string{"ko-KR", "en-US", "ja-JP", "zh-CN", "zh-TW", "vi-VN", "id-ID"}

func TranslationTargets(locale string) []string {
	var targets []string
	for _, key := range feedLocales {
		if key != locale {
			targets = append(targets, key)
		}
	}
	return targets
}

// The missing key encodes the original. Legacy three-language caches remain
// readable until replaced, even if script detection has improved since then.
func servedContent(record *core.Record, source SourceContent, requested string) (LocalizedContent, string, bool) {
	original := LocalizedContent{Title: source.Title, Body: source.Body}
	fallback := SourceLocale(source)
	if !translationsPublic() || !inTranslationWindow(record) {
		return original, fallback, false
	}
	cached := decodeTranslations(record)
	if record.GetString("translation_status") != "ready" && (len(cached) != 2 || record.GetString("original_hash") != contentHash(source.Title, source.Body)) {
		return original, fallback, false
	}
	locales := feedLocales
	if len(cached) == 2 {
		locales = feedLocales[:3]
	}
	if len(cached) != len(locales)-1 {
		return original, fallback, false
	}
	missing := ""
	for _, key := range locales {
		value, ok := cached[key]
		if !ok {
			if missing != "" {
				return original, fallback, false
			}
			missing = key
			continue
		}
		if (value.Body == "") != (source.Body == "") || (value.Title == "") != (source.Title == "") {
			return original, fallback, false
		}
	}
	if value, ok := cached[requested]; ok {
		return value, missing, true
	}
	return original, missing, false
}

func translationWindow() (time.Time, time.Time, error) {
	day := os.Getenv("MUSECAT_TRANSLATION_KST_DATE")
	if day == "" {
		return time.Time{}, time.Time{}, nil
	}
	start, err := time.ParseInLocation("2006-01-02", day, time.FixedZone("KST", 9*60*60))
	return start.UTC(), start.AddDate(0, 0, 1).UTC(), err
}
func inTranslationWindow(record *core.Record) bool {
	start, end, err := translationWindow()
	created := record.GetDateTime("created").Time()
	return err == nil && (start.IsZero() || (!created.Before(start) && created.Before(end)))
}

func detectOriginal(source SourceContent, mentions []communitymention.Mention) string {
	title, _ := maskField("T", source.Title, nil)
	body, err := maskField("B", source.Body, mentions)
	if err != nil {
		return SourceLocale(source)
	}
	return SourceLocale(SourceContent{Title: title.text, Body: body.text})
}
