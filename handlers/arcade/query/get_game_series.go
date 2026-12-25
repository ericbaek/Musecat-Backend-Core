package query

import (
	"net/http"

	"github.com/pocketbase/pocketbase/core"

	arcadeinternal "github.com/ericbaek/musecat-backend-core/handlers/arcade/internal"
)

// BuildGameSeriesBundle keeps the same catalog projection as game expansion.
func BuildGameSeriesBundle(app core.App, versionID string) (map[string]any, error) {
	return arcadeinternal.BuildGameSeriesBundle(app, versionID)
}

// GetGameSeriesVersion handles GET /game_series_version?id=...
// Returns the version record plus the related series record (via version.series relation).
func GetGameSeriesVersion(re *core.RequestEvent) error {
	q := re.Request.URL.Query()
	id := q.Get("id")
	if id == "" {
		return re.JSON(http.StatusBadRequest, map[string]any{
			"error": "missing required query param 'id'",
		})
	}
	bundle, err := BuildGameSeriesBundle(re.App, id)
	if err != nil {
		return re.JSON(http.StatusNotFound, map[string]any{
			"error":   "game_series_version not found",
			"details": err.Error(),
		})
	}
	return re.JSON(http.StatusOK, bundle)
}
