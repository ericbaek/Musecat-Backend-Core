package arcade_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"
	pbtypes "github.com/pocketbase/pocketbase/tools/types"

	"github.com/ericbaek/musecat-backend-core/testutil/accessfixture"
)

func TestCampaignLocationBypass(t *testing.T) {
	accessfixture.FoundingPeriod(t)
	for _, tag := range []string{"season_supporter", "founding_supporter", "admin", "moderator"} {
		t.Run(tag+" can bypass location verification", func(t *testing.T) {
			app := newArcadeTestApp(t)
			token, arcadeID, campaignID, gameID, initialStateID := seedCampaignCheckFixture(t, app, []string{tag})

			response := executeJSONRequest(t, app, http.MethodPost, "/campaign/check", fmt.Sprintf(`{"campaign":%q,"arcade":%q,"game_id":%q,"result":"updated","bypass_location":true}`, campaignID, arcadeID, gameID), map[string]string{
				"Authorization": "Bearer " + token,
			})
			defer response.Body.Close()
			if response.StatusCode != http.StatusOK {
				t.Fatalf("expected bypass to succeed, got %d", response.StatusCode)
			}
			var responseBody struct {
				GainedExp int `json:"gained_exp"`
			}
			if err := json.NewDecoder(response.Body).Decode(&responseBody); err != nil {
				t.Fatalf("failed to decode campaign check response: %v", err)
			}
			if responseBody.GainedExp != 1 {
				t.Fatalf("expected bypass to award 1 XP, got %d", responseBody.GainedExp)
			}

			arcade, err := app.FindRecordById("arcade", arcadeID)
			if err != nil {
				t.Fatal(err)
			}
			if arcade.GetString("game_v2") == initialStateID {
				t.Fatal("expected campaign update to move the game state")
			}
			checks, err := app.FindRecordsByFilter("arcade_campaign_check", "campaign={:campaign} && game_id={:game_id}", "", 0, 0, map[string]any{
				"campaign": campaignID,
				"game_id":  gameID,
			})
			if err != nil || len(checks) != 1 || checks[0].GetString("result") != "updated" {
				t.Fatalf("expected updated campaign check, err=%v checks=%d", err, len(checks))
			}
		})
	}
}

func TestListArcadeCampaignsRequiresAuthentication(t *testing.T) {
	app := newArcadeTestApp(t)
	_, arcadeID, _, _, _ := seedCampaignCheckFixture(t, app, nil)

	response := executeJSONRequest(t, app, http.MethodGet, "/arcade/campaigns?id="+arcadeID, "", nil)
	defer response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected unauthenticated campaign list to be rejected, got %d", response.StatusCode)
	}
}

func TestListArcadeCampaignPresenceIsPublicAndRedacted(t *testing.T) {
	app := newArcadeTestApp(t)
	_, arcadeID, campaignID, gameID, _ := seedCampaignCheckFixture(t, app, nil)

	response := executeJSONRequest(t, app, http.MethodGet, "/arcade/campaigns/presence?id="+arcadeID, "", nil)
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("expected public campaign presence to succeed, got %d", response.StatusCode)
	}
	var payload struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
		t.Fatalf("failed to decode campaign presence response: %v", err)
	}
	if len(payload.Items) != 1 || payload.Items[0]["game_id"] != gameID {
		t.Fatalf("expected campaign %s to expose only game %s, got %#v", campaignID, gameID, payload.Items)
	}
	if _, ok := payload.Items[0]["campaign"]; ok {
		t.Fatal("campaign presence must not expose campaign details")
	}
}

func TestArcadeCampaignPromptsReviewWindow(t *testing.T) {
	type report struct {
		age      time.Duration
		verified bool
		wrong    bool
	}
	day := 24 * time.Hour
	for _, scenario := range []struct {
		name           string
		alreadyUpdated bool
		reports        []report
		wantPrompt     bool
	}{
		{name: "old version without reports", wantPrompt: true},
		{name: "already updated without campaign reports", alreadyUpdated: true},
		{name: "unverified within seven days", reports: []report{{age: 7*day - time.Hour}}, wantPrompt: true},
		{name: "unverified exactly seven days", reports: []report{{age: 7 * day}}},
		{name: "unverified expired", reports: []report{{age: 8 * day}}},
		{name: "one verified report hides immediately", reports: []report{{age: time.Minute, verified: true}}},
		{name: "verified exactly three days", reports: []report{{age: 3 * day, verified: true}}},
		{name: "verified expired", reports: []report{{age: 4 * day, verified: true}}},
		{name: "later unverified does not extend", reports: []report{{age: 8 * day}, {age: day}}},
		{name: "later verified does not extend", reports: []report{{age: 4 * day, verified: true}, {age: day, verified: true}}},
		{name: "verified after unverified hides immediately", reports: []report{{age: 4 * day}, {age: time.Minute, verified: true}}},
		{name: "verified replaces unverified deadline", reports: []report{{age: 5 * day}, {age: 4 * day, verified: true}}},
		{name: "unverified cannot extend verified deadline", reports: []report{{age: 4 * day, verified: true}, {age: day}}},
		{name: "two verified reports hide immediately", reports: []report{{age: 2 * day, verified: true}, {age: day, verified: true}}},
		{name: "two unverified reports hide immediately", reports: []report{{age: 2 * day}, {age: time.Minute}}},
		{name: "verified after wrong hides immediately", reports: []report{{age: 5 * day, verified: true}, {age: 4 * day, verified: true}, {age: 3 * day, wrong: true}, {age: time.Minute, verified: true}}},
		{name: "two verified after wrong hide immediately", reports: []report{{age: 5 * day, verified: true}, {age: 4 * day, wrong: true}, {age: 2 * day, verified: true}, {age: day, verified: true}}},
		{name: "wrong resets verified deadline", reports: []report{{age: 5 * day, verified: true}, {age: 4 * day, wrong: true}, {age: day}}, wantPrompt: true},
		{name: "wrong resets unverified count", reports: []report{{age: 5 * day}, {age: 4 * day}, {age: 3 * day, wrong: true}, {age: day}}, wantPrompt: true},
		{name: "two unverified after wrong hide immediately", reports: []report{{age: 5 * day}, {age: 4 * day, wrong: true}, {age: 2 * day}, {age: time.Minute}}},
		{name: "wrong resets unverified deadline", reports: []report{{age: 9 * day}, {age: 8 * day, wrong: true}, {age: 6 * day}}, wantPrompt: true},
		{name: "verified after wrong hides even after four days", reports: []report{{age: 9 * day}, {age: 8 * day, wrong: true}, {age: 5 * day}, {age: 4 * day, verified: true}}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			app := newArcadeTestApp(t)
			token, arcadeID, campaignID, gameID, _ := seedCampaignCheckFixture(t, app, []string{"season_supporter"})
			campaign, err := app.FindRecordById("arcade_campaign", campaignID)
			if err != nil {
				t.Fatal(err)
			}
			campaign.Set("start_at", time.Now().UTC().Add(-10*24*time.Hour))
			if err := app.Save(campaign); err != nil {
				t.Fatal(err)
			}
			if scenario.alreadyUpdated {
				arcade, err := app.FindRecordById("arcade", arcadeID)
				if err != nil {
					t.Fatal(err)
				}
				arcadeID, _ = seedPublicArcade(t, app, arcade.GetString("createdBy"), arcadeSeed{
					Name: "Already Updated Arcade", Address: "Updated Street", Country: "KR",
					Timezone: "Asia/Seoul", Location: location{Lat: 37.5, Lon: 127.0},
				})
				entries, _ := seedBulkHistoryState(t, app, arcadeID, arcade.GetString("createdBy"), campaign.GetString("to_version"))
				gameID = entries[0]
			} else if len(scenario.reports) > 0 {
				response := executeJSONRequest(t, app, http.MethodPost, "/campaign/check", fmt.Sprintf(`{"campaign":%q,"arcade":%q,"game_id":%q,"result":"updated","bypass_location":true}`, campaignID, arcadeID, gameID), map[string]string{"Authorization": "Bearer " + token})
				response.Body.Close()
				if response.StatusCode != http.StatusOK {
					t.Fatalf("expected updated report to succeed, got %d", response.StatusCode)
				}
				checks, err := app.FindRecordsByFilter("arcade_campaign_check", "campaign={:campaign}", "", 1, 0, dbx.Params{"campaign": campaignID})
				if err != nil || len(checks) != 1 {
					t.Fatalf("load report: %v", err)
				}
				first := checks[0]
				for index, input := range scenario.reports {
					check := first
					if index > 0 {
						check = core.NewRecord(first.Collection())
						for _, field := range []string{"campaign", "arcade", "game_id", "user", "state_id"} {
							check.Set(field, first.Get(field))
						}
					}
					result := "updated"
					if input.wrong {
						result = "still_old"
					}
					check.Set("result", result)
					check.Set("location_verified", input.verified)
					if err := app.Save(check); err != nil {
						t.Fatal(err)
					}
					created, _ := pbtypes.ParseDateTime(time.Now().UTC().Add(-input.age))
					// Keep updated fresh: only immutable creation time controls expiry.
					if _, err := app.NonconcurrentDB().NewQuery("UPDATE arcade_campaign_check SET created={:created} WHERE id={:id}").Bind(dbx.Params{"created": created, "id": check.Id}).Execute(); err != nil {
						t.Fatal(err)
					}
				}
			}

			for _, endpoint := range []struct {
				path    string
				headers map[string]string
			}{
				{path: "/arcade/campaigns", headers: map[string]string{"Authorization": "Bearer " + token}},
				{path: "/arcade/campaigns/presence"},
			} {
				response := executeJSONRequest(t, app, http.MethodGet, endpoint.path+"?id="+arcadeID, "", endpoint.headers)
				var payload struct {
					Items []map[string]any `json:"items"`
				}
				err := json.NewDecoder(response.Body).Decode(&payload)
				response.Body.Close()
				if response.StatusCode != http.StatusOK || err != nil {
					t.Fatalf("%s failed: status=%d err=%v", endpoint.path, response.StatusCode, err)
				}
				wantCount := 0
				if scenario.wantPrompt {
					wantCount = 1
				}
				if len(payload.Items) != wantCount {
					t.Fatalf("%s: expected %d prompts, got %#v", endpoint.path, wantCount, payload.Items)
				}
				if scenario.wantPrompt {
					if endpoint.path == "/arcade/campaigns/presence" {
						if payload.Items[0]["game_id"] != gameID {
							t.Fatalf("expected presence for game %s, got %#v", gameID, payload.Items)
						}
					} else {
						target := payload.Items[0]["target"].(map[string]any)
						if len(scenario.reports) > 0 {
							expires, ok := target["review_expires_at"].(string)
							deadline, err := time.Parse(time.RFC3339Nano, expires)
							if !ok || err != nil {
								t.Fatalf("expected review deadline, got %#v", target)
							}
							var anchor *report
							for index := range scenario.reports {
								input := &scenario.reports[index]
								if input.wrong {
									anchor = nil
									continue
								}
								if anchor == nil {
									anchor = input
								}
							}
							expected := time.Now().UTC().Add(7*day - anchor.age)
							if delta := deadline.Sub(expected); delta < -time.Second || delta > time.Second {
								t.Fatalf("expected deadline near %s, got %s", expected, deadline)
							}
						}
						game := target["game"].(map[string]any)
						if game["id"] != gameID {
							t.Fatalf("expected prompt for game %s, got %#v", gameID, payload.Items)
						}
					}
				}
			}
		})
	}
}

func TestPhotoCampaignListsOnlyPublicOpenArcadesWithoutPhotos(t *testing.T) {
	app := newArcadeTestApp(t)
	t.Cleanup(app.Cleanup)
	_, user := createAuthUser(t, app)

	missingID, _ := seedPublicArcade(t, app, user.Id, arcadeSeed{
		Name:     "Photo Campaign Missing",
		Address:  "Missing Photo Street",
		Location: location{Lat: 37.5665, Lon: 126.978},
	})
	closedID, _ := seedPublicArcade(t, app, user.Id, arcadeSeed{
		Name:     "Photo Campaign Closed",
		Address:  "Closed Photo Street",
		Location: location{Lat: 37.5666, Lon: 126.978},
	})
	setArcadeVisibility(t, app, closedID, true, true)

	response := executeJSONRequest(t, app, http.MethodGet, "/campaign/photo?page=1&per_page=1", "", nil)
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("expected photo campaign list to succeed, got %d", response.StatusCode)
	}
	var payload struct {
		Page     int `json:"page"`
		PerPage  int `json:"per_page"`
		LastPage int `json:"last_page"`
		Total    int `json:"total"`
		Items    []struct {
			Arcade struct {
				ID string `json:"id"`
			} `json:"arcade"`
			PhotoStatus     string  `json:"photo_status"`
			LastPublicPhoto *string `json:"last_public_photo_at"`
		} `json:"items"`
	}
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
		t.Fatalf("decode photo campaign response: %v", err)
	}
	if payload.Page != 1 || payload.PerPage != 1 || payload.Total != 1 || payload.LastPage != 1 || len(payload.Items) != 1 {
		t.Fatalf("unexpected photo campaign pagination: %#v", payload)
	}
	item := payload.Items[0]
	if item.Arcade.ID != missingID || item.PhotoStatus != "missing" || item.LastPublicPhoto != nil {
		t.Fatalf("unexpected photo campaign item: %#v", item)
	}
}

func TestCampaignLocationBypassWithoutLevelRestriction(t *testing.T) {
	app := newArcadeTestApp(t)
	token, arcadeID, campaignID, gameID, initialStateID := seedCampaignCheckFixture(t, app, nil)

	response := executeJSONRequest(t, app, http.MethodPost, "/campaign/check", fmt.Sprintf(`{"campaign":%q,"arcade":%q,"game_id":%q,"result":"updated","bypass_location":true}`, campaignID, arcadeID, gameID), map[string]string{
		"Authorization": "Bearer " + token,
	})
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("expected below-level-10 bypass to succeed, got %d", response.StatusCode)
	}

	arcade, err := app.FindRecordById("arcade", arcadeID)
	if err != nil {
		t.Fatal(err)
	}
	if arcade.GetString("game_v2") == initialStateID {
		t.Fatal("expected bypass to move the game state")
	}
}

func TestCampaignStillOldBypassAwardsNoXP(t *testing.T) {
	app := newArcadeTestApp(t)
	token, arcadeID, campaignID, gameID, _ := seedCampaignCheckFixture(t, app, []string{"season_supporter"})
	body := fmt.Sprintf(`{"campaign":%q,"arcade":%q,"game_id":%q,"result":"still_old","bypass_location":true}`, campaignID, arcadeID, gameID)

	for index, wantExp := range []int{0, 0} {
		response := executeJSONRequest(t, app, http.MethodPost, "/campaign/check", body, map[string]string{
			"Authorization": "Bearer " + token,
		})
		defer response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Fatalf("request %d: expected 200, got %d", index+1, response.StatusCode)
		}
		var responseBody struct {
			GainedExp int `json:"gained_exp"`
		}
		if err := json.NewDecoder(response.Body).Decode(&responseBody); err != nil {
			t.Fatalf("request %d: failed to decode response: %v", index+1, err)
		}
		if responseBody.GainedExp != wantExp {
			t.Fatalf("request %d: expected %d XP, got %d", index+1, wantExp, responseBody.GainedExp)
		}
	}
}

func TestCampaignStillOldVerifiedAwardsCampaignXPOnlyOnce(t *testing.T) {
	for _, rollback := range []bool{false, true} {
		for _, initialUnverified := range []bool{false, true} {
			t.Run(fmt.Sprintf("rollback=%t/initial_unverified=%t", rollback, initialUnverified), func(t *testing.T) {
				app := newArcadeTestApp(t)
				token, arcadeID, campaignID, gameID, _ := seedCampaignCheckFixture(t, app, nil)
				headers := map[string]string{"Authorization": "Bearer " + token}
				if initialUnverified {
					body := fmt.Sprintf(`{"campaign":%q,"arcade":%q,"game_id":%q,"result":"still_old","bypass_location":true}`, campaignID, arcadeID, gameID)
					payload := decodeJSONMap(t, executeJSONRequest(t, app, http.MethodPost, "/campaign/check", body, headers))
					if payload["gained_exp"] != float64(0) {
						t.Fatalf("unverified report awarded XP: %#v", payload)
					}
				}
				if rollback {
					body := fmt.Sprintf(`{"campaign":%q,"arcade":%q,"game_id":%q,"result":"updated","bypass_location":true}`, campaignID, arcadeID, gameID)
					assertContractStatus(t, executeJSONRequest(t, app, http.MethodPost, "/campaign/check", body, headers), http.StatusOK)
				}
				arcade, err := app.FindRecordById("arcade", arcadeID)
				if err != nil {
					t.Fatal(err)
				}
				userID := arcade.GetString("createdBy")
				visitAt := time.Now().UTC()
				seedArcadeVisit(t, app, userID, arcadeID, visitAt)
				zone, err := time.LoadLocation(arcade.GetString("timezone"))
				if err != nil {
					t.Fatal(err)
				}
				visit, err := app.FindFirstRecordByFilter("arcade_visit", "user={:user} && arcade={:arcade}", dbx.Params{"user": userID, "arcade": arcadeID})
				if err != nil {
					t.Fatal(err)
				}
				visit.Set("visit_day", visitAt.In(zone).Format("2006-01-02"))
				if err := app.Save(visit); err != nil {
					t.Fatal(err)
				}
				body := fmt.Sprintf(`{"campaign":%q,"arcade":%q,"game_id":%q,"result":"still_old"}`, campaignID, arcadeID, gameID)
				for _, wantXP := range []float64{10, 0} {
					payload := decodeJSONMap(t, executeJSONRequest(t, app, http.MethodPost, "/campaign/check", body, headers))
					if payload["gained_exp"] != wantXP {
						t.Fatalf("expected %v XP, got %#v", wantXP, payload)
					}
				}
			})
		}
	}
}

func TestCampaignStillOldRevertsRecentUpdateAndKeepsReportHistory(t *testing.T) {
	accessfixture.FoundingPeriod(t)
	app := newArcadeTestApp(t)
	firstToken, arcadeID, campaignID, gameID, initialStateID := seedCampaignCheckFixture(t, app, []string{"season_supporter"})
	secondToken, secondUser := createAuthUserWithGrants(t, app, "founding_supporter")
	setCampaignUserExp(t, app, secondUser.Id, 59)

	updatedBody := fmt.Sprintf(`{"campaign":%q,"arcade":%q,"game_id":%q,"result":"updated","bypass_location":true}`, campaignID, arcadeID, gameID)
	response := executeJSONRequest(t, app, http.MethodPost, "/campaign/check", updatedBody, map[string]string{
		"Authorization": "Bearer " + firstToken,
	})
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("expected update report to succeed, got %d", response.StatusCode)
	}
	arcade, err := app.FindRecordById("arcade", arcadeID)
	if err != nil {
		t.Fatalf("failed to load updated arcade: %v", err)
	}
	updatedStateID := arcade.GetString("game_v2")
	if updatedStateID == initialStateID {
		t.Fatal("expected update report to move the game state")
	}

	stillOldBody := fmt.Sprintf(`{"campaign":%q,"arcade":%q,"game_id":%q,"result":"still_old","bypass_location":true}`, campaignID, arcadeID, gameID)
	response = executeJSONRequest(t, app, http.MethodPost, "/campaign/check", stillOldBody, map[string]string{
		"Authorization": "Bearer " + secondToken,
	})
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("expected rollback report to succeed, got %d", response.StatusCode)
	}
	var responseBody struct {
		RolledBack bool `json:"rolled_back"`
		GainedExp  int  `json:"gained_exp"`
	}
	if err := json.NewDecoder(response.Body).Decode(&responseBody); err != nil {
		t.Fatalf("failed to decode rollback response: %v", err)
	}
	if !responseBody.RolledBack || responseBody.GainedExp != 0 {
		t.Fatalf("expected rollback and no XP, got %#v", responseBody)
	}

	arcade, err = app.FindRecordById("arcade", arcadeID)
	if err != nil {
		t.Fatalf("failed to load rolled-back arcade: %v", err)
	}
	rolledBackStateID := arcade.GetString("game_v2")
	if rolledBackStateID == updatedStateID {
		t.Fatal("expected rollback to create a new game state")
	}
	rows, err := app.FindRecordsByFilter("arcade_game_history", "batch={:batch} && entry={:entry}", "", 1, 0, map[string]any{
		"batch": rolledBackStateID,
		"entry": gameID,
	})
	if err != nil || len(rows) != 1 {
		t.Fatalf("expected one rolled-back game row, err=%v rows=%d", err, len(rows))
	}
	campaign, err := app.FindRecordById("arcade_campaign", campaignID)
	if err != nil {
		t.Fatalf("failed to load campaign: %v", err)
	}
	if rows[0].GetString("version") != campaign.GetString("from_version") {
		t.Fatalf("expected rollback version %q, got %q", campaign.GetString("from_version"), rows[0].GetString("version"))
	}

	checks, err := app.FindRecordsByFilter("arcade_campaign_check", "campaign={:campaign} && arcade={:arcade} && game_id={:game_id}", "-created", 0, 0, map[string]any{
		"campaign": campaignID,
		"arcade":   arcadeID,
		"game_id":  gameID,
	})
	if err != nil || len(checks) != 2 {
		t.Fatalf("expected two campaign report events, err=%v checks=%d", err, len(checks))
	}
	if checks[0].GetString("result") != "still_old" || checks[0].GetBool("location_verified") || checks[1].GetString("result") != "updated" || checks[1].GetBool("location_verified") {
		t.Fatalf("expected newest-first unverified report history, got %#v", checks)
	}
}

func TestCampaignCheckStoresVerifiedLocation(t *testing.T) {
	accessfixture.FoundingPeriod(t)
	for _, initialUnverified := range []bool{false, true} {
		t.Run(fmt.Sprintf("initial_unverified=%t", initialUnverified), func(t *testing.T) {
			app := newArcadeTestApp(t)
			token, arcadeID, campaignID, gameID, _ := seedCampaignCheckFixture(t, app, []string{"season_supporter"})
			if initialUnverified {
				response := executeJSONRequest(t, app, http.MethodPost, "/campaign/check", fmt.Sprintf(`{"campaign":%q,"arcade":%q,"game_id":%q,"result":"updated","bypass_location":true}`, campaignID, arcadeID, gameID), map[string]string{"Authorization": "Bearer " + token})
				response.Body.Close()
				if response.StatusCode != http.StatusOK {
					t.Fatalf("unverified report failed: %d", response.StatusCode)
				}
			}
			arcade, err := app.FindRecordById("arcade", arcadeID)
			if err != nil {
				t.Fatalf("failed to load arcade: %v", err)
			}
			visitAt := time.Now().UTC()
			userID := arcade.GetString("createdBy")
			seedArcadeVisit(t, app, userID, arcadeID, visitAt)
			location, err := time.LoadLocation(arcade.GetString("timezone"))
			if err != nil {
				t.Fatalf("failed to load arcade timezone: %v", err)
			}
			visits, err := app.FindRecordsByFilter("arcade_visit", "user={:user} && arcade={:arcade}", "", 1, 0, map[string]any{
				"user":   userID,
				"arcade": arcadeID,
			})
			if err != nil || len(visits) != 1 {
				t.Fatalf("failed to load seeded arcade visit: err=%v visits=%d", err, len(visits))
			}
			visits[0].Set("visit_day", visitAt.In(location).Format("2006-01-02"))
			if err := app.Save(visits[0]); err != nil {
				t.Fatalf("failed to set seeded visit day in arcade timezone: %v", err)
			}

			body := fmt.Sprintf(`{"campaign":%q,"arcade":%q,"game_id":%q,"result":"updated"}`, campaignID, arcadeID, gameID)
			response := executeJSONRequest(t, app, http.MethodPost, "/campaign/check", body, map[string]string{
				"Authorization": "Bearer " + token,
			})
			response.Body.Close()
			if response.StatusCode != http.StatusOK {
				t.Fatalf("expected verified report to succeed, got %d", response.StatusCode)
			}
			checks, err := app.FindRecordsByFilter("arcade_campaign_check", "campaign={:campaign} && game_id={:game_id}", "-created", 0, 0, map[string]any{
				"campaign": campaignID,
				"game_id":  gameID,
			})
			wantCount := 1
			if initialUnverified {
				wantCount = 2
			}
			if err != nil || len(checks) != wantCount || !checks[0].GetBool("location_verified") {
				t.Fatalf("expected verified campaign report, err=%v checks=%d", err, len(checks))
			}
			response = executeJSONRequest(t, app, http.MethodPost, "/campaign/check", body, map[string]string{"Authorization": "Bearer " + token})
			response.Body.Close()
			if response.StatusCode != http.StatusOK {
				t.Fatalf("repeat verified report failed: %d", response.StatusCode)
			}
			repeated, err := app.FindRecordsByFilter("arcade_campaign_check", "campaign={:campaign}", "", 0, 0, dbx.Params{"campaign": campaignID})
			if err != nil || len(repeated) != wantCount {
				t.Fatalf("repeat verification created another report: count=%d err=%v", len(repeated), err)
			}
			// A Wrong report starts a new cycle even for an earlier verified reporter.
			secondToken, secondUser := createAuthUserWithGrants(t, app, "founding_supporter")
			setCampaignUserExp(t, app, secondUser.Id, 59)
			for _, result := range []string{"still_old", "updated"} {
				response = executeJSONRequest(t, app, http.MethodPost, "/campaign/check", fmt.Sprintf(`{"campaign":%q,"arcade":%q,"game_id":%q,"result":%q,"bypass_location":true}`, campaignID, arcadeID, gameID, result), map[string]string{"Authorization": "Bearer " + secondToken})
				response.Body.Close()
				if response.StatusCode != http.StatusOK {
					t.Fatalf("new cycle %s failed: %d", result, response.StatusCode)
				}
			}
			response = executeJSONRequest(t, app, http.MethodPost, "/campaign/check", body, map[string]string{"Authorization": "Bearer " + token})
			response.Body.Close()
			if response.StatusCode != http.StatusOK {
				t.Fatalf("new cycle verification failed: %d", response.StatusCode)
			}
			checks, err = app.FindRecordsByFilter("arcade_campaign_check", "campaign={:campaign}", "", 0, 0, dbx.Params{"campaign": campaignID})
			if err != nil || len(checks) != wantCount+3 {
				t.Fatalf("expected verified report after Wrong, count=%d err=%v", len(checks), err)
			}

		})
	}
}

func TestGetCampaignIncludesUpdatedItemsAndReportLog(t *testing.T) {
	accessfixture.FoundingPeriod(t)
	app := newArcadeTestApp(t)
	firstToken, arcadeID, campaignID, gameID, _ := seedCampaignCheckFixture(t, app, []string{"season_supporter"})
	secondToken, secondUser := createAuthUserWithGrants(t, app, "founding_supporter")
	setCampaignUserExp(t, app, secondUser.Id, 59)
	campaign, err := app.FindRecordById("arcade_campaign", campaignID)
	if err != nil {
		t.Fatalf("failed to load campaign: %v", err)
	}
	_, alreadyUpdatedOwner := createAuthUser(t, app)
	alreadyUpdatedArcadeID, _ := seedPublicArcade(t, app, alreadyUpdatedOwner.Id, arcadeSeed{
		Name:     "Already Updated Arcade",
		Address:  "Updated Street",
		Country:  "KR",
		Timezone: "Asia/Seoul",
		Location: location{Lat: 37.51, Lon: 127.01},
	})
	seedBulkHistoryState(t, app, alreadyUpdatedArcadeID, alreadyUpdatedOwner.Id, campaign.GetString("to_version"))

	stillOld := fmt.Sprintf(`{"campaign":%q,"arcade":%q,"game_id":%q,"result":"still_old","bypass_location":true}`, campaignID, arcadeID, gameID)
	response := executeJSONRequest(t, app, http.MethodPost, "/campaign/check", stillOld, map[string]string{
		"Authorization": "Bearer " + firstToken,
	})
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("expected still_old report to succeed, got %d", response.StatusCode)
	}

	updated := fmt.Sprintf(`{"campaign":%q,"arcade":%q,"game_id":%q,"result":"updated","bypass_location":true}`, campaignID, arcadeID, gameID)
	response = executeJSONRequest(t, app, http.MethodPost, "/campaign/check", updated, map[string]string{
		"Authorization": "Bearer " + secondToken,
	})
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("expected updated report to succeed, got %d", response.StatusCode)
	}

	response = executeJSONRequest(t, app, http.MethodGet, "/campaign?id="+campaignID, "", nil)
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(response.Body)
		t.Fatalf("expected campaign detail to succeed, got %d: %s", response.StatusCode, body)
	}
	var payload struct {
		Campaign map[string]any   `json:"campaign"`
		Items    []map[string]any `json:"items"`
		Updated  []map[string]any `json:"updated_items"`
		Logs     []map[string]any `json:"logs"`
		Latest   map[string]any   `json:"latest_still_old_report"`
	}
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
		t.Fatalf("failed to decode campaign detail: %v", err)
	}
	if len(payload.Items) != 0 {
		t.Fatalf("expected old target to leave the pending list after update, got %d", len(payload.Items))
	}
	if len(payload.Updated) != 2 {
		t.Fatalf("expected both reported and already-updated targets, got %d", len(payload.Updated))
	}
	foundAlreadyUpdated := false
	for _, item := range payload.Updated {
		if item["status"] != "updated" {
			t.Fatalf("expected updated target status, got %#v", item["status"])
		}
		arcade, ok := item["arcade"].(map[string]any)
		if ok && arcade["id"] == alreadyUpdatedArcadeID {
			foundAlreadyUpdated = true
		}
	}
	if !foundAlreadyUpdated {
		t.Fatalf("expected already-updated arcade %q in updated targets", alreadyUpdatedArcadeID)
	}
	var reportedTarget map[string]any
	for _, item := range payload.Updated {
		arcade, _ := item["arcade"].(map[string]any)
		if arcade["id"] == arcadeID {
			reportedTarget = item
			break
		}
	}
	if reportedTarget["last_still_old_report"] == nil {
		t.Fatal("expected updated target to retain the latest still_old reporter")
	}
	reports, ok := reportedTarget["reports"].([]any)
	if !ok || len(reports) != 2 {
		t.Fatalf("expected updated target report history, got %#v", reportedTarget["reports"])
	}
	if report, ok := reports[0].(map[string]any); !ok || report["location_verified"] != false {
		t.Fatalf("expected report location status in target history, got %#v", reports[0])
	}
	if len(payload.Logs) != 2 {
		t.Fatalf("expected two campaign reports, got %d", len(payload.Logs))
	}
	if payload.Logs[0]["reaction"] != "updated" || payload.Logs[1]["reaction"] != "still_old" {
		t.Fatalf("expected newest-first report reactions, got %#v and %#v", payload.Logs[0]["reaction"], payload.Logs[1]["reaction"])
	}
	if payload.Latest == nil || payload.Latest["reaction"] != "still_old" {
		t.Fatalf("expected latest still_old report, got %#v", payload.Latest)
	}
	if got, ok := payload.Campaign["updated_count"].(float64); !ok || got != 2 {
		t.Fatalf("expected campaign updated_count=2, got %#v", payload.Campaign["updated_count"])
	}
}

func TestNearbyIncludesCampaignsForVisibleArcades(t *testing.T) {
	app := newArcadeTestApp(t)
	token, arcadeID, campaignID, gameID, _ := seedCampaignCheckFixture(t, app, []string{"season_supporter"})
	campaign, err := app.FindRecordById("arcade_campaign", campaignID)
	if err != nil {
		t.Fatalf("failed to load campaign: %v", err)
	}
	fromVersion, err := app.FindRecordById("game_series_version", campaign.GetString("from_version"))
	if err != nil {
		t.Fatalf("failed to load campaign version: %v", err)
	}
	seriesID := fromVersion.GetString("series")

	arcade, err := app.FindRecordById("arcade", arcadeID)
	if err != nil {
		t.Fatalf("failed to load arcade: %v", err)
	}
	basic, err := app.FindRecordById("arcade_basic", arcade.GetString("basic"))
	if err != nil {
		t.Fatalf("failed to load arcade basic: %v", err)
	}
	basic.Set("location", map[string]any{"lat": 38.0, "lon": 127.0})
	if err := app.Save(basic); err != nil {
		t.Fatalf("failed to move arcade: %v", err)
	}

	guest := executeJSONRequest(t, app, http.MethodGet, "/arcades/nearby?lat=37.5&lon=127.0&expand=true&game_series="+seriesID, "", nil)
	var guestPayload struct {
		Items     []map[string]any `json:"items"`
		Campaigns []any            `json:"campaigns"`
	}
	if err := json.NewDecoder(guest.Body).Decode(&guestPayload); err != nil {
		t.Fatal(err)
	}
	guest.Body.Close()
	if guest.StatusCode != 200 || len(guestPayload.Campaigns) != 0 {
		t.Fatal("guest campaign series disclosure", guestPayload)
	}
	for _, item := range guestPayload.Items {
		for _, key := range []string{"game", "game_series", "campaigns"} {
			if _, ok := item[key]; ok {
				t.Fatalf("guest exposed %s", key)
			}
		}
	}
	response := executeJSONRequest(t, app, http.MethodGet, "/arcades/nearby?lat=37.5&lon=127.0&game_series="+seriesID, "", map[string]string{"Authorization": "Bearer " + token})
	var payload struct {
		Items     []map[string]any `json:"items"`
		Campaigns []map[string]any `json:"campaigns"`
	}
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
		response.Body.Close()
		t.Fatalf("failed to decode nearby response: %v", err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("expected nearby request to succeed, got %d", response.StatusCode)
	}
	var visibleItem map[string]any
	for _, item := range payload.Items {
		if item["id"] == arcadeID {
			visibleItem = item
			break
		}
	}
	if visibleItem == nil {
		t.Fatalf("expected moved arcade %q in nearby results", arcadeID)
	}
	itemCampaigns, ok := visibleItem["campaigns"].([]any)
	if !ok || len(itemCampaigns) != 1 || itemCampaigns[0].(map[string]any)["id"] != campaignID {
		t.Fatalf("expected campaign marker on nearby arcade, got %#v", visibleItem["campaigns"])
	}
	if len(payload.Campaigns) != 1 || payload.Campaigns[0]["id"] != campaignID || payload.Campaigns[0]["nearby_target_count"] != float64(1) {
		t.Fatalf("expected current-page campaign summary, got %#v", payload.Campaigns)
	}

	check := fmt.Sprintf(`{"campaign":%q,"arcade":%q,"game_id":%q,"result":"updated","bypass_location":true}`, campaignID, arcadeID, gameID)
	response = executeJSONRequest(t, app, http.MethodPost, "/campaign/check", check, map[string]string{
		"Authorization": "Bearer " + token,
	})
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("expected campaign update to succeed, got %d", response.StatusCode)
	}

	response = executeJSONRequest(t, app, http.MethodGet, "/arcades/nearby?lat=37.5&lon=127.0&game_series="+seriesID, "", nil)
	defer response.Body.Close()
	payload = struct {
		Items     []map[string]any `json:"items"`
		Campaigns []map[string]any `json:"campaigns"`
	}{}
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
		t.Fatalf("failed to decode updated nearby response: %v", err)
	}
	if len(payload.Campaigns) != 0 {
		t.Fatalf("expected no campaign after the visible target was updated, got %#v", payload.Campaigns)
	}
}

func seedCampaignCheckFixture(tb testing.TB, app *tests.TestApp, tags []string) (token, arcadeID, campaignID, gameID, stateID string) {
	tb.Helper()
	ensureCampaignCollectionsForTest(tb, app)

	token, user := createAuthUserWithGrants(tb, app, tags...)
	if len(tags) > 0 {
		setCampaignUserExp(tb, app, user.Id, 59)
	}
	arcadeID, _ = seedPublicArcade(tb, app, user.Id, arcadeSeed{
		Name:     "Campaign Arcade",
		Address:  "Campaign Street",
		Country:  "KR",
		Timezone: "Asia/Seoul",
		Location: location{Lat: 37.5, Lon: 127.0},
	})
	seriesID := seedGameSeries(tb, app, 901, "Campaign Series")
	fromVersion := seedGameSeriesVersionWithSeries(tb, app, seriesID, "2025-01-01", "Old Version")
	toVersion := seedGameSeriesVersionWithSeries(tb, app, seriesID, "2026-01-01", "New Version")
	entries, stateID := seedBulkHistoryState(tb, app, arcadeID, user.Id, fromVersion)
	gameID = entries[0]

	collection, err := app.FindCollectionByNameOrId("arcade_campaign")
	if err != nil {
		tb.Fatalf("failed to load campaign collection: %v", err)
	}
	campaign := core.NewRecord(collection)
	campaign.Set("from_version", fromVersion)
	campaign.Set("to_version", toVersion)
	campaign.Set("cabinet_scope", "all")
	campaign.Set("cabinets", []string{})
	campaign.Set("country_scope", "all")
	campaign.Set("countries", []string{})
	campaign.Set("reward_exp", 10)
	campaign.Set("status", "active")
	campaign.Set("start_at", time.Now().UTC().Add(-time.Hour))
	campaign.Set("end_at", time.Now().UTC().Add(time.Hour))
	campaign.Set("created_by", user.Id)
	if err := app.Save(campaign); err != nil {
		tb.Fatalf("failed to seed campaign: %v", err)
	}
	campaignID = campaign.Id

	return token, arcadeID, campaignID, gameID, stateID
}

func setCampaignUserExp(tb testing.TB, app *tests.TestApp, userID string, exp int) {
	tb.Helper()
	collection, err := app.FindCollectionByNameOrId("user_level")
	if err != nil {
		tb.Fatalf("failed to load user level collection: %v", err)
	}
	record, err := app.FindRecordById("user_level", userID)
	if err != nil {
		record = core.NewRecord(collection)
		record.Set("id", userID)
		record.Set("user", userID)
	}
	record.Set("exp", exp)
	if err := app.Save(record); err != nil {
		tb.Fatalf("failed to set campaign user exp: %v", err)
	}
}

func ensureCampaignCollectionsForTest(tb testing.TB, app core.App) {
	tb.Helper()
	// Campaign collections are deployed by Backend Full, so Core tests create
	// only the reusable API contract needed for this handler coverage.
	if _, err := app.FindCollectionByNameOrId("arcade_campaign"); err != nil {
		users, err := app.FindCollectionByNameOrId("user")
		if err != nil {
			tb.Fatalf("failed to load user collection: %v", err)
		}
		versions, err := app.FindCollectionByNameOrId("game_series_version")
		if err != nil {
			tb.Fatalf("failed to load game version collection: %v", err)
		}
		cabinets, err := app.FindCollectionByNameOrId("game_cabinet")
		if err != nil {
			tb.Fatalf("failed to load cabinet collection: %v", err)
		}
		campaign := core.NewBaseCollection("arcade_campaign")
		campaign.Fields.Add(
			&core.RelationField{Name: "from_version", CollectionId: versions.Id, Required: true, MaxSelect: 1},
			&core.RelationField{Name: "to_version", CollectionId: versions.Id, Required: true, MaxSelect: 1},
			&core.SelectField{Name: "cabinet_scope", Values: []string{"all", "include"}, Required: true, MaxSelect: 1},
			&core.RelationField{Name: "cabinets", CollectionId: cabinets.Id, MaxSelect: 50},
			&core.SelectField{Name: "country_scope", Values: []string{"all", "include", "exclude"}, Required: true, MaxSelect: 1},
			&core.JSONField{Name: "countries"},
			&core.NumberField{Name: "reward_exp", Required: true, OnlyInt: true, Min: func() *float64 { value := float64(1); return &value }()},
			&core.SelectField{Name: "status", Values: []string{"draft", "active", "ended"}, Required: true, MaxSelect: 1},
			&core.DateField{Name: "start_at", Required: true},
			&core.DateField{Name: "end_at", Required: true},
			&core.RelationField{Name: "created_by", CollectionId: users.Id, Required: true, MaxSelect: 1},
		)
		if err := app.Save(campaign); err != nil {
			tb.Fatalf("failed to create campaign collection: %v", err)
		}
	}

	if _, err := app.FindCollectionByNameOrId("arcade_campaign_check"); err != nil {
		campaign, err := app.FindCollectionByNameOrId("arcade_campaign")
		if err != nil {
			tb.Fatalf("failed to load campaign collection: %v", err)
		}
		arcades, err := app.FindCollectionByNameOrId("arcade")
		if err != nil {
			tb.Fatalf("failed to load arcade collection: %v", err)
		}
		users, err := app.FindCollectionByNameOrId("user")
		if err != nil {
			tb.Fatalf("failed to load user collection: %v", err)
		}
		entries, err := app.FindCollectionByNameOrId("arcade_game_id")
		if err != nil {
			tb.Fatalf("failed to load game entry collection: %v", err)
		}
		checks := core.NewBaseCollection("arcade_campaign_check")
		checks.Fields.Add(
			&core.RelationField{Name: "campaign", CollectionId: campaign.Id, Required: true, MaxSelect: 1},
			&core.RelationField{Name: "arcade", CollectionId: arcades.Id, Required: true, MaxSelect: 1},
			&core.RelationField{Name: "game_id", CollectionId: entries.Id, Required: true, MaxSelect: 1},
			&core.RelationField{Name: "user", CollectionId: users.Id, Required: true, MaxSelect: 1},
			&core.SelectField{Name: "result", Values: []string{"still_old", "updated"}, Required: true, MaxSelect: 1},
			&core.BoolField{Name: "location_verified"},
			&core.TextField{Name: "state_id", Max: 15},
			&core.AutodateField{Name: "created", OnCreate: true},
			&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true},
		)
		if err := app.Save(checks); err != nil {
			tb.Fatalf("failed to create campaign check collection: %v", err)
		}
	}
}
