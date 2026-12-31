package connections

import (
	"maps"
	"testing"
	"time"

	"github.com/pocketbase/pocketbase/core"
)

func TestPublicMaimaiRatings(t *testing.T) {
	f := newMaiFlow(t)
	uid := f.actor.UserID
	check := func(want map[string]int) {
		t.Helper()
		got, err := f.m.PublicMaimaiRatings(f.app, []string{uid, "unlinked", uid})
		f.must(err)
		if !maps.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	check(nil)
	set := func(fields ...string) {
		t.Helper()
		f.must(f.m.SetVisibility(f.app, f.actor, f.id, f.account().GetString("version"), "maimai", "public", fields))
	}
	set("sections.best_new")
	check(nil)
	set("fields.rating", "sections.best_new")
	check(map[string]int{uid: 15342})
	row, err := recordRow(f.app, f.id, "maimai")
	f.must(err)
	for _, offset := range []time.Duration{-recordFreshFor, time.Minute} {
		row.Set("fetched", time.Now().Add(offset))
		f.must(f.app.Save(row))
		check(nil)
	}
	row.Set("fetched", time.Now())
	row.Set("status", RecordPrivate)
	f.must(f.app.Save(row))
	check(nil)
	row.Set("status", RecordOK)
	f.must(f.app.Save(row))
	check(map[string]int{uid: 15342})
	f.must(f.app.Delete(f.account()))
	check(nil)
}

func TestPublicMaimaiRatingsIsolatesAuthors(t *testing.T) {
	f := newMaiFlow(t)
	f.must(f.m.SetVisibility(f.app, f.actor, f.id, f.account().GetString("version"), "maimai", "public", []string{"fields.rating"}))
	users, err := f.app.FindCollectionByNameOrId("user")
	f.must(err)
	user := core.NewRecord(users)
	user.SetEmail("other@example.test")
	user.SetRandomPassword()
	f.must(f.app.Save(user))

	second := f.account().Fresh()
	second.Id = ""
	second.MarkAsNew()
	second.Set("subject", "second")
	second.Set("user", user.Id)
	f.must(f.app.Save(second))
	grant, err := consent(f.app, f.id, "maimai")
	f.must(err)
	grant.Id = ""
	grant.MarkAsNew()
	grant.Set("connection", second.Id)
	f.must(f.app.Save(grant))
	row, err := recordRow(f.app, f.id, "maimai")
	f.must(err)
	row.Id = ""
	row.MarkAsNew()
	row.Set("connection", second.Id)
	f.must(f.app.Save(row))

	check := func(want map[string]int) {
		t.Helper()
		got, err := f.m.PublicMaimaiRatings(f.app, []string{user.Id, f.actor.UserID})
		f.must(err)
		if !maps.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	// A payload bound to a different connection must fail closed.
	firstOnly := map[string]int{f.actor.UserID: 15342}
	check(firstOnly)
	card := RecordEnvelope{Spec: RecordSpec, Service: "maimai", Visibility: "public", Fields: []RecordField{{Key: "rating", Type: "integer", Value: 0}}}
	store := func() {
		t.Helper()
		payload, err := f.m.seal(card, payloadPurpose(second, "maimai"))
		f.must(err)
		row.Set("payload", payload)
		f.must(f.app.Save(row))
	}
	store()
	check(map[string]int{f.actor.UserID: 15342, user.Id: 0})
	card.Visibility = "private"
	store()
	check(firstOnly)
	card.Visibility = "public"
	store()
	grant.Set("fields", []string{"fields.rating", "sections.missing"})
	f.must(f.app.Save(grant))
	check(firstOnly)
}
