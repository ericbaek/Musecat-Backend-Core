package recap

import (
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pocketbase/pocketbase/core"
)

// mine caches the owner's recap briefly: the story and its share images ask
// for it several times in a row, and the full load is the expensive one.
var mine struct {
	sync.Mutex
	m map[string]cachedRecap
}

type cachedRecap struct {
	recap Recap
	at    time.Time
}

const mineTTL = 30 * time.Second

func forgetMine(userID string) {
	mine.Lock()
	for k := range mine.m {
		if strings.HasPrefix(k, userID+":") {
			delete(mine.m, k)
		}
	}
	mine.Unlock()
}

func loadMine(app core.App, userID string, year int) (Recap, error) {
	key := userID + ":" + strconv.Itoa(year)
	mine.Lock()
	if c, hit := mine.m[key]; hit && time.Since(c.at) < mineTTL {
		mine.Unlock()
		return c.recap, nil
	}
	mine.Unlock()
	r, err := Load(app, userID, year)
	if err != nil {
		return r, err
	}
	mine.Lock()
	if mine.m == nil || len(mine.m) > 2000 {
		mine.m = map[string]cachedRecap{}
	}
	mine.m[key] = cachedRecap{r, time.Now()}
	mine.Unlock()
	return r, nil
}

// ResetForTest drops cached recaps.
func ResetForTest() {
	mine.Lock()
	mine.m = nil
	mine.Unlock()
}

var errClosed = map[string]any{"error": "the recap is not open"}

func parseYear(raw string) (int, bool) {
	y, err := strconv.Atoi(strings.TrimSpace(raw))
	return y, err == nil && Years[y]
}

// GetMine serves the signed-in user's recap: GET /user/recap?year=2026.
func GetMine(re *core.RequestEvent) error {
	if re.Auth == nil {
		return re.JSON(http.StatusUnauthorized, map[string]any{"error": "authentication required"})
	}
	year, ok := parseYear(re.Request.URL.Query().Get("year"))
	if !ok {
		return re.JSON(http.StatusNotFound, map[string]any{"error": "no recap for this year"})
	}
	if !Open() {
		return re.JSON(http.StatusNotFound, errClosed)
	}
	out, err := loadMine(re.App, re.Auth.Id, year)
	if err != nil {
		return re.InternalServerError("Failed to load recap.", err)
	}
	re.Response.Header().Set("Cache-Control", "private, no-store")
	return re.JSON(http.StatusOK, out)
}

// SaveMyShare creates or updates the share link: PUT /user/recap/share.
func SaveMyShare(re *core.RequestEvent) error {
	if re.Auth == nil {
		return re.JSON(http.StatusUnauthorized, map[string]any{"error": "authentication required"})
	}
	var body struct {
		Year      int  `json:"year"`
		WithPlace bool `json:"with_place"`
	}
	if err := re.BindBody(&body); err != nil || !Years[body.Year] {
		return re.JSON(http.StatusBadRequest, map[string]any{"error": "invalid year"})
	}
	if !Open() {
		return re.JSON(http.StatusNotFound, errClosed)
	}
	rec, err := SaveShare(re.App, re.Auth.Id, body.Year, body.WithPlace)
	forgetMine(re.Auth.Id)
	if err != nil {
		return re.InternalServerError("Failed to save share link.", err)
	}
	return re.JSON(http.StatusOK, Share{ID: rec.Id, WithPlace: rec.GetBool("with_place")})
}

// DeleteMyShare turns the share link off: DELETE /user/recap/share?year=2026.
func DeleteMyShare(re *core.RequestEvent) error {
	if re.Auth == nil {
		return re.JSON(http.StatusUnauthorized, map[string]any{"error": "authentication required"})
	}
	year, ok := parseYear(re.Request.URL.Query().Get("year"))
	if !ok {
		return re.JSON(http.StatusBadRequest, map[string]any{"error": "invalid year"})
	}
	rec, err := FindShare(re.App, re.Auth.Id, year)
	if err != nil {
		return re.InternalServerError("Failed to load share link.", err)
	}
	if rec != nil {
		if err := re.App.Delete(rec); err != nil {
			return re.InternalServerError("Failed to delete share link.", err)
		}
	}
	forgetMine(re.Auth.Id)
	return re.NoContent(http.StatusNoContent)
}

// GetShared serves a share card to anyone with the link: GET /recap/share/{id}.
func GetShared(re *core.RequestEvent) error {
	if !SharesOpen() {
		return re.JSON(http.StatusNotFound, map[string]any{"error": "not found"})
	}
	card, ok, err := LoadCard(re.App, re.Request.PathValue("id"))
	if err != nil {
		return re.InternalServerError("Failed to load recap.", err)
	}
	if !ok {
		return re.JSON(http.StatusNotFound, map[string]any{"error": "not found"})
	}
	// Taking a link down or leaving public must show at once.
	re.Response.Header().Set("Cache-Control", "no-store")
	return re.JSON(http.StatusOK, card)
}
