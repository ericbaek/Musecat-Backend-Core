// Package selection defines the catalog rows that may be newly assigned to
// an installation or campaign. Historical references may remain in use.
package selection

import (
	"database/sql"
	"errors"
	"strings"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

var ErrUnavailable = errors.New("game version or cabinet is unavailable or incompatible")

// ActiveVersion is the in-memory counterpart to the version filter below.
func ActiveVersion(record *core.Record) bool {
	return !record.GetBool("archived") && strings.TrimSpace(record.GetString("alias_of")) == ""
}

const versionSQL = ` FROM game_series_version v
JOIN game_series s ON s.id = v.series
WHERE v.id = {:to_version}`

const activeVersionSQL = versionSQL + `
  AND v.archived = 0 AND TRIM(COALESCE(v.alias_of, '')) = ''
  AND s.archived = 0`

const cabinetSQL = ` FROM game_series_version_cabinet link
JOIN game_cabinet cab ON cab.id = link.cabinet
WHERE link.version = v.id`

const activeCabinetSQL = cabinetSQL + `
  AND cab.series = v.series AND cab.archived = 0 AND link.archived = 0`

// PendingCampaignTargetSQL is used only for pending installations (alias r).
// Reports and already-updated installations retain their historical identity.
const PendingCampaignTargetSQL = `EXISTS (SELECT 1` + activeVersionSQL + `
  AND (TRIM(COALESCE(r.cabinet, '')) = '' OR EXISTS (SELECT 1` + activeCabinetSQL + `
  AND cab.id = r.cabinet)))`

// Series returns the canonical series for a selectable version and optional
// cabinet. An empty cabinet represents an unverified installation.
func Series(app core.App, versionID, cabinetID string) (string, error) {
	return series(app, versionID, cabinetID, activeVersionSQL, activeCabinetSQL)
}

// RetainedSeries permits an existing pair that was later archived or aliased.
// A submitted pair still needs a real version and explicit cabinet link.
func RetainedSeries(app core.App, versionID, cabinetID string) (string, error) {
	return series(app, versionID, cabinetID, versionSQL, cabinetSQL)
}

func series(app core.App, versionID, cabinetID, versions, cabinets string) (string, error) {
	query := "SELECT v.series" + versions
	params := dbx.Params{"to_version": versionID}
	if cabinetID != "" {
		query += " AND EXISTS (SELECT 1" + cabinets + " AND cab.id = {:cabinet})"
		params["cabinet"] = cabinetID
	}
	var id string
	err := app.DB().NewQuery(query).Bind(params).Row(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrUnavailable
	}
	return id, err
}
