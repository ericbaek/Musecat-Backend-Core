package connections

import (
	"bytes"
	"encoding/json"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"
)

// encoding/json also accepts case-insensitive field names, duplicate keys and
// null in place of a scalar. Never turn a missing metric into a real zero.
func validWire(data []byte) bool {
	if !utf8.Valid(data) || !pairedSurrogates(data) {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if !validToken(d, "", 0) {
		return false
	}
	_, err := d.Token()
	return err == io.EOF
}
func validToken(d *json.Decoder, key string, depth int) bool {
	if depth > 12 {
		return false
	}
	t, err := d.Token()
	if err != nil {
		return false
	}
	metric := key == "value" || key == "cell"
	switch v := t.(type) {
	case json.Delim:
		if metric {
			return false
		}
		switch v {
		case '{':
			seen := map[string]bool{}
			for d.More() {
				name, err := d.Token()
				k, ok := name.(string)
				if err != nil || !ok || k == "" || seen[k] || strings.IndexFunc(k, func(r rune) bool { return (r < 'a' || r > 'z') && r != '_' }) >= 0 || !validToken(d, k, depth+1) {
					return false
				}
				seen[k] = true
			}
			if key == "fields" && !seen["value"] {
				return false
			}
			end, err := d.Token()
			return err == nil && end == json.Delim('}')
		case '[':
			element := key
			if key == "rows" {
				element = "row"
			} else if key == "row" {
				element = "cell"
			}
			for d.More() {
				if !validToken(d, element, depth+1) {
					return false
				}
			}
			end, err := d.Token()
			return err == nil && end == json.Delim(']')
		}
	case nil:
		return metric
	case string:
		if key == "played_at" && !dateTime.MatchString(v) {
			return false
		}
		return metric || strings.TrimSpace(v) != ""
	case json.Number:
		return true
	}
	return false
}

// The JSON decoder substitutes malformed UTF-16 escapes. Reject them before
// comparing an externally supplied subject with the authenticated account.
func pairedSurrogates(raw []byte) bool {
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' {
			continue
		}
		i++
		if i+4 >= len(raw) || raw[i] != 'u' {
			continue
		}
		code, err := strconv.ParseUint(string(raw[i+1:i+5]), 16, 16)
		if err != nil {
			return false
		}
		i += 4
		if code < 0xd800 || code > 0xdfff {
			continue
		}
		if code >= 0xdc00 || i+6 >= len(raw) || raw[i+1] != '\\' || raw[i+2] != 'u' {
			return false
		}
		low, err := strconv.ParseUint(string(raw[i+3:i+7]), 16, 16)
		if err != nil || low < 0xdc00 || low > 0xdfff {
			return false
		}
		i += 6
	}
	return true
}
