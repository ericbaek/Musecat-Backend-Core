package community_test

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/ericbaek/musecat-backend-core/handlers/community"
	"github.com/ericbaek/musecat-backend-core/service/messaging"
	"github.com/ericbaek/musecat-backend-core/testutil"
	"github.com/pocketbase/pocketbase/core"
)

func TestFeedPublishedRatingBatch(t *testing.T) {
	app := testutil.NewTestApp(t)
	defer app.Cleanup()
	token, author := createCommunityUser(t, app)
	viewerToken, viewer := createCommunityUser(t, app)
	calls := 0
	fail := false
	app.OnServe().BindFunc(func(se *core.ServeEvent) error {
		community.RegisterAccountRoutes(se.Router.RouterGroup, community.WithPublicRatings(func(_ core.App, ids []string) (map[string]int, error) {
			calls++
			if len(ids) != 1 || ids[0] != author.Id {
				t.Fatalf("wrong authors: %v", ids)
			}
			if fail {
				return nil, errors.New("offline")
			}
			return map[string]int{author.Id: 15326}, nil
		}))
		return se.Next()
	})
	const series = "hyv49oemkj6xl1h"
	c, err := app.FindCollectionByNameOrId("game_series")
	if err != nil {
		t.Fatal(err)
	}
	var postID string
	for _, id := range []string{series, "othergame000001"} {
		g := core.NewRecord(c)
		g.Id = id
		g.Set("en", id)
		if err := app.Save(g); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 2; i++ {
			r := communityRequest(t, app, http.MethodPost, "/community/post", fmt.Sprintf(`{"body":"A new score %d","game_series":%q}`, i, id), token)
			if r.StatusCode != 201 {
				t.Fatalf("create %d %v", r.StatusCode, decodeBody(t, r))
			}
			post := decodeBody(t, r)
			if id == series {
				postID = post["id"].(string)
			}
		}
	}
	read := func(token string, visible bool, wantCalls int) {
		t.Helper()
		calls = 0
		r := communityRequest(t, app, http.MethodGet, "/community/posts", "", token)
		if r.StatusCode != 200 {
			t.Fatalf("list %d", r.StatusCode)
		}
		items := decodeBody(t, r)["items"].([]any)
		if len(items) != 4 || calls != wantCalls {
			t.Fatalf("%d posts, %d batch calls; want 4 and %d", len(items), calls, wantCalls)
		}
		for _, entry := range items {
			post := entry.(map[string]any)
			rating, ok := post["author_maimai_rating"]
			if ok != (visible && post["game_series"] == series) || ok && rating != float64(15326) {
				t.Fatalf("unexpected rating %v", rating)
			}
		}
	}
	read("", true, 1)
	read(viewerToken, true, 1)
	detail := communityRequest(t, app, http.MethodGet, "/community/post?id="+postID, "", viewerToken)
	if decodeBody(t, detail)["author_maimai_rating"] != float64(15326) {
		t.Fatal("missing detail rating")
	}
	fail = true
	read("", false, 1)
	fail = false
	blocks, err := app.FindCollectionByNameOrId(messaging.Blocks)
	if err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{{author.Id, viewer.Id}, {viewer.Id, author.Id}} {
		b := core.NewRecord(blocks)
		b.Set("user", pair[0])
		b.Set("blocked_user", pair[1])
		if err := app.Save(b); err != nil {
			t.Fatal(err)
		}
		read(viewerToken, false, 0)
		if err := app.Delete(b); err != nil {
			t.Fatal(err)
		}
	}
	author.Set("withdrawn", true)
	if err := app.Save(author); err != nil {
		t.Fatal(err)
	}
	read("", false, 0)
}
