package user

import (
	"encoding/json"
	"github.com/pocketbase/pocketbase/core"
	"testing"
)

func TestProfileSeriesLocaleWire(t *testing.T) {
	c := core.NewBaseCollection("game_series")
	keys := []string{"cn_short", "tw_short", "vi_short", "idn_short"}
	for _, k := range keys {
		c.Fields.Add(&core.TextField{Name: k})
	}
	r := core.NewRecord(c)
	for _, k := range keys {
		r.Set(k, "short-"+k)
	}
	b, err := json.Marshal(exportProfileSeries(r))
	if err != nil {
		t.Fatal(err)
	}
	var obj map[string]any
	if err = json.Unmarshal(b, &obj); err != nil {
		t.Fatal(err)
	}
	for _, k := range keys {
		if obj[k] != "short-"+k {
			t.Error(k)
		}
	}
}
