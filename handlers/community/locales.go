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
	for _, r := range protectedText.ReplaceAllString(s.Title+" "+s.Body, "") {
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
	case kana > ko || ko == 0 && han > 0:
		return "ja-JP"
	case ko > 0:
		return "ko-KR"
	case latin > 0:
		return "en-US"
	default:
		return OriginalLocale
	}
}

func TranslationTargets(locale string) []string {
	switch locale {
	case "en-US":
		return []string{"ko-KR", "ja-JP"}
	case "ja-JP":
		return []string{"ko-KR", "en-US"}
	default:
		return []string{"en-US", "ja-JP"}
	}
}

// Original_locale is a legacy Korean-only select. The two cached keys uniquely
// identify the source without rewriting the original or migrating prior rows.
func servedContent(record *core.Record, source SourceContent, requested string) (LocalizedContent, string, bool) {
	original := LocalizedContent{Title: source.Title, Body: source.Body}
	fallback := SourceLocale(source)
	if record.GetString("translation_status") != "ready" || !translationsPublic() || !inTranslationWindow(record) {
		return original, fallback, false
	}
	cached := decodeTranslations(record)
	if len(cached) != 2 {
		return original, fallback, false
	}
	for _, locale := range []string{"ko-KR", "en-US", "ja-JP"} {
		if _, ok := cached[locale]; ok {
			continue
		}
		for _, key := range TranslationTargets(locale) {
			value, ok := cached[key]
			if !ok || (value.Body == "") != (source.Body == "") || (value.Title == "") != (source.Title == "") {
				return original, fallback, false
			}
		}
		if value, ok := cached[requested]; ok {
			return value, locale, true
		}
		return original, locale, false
	}
	return original, fallback, false
}

func translationWindow() (time.Time, time.Time, error) {
	day := os.Getenv("MUSECAT_TRANSLATION_KST_DATE")
	if day == "" {
		return time.Time{}, time.Time{}, nil
	}
	day, since := strings.CutSuffix(day, "+")
	start, err := time.ParseInLocation("2006-01-02", day, time.FixedZone("KST", 9*60*60))
	if since {
		return start.UTC(), time.Time{}, err
	}
	return start.UTC(), start.AddDate(0, 0, 1).UTC(), err
}
func inTranslationWindow(record *core.Record) bool {
	start, end, err := translationWindow()
	created := record.GetDateTime("created").Time()
	return err == nil && (start.IsZero() || (!created.Before(start) && (end.IsZero() || created.Before(end))))
}

func detectOriginal(source SourceContent, mentions []communitymention.Mention) string {
	title, _ := maskField("T", source.Title, nil)
	body, err := maskField("B", source.Body, mentions)
	if err != nil {
		return SourceLocale(source)
	}
	return SourceLocale(SourceContent{Title: title.text, Body: body.text})
}
