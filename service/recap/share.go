package recap

import (
	"database/sql"
	"errors"
	"fmt"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"

	userhandler "github.com/ericbaek/musecat-backend-core/handlers/user"
)

// RegisterHooks keeps share links in step with the passport answer.
func RegisterHooks(app core.App) {
	// Places on a share link need a public passport. Leaving public turns
	// them off for good, so they never come back without a fresh choice.
	app.OnRecordAfterUpdateSuccess(userhandler.CollectionUserInfo).BindFunc(func(e *core.RecordEvent) error {
		if userhandler.VisitVisibility(e.Record.GetString("visit_visibility")) != userhandler.VisitVisibilityPublic {
			if _, err := e.App.DB().NewQuery("UPDATE " + Shares + " SET with_place = FALSE WHERE user = {:user} AND with_place = TRUE").
				Bind(dbx.Params{"user": e.Record.Id}).Execute(); err != nil {
				e.App.Logger().Warn("recap: turning off shared places failed", "user", e.Record.Id, "error", err)
			}
		}
		forgetMine(e.Record.Id)
		return e.Next()
	})
}

// Shares holds owner-created share links. A link exists only after the owner
// presses share, shows the summary card alone, and disappears when deleted.
const Shares = "user_recap_share"

// EnsureSchema creates the locked share collection; API rules stay closed and
// every read or write goes through the handlers.
func EnsureSchema(app core.App) error {
	return app.RunInTransaction(func(tx core.App) error {
		user, err := tx.FindCollectionByNameOrId("user")
		if err != nil {
			return err
		}
		col, err := tx.FindCollectionByNameOrId(Shares)
		if errors.Is(err, sql.ErrNoRows) {
			col = core.NewBaseCollection(Shares)
		} else if err != nil {
			return err
		}
		if !col.IsBase() || col.ListRule != nil || col.ViewRule != nil || col.CreateRule != nil || col.UpdateRule != nil || col.DeleteRule != nil {
			return fmt.Errorf("incompatible or unlocked %s collection", Shares)
		}
		for _, f := range []core.Field{
			&core.RelationField{Name: "user", CollectionId: user.Id, Required: true, MaxSelect: 1, CascadeDelete: true},
			&core.NumberField{Name: "year", Required: true, OnlyInt: true},
			&core.BoolField{Name: "with_place"},
			&core.AutodateField{Name: "created", OnCreate: true},
			&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true},
		} {
			if col.Fields.GetByName(f.GetName()) == nil {
				col.Fields.Add(f)
			}
		}
		col.AddIndex("idx_user_recap_share_user_year", true, "user, year", "")
		return tx.Save(col)
	})
}

// FindShare returns the owner's share link for year, or nil.
func FindShare(app core.App, userID string, year int) (*core.Record, error) {
	rec, err := app.FindFirstRecordByFilter(Shares, "user = {:user} && year = {:year}", dbx.Params{"user": userID, "year": year})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return rec, err
}

// SaveShare creates or updates the owner's link. Places are kept only while
// the passport is public.
func SaveShare(app core.App, userID string, year int, withPlace bool) (*core.Record, error) {
	if withPlace {
		info, err := app.FindRecordById("user_info", userID)
		withPlace = err == nil && userhandler.VisitVisibility(info.GetString("visit_visibility")) == userhandler.VisitVisibilityPublic
	}
	rec, err := FindShare(app, userID, year)
	if err != nil {
		return nil, err
	}
	if rec == nil {
		col, err := app.FindCollectionByNameOrId(Shares)
		if err != nil {
			return nil, err
		}
		rec = core.NewRecord(col)
		rec.Set("user", userID)
		rec.Set("year", year)
	}
	rec.Set("with_place", withPlace)
	if err := app.Save(rec); err != nil {
		// A concurrent first share won the unique (user, year) index: update it.
		if again, findErr := FindShare(app, userID, year); findErr == nil && again != nil && again.Id != rec.Id {
			again.Set("with_place", withPlace)
			return again, app.Save(again)
		}
		return nil, err
	}
	return rec, nil
}

// Card is what anyone holding a share link sees: the summary only.
type Card struct {
	Year       int        `json:"year"`
	Nickname   string     `json:"nickname"`
	Type       string     `json:"type"`
	Attendance Attendance `json:"attendance"`
	Visits     int        `json:"visits"`
	Arcades    int        `json:"arcades"`
	Edits      int        `json:"edits"`
	Photos     int        `json:"photos"`
	Badges     []Badge    `json:"badges"`
	WithPlace  bool       `json:"with_place"`
	// Cities are the only places a share link shows: one centre and a visit
	// count per city, never an arcade, its location or a visit date.
	Cities []City `json:"cities"`
	// Story is the owner's year as friends may see it, built from an
	// allowlist (see publicStory).
	Story *Recap `json:"story"`
}

// LoadCard resolves a share link. Hidden feats never appear, and places only
// while the owner both chose them and keeps the passport public.
func LoadCard(app core.App, shareID string) (Card, bool, error) {
	rec, err := app.FindRecordById(Shares, shareID)
	if errors.Is(err, sql.ErrNoRows) {
		return Card{}, false, nil
	}
	if err != nil {
		return Card{}, false, err
	}
	userID, year := rec.GetString("user"), rec.GetInt("year")
	user, err := app.FindRecordById("user", userID)
	if err != nil || !Years[year] {
		return Card{}, false, nil
	}
	// Withdrawn or banned accounts take their cards down with them.
	if restricted, err := userhandler.AccountRestricted(app, user); err != nil {
		return Card{}, false, err
	} else if restricted {
		return Card{}, false, nil
	}
	r, err := load(app, userID, year, false)
	if err != nil {
		return Card{}, false, err
	}
	card := Card{
		Year: year, Nickname: r.Nickname, Type: r.Type, Attendance: r.Attendance,
		Visits: r.Visits.Count, Arcades: r.Visits.Arcades, Edits: r.Contributions.Edits, Photos: r.Contributions.Photos,
		Badges: []Badge{}, Cities: []City{},
	}
	for _, b := range r.Badges {
		if !b.Hidden {
			card.Badges = append(card.Badges, b)
		}
	}
	if rec.GetBool("with_place") && r.PassportVisibility == userhandler.VisitVisibilityPublic {
		card.WithPlace = true
		card.Cities = publicCities(r.Visits.CityList)
	}
	card.Story = publicStory(r, card.WithPlace)
	return card, true, nil
}

// publicCities keeps a city's name, centre and visit count.
func publicCities(list []City) []City {
	out := make([]City, 0, len(list))
	for _, c := range list {
		out = append(out, City{ID: c.ID, Name: c.Name, Names: c.Names, Count: c.Count, Lat: c.Lat, Lon: c.Lon})
	}
	return out
}

// publicStory copies only what the shared story shows. Anything not listed
// here (username, ranks, XP by domain, views, own photos, community, share
// state, arcades, visit dates and the route) never leaves the server.
func publicStory(r Recap, withPlace bool) *Recap {
	story := &Recap{
		Year:       r.Year,
		Nickname:   r.Nickname,
		Joined:     r.Joined,
		Attendance: r.Attendance,
		Type:       r.Type,
		Visits: Visits{
			Count: r.Visits.Count, Arcades: r.Visits.Arcades,
			Cities: r.Visits.Cities, Countries: r.Visits.Countries,
			CityList: []City{}, Route: []RoutePoint{},
		},
		Contributions: Contributions{
			Edits: r.Contributions.Edits, EditedArcades: r.Contributions.EditedArcades,
			GameEdits: r.Contributions.GameEdits, Photos: r.Contributions.Photos,
			Flags: r.Contributions.Flags, Reactions: r.Contributions.Reactions,
			OwnPhotos: []Photo{},
		},
		Domains:   map[string]int{},
		Badges:    make([]Badge, 0, len(r.Badges)),
		DataSince: map[string]string{},
	}
	if withPlace {
		story.Visits.CityList = publicCities(r.Visits.CityList)
	}
	for _, b := range r.Badges {
		if b.Hidden {
			b = Badge{Hidden: true}
		}
		story.Badges = append(story.Badges, b)
	}
	return story
}
