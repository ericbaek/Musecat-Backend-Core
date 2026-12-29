package query

import (
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/pocketbase/pocketbase/core"

	arcadeinternal "github.com/ericbaek/musecat-backend-core/handlers/arcade/internal"
	"github.com/ericbaek/musecat-backend-core/service/access"
	"github.com/ericbaek/musecat-backend-core/service/readpolicy"
)

const nearbyPageSize = 15

var regionAliasReplacer = strings.NewReplacer(
	"서울특별시", "서울",
	"부산광역시", "부산",
	"대구광역시", "대구",
	"인천광역시", "인천",
	"광주광역시", "광주",
	"대전광역시", "대전",
	"울산광역시", "울산",
	"세종특별자치시", "세종",
	"제주특별자치도", "제주",
	"강원특별자치도", "강원",
	"강원도", "강원",
	"경기도", "경기",
	"충청북도", "충북",
	"충청남도", "충남",
	"전북특별자치도", "전북",
	"전라북도", "전북",
	"전라남도", "전남",
	"경상북도", "경북",
	"경상남도", "경남",
)

type arcadeDistance struct {
	distance     float64
	sortDistance float64
	candidate    *ArcadeCandidate
}

type countryTotal struct {
	Total         int `json:"total"`
	NearestArcade struct {
		ID         string  `json:"id"`
		DistanceKm float64 `json:"distance_km"`
	} `json:"nearest_arcade"`
}

type nearbyGameFilter struct {
	SeriesID  string
	CabinetID string
}

type nearbyGameFilterQuery struct {
	SeriesID  string `json:"series"`
	CabinetID string `json:"cabinet"`
}

// ListArcadesBySeriesAndLocation 는 GET /arcades/nearby?game_filter=...&lat=...&lon=...&address=...&country=...&page=... 요청을 처리한다.
// 기본은 공개·영업 중인 매장이며, 중복 확인용 include_closed=true일 때 공개 폐업 매장도 포함한다.
func ListArcadesBySeriesAndLocation(re *core.RequestEvent) error {
	q := re.Request.URL.Query()
	isExplorer := readpolicy.IsExplorer(re)
	includeClosed := false
	if values, ok := q["include_closed"]; ok {
		if len(values) != 1 || (values[0] != "true" && values[0] != "false") {
			return re.JSON(http.StatusBadRequest, map[string]any{"error": "include_closed must be true or false"})
		}
		includeClosed = !isExplorer && values[0] == "true"
	}
	// Acknowledge the opt-in even on an empty page. Importers must be able to
	// distinguish zero matches from an older server that ignored the filter.
	respond := func(response map[string]any) error {
		if includeClosed {
			response["include_closed"] = true
		}
		return re.JSON(http.StatusOK, response)
	}

	// 1. 쿼리 파라미터에서 게임 시리즈 ID 들을 읽어온다. 쉼표 또는 다중 쿼리 파라미터를 모두 허용한다.
	var gameFilters []nearbyGameFilter
	var err error
	if len(q["game_filter"]) > 0 {
		if len(q["game_series"]) > 0 || len(q["game_cabinet"]) > 0 {
			return re.JSON(http.StatusBadRequest, map[string]any{
				"error": "game_filter cannot be combined with game_series or game_cabinet",
			})
		}
		gameFilters, err = parseGroupedNearbyGameFilters(q["game_filter"])
	} else {
		seriesIDs := parseOrderedIDs(q["game_series"])
		cabinetIDs := parseOrderedIDs(q["game_cabinet"])
		gameFilters, err = buildNearbyGameFilters(seriesIDs, cabinetIDs)
	}
	if err != nil {
		return re.JSON(http.StatusBadRequest, map[string]any{
			"error": err.Error(),
		})
	}
	viewer, err := access.OptionalViewer(re)
	if err != nil {
		return err
	}
	if hasNearbyCabinetFilter(gameFilters) && viewer == nil {
		return re.JSON(http.StatusUnauthorized, map[string]any{
			"error": "authentication required",
		})
	}
	addressFilter := normalizeAddressKeyword(q.Get("address"))
	countryFilter := strings.ToUpper(strings.TrimSpace(q.Get("country")))
	expandGame, err := strconv.ParseBool(strings.TrimSpace(q.Get("expand")))
	if strings.TrimSpace(q.Get("expand")) != "" && err != nil {
		return re.JSON(http.StatusBadRequest, map[string]any{
			"error": "expand must be a boolean value",
		})
	}
	// Guests receive venue summaries only, including when expand=true is requested.
	expandGame = !isExplorer && expandGame && viewer != nil
	distanceLimitKm, hasDistanceLimit, err := parseDistanceLimit(q.Get("distance_limit"))
	if err != nil {
		return re.JSON(http.StatusBadRequest, map[string]any{
			"error":   "invalid distance_limit value",
			"details": err.Error(),
		})
	}

	// 2. 좌표 파라미터를 검증하고 파싱한다.
	lat, lon, err := parseLatLon(q)
	if err != nil {
		return re.JSON(http.StatusBadRequest, map[string]any{
			"error":   "invalid location",
			"details": err.Error(),
		})
	}

	page := 1
	if pv := strings.TrimSpace(q.Get("page")); pv != "" {
		val, err := strconv.Atoi(pv)
		if err != nil || val < 1 {
			return re.JSON(http.StatusBadRequest, map[string]any{
				"error": "page must be a positive integer",
			})
		}
		page = val
	}

	// 3. 공개 후보 스냅샷을 공유한 뒤, 메모리에서 시리즈/주소/거리 필터를 적용한다.
	arcadeCandidates, err := GetArcadeCandidates(re.App)
	if err != nil {
		return re.JSON(http.StatusBadGateway, map[string]any{
			"error":   "failed to load arcade candidates",
			"details": err.Error(),
		})
	}

	results := make([]arcadeDistance, 0, len(arcadeCandidates))

	// 4. 후보 스냅샷으로 거리와 필터에 맞는 기기 수를 계산한다.
	for idx := range arcadeCandidates {
		candidate := &arcadeCandidates[idx]
		if candidate.Closed && !includeClosed {
			continue
		}
		if candidate.Name == "" && candidate.Address == "" {
			continue
		}
		if countryFilter != "" && !strings.EqualFold(candidate.Country, countryFilter) {
			continue
		}
		if !matchesAllGameFilters(candidate.GameInstallations, gameFilters) {
			continue
		}
		// 주소 필터: 행정구역 축약/정식 명칭(예: 대구/대구광역시)을 모두 매칭
		if addressFilter != "" && !addressMatchesFilter(candidate.Address, addressFilter) {
			continue
		}

		if candidate.Location == nil {
			continue
		}

		distance := arcadeinternal.DistanceKm(lat, lon, candidate.Location.Lat, candidate.Location.Lon)
		if hasDistanceLimit && distance > distanceLimitKm {
			continue
		}
		sortDistance := distance
		if expandGame {
			sortDistance -= 3 * float64(matchingMachineCount(candidate.GameInstallations, gameFilters))
		}
		results = append(results, arcadeDistance{
			distance:     distance,
			sortDistance: sortDistance,
			candidate:    candidate,
		})
	}

	// 5. 기기 수 보정 후 실제 거리, 후보 순서를 차례대로 적용한다.
	sort.SliceStable(results, func(i, j int) bool {
		if results[i].sortDistance == results[j].sortDistance {
			return results[i].distance < results[j].distance
		}
		return results[i].sortDistance < results[j].sortDistance
	})

	// 6. 순위가 정해진 뒤 요청한 페이지의 게임과 신고만 일괄 조회한다.
	total := len(results)
	lastPage := (total + nearbyPageSize - 1) / nearbyPageSize
	start := total
	if page <= lastPage {
		start = (page - 1) * nearbyPageSize
	}
	selected := results[start:min(start+nearbyPageSize, total)]
	var games map[string]map[string]any
	if expandGame {
		stateIDs := make([]string, 0, len(selected))
		for _, result := range selected {
			stateIDs = append(stateIDs, result.candidate.GameID)
		}
		games, err = arcadeinternal.BuildExpandedGameValuesForUser(re.App, stateIDs, viewer.Id)
		if err != nil {
			return re.JSON(http.StatusBadGateway, map[string]any{"error": "failed to load nearby games"})
		}
	}
	items := make([]map[string]any, 0, len(selected))
	expandedIDs := make([]string, 0, len(selected))
	for _, result := range selected {
		candidate := result.candidate
		item := candidate.Summary(true, viewer != nil && !isExplorer)
		item["distance_km"] = result.distance
		if viewer == nil || isExplorer {
			delete(item, "game")
		} else if game := games[candidate.GameID]; game != nil {
			if len(gameFilters) > 0 {
				game["items"] = filterExpandedGameItems(game["items"], gameFilters)
			}
			item["game"] = game
			expandedIDs = append(expandedIDs, candidate.ID)
		}
		items = append(items, item)
	}
	campaignSummaries := []map[string]any{}
	if !isExplorer && viewer != nil && len(items) > 0 {
		campaignFilters := make([]arcadeinternal.NearbyCampaignFilter, 0, len(gameFilters))
		for _, filter := range gameFilters {
			campaignFilters = append(campaignFilters, arcadeinternal.NearbyCampaignFilter(filter))
		}
		nearbyCampaigns, err := arcadeinternal.BuildNearbyCampaigns(re.App, campaignFilters)
		if err != nil {
			return re.JSON(http.StatusBadGateway, map[string]any{
				"error":   "failed to load nearby campaign targets",
				"details": err.Error(),
			})
		}
		campaignSummaries, err = decorateNearbyCampaigns(re.App, items, nearbyCampaigns)
		if err != nil {
			return re.JSON(http.StatusBadGateway, map[string]any{
				"error":   "failed to build nearby campaigns",
				"details": err.Error(),
			})
		}
	}
	if err := readpolicy.CheckSummaries(re, items); err != nil {
		return err
	}
	// Never return IDs of venues outside the counted page.
	countryTotals := summarizeCountryTotals(results)
	if isExplorer {
		// The country pills show totals, but only the current page can
		// contribute a nearest venue or its distance.
		pageTotals := summarizeCountryTotals(selected)
		for country, visible := range pageTotals {
			visible.Total = countryTotals[country].Total
			pageTotals[country] = visible
		}
		countryTotals = pageTotals
	}
	response := map[string]any{
		"page":           page,
		"per_page":       nearbyPageSize,
		"last_page":      lastPage,
		"total":          total,
		"country_totals": countryTotals,
		"items":          items,
		"campaigns":      campaignSummaries,
	}

	if expandGame {
		if err := readpolicy.Check(re, expandedIDs...); err != nil {
			return err
		}
	}
	return respond(response)
}

func hasNearbyCabinetFilter(filters []nearbyGameFilter) bool {
	for _, filter := range filters {
		if strings.TrimSpace(filter.CabinetID) != "" {
			return true
		}
	}
	return false
}

func summarizeCountryTotals(results []arcadeDistance) map[string]countryTotal {
	totals := map[string]countryTotal{}
	for _, result := range results {
		country := result.candidate.Country
		if country == "" {
			continue
		}
		total, ok := totals[country]
		if !ok || result.distance < total.NearestArcade.DistanceKm {
			total.NearestArcade.ID = result.candidate.ID
			total.NearestArcade.DistanceKm = result.distance
		}
		total.Total++
		totals[country] = total
	}
	return totals
}

func parseOrderedIDs(params []string) []string {
	out := make([]string, 0, len(params))
	seen := map[string]struct{}{}
	for _, p := range params {
		for _, part := range strings.Split(p, ",") {
			if id := strings.TrimSpace(part); id != "" {
				if _, exists := seen[id]; exists {
					continue
				}
				seen[id] = struct{}{}
				out = append(out, id)
			}
		}
	}
	return out
}

func buildNearbyGameFilters(seriesIDs, cabinetIDs []string) ([]nearbyGameFilter, error) {
	if len(cabinetIDs) > 0 && len(seriesIDs) == 0 {
		return nil, errors.New("game_cabinet requires a paired game_series")
	}
	if len(cabinetIDs) > 0 && len(cabinetIDs) != len(seriesIDs) {
		return nil, errors.New("game_series and game_cabinet must have the same number of paired ids")
	}

	filters := make([]nearbyGameFilter, 0, len(seriesIDs))
	for i, seriesID := range seriesIDs {
		filter := nearbyGameFilter{SeriesID: seriesID}
		if len(cabinetIDs) > 0 {
			filter.CabinetID = cabinetIDs[i]
		}
		filters = append(filters, filter)
	}
	return filters, nil
}

func parseGroupedNearbyGameFilters(params []string) ([]nearbyGameFilter, error) {
	if len(params) == 0 {
		return nil, errors.New("game_filter requires at least one filter")
	}

	filters := make([]nearbyGameFilter, 0, len(params))
	seenSeries := make(map[string]struct{}, len(params))
	for _, raw := range params {
		var query nearbyGameFilterQuery
		if err := json.Unmarshal([]byte(raw), &query); err != nil {
			return nil, errors.New("game_filter must be valid JSON")
		}

		seriesID := strings.TrimSpace(query.SeriesID)
		if seriesID == "" {
			return nil, errors.New("game_filter series is required")
		}
		if _, exists := seenSeries[seriesID]; exists {
			return nil, errors.New("game_filter cannot contain duplicate series")
		}
		seenSeries[seriesID] = struct{}{}

		filters = append(filters, nearbyGameFilter{
			SeriesID:  seriesID,
			CabinetID: strings.TrimSpace(query.CabinetID),
		})
	}
	return filters, nil
}

func parseDistanceLimit(raw string) (float64, bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false, nil
	}
	val, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, false, err
	}
	if val < 0 {
		return 0, false, errors.New("distance_limit must be non-negative")
	}
	return val, true, nil
}

func filterExpandedGameItems(items any, filters []nearbyGameFilter) []map[string]any {
	raw, ok := items.([]map[string]any)
	if !ok || len(raw) == 0 || len(filters) == 0 {
		if ok {
			return raw
		}
		return []map[string]any{}
	}

	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		seriesID := expandedGameItemSeriesID(item)
		cabinetID := expandedGameItemCabinetID(item)
		if matchesNearbyGame(seriesID, cabinetID, filters) {
			out = append(out, item)
		}
	}
	return out
}

func expandedGameItemCabinetID(item map[string]any) string {
	if item == nil {
		return ""
	}
	switch cabinet := item["cabinet"].(type) {
	case string:
		return strings.TrimSpace(cabinet)
	case map[string]any:
		id, _ := cabinet["id"].(string)
		return strings.TrimSpace(id)
	default:
		return ""
	}
}

func expandedGameItemSeriesID(item map[string]any) string {
	seriesObj, ok := item["series"].(map[string]any)
	if !ok {
		return ""
	}
	seriesID, _ := seriesObj["id"].(string)
	return strings.TrimSpace(seriesID)
}

// One installed row contributes its quantity once. Filtering the expanded
// page uses this same predicate; venue inclusion still requires every group.
func matchesNearbyGame(seriesID, cabinetID string, filters []nearbyGameFilter) bool {
	for _, filter := range filters {
		if filter.matches(seriesID, cabinetID) {
			return true
		}
	}
	return len(filters) == 0
}

func matchingMachineCount(installations []ArcadeGameInstallation, filters []nearbyGameFilter) int {
	total := 0
	for _, installation := range installations {
		if matchesNearbyGame(installation.SeriesID, installation.CabinetID, filters) {
			total += installation.Quantity
		}
	}
	return total
}

func matchesAllGameFilters(installations []ArcadeGameInstallation, filters []nearbyGameFilter) bool {
	for _, filter := range filters {
		matched := false
		for _, installation := range installations {
			if filter.matches(installation.SeriesID, installation.CabinetID) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func (f nearbyGameFilter) matches(seriesID, cabinetID string) bool {
	return f.SeriesID == seriesID && (f.CabinetID == "" || strings.TrimSpace(cabinetID) == f.CabinetID)
}

func addressMatchesFilter(rawAddress any, normalizedFilter string) bool {
	address, ok := rawAddress.(string)
	if !ok {
		return false
	}
	normalizedAddress := normalizeAddressKeyword(address)
	if normalizedAddress == "" || normalizedFilter == "" {
		return false
	}

	addressTokens := strings.Fields(normalizedAddress)
	filterTokens := strings.Fields(normalizedFilter)
	if len(addressTokens) == 0 || len(filterTokens) == 0 {
		return false
	}

	// 단일 토큰 검색은 각 주소 토큰의 prefix 로 매칭해 오탐(예: 해운대구 vs 대구)을 줄인다.
	if len(filterTokens) == 1 {
		filterToken := filterTokens[0]
		for _, token := range addressTokens {
			if strings.HasPrefix(token, filterToken) {
				return true
			}
		}
		return false
	}

	// 다중 토큰 검색은 연속된 주소 토큰 구간에서 각 토큰 prefix 일치를 확인한다.
	window := len(filterTokens)
	for i := 0; i+window <= len(addressTokens); i++ {
		matched := true
		for j := 0; j < window; j++ {
			if !strings.HasPrefix(addressTokens[i+j], filterTokens[j]) {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

func normalizeAddressKeyword(raw string) string {
	normalized := strings.ToLower(strings.TrimSpace(raw))
	if normalized == "" {
		return ""
	}
	normalized = strings.Join(strings.Fields(normalized), " ")
	return regionAliasReplacer.Replace(normalized)
}
