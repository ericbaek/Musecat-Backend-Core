package community_test

import (
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

func TestCommunityPostsInfoFilter(t *testing.T) {
	app := newCommunityTestApp(t)
	defer app.Cleanup()
	token, author := createCommunityUser(t, app)
	other, _ := createCommunityUser(t, app)
	collection, err := app.FindCollectionByNameOrId("game_series")
	if err != nil {
		t.Fatal(err)
	}
	game := func(name string) string {
		t.Helper()
		record := core.NewRecord(collection)
		record.Set("en", name)
		if err := app.Save(record); err != nil {
			t.Fatal(err)
		}
		return record.Id
	}
	a, b, c, d := game("First"), game("Second"), game("Other author"), game("Excluded")
	flairs := map[string]string{}
	create := func(actor, flair, series string, photos int) string {
		t.Helper()
		fields := map[string]string{"game_series": series, "flair": flair, "body": "본문"}
		res := achievementRequest(t, app, "POST", "", actor, fields, photos)
		data := decodeBody(t, res)
		if res.StatusCode != http.StatusCreated || data["flair"] != flair || data["game_series"] != series {
			t.Fatalf("create %s: %d %#v", flair, res.StatusCode, data)
		}
		id := data["id"].(string)
		flairs[id] = flair
		// Use distinct timestamps so page expectations never depend on random IDs.
		created := fmt.Sprintf("2026-01-02 12:00:%02d.000Z", len(flairs))
		if _, err := app.DB().NewQuery("UPDATE community_post SET created={:created} WHERE id={:id}").
			Bind(dbx.Params{"created": created, "id": id}).Execute(); err != nil {
			t.Fatal(err)
		}
		return id
	}
	tip := create(token, "tip", a, 1)
	news := create(token, "news", b, 1)
	text := create(token, "tip", b, 0)
	textOnly := game("Text only")
	plain := create(token, "tip", textOnly, 0)
	general := create(token, "news", "", 0)
	foreign := create(other, "news", c, 1)
	create(token, "question", d, 1)
	removed := create(token, "tip", d, 1)
	expectSocialStatus(t, app, "DELETE", "/community/post?id="+removed, "", token, 204)
	expectSocialStatus(t, app, "PUT", "/community/post/like?id="+tip, "", other, 200)

	check := func(query string, total, pages int, games []string, ids ...string) {
		t.Helper()
		res := communityRequest(t, app, "GET", "/community/posts?"+query, "", "")
		data := decodeBody(t, res)
		if res.StatusCode != 200 || data["total"] != float64(total) || data["last_page"] != float64(pages) {
			t.Fatalf("%s: status %d, page %#v", query, res.StatusCode, data)
		}
		if _, ok := data["author_received_like_count"]; ok {
			t.Fatalf("%s: unexpected achievement gallery count", query)
		}
		gotGames := data["game_series_ids"].([]any)
		slices.Sort(games)
		if !slices.EqualFunc(gotGames, games, func(got any, want string) bool { return got == want }) {
			t.Fatalf("%s: games %v, want %v", query, gotGames, games)
		}
		items := data["items"].([]any)
		if len(items) != len(ids) {
			t.Fatalf("%s: got %d items, want %d", query, len(items), len(ids))
		}
		for i, id := range ids {
			item := items[i].(map[string]any)
			if item["id"] != id || item["flair"] != flairs[id] {
				t.Fatalf("%s: item %d got %v/%v, want %s/%s", query, i, item["id"], item["flair"], id, flairs[id])
			}
		}
	}
	all := []string{a, b, c, textOnly}
	check("flair=info", 6, 1, all, foreign, general, plain, text, news, tip)
	check("flair=tip", 3, 1, []string{a, b, textOnly}, plain, text, tip)
	check("flair=news", 3, 1, []string{b, c}, foreign, general, news)
	owner := "flair=info&author=" + author.Id
	check(owner+"&has_images=true", 2, 1, []string{a, b}, news, tip)
	for _, sort := range []string{"newest", "popular"} {
		base := "flair=info&sort=" + sort
		check(base+"&game_series="+b, 2, 1, all, text, news)
		check(base+"&game_series="+d, 0, 0, all)
		check(base+"&author="+author.Id+"&has_images=true&game_series="+a, 1, 1, []string{a, b}, tip)
		query := base + "&game_series=" + a + "&game_series=" + b + "&per_page=2"
		want := []string{text, news, tip}
		if sort == "popular" {
			want = []string{tip, text, news}
		}
		check(query+"&page=1", 3, 2, all, want[:2]...)
		check(query+"&page=2", 3, 2, all, want[2])
	}
	for _, query := range []string{"flair=unknown", "flair=tip,news", "flair=info&game_series="} {
		expectSocialStatus(t, app, "GET", "/community/posts?"+query, "", "", 400)
	}
}

func TestCommunityInfoIsListOnly(t *testing.T) {
	app := newCommunityTestApp(t)
	defer app.Cleanup()
	token, _ := createCommunityUser(t, app)
	res := communityRequest(t, app, "POST", "/community/post", `{"flair":"tip","body":"원본"}`, token)
	id := decodeBody(t, res)["id"].(string)
	path := "/community/post?id=" + id
	bad := `{"flair":"info","body":"수정"}`
	expectSocialStatus(t, app, "POST", "/community/post", bad, token, 400)
	expectSocialStatus(t, app, "PUT", path, bad, token, 400)
	for _, method := range []string{"POST", "PUT"} {
		res = achievementRequest(t, app, method, id, token, map[string]string{"flair": "info", "body": "수정"}, 1)
		res.Body.Close()
		if res.StatusCode != 400 {
			t.Fatalf("multipart %s info status %d", method, res.StatusCode)
		}
	}
	detail := decodeBody(t, communityRequest(t, app, "GET", path, "", ""))
	if detail["flair"] != "tip" || detail["body"] != "원본" {
		t.Fatalf("invalid edit changed post: %#v", detail)
	}
	expectSocialStatus(t, app, "PUT", path, `{"flair":"news","body":"수정"}`, token, 200)
	news := decodeBody(t, communityRequest(t, app, "GET", path, "", ""))
	if news["id"] != id || news["flair"] != "news" {
		t.Fatalf("updated post lost its detail link or flair: %#v", news)
	}
}

func TestNonAchievementPostsCanOmitGame(t *testing.T) {
	app := newCommunityTestApp(t)
	defer app.Cleanup()
	token, _ := createCommunityUser(t, app)
	series := achievementSeries(t, app)
	for _, flair := range []string{"chitchat", "question", "tip", "news", "art", "event"} {
		body := fmt.Sprintf(`{"flair":%q,"body":"게임 미지정"}`, flair)
		res := communityRequest(t, app, "POST", "/community/post", body, token)
		payload := decodeBody(t, res)
		if res.StatusCode != 201 || payload["game_series"] != "" || payload["flair"] != flair || payload["xp_feedback"] != nil {
			t.Fatalf("create %s without game: %d %#v", flair, res.StatusCode, payload)
		}
		path := "/community/post?id=" + payload["id"].(string)
		set := fmt.Sprintf(`{"flair":%q,"body":"게임 지정","game_series":%q}`, flair, series.Id)
		clear := fmt.Sprintf(`{"flair":%q,"body":"게임 해제","game_series":""}`, flair)
		for _, edit := range []struct{ input, want string }{{set, series.Id}, {clear, ""}, {set, series.Id}, {body, ""}} {
			res = communityRequest(t, app, "PUT", path, edit.input, token)
			if data := decodeBody(t, res); res.StatusCode != 200 || data["game_series"] != edit.want {
				t.Fatalf("update %s game %q: %d %#v", flair, edit.want, res.StatusCode, data)
			}
		}
	}
	for query, want := range map[string]int{"": 6, "?flair=info": 2, "?game_series=" + series.Id: 0, "?flair=info&game_series=" + series.Id: 0} {
		res := communityRequest(t, app, "GET", "/community/posts"+query, "", "")
		data := decodeBody(t, res)
		if res.StatusCode != 200 || data["total"] != float64(want) || len(data["items"].([]any)) != want || len(data["game_series_ids"].([]any)) != 0 {
			t.Fatalf("untagged posts %s: %d %#v", query, res.StatusCode, data)
		}
	}
}
