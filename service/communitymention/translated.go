package communitymention

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf16"
)

// TranslatedDocument projects cached text into the same format used by feed
// and detail views. Only the original document can supply a link identity.
// Ambiguous labels remain plain text instead of linking to the wrong profile.
func TranslatedDocument(body string, original []Mention) (Node, []Mention, bool) {
	links := make([]Mention, 0, len(original))
	for _, m := range original {
		token := "@" + m.Label
		if strings.Count(body, token) != 1 {
			continue
		}
		ambiguous := false
		for _, other := range original {
			if other.Start != m.Start && strings.HasPrefix(other.Label, m.Label) {
				ambiguous = true
				break
			}
		}
		if ambiguous {
			continue
		}
		index := strings.Index(body, token)
		m.Start = len(utf16.Encode([]rune(body[:index])))
		m.End = m.Start + len(utf16.Encode([]rune(token)))
		links = append(links, m)
	}
	slices.SortFunc(links, func(a, b Mention) int { return a.Start - b.Start })
	if ValidateRanges(body, links) != nil {
		links = []Mention{}
	}
	raw, err := json.Marshal(DocumentFromText(body, links))
	if err != nil {
		return Node{}, nil, false
	}
	doc, text, mentions, err := ParseDocument(raw)
	return doc, mentions, err == nil && text == body
}
