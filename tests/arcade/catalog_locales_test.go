package arcade_test

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestCatalogLocaleRoundTrip(t *testing.T) {
	app := nativeNearbyApp(t, true)
	_, user := createAuthUserWithGrants(t, app, "moderator")
	_, session := nativeNearbySession(t, app, user)
	write := func(method, entity, id string, rev int, values map[string]any) map[string]any {
		body := map[string]any{"entity": entity, "operation_id": catalogOperation(), "reason": "Catalog locale test", "values": values}
		if id != "" {
			body["id"] = id
			body["expected_revision"] = rev
		}
		return nativeBulkRequest(t, app, method, "/moderation/game/catalog", session.AccessToken, body, 200).(map[string]any)["item"].(map[string]any)
	}
	game := write("POST", "series", "", 0, map[string]any{"series_number": 415, "en": "Game", "kr": "게임", "jp": "ゲーム", "cn": "游戏", "cn_short": "游", "tw": "遊戲", "vi": "Trò chơi", "idn": "Gim", "aliases": []string{"custom game"}})
	id := game["id"].(string)
	old := map[string]any{"series": id, "en": "PRiSM PLUS", "kr": "프리즘", "jp": "プリズム", "released_on": "2026-01-01"}
	old["price_default"] = map[string]any{"global": map[string]any{"modes": []any{map[string]any{"mode_key": "normal", "represent": true}}}}
	old["cn"] = "简体版本"
	old["aliases"] = []string{"prism+"}
	version := write("POST", "version", "", 0, old)
	delete(old, "cn")
	delete(old, "aliases")
	vid := version["id"].(string)
	edited := write("PUT", "version", vid, 1, old)
	if edited["cn"] != "简体版本" {
		t.Fatal(edited)
	}
	for tag, want := range map[string]string{"zh-CN": "游", "zh-TW": "遊戲", "id-ID": "Gim", "vi-VN": "Trò chơi", "en-US": "Game", "ko-KR": "게임", "ja-JP": "ゲーム"} {
		res := executeJSONRequest(t, app, "GET", "/game/catalog?locale="+tag, "", nil)
		var payload struct {
			Series, Versions []struct {
				ID, Name string
				Aliases  []string
			}
		}
		if err := json.NewDecoder(res.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		matched := 0
		for _, row := range payload.Series {
			if row.ID == id && row.Name == want && slices.Contains(row.Aliases, "custom game") {
				matched++
			}
		}
		for _, row := range payload.Versions {
			if row.ID == vid && slices.Contains(row.Aliases, "prism+") && (tag != "zh-CN" || row.Name == "简体版本") {
				matched++
			}
		}
		if matched != 2 {
			t.Fatalf("%s: %+v", tag, payload)
		}
	}
}
