package community

import (
	"time"

	"github.com/ericbaek/musecat-backend-core/service/access"
	"github.com/ericbaek/musecat-backend-core/service/messaging"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/hook"
)

const maimaiSeries = "hyv49oemkj6xl1h"
const ratingsKey = "community.publicMaimaiRatings"

type ratingLookup func(core.App, []string) (map[string]int, error)

// WithPublicRatings enables published ratings on the first-party routes only.
func WithPublicRatings(load ratingLookup) *hook.Handler[*core.RequestEvent] {
	return &hook.Handler[*core.RequestEvent]{Func: func(re *core.RequestEvent) error {
		re.Set(ratingsKey, load)
		return re.Next()
	}}
}

// Match the public profile checks using the authors already loaded for this page.
func postRatings(re *core.RequestEvent, posts []*core.Record, authors map[string]authorSummary) map[string]int {
	load, _ := re.Get(ratingsKey).(ratingLookup)
	if load == nil {
		return nil
	}
	emails := map[string]string{}
	for _, post := range posts {
		if post.GetString("game_series") != maimaiSeries {
			continue
		}
		id := post.GetString("author")
		if account := authors[id].activeAccount; account != nil {
			emails[id] = account.Email()
		}
	}
	if len(emails) == 0 {
		return nil
	}
	viewer := viewerID(re)
	_, isAuthor := emails[viewer]
	if viewer == "" {
		if re.Auth != nil || len(re.Request.Header.Values("Authorization")) > 0 {
			return nil
		}
	} else {
		if re.Auth.GetBool("withdrawn") {
			return nil
		}
		emails[viewer] = re.Auth.Email()
	}
	excluded, err := access.BannedAccounts(re.App, emails, time.Now())
	if err != nil || excluded[viewer] {
		return nil
	}
	if !isAuthor {
		delete(emails, viewer)
	}
	if viewer != "" {
		ids := make([]any, 0, len(emails))
		for id := range emails {
			ids = append(ids, id)
		}
		blocks, err := re.App.FindAllRecords(messaging.Blocks, dbx.Or(
			dbx.And(dbx.HashExp{"user": viewer}, dbx.In("blocked_user", ids...)),
			dbx.And(dbx.HashExp{"blocked_user": viewer}, dbx.In("user", ids...))))
		if err != nil {
			return nil
		}
		for _, b := range blocks {
			for _, key := range []string{"user", "blocked_user"} {
				if id := b.GetString(key); id != viewer {
					excluded[id] = true
				}
			}
		}
	}
	ids := make([]string, 0, len(emails))
	for id := range emails {
		if !excluded[id] {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	ratings, err := load(re.App, ids)
	if err != nil {
		return nil
	}
	return ratings
}
