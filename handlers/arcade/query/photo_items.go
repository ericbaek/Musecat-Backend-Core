package query

import (
	"net/url"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"

	arcadeinternal "github.com/ericbaek/musecat-backend-core/handlers/arcade/internal"
	"github.com/ericbaek/musecat-backend-core/service/displayname"
)

// Keep the stored order, including placeholders for unavailable draft photos.
// Fetch only visible atoms belonging to this arcade, then their public names.
func expandedPhotoItems(app core.App, arcade *core.Record, ids []string) ([]map[string]any, error) {
	items := make([]map[string]any, 0, len(ids))
	if len(ids) == 0 {
		return items, nil
	}
	public := arcade.GetBool("public")
	atoms, err := app.FindRecordsByIds(arcadeinternal.CollectionArcadePhotoAtoms, ids, func(q *dbx.SelectQuery) error {
		q.AndWhere(dbx.HashExp{"arcade": arcade.Id})
		if public {
			q.AndWhere(dbx.HashExp{"public": true})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	byID := make(map[string]*core.Record, len(atoms))
	authors := []string{}
	seen := map[string]bool{}
	for _, atom := range atoms {
		byID[atom.Id] = atom
		if id := atom.GetString("createdBy"); id != "" && !seen[id] {
			seen[id] = true
			authors = append(authors, id)
		}
	}
	names, err := displayname.Load(app, authors)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if id == "" {
			continue
		}
		atom := byID[id]
		if atom == nil {
			if !public {
				items = append(items, map[string]any{"id": id, "photo": "", "public": false, "created": nil, "createdBy": names.Lookup("")})
			}
			continue
		}
		items = append(items, map[string]any{
			"id":          atom.Id,
			"photo":       atom.GetString("photo"),
			"file_url":    "/arcade/photo/file?id=" + url.QueryEscape(atom.Id),
			"public":      atom.GetBool("public"),
			"created":     atom.Get("created"),
			"captured_at": atom.Get("captured_at"),
			"createdBy":   names.Lookup(atom.GetString("createdBy")),
		})
	}
	return items, nil
}
