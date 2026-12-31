package catalognames

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/pocketbase/pocketbase/core"
)

var fields = map[string]string{"ko-KR": "kr", "ja-JP": "jp", "en-US": "en", "zh-CN": "cn", "zh-TW": "tw", "vi-VN": "vi", "id-ID": "idn"}

func Valid(locale string) bool { return fields[locale] != "" }
func Name(r *core.Record, locale string, short bool) string {
	for _, k := range []string{fields[locale], "en", "kr", "jp"} {
		if k == "" {
			continue
		}
		if short {
			if v := strings.TrimSpace(r.GetString(k + "_short")); v != "" {
				return v
			}
		}
		if v := strings.TrimSpace(r.GetString(k)); v != "" {
			return v
		}
	}
	return "Untitled"
}
func Aliases(r *core.Record) []string {
	var out []string
	if json.Unmarshal([]byte(r.GetString("aliases")), &out) != nil || out == nil {
		return []string{}
	}
	return out
}
func Search(r *core.Record) []string {
	out := Aliases(r)
	for _, key := range []string{"en", "kr", "jp", "cn", "tw", "vi", "idn"} {
		for _, suffix := range []string{"", "_short"} {
			if v := strings.TrimSpace(r.GetString(key + suffix)); v != "" && !slices.Contains(out, v) {
				out = append(out, v)
			}
		}
	}
	return out
}
func EnsureSchema(app core.App) error {
	for _, table := range []string{"game_series", "game_series_version"} {
		c, err := app.FindCollectionByNameOrId(table)
		if err != nil {
			return err
		}
		for _, key := range []string{"cn", "tw", "vi", "idn"} {
			for _, suffix := range []string{"", "_short"} {
				if suffix != "" && table != "game_series" {
					continue
				}
				n := key + suffix
				if old := c.Fields.GetByName(n); old != nil {
					if _, ok := old.(*core.TextField); !ok {
						return fmt.Errorf("unexpected %s.%s", table, n)
					}
					continue
				}
				max := 120
				if suffix != "" {
					max = 60
				}
				c.Fields.Add(&core.TextField{Name: n, Max: max})
			}
		}
		if old := c.Fields.GetByName("aliases"); old == nil {
			c.Fields.Add(&core.JSONField{Name: "aliases", MaxSize: 32768})
		} else if _, ok := old.(*core.JSONField); !ok {
			return fmt.Errorf("unexpected %s.aliases", table)
		}
		if err = app.Save(c); err != nil {
			return err
		}
	}
	return nil
}
