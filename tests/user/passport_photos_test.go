package user_test

import (
	"testing"
	"time"

	userhandler "github.com/ericbaek/musecat-backend-core/handlers/user"
	"github.com/ericbaek/musecat-backend-core/testutil"
)

func TestPassportPhotosBatchVisibleStamps(t *testing.T) {
	app := newUserFetchTestApp(t)
	_, u := createAuthUser(t, app, true)
	at := time.Date(2026, 7, 2, 12, 0, 0, 0, time.UTC)
	want := map[string]string{}
	foreign := seedVisitArcade(t, app, "Asia/Seoul")
	foreignID := seedVisitArcadePhoto(t, app, foreign.Id, u.Id, "foreign.png")
	linkVisitArcadePhotos(t, app, foreign, u.Id, []string{foreignID})

	check := func(year string, n int) {
		t.Helper()
		var p userhandler.Passport
		var err error
		counts := testutil.CountQueries(t, app, func() {
			p, err = userhandler.LoadPassport(app, u.Id, year)
		}, "arcade_photo ", "arcade_photo_atoms ")
		if err != nil || len(p.Stamps) != n {
			t.Fatal(year, err, len(p.Stamps))
		}
		for _, s := range p.Stamps {
			if url, ok := want[s.Arcade]; !ok || url != s.PhotoURL {
				t.Fatalf("wrong stamp image for %s: %q, want %q", s.Arcade, s.PhotoURL, url)
			}
		}
		reads := 0
		if n > 0 {
			reads = 1
		}
		if counts["arcade_photo "] != reads || counts["arcade_photo_atoms "] != reads {
			t.Errorf("%d stamps: %v", n, counts)
		}
	}
	for i := 0; i < 12; i++ {
		a := seedVisitArcade(t, app, "Asia/Seoul")
		seedProfileVisit(t, app, u.Id, a.Id, "2026-07-02", at)
		hidden := seedVisitArcadePhoto(t, app, a.Id, u.Id, "hidden.png")
		r, err := app.FindRecordById("arcade_photo_atoms", hidden)
		if err != nil {
			t.Fatal(err)
		}
		r.Set("public", false)
		if err := app.Save(r); err != nil {
			t.Fatal(err)
		}
		switch i {
		case 1:
			a.Set("photo", foreign.GetString("photo"))
			if err := app.Save(a); err != nil {
				t.Fatal(err)
			}
			want[a.Id] = ""
		case 2:
			linkVisitArcadePhotos(t, app, a, u.Id, []string{hidden, foreignID})
			want[a.Id] = ""
		default:
			visible := seedVisitArcadePhoto(t, app, a.Id, u.Id, "visible.png")
			extra := seedVisitArcadePhoto(t, app, a.Id, u.Id, "extra.png")
			linkVisitArcadePhotos(t, app, a, u.Id, []string{hidden, foreignID, visible, extra})
			want[a.Id] = "/arcade/photo/file?id=" + visible
		}
		if i == 0 {
			check("all", 1)
		}
	}
	check("all", 12)
	check("2026", 12)
	check("2025", 0)
}
