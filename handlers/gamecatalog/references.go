package gamecatalog

import (
	"encoding/json"
	"fmt"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

type blockingReference struct {
	Kind  string `json:"kind"`
	Count int64  `json:"count"`
}

func blockingReferences(app core.App, entity, id string) ([]blockingReference, error) {
	blockers := []blockingReference{}
	children := func(kind, collection, field string) error {
		count, err := app.CountRecords(collection, dbx.HashExp{field: id, "archived": false})
		if count > 0 {
			blockers = append(blockers, blockingReference{kind, count})
		}
		return err
	}
	switch entity {
	case "manufacturer":
		err := children("active_game_series", collectionGameSeries, "manufacturer")
		return blockers, err
	case "series":
		if err := children("active_versions", collectionGameSeriesVersion, "series"); err != nil {
			return nil, err
		}
		if err := children("active_cabinets", collectionGameCabinet, "series"); err != nil {
			return nil, err
		}
	case "version", "cabinet":
		if err := children("active_compatibilities", collectionGameSeriesVersionCabinet, entity); err != nil {
			return nil, err
		}
	}
	usage, err := catalogUsage(app, entity, []string{id})
	if err != nil {
		return nil, err
	}
	return append(blockers, usage[id]...), nil
}

// catalogUsage loads references for a single archive or the whole removal
// set of a compatibility reconciliation. Only the selected batch counts.
// Private and closed installations remain references, as do draft campaigns.
func catalogUsage(app core.App, entity string, ids []string) (map[string][]blockingReference, error) {
	usage := make(map[string][]blockingReference, len(ids))
	if len(ids) == 0 {
		return usage, nil
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	params := dbx.Params{"ids": string(raw)}
	const versionMatch = " IN (c.from_version, c.to_version)"
	const cabinetList = " IN (SELECT value FROM json_each(COALESCE(NULLIF(c.cabinets, ''), '[]')))"
	var installationKey, installationJoin, campaignJoin, campaignMatch string
	switch entity {
	case "series":
		installationKey = "v.series"
		installationJoin = " JOIN game_series_version v ON v.id = r.version"
		campaignMatch = "EXISTS (SELECT 1 FROM game_series_version v WHERE v.series = wanted.id AND v.id" + versionMatch + ")"
	case "version":
		installationKey = "r.version"
		campaignMatch = "wanted.id" + versionMatch
	case "cabinet":
		installationKey = "r.cabinet"
		campaignJoin = " JOIN game_cabinet cab ON cab.id = wanted.id"
		campaignMatch = `((c.cabinet_scope = 'all' AND EXISTS (
			SELECT 1 FROM game_series_version v WHERE v.series = cab.series AND v.id` + versionMatch + `))
			OR (c.cabinet_scope = 'include' AND cab.id` + cabinetList + "))"
	case "compatibility":
		installationKey = "link.id"
		installationJoin = " CROSS JOIN game_series_version_cabinet link ON link.version = r.version AND link.cabinet = r.cabinet"
		campaignJoin = " JOIN game_series_version_cabinet link ON link.id = wanted.id"
		campaignMatch = "link.version" + versionMatch + " AND (c.cabinet_scope = 'all' OR link.cabinet" + cabinetList + ")"
	default:
		return nil, fmt.Errorf("unknown game catalog reference type %q", entity)
	}

	// Keep arcade before history in SQLite's loop order, so the batch index
	// can serve each current pointer without scanning historical revisions.
	installations := `SELECT ` + installationKey + ` AS target, COUNT(*) AS n
		FROM arcade a CROSS JOIN arcade_game_history r ON r.batch = a.game_v2` + installationJoin + `
		WHERE a.game_v2 <> '' AND ` + installationKey + ` IN (SELECT value FROM json_each({:ids}))
		GROUP BY target`
	campaigns := `WITH wanted AS (SELECT value AS id FROM json_each({:ids}))
		SELECT wanted.id AS target, COUNT(*) AS n FROM wanted` + campaignJoin + `
		JOIN arcade_campaign c ON ` + campaignMatch + `
		WHERE c.status <> 'ended'
		GROUP BY wanted.id`

	for _, source := range []struct{ kind, query string }{
		{"current_arcade_installations", installations},
		{"active_campaigns", campaigns},
	} {
		var counts []struct {
			Target string `db:"target"`
			Count  int64  `db:"n"`
		}
		if err := app.DB().NewQuery(source.query).Bind(params).All(&counts); err != nil {
			return nil, err
		}
		for _, row := range counts {
			usage[row.Target] = append(usage[row.Target], blockingReference{source.kind, row.Count})
		}
	}
	return usage, nil
}
