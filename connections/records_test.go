package connections

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func example(t testing.TB, service string) []byte {
	t.Helper()
	b, err := os.ReadFile("../sdk/records/examples/" + service + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSDKContract(t *testing.T) {
	for service, subject := range map[string]string{"maimai": "demo-maimai-player", "orbit-beat": "demo-orbit-player"} {
		raw := example(t, service)
		e, err := ParseEnvelope(raw, service, subject)
		if err != nil || e.Service != service {
			t.Fatalf("could not import %s: %v", service, err)
		}
		clean, err := json.Marshal(e)
		if err != nil || bytes.Contains(clean, []byte(subject)) || bytes.Contains(clean, []byte(`"sub"`)) {
			t.Fatal("external identity escaped projection")
		}
		if _, err = ParseEnvelope(raw, service, "different"); err == nil {
			t.Fatal("wrong subject accepted")
		}
		if _, err = ParseEnvelope(raw, "other-service", subject); err == nil {
			t.Fatal("wrong game accepted")
		}
	}
}

func TestInvalidCardWire(t *testing.T) {
	raw := string(example(t, "maimai"))
	for _, c := range [][2]string{
		{`"sub":`, `"sub":"spoofed","sub":`},
		{`"sub":`, `"Sub":`},
		{`"source":`, `"embed":"<b>markup</b>","source":`},
		{`"rating"`, `"region"`},
		{`"region"`, `"Region"`},
		{`"value": 15342`, `"value": 9007199254740992`},
		{`"value": 15342`, `"value": 1.2`},
		{`"value": 15342`, `"value": false`},
		{`"value": 15342`, `"precision": 2`},
		{`"intl"`, `"\ud800"`},
		{`"2025-12-28T03:00:00Z"`, `"2025-02-31T03:00:00Z"`},
		{`"fields":`, `"recent_plays":null,"fields":`},
		{`"visibility": "public"`, `"visibility":"friends"`},
		{`"musecat-game/maimai/v1"`, `"musecat-game/other/v1"`},
		{`"Sample Track"`, `"Sample Track","too many cells"`},
	} {
		changed := strings.Replace(raw, c[0], c[1], 1)
		if changed == raw {
			t.Fatalf("test fixture missing %s", c[0])
		}
		if _, err := ParseEnvelope([]byte(changed), "maimai", "demo-maimai-player"); err == nil {
			t.Errorf("accepted %s", c[1])
		}
	}
	for _, s := range []string{raw + "{}", raw + strings.Repeat(" ", recordMaxBytes), strings.Replace(raw, "intl", "\xff", 1)} {
		if _, err := ParseEnvelope([]byte(s), "maimai", "demo-maimai-player"); err == nil {
			t.Fatal("invalid document accepted")
		}
	}
}

func TestPublishedViewStripsUnselectedFieldsAndLinkMetadata(t *testing.T) {
	e, err := ParseEnvelope(example(t, "orbit-beat"), "orbit-beat", "demo-orbit-player")
	if err != nil {
		t.Fatal(err)
	}
	e.Source.URL = "https://host.example/person"
	e.RecentPlays.MoreURL = "https://host.example/player"
	e.RecentPlays.Plays[0].Song.ImageURL = "https://host.example/art"
	out, ok := publication(&e, []string{"fields.skill", "recent_plays"}, "Trusted label")
	if !ok || out.Source.Name != "Trusted label" || len(out.Fields) != 1 || out.Player != nil || out.RecentPlays == nil || e.RecentPlays.Plays[0].ID == "" {
		t.Fatal("wrong public projection or original mutated")
	}
	b, _ := json.Marshal(out)
	for _, forbidden := range []string{"host.example", "season_grade", "team", "round-008", "track-7", "7-A", "demo-orbit-player", "Orbit Beat Demo"} {
		if bytes.Contains(b, []byte(forbidden)) {
			t.Errorf("public response included %s", forbidden)
		}
	}
	for _, keys := range [][]string{nil, {}, {"*"}, {"fields.skill", "fields.skill"}, {"fields.new_metric"}, {"sections.rating"}, {"sub"}, {"fields"}} {
		if _, ok := publication(&e, keys, "Trusted label"); ok {
			t.Fatalf("accepted %v", keys)
		}
	}
	e.Visibility = "private"
	if _, ok = publication(&e, []string{"player"}, "Trusted label"); ok {
		t.Fatal("private source published")
	}
}
