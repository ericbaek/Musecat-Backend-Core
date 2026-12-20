package community

import (
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/ericbaek/musecat-backend-core/service/communitymention"
)

// Match each class independently: a phone number in a URL or the domain of an
// email can overlap another match. Merge all spans before issuing placeholders.
var privatePatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(?:(?:https?|ftp)://|www\.)[^\s<>"“”]+|(?:[a-z0-9-]+\.)+[a-z]{2,63}(?::[0-9]+)?(?:[/?#][^\s<>"“”]*)?`),
	regexp.MustCompile(`[\pL\pN.!#$%&'*+/=?^_{}|~-]+[@＠][\pL\pN._-]+\.[\pL\pN-]+`),
	regexp.MustCompile(`[@＠][\pL\pM\pN_.-]+`),
	regexp.MustCompile(`(?:\+?82[ .()-]*(?:0[ .()-]*)?|0)[1-9][0-9]?[ .()-]*[0-9]{3,4}[ .-]*[0-9]{4}`),
	regexp.MustCompile(`\+[0-9]{1,3}(?:[ .()-]*[0-9]){7,14}`),
	regexp.MustCompile(`[0-9]{6}[ -]?[1-8][0-9]{6}|[0-9]{4}(?:[ -]?[0-9]{4}){3}|[0-9]{10,}`),
	regexp.MustCompile(`(?:[0-9]{1,3}\.){3}[0-9]{1,3}`),
	regexp.MustCompile(`(?i)(?:실명|성명|이름|주소|카카오톡(?: 아이디)?|카톡(?: 아이디)?|디스코드|discord|kakao(?:talk)?|address|name)[ \t]*[:：=][^\r\n]+`),
	regexp.MustCompile(`(?i)\[\[MC[^\]\r\n]*\]?\]?`),
}

var errMaskedText = errors.New("translation privacy placeholder mismatch")

type maskedField struct {
	field  string
	text   string
	values []string
}

func maskField(name, text string, mentions []communitymention.Mention) (maskedField, error) {
	var spans [][]int
	if len(mentions) > 0 {
		if communitymention.ValidateRanges(text, mentions) != nil {
			return maskedField{}, errMaskedText
		}
		units := utf16.Encode([]rune(text))
		for _, m := range mentions {
			start := len(string(utf16.Decode(units[:m.Start])))
			spans = append(spans, []int{start, start + len("@"+m.Label)})
		}
	}
	for _, pattern := range privatePatterns {
		spans = append(spans, pattern.FindAllStringIndex(text, -1)...)
	}
	slices.SortFunc(spans, func(a, b []int) int { return a[0] - b[0] })
	field := maskedField{field: name}
	var buf strings.Builder
	cursor := 0
	for i := 0; i < len(spans); {
		start, end := spans[i][0], spans[i][1]
		i++
		for i < len(spans) && spans[i][0] < end {
			end = max(end, spans[i][1])
			i++
		}
		buf.WriteString(text[cursor:start])
		buf.WriteString("[[MC" + name + strconv.Itoa(len(field.values)) + "]]")
		field.values = append(field.values, text[start:end])
		cursor = end
	}
	buf.WriteString(text[cursor:])
	field.text = buf.String()
	return field, nil
}

// Tokens are scoped to a field and must be returned once, in order. Build a
// new string so source text that resembles a placeholder is never expanded.
func (f maskedField) restore(text string) (string, error) {
	var buf strings.Builder
	for i, value := range f.values {
		token := "[[MC" + f.field + strconv.Itoa(i) + "]]"
		before, after, ok := strings.Cut(text, token)
		if !ok || strings.Contains(strings.ToUpper(before), "[[MC") {
			return "", errMaskedText
		}
		buf.WriteString(before)
		buf.WriteString(value)
		text = after
	}
	if strings.Contains(strings.ToUpper(text), "[[MC") {
		return "", errMaskedText
	}
	buf.WriteString(text)
	if utf8.RuneCountInString(buf.String()) > 10000 {
		return "", errMaskedText
	}
	return buf.String(), nil
}
