package user

import (
	"encoding/json"
	"net/url"
	"strings"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

// Fetch only photos for stamps in this period. Use both arcade checks so a
// stale reference cannot supply a different venue's image. The first public
// file in the stored list wins, even when earlier entries have gone missing.
func attachStampPhotos(app core.App, stamps []PassportStamp) error {
	ids := make(map[string]string)
	for i := range stamps {
		s := &stamps[i]
		if s.Arcade != "" && strings.TrimSpace(s.photoID) != "" {
			ids[s.Arcade] = s.photoID
		}
	}
	if len(ids) == 0 {
		return nil
	}
	params, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	var photos []struct {
		Arcade string `db:"arcade"`
		Atom   string `db:"atom"`
	}
	err = app.DB().NewQuery(`SELECT p.arcade, COALESCE((
        SELECT a.id
        FROM json_each(CASE WHEN json_valid(p.photos) THEN p.photos ELSE '[]' END) AS item
        JOIN arcade_photo_atoms a ON a.id=trim(item.value) AND a.arcade=p.arcade
        WHERE a.public=true AND trim(a.photo)!=''
        ORDER BY item.key LIMIT 1
    ), '') AS atom
    FROM json_each({:ids}) requested
    JOIN arcade_photo p ON p.id=requested.value AND p.arcade=requested.key`).
		Bind(dbx.Params{"ids": string(params)}).All(&photos)
	if err != nil {
		return err
	}
	urls := make(map[string]string, len(photos))
	for _, p := range photos {
		if p.Atom != "" {
			urls[p.Arcade] = "/arcade/photo/file?id=" + url.QueryEscape(p.Atom)
		}
	}
	for i := range stamps {
		stamps[i].PhotoURL = urls[stamps[i].Arcade]
	}
	return nil
}
