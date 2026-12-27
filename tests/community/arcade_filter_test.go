package community_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/ericbaek/musecat-backend-core/service/communitymention"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

func TestArcadeAchievementFilter(t *testing.T) {
	app := newCommunityTestApp(t)
	defer app.Cleanup()
	token, author := createCommunityUser(t, app)
	other, _ := createCommunityUser(t, app)
	save := func(record *core.Record) {
		t.Helper()
		if err := app.Save(record); err != nil {
			t.Fatal(err)
		}
	}
	record := func(name string) *core.Record {
		t.Helper()
		c, err := app.FindCollectionByNameOrId(name)
		if err != nil {
			t.Fatal(err)
		}
		return core.NewRecord(c)
	}
	game := func(name string) string {
		g := record("game_series")
		g.Set("en", name)
		save(g)
		return g.Id
	}
	const label = "Same Name"
	venue := func() *core.Record {
		a := record("arcade")
		a.Set("country", "KR")
		a.Set("timezone", "Asia/Seoul")
		save(a)
		basic := record("arcade_basic")
		basic.Set("arcade", a.Id)
		basic.Set("name", label)
		save(basic)
		a.Set("public", true)
		a.Set("basic", basic.Id)
		save(a)
		return a
	}
	a, b, empty := venue(), venue(), venue()
	first, second, excluded := game("First"), game("Second"), game("Other")
	create := func(actor, series, flair string, tags ...string) string {
		t.Helper()
		var mentions []communitymention.Mention
		body := ""
		for _, id := range tags {
			if body != "" {
				body += " "
			}
			start := len(body)
			body += "@" + label
			mentions = append(mentions, communitymention.Mention{Kind: "arcade", ID: id, Label: label, Start: start, End: len(body)})
		}
		fields := map[string]string{"game_series": series, "flair": flair, "body": "@" + label}
		if len(tags) > 0 {
			raw, err := json.Marshal(mentions)
			if err != nil {
				t.Fatal(err)
			}
			fields["body"], fields["mentions"] = body, string(raw)
		}
		res := achievementRequest(t, app, "POST", "", actor, fields, 1)
		data := decodeBody(t, res)
		if res.StatusCode != http.StatusCreated {
			t.Fatal(res.StatusCode, data)
		}
		return data["id"].(string)
	}
	check := func(query, venueID string, total int, games []string, ids ...string) {
		t.Helper()
		res := communityRequest(t, app, "GET", "/community/posts?"+query, "", "")
		data := decodeBody(t, res)
		if res.StatusCode != 200 || data["total"] != float64(total) || !strings.Contains(res.Header.Get("Cache-Control"), "no-store") {
			t.Fatalf("%s: %d %#v", query, res.StatusCode, data)
		}
		meta, ok := data["arcade"].(map[string]any)
		if !ok || meta["id"] != venueID || meta["name"] != label {
			t.Fatalf("%s: wrong arcade %#v", query, data["arcade"])
		}
		var gotGames, gotIDs []string
		for _, g := range data["game_series_ids"].([]any) {
			gotGames = append(gotGames, g.(string))
		}
		for _, item := range data["items"].([]any) {
			gotIDs = append(gotIDs, item.(map[string]any)["id"].(string))
		}
		slices.Sort(games)
		if !slices.Equal(gotGames, games) || !slices.Equal(gotIDs, ids) {
			t.Fatalf("%s: games %v want %v, posts %v want %v", query, gotGames, games, gotIDs, ids)
		}
	}
	path := "arcade=" + a.Id
	check(path, a.Id, 0, nil)
	older := create(token, first, "achievement", a.Id, a.Id)
	shared := create(other, second, "achievement", a.Id, b.Id)
	create(token, excluded, "achievement", b.Id)
	create(token, excluded, "achievement")
	create(token, excluded, "tip", a.Id)
	removed := create(token, excluded, "achievement", a.Id)
	expectSocialStatus(t, app, "DELETE", "/community/post?id="+removed, "", token, 204)
	missingPhoto := create(token, excluded, "achievement", a.Id)
	if _, err := app.DB().NewQuery("UPDATE community_post SET photos='[]' WHERE id={:id}").Bind(dbx.Params{"id": missingPhoto}).Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB().NewQuery("UPDATE community_post SET created='2025-10-01 00:00:00.000Z' WHERE id={:id}").Bind(dbx.Params{"id": older}).Execute(); err != nil {
		t.Fatal(err)
	}
	expectSocialStatus(t, app, "PUT", "/community/post/like?id="+older, "", other, 200)
	games := []string{first, second}
	check(path, a.Id, 2, games, shared, older)
	check(path+"&flair=achievement&has_images=true&sort=newest&per_page=1", a.Id, 2, games, shared)
	check(path+"&per_page=1&page=2", a.Id, 2, games, older)
	check(path+"&sort=popular&per_page=1", a.Id, 2, games, older)
	check(path+"&game_series="+first, a.Id, 1, games, older)
	check(path+"&author="+author.Id, a.Id, 1, []string{first}, older)
	check(path+"&game_series="+excluded, a.Id, 0, games)
	check("arcade="+empty.Id, empty.Id, 0, nil)
	for _, invalid := range []string{"arcade=", "arcade=%20", path + "&arcade=" + b.Id, path + "&flair=info"} {
		expectSocialStatus(t, app, "GET", "/community/posts?"+invalid, "", "", 400)
	}
	expectSocialStatus(t, app, "GET", "/community/posts?arcade=unknown", "", "", 404)
	for _, key := range []string{"public", "closed"} {
		a.Set(key, key == "closed")
		save(a)
		for _, who := range []string{"", token} {
			expectSocialStatus(t, app, "GET", "/community/posts?"+path, "", who, 404)
		}
		a.Set(key, key == "public")
		save(a)
	}
	// Removing the mention updates the scoped feed without moving or duplicating the original.
	res := communityRequest(t, app, "PUT", "/community/post?id="+shared, fmt.Sprintf(`{"body":"untagged","flair":"achievement","game_series":%q,"mentions":[]}`, second), other)
	if res.StatusCode != http.StatusOK {
		t.Fatal(res.StatusCode, decodeBody(t, res))
	}
	res.Body.Close()
	check(path, a.Id, 1, []string{first}, older)
	global := decodeBody(t, communityRequest(t, app, "GET", "/community/posts?flair=achievement&has_images=true", "", ""))
	if _, ok := global["arcade"]; ok || global["total"] != float64(4) {
		t.Fatalf("global feed was scoped: %#v", global)
	}
}
