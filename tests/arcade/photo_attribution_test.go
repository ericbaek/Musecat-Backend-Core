package arcade_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/ericbaek/musecat-backend-core/handlers/user"
	"github.com/ericbaek/musecat-backend-core/testutil"
)

func TestExpandedPhotoAttributionIsBoundedAndOrdered(t *testing.T) {
	app := newArcadeTestApp(t)
	_, creator := createAuthUser(t, app)
	creator.Set("username", "gallery")
	if err := app.Save(creator); err != nil {
		t.Fatal(err)
	}
	info := ensureUserInfo(t, app, creator.Id)
	info.Set("nickname", "Photographer")
	info.Set("visit_visibility", "public")
	if err := app.Save(info); err != nil {
		t.Fatal(err)
	}
	_, other := createAuthUser(t, app)
	other.Set("username", "nofullname")
	if err := app.Save(other); err != nil {
		t.Fatal(err)
	}
	_, former := createAuthUser(t, app)
	former.Set("withdrawn", true)
	if err := app.Save(former); err != nil {
		t.Fatal(err)
	}
	arcade, _ := seedPublicArcade(t, app, creator.Id, arcadeSeed{Name: "Gallery", Address: "A", Location: location{Lat: 37.5, Lon: 127}})
	otherArcade, _ := seedPublicArcade(t, app, other.Id, arcadeSeed{Name: "Other", Address: "B", Location: location{Lat: 37.3, Lon: 127}})
	photos := []string{}
	for range 8 {
		photos = append(photos, seedPhotoAtom(t, app, arcade, creator.Id, true))
	}
	slices.Reverse(photos)
	photos = append(photos, seedPhotoAtom(t, app, arcade, other.Id, true), seedPhotoAtom(t, app, arcade, former.Id, true))
	hidden := seedPhotoAtom(t, app, arcade, creator.Id, false)
	unrelated := seedPhotoAtom(t, app, otherArcade, other.Id, true)
	type item struct {
		ID        string            `json:"id"`
		CreatedBy map[string]string `json:"createdBy"`
	}
	for _, n := range []int{1, len(photos)} {
		ids := slices.Clone(photos[:n])
		ids = slices.Insert(ids, 1, hidden, unrelated)
		seedPhotoMolecule(t, app, arcade, creator.Id, ids)
		var body struct{ Photo struct{ Items []item } }
		const atoms = "from arcade_photo_atoms "
		const names = "from user u left join user_info"
		counts := testutil.CountQueries(t, app, func() {
			res := executeJSONRequest(t, app, "GET", "/arcade?id="+arcade+"&expand=photo", "", nil)
			defer res.Body.Close()
			if res.StatusCode != http.StatusOK {
				t.Fatalf("detail %d", res.StatusCode)
			}
			if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
		}, atoms, names, "from arcade_visit ", "from user_award ", "from arcade_favorite ")
		if counts[atoms] != 1 || counts[names] != 1 || len(counts) != 2 {
			t.Fatalf("%d photos: unexpected query counts %v", n, counts)
		}
		if len(body.Photo.Items) != n {
			t.Fatalf("got %d visible photos, want %d", len(body.Photo.Items), n)
		}
		for i, it := range body.Photo.Items {
			username, nickname := "gallery", "Photographer"
			switch i {
			case 8:
				username, nickname = "nofullname", "nofullname"
			case 9:
				username, nickname = user.WithdrawnDisplayName(), user.WithdrawnDisplayName()
			}
			if it.ID != photos[i] || len(it.CreatedBy) != 2 || it.CreatedBy["username"] != username || it.CreatedBy["nickname"] != nickname {
				t.Fatalf("incorrect attribution or ordering at %d: %+v", i, it)
			}
		}
	}
}
