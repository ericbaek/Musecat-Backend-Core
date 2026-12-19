package arcade_test

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"testing"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"
	"github.com/pocketbase/pocketbase/tools/types"

	"github.com/ericbaek/musecat-backend-core/testutil/accessfixture"
)

func createNoticeBody(arcadeID string) []byte {
	payload := map[string]any{
		"arcade":   arcadeID,
		"title":    "Notice",
		"type":     "alert",
		"document": noticeDocument("**notice**"),
		"link":     "https://example.com/notice",
		"until":    time.Date(2026, 7, 7, 0, 0, 0, 0, time.UTC),
		"priority": 2,
	}

	body, _ := json.Marshal(payload)
	return body
}

func noticeDocument(text string) map[string]any {
	return map[string]any{
		"type": "doc",
		"content": []any{map[string]any{
			"type": "paragraph",
			"content": []any{map[string]any{
				"type": "text",
				"text": text,
			}},
		}},
	}
}

func noticeDocumentText(value any) string {
	if raw, ok := value.(string); ok {
		var parsed any
		if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
			return ""
		}
		return noticeDocumentText(parsed)
	}
	if raw, ok := value.(json.RawMessage); ok {
		var parsed any
		if err := json.Unmarshal(raw, &parsed); err != nil {
			return ""
		}
		return noticeDocumentText(parsed)
	}
	if raw, ok := value.(types.JSONRaw); ok {
		var parsed any
		if err := json.Unmarshal(raw, &parsed); err != nil {
			return ""
		}
		return noticeDocumentText(parsed)
	}
	document, ok := value.(map[string]any)
	if !ok {
		return ""
	}
	content, ok := document["content"].([]any)
	if !ok || len(content) == 0 {
		return ""
	}
	paragraph, ok := content[0].(map[string]any)
	if !ok {
		return ""
	}
	paragraphContent, ok := paragraph["content"].([]any)
	if !ok || len(paragraphContent) == 0 {
		return ""
	}
	textNode, ok := paragraphContent[0].(map[string]any)
	if !ok {
		return ""
	}
	text, _ := textNode["text"].(string)
	return text
}

func noticeDocumentJSON(text string) string {
	body, _ := json.Marshal(noticeDocument(text))
	return string(body)
}

func decodeJSONMap(tb testing.TB, res *http.Response) map[string]any {
	tb.Helper()

	defer res.Body.Close()
	var payload map[string]any
	if err := json.NewDecoder(res.Body).Decode(&payload); err != nil {
		tb.Fatalf("failed to decode JSON: %v", err)
	}
	return payload
}

func TestArcadeNotice_OwnerCanCreateUpdateDelete(t *testing.T) {
	app := newArcadeTestApp(t)
	arcadeID, _ := seedPublicArcade(t, app, "", arcadeSeed{
		Name:     "Owned Arcade",
		Address:  "1 Owner St",
		Location: location{Lat: 37.5, Lon: 127.0},
	})

	token, user := createAuthUser(t, app)
	accessfixture.Own(t, app, user, arcadeID)

	headers := map[string]string{"Authorization": "Bearer " + token}

	createResp := executeJSONRequest(t, app, http.MethodPost, "/arcade/notice", string(createNoticeBody(arcadeID)), headers)
	if createResp.StatusCode != http.StatusOK {
		t.Fatalf("expected create to succeed, got %d", createResp.StatusCode)
	}

	createPayload := decodeJSONMap(t, createResp)
	noticeID, _ := createPayload["id"].(string)
	if noticeID == "" {
		t.Fatalf("expected created notice id")
	}
	if got := createPayload["createdBy"]; got != user.Id {
		t.Fatalf("expected createdBy %q, got %v", user.Id, got)
	}

	updateBody, _ := json.Marshal(map[string]any{
		"id":       noticeID,
		"document": noticeDocument("**updated**"),
		"priority": 5,
	})
	updateResp := executeJSONRequest(t, app, http.MethodPut, "/arcade/notice", string(updateBody), headers)
	if updateResp.StatusCode != http.StatusOK {
		t.Fatalf("expected update to succeed, got %d", updateResp.StatusCode)
	}

	deleteBody, _ := json.Marshal(map[string]any{"id": noticeID})
	deleteResp := executeJSONRequest(t, app, http.MethodDelete, "/arcade/notice", string(deleteBody), headers)
	if deleteResp.StatusCode != http.StatusOK {
		t.Fatalf("expected delete to succeed, got %d", deleteResp.StatusCode)
	}

	deletePayload := decodeJSONMap(t, deleteResp)
	if got := deletePayload["delete"]; got != true {
		t.Fatalf("expected delete flag true, got %v", got)
	}

	rec, err := app.FindRecordById("arcade_notice", noticeID)
	if err != nil {
		t.Fatalf("expected notice record to remain after soft delete: %v", err)
	}
	if !rec.GetBool("delete") {
		t.Fatalf("expected notice record delete flag to be true")
	}
}

func TestArcadeNotice_OptionalFieldsPreserveOrClear(t *testing.T) {
	for _, encoding := range []string{"json", "multipart"} {
		t.Run(encoding, func(t *testing.T) {
			app, arcadeID, headers := noticePolicyFixture(t)
			body := policyNoticeBody(arcadeID, "normal")
			body["link"] = "https://example.com/notice"
			body["until"] = "2099-01-01T00:00:00Z"
			created := noticePolicyRequest(t, app, headers, http.MethodPost, body, http.StatusOK)
			id := created["id"].(string)
			for _, step := range []struct {
				name   string
				fields map[string]string
				status int
				link   any
				until  any
			}{
				{"omitted", map[string]string{"title": "Updated"}, http.StatusOK, created["link"], created["until"]},
				{"invalid", map[string]string{"link": "", "until": "not-a-date"}, http.StatusBadRequest, created["link"], created["until"]},
				{"clear", map[string]string{"link": "", "until": ""}, http.StatusOK, "", ""},
			} {
				t.Run(step.name, func(t *testing.T) {
					step.fields["id"] = id
					var requestBody bytes.Buffer
					if encoding == "multipart" {
						writer := multipart.NewWriter(&requestBody)
						for key, value := range step.fields {
							if err := writer.WriteField(key, value); err != nil {
								t.Fatal(err)
							}
						}
						if err := writer.Close(); err != nil {
							t.Fatal(err)
						}
						headers["Content-Type"] = writer.FormDataContentType()
					} else if err := json.NewEncoder(&requestBody).Encode(step.fields); err != nil {
						t.Fatal(err)
					}
					res := executeRequest(t, app, http.MethodPut, "/arcade/notice", &requestBody, headers)
					payload := decodeJSONMap(t, res)
					if res.StatusCode != step.status {
						t.Fatalf("expected %d, got %d: %#v", step.status, res.StatusCode, payload)
					}
					record, err := app.FindRecordById("arcade_notice", id)
					if err != nil {
						t.Fatal(err)
					}
					if record.GetString("link") != step.link || record.GetDateTime("until").String() != step.until {
						t.Fatalf("wrong persisted fields: %q / %q", record.GetString("link"), record.GetDateTime("until"))
					}
					read := decodeJSONMap(t, executeJSONRequest(t, app, http.MethodGet, "/arcade/notice?arcade="+arcadeID, "", nil))
					items := read["items"].([]any)
					if len(items) != 1 || items[0].(map[string]any)["link"] != step.link || items[0].(map[string]any)["until"] != step.until {
						t.Fatalf("wrong read-back fields: %#v", read)
					}
				})
			}
		})
	}
}

func TestArcadeNotice_SupporterCreateAndAuthorOnlyMutation(t *testing.T) {
	accessfixture.FoundingPeriod(t)
	app := newArcadeTestApp(t)
	arcadeID, _ := seedPublicArcade(t, app, "", arcadeSeed{
		Name:     "Community Arcade",
		Address:  "6 Supporter St",
		Location: location{Lat: 37.91, Lon: 127.41},
	})

	token, user := createAuthUserWithGrants(t, app, "founding_supporter")
	setUserLevel(t, app, user.Id, 30)
	headers := map[string]string{"Authorization": "Bearer " + token}
	createResp := executeJSONRequest(t, app, http.MethodPost, "/arcade/notice", string(createNoticeBody(arcadeID)), headers)
	if createResp.StatusCode != http.StatusOK {
		t.Fatalf("expected supporter create to succeed, got %d", createResp.StatusCode)
	}
	noticeID, _ := decodeJSONMap(t, createResp)["id"].(string)
	if noticeID == "" {
		t.Fatal("expected supporter notice id")
	}

	otherToken, otherUser := createAuthUserWithGrants(t, app, "founding_supporter")
	setUserLevel(t, app, otherUser.Id, 30)
	otherHeaders := map[string]string{"Authorization": "Bearer " + otherToken}
	updateBody, _ := json.Marshal(map[string]any{"id": noticeID, "document": noticeDocument("**blocked**")})
	if res := executeJSONRequest(t, app, http.MethodPut, "/arcade/notice", string(updateBody), otherHeaders); res.StatusCode != http.StatusForbidden {
		t.Fatalf("expected other supporter update to be forbidden, got %d", res.StatusCode)
	} else {
		res.Body.Close()
	}
	deleteBody, _ := json.Marshal(map[string]any{"id": noticeID})
	if res := executeJSONRequest(t, app, http.MethodDelete, "/arcade/notice", string(deleteBody), otherHeaders); res.StatusCode != http.StatusForbidden {
		t.Fatalf("expected other supporter delete to be forbidden, got %d", res.StatusCode)
	} else {
		res.Body.Close()
	}

	unchanged, err := app.FindRecordById("arcade_notice", noticeID)
	if err != nil {
		t.Fatal(err)
	}
	if unchanged.GetBool("delete") || noticeDocumentText(unchanged.Get("document")) != "**notice**" {
		t.Fatal("another author changed the notice despite permission denial")
	}

	if res := executeJSONRequest(t, app, http.MethodPut, "/arcade/notice", string(updateBody), headers); res.StatusCode != http.StatusOK {
		t.Fatalf("expected author update to succeed, got %d", res.StatusCode)
	} else {
		res.Body.Close()
	}
	if res := executeJSONRequest(t, app, http.MethodDelete, "/arcade/notice", string(deleteBody), headers); res.StatusCode != http.StatusOK {
		t.Fatalf("expected author delete to succeed, got %d", res.StatusCode)
	} else {
		res.Body.Close()
	}
}

func TestArcadeNotice_SupporterRequiresLevel30ForMutations(t *testing.T) {
	accessfixture.FoundingPeriod(t)
	for _, role := range []string{"season_supporter", "founding_supporter"} {
		t.Run(role, func(t *testing.T) {
			app := newArcadeTestApp(t)
			arcadeID, _ := seedPublicArcade(t, app, "", arcadeSeed{
				Name:     "Level-Gated Arcade",
				Address:  "6 Level St",
				Location: location{Lat: 37.91, Lon: 127.41},
			})

			token, user := createAuthUserWithGrants(t, app, role)
			headers := map[string]string{"Authorization": "Bearer " + token}

			setUserLevel(t, app, user.Id, 29)
			res := executeJSONRequest(t, app, http.MethodPost, "/arcade/notice", string(createNoticeBody(arcadeID)), headers)
			if res.StatusCode != http.StatusForbidden {
				t.Fatalf("expected level 29 %s to receive 403, got %d", role, res.StatusCode)
			}
			res.Body.Close()

			setUserLevel(t, app, user.Id, 30)
			res = executeJSONRequest(t, app, http.MethodPost, "/arcade/notice", string(createNoticeBody(arcadeID)), headers)
			if res.StatusCode != http.StatusOK {
				t.Fatalf("expected level 30 %s to create notice, got %d", role, res.StatusCode)
			}
			noticeID, _ := decodeJSONMap(t, res)["id"].(string)

			setUserLevel(t, app, user.Id, 29)
			updateBody, _ := json.Marshal(map[string]any{"id": noticeID, "document": noticeDocument("**blocked**")})
			res = executeJSONRequest(t, app, http.MethodPut, "/arcade/notice", string(updateBody), headers)
			if res.StatusCode != http.StatusForbidden {
				t.Fatalf("expected level 29 %s update to receive 403, got %d", role, res.StatusCode)
			}
			res.Body.Close()

			deleteBody, _ := json.Marshal(map[string]any{"id": noticeID})
			res = executeJSONRequest(t, app, http.MethodDelete, "/arcade/notice", string(deleteBody), headers)
			if res.StatusCode != http.StatusForbidden {
				t.Fatalf("expected level 29 %s delete to receive 403, got %d", role, res.StatusCode)
			}
			res.Body.Close()
			unchanged, err := app.FindRecordById("arcade_notice", noticeID)
			if err != nil {
				t.Fatal(err)
			}
			if unchanged.GetBool("delete") || noticeDocumentText(unchanged.Get("document")) != "**notice**" {
				t.Fatal("ineligible author changed notice after level dropped")
			}
		})
	}
}

func TestArcadeNotice_SupporterCannotCreateForOfficialManagedArcade(t *testing.T) {
	accessfixture.FoundingPeriod(t)
	app := newArcadeTestApp(t)
	arcadeID, _ := seedPublicArcade(t, app, "", arcadeSeed{
		Name:     "Official Arcade",
		Address:  "7 Official St",
		Location: location{Lat: 37.92, Lon: 127.42},
	})

	_, official := createAuthUser(t, app)
	accessfixture.Own(t, app, official, arcadeID)
	token, supporter := createAuthUserWithGrants(t, app, "founding_supporter")
	setUserLevel(t, app, supporter.Id, 30)
	res := executeJSONRequest(t, app, http.MethodPost, "/arcade/notice", string(createNoticeBody(arcadeID)), map[string]string{"Authorization": "Bearer " + token})
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("expected supporter create on official arcade to be forbidden, got %d", res.StatusCode)
	}
	res.Body.Close()
	records, err := app.FindRecordsByFilter("arcade_notice", "arcade={:arcade}", "", 0, 0, dbx.Params{"arcade": arcadeID})
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 0 {
		t.Fatal("denied supporter created notice for officially managed arcade")
	}
}

func TestArcadeNotice_ModeratorCanMutateAnotherAuthorNotice(t *testing.T) {
	accessfixture.FoundingPeriod(t)
	app := newArcadeTestApp(t)
	arcadeID, _ := seedPublicArcade(t, app, "", arcadeSeed{
		Name:     "Moderated Arcade",
		Address:  "8 Moderator St",
		Location: location{Lat: 37.93, Lon: 127.43},
	})
	token, user := createAuthUserWithGrants(t, app, "founding_supporter")
	setUserLevel(t, app, user.Id, 30)
	headers := map[string]string{"Authorization": "Bearer " + token}
	created := executeJSONRequest(t, app, http.MethodPost, "/arcade/notice", string(createNoticeBody(arcadeID)), headers)
	if created.StatusCode != http.StatusOK {
		t.Fatalf("expected supporter create to succeed, got %d", created.StatusCode)
	}
	noticeID, _ := decodeJSONMap(t, created)["id"].(string)

	moderatorToken, _ := createAuthUserWithGrants(t, app, "moderator")
	moderatorHeaders := map[string]string{"Authorization": "Bearer " + moderatorToken}
	updateBody, _ := json.Marshal(map[string]any{"id": noticeID, "document": noticeDocument("**moderated**")})
	if res := executeJSONRequest(t, app, http.MethodPut, "/arcade/notice", string(updateBody), moderatorHeaders); res.StatusCode != http.StatusOK {
		t.Fatalf("expected moderator update to succeed, got %d", res.StatusCode)
	} else {
		res.Body.Close()
	}
	developerToken, _ := createAuthUserWithGrants(t, app, "admin")
	deleteBody, _ := json.Marshal(map[string]any{"id": noticeID})
	if res := executeJSONRequest(t, app, http.MethodDelete, "/arcade/notice", string(deleteBody), map[string]string{"Authorization": "Bearer " + developerToken}); res.StatusCode != http.StatusOK {
		t.Fatalf("expected developer delete to succeed, got %d", res.StatusCode)
	} else {
		res.Body.Close()
	}
}

func TestArcadeNotice_ArcadeOwnerRequiresOwnership(t *testing.T) {
	app := newArcadeTestApp(t)
	arcadeID, _ := seedPublicArcade(t, app, "", arcadeSeed{
		Name:     "Unowned Arcade",
		Address:  "2 Owner St",
		Location: location{Lat: 37.6, Lon: 127.1},
	})

	token, _ := createOtherOwner(t, app)
	headers := map[string]string{"Authorization": "Bearer " + token}

	createResp := executeJSONRequest(t, app, http.MethodPost, "/arcade/notice", string(createNoticeBody(arcadeID)), headers)
	if createResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected create to be forbidden, got %d", createResp.StatusCode)
	}
	createPayload := decodeJSONMap(t, createResp)
	if got := createPayload["error"]; got != "notice creation is not allowed for this arcade" {
		t.Fatalf("unexpected create error: %v", got)
	}

	seededNoticeID := seedNotice(t, app, arcadeID)

	updateBody, _ := json.Marshal(map[string]any{
		"id":       seededNoticeID,
		"document": noticeDocument("**blocked**"),
	})
	updateResp := executeJSONRequest(t, app, http.MethodPut, "/arcade/notice", string(updateBody), headers)
	if updateResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected update to be forbidden, got %d", updateResp.StatusCode)
	}

	deleteBody, _ := json.Marshal(map[string]any{"id": seededNoticeID})
	deleteResp := executeJSONRequest(t, app, http.MethodDelete, "/arcade/notice", string(deleteBody), headers)
	if deleteResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected delete to be forbidden, got %d", deleteResp.StatusCode)
	}
}

func TestArcadeNotice_ModeratorAndDeveloperBypassOwnership(t *testing.T) {
	cases := []struct {
		name string
		tags []string
	}{
		{name: "moderator", tags: []string{"moderator"}},
		{name: "admin", tags: []string{"admin"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := newArcadeTestApp(t)
			arcadeID, _ := seedArcade(t, app, "", arcadeSeed{
				Name:     "Shared Arcade",
				Address:  "3 Owner St",
				Location: location{Lat: 37.7, Lon: 127.2},
			})

			token, _ := createAuthUserWithGrants(t, app, tc.tags...)
			headers := map[string]string{"Authorization": "Bearer " + token}

			createResp := executeJSONRequest(t, app, http.MethodPost, "/arcade/notice", string(createNoticeBody(arcadeID)), headers)
			if createResp.StatusCode != http.StatusOK {
				t.Fatalf("expected create to succeed, got %d", createResp.StatusCode)
			}
		})
	}
}

func TestArcadeNotice_ListFiltersAndSorts(t *testing.T) {
	app := newArcadeTestApp(t)
	arcadeID, _ := seedPublicArcade(t, app, "", arcadeSeed{
		Name:     "Listed Arcade",
		Address:  "4 Owner St",
		Location: location{Lat: 37.8, Lon: 127.3},
	})

	baseTime := time.Date(2026, 7, 7, 10, 0, 0, 0, time.UTC)
	seedNoticeWithPriority(t, app, arcadeID, 0, "**zero**", baseTime)
	seedNoticeWithPriority(t, app, arcadeID, 2, "*older high*", baseTime.Add(1*time.Minute))
	seedNoticeWithPriority(t, app, arcadeID, 2, "*newer high*", baseTime.Add(2*time.Minute))
	seedNoticeWithPriority(t, app, arcadeID, 1, "**mid**", baseTime.Add(3*time.Minute))
	deletedNoticeID := seedNoticeWithPriority(t, app, arcadeID, 1, "**deleted**", baseTime.Add(4*time.Minute))
	deletedRec, err := app.FindRecordById("arcade_notice", deletedNoticeID)
	if err != nil {
		t.Fatalf("failed to load deleted notice: %v", err)
	}
	deletedRec.Set("delete", true)
	if err := app.Save(deletedRec); err != nil {
		t.Fatalf("failed to soft delete notice: %v", err)
	}

	res := executeJSONRequest(t, app, http.MethodGet, "/arcade/notice?arcade="+arcadeID, "", nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected list to succeed, got %d", res.StatusCode)
	}

	payload := decodeJSONMap(t, res)
	items, ok := payload["items"].([]any)
	if !ok {
		t.Fatalf("expected items array, got %T", payload["items"])
	}
	if len(items) != 4 {
		t.Fatalf("expected 4 notices including priority 0 and excluding deleted, got %d", len(items))
	}

	first := items[0].(map[string]any)
	second := items[1].(map[string]any)
	third := items[2].(map[string]any)
	fourth := items[3].(map[string]any)

	if got, ok := first["priority"].(float64); !ok || got != 1 {
		t.Fatalf("expected first priority 1, got %v", got)
	}
	if noticeDocumentText(first["document"]) != "**mid**" {
		t.Fatalf("expected priority 1 notice first, got %v", first["document"])
	}
	if got, ok := second["priority"].(float64); !ok || got != 2 {
		t.Fatalf("expected second priority 2, got %v", got)
	}
	if got, ok := third["priority"].(float64); !ok || got != 2 {
		t.Fatalf("expected third priority 2, got %v", got)
	}
	if got, ok := fourth["priority"].(float64); !ok || got != 0 {
		t.Fatalf("expected fourth priority 0, got %v", got)
	}
	if noticeDocumentText(second["document"]) != "*newer high*" {
		t.Fatalf("expected newer same-priority notice second, got %v", second["document"])
	}
	if noticeDocumentText(third["document"]) != "*older high*" {
		t.Fatalf("expected older same-priority notice third, got %v", third["document"])
	}
	if noticeDocumentText(fourth["document"]) != "**zero**" {
		t.Fatalf("expected priority 0 notice last, got %v", fourth["document"])
	}
}

func TestArcadeNotice_ListExpiresPastNotices(t *testing.T) {
	app := newArcadeTestApp(t)
	arcadeID, _ := seedPublicArcade(t, app, "", arcadeSeed{
		Name:     "Expiry Arcade",
		Address:  "5 Expiry St",
		Location: location{Lat: 37.9, Lon: 127.4},
	})

	expiredID := seedNotice(t, app, arcadeID)
	expiredRec, err := app.FindRecordById("arcade_notice", expiredID)
	if err != nil {
		t.Fatalf("failed to load expired notice: %v", err)
	}
	expiredRec.Set("until", time.Now().UTC().Add(-time.Minute))
	if err := app.Save(expiredRec); err != nil {
		t.Fatalf("failed to set notice expiry: %v", err)
	}

	res := executeJSONRequest(t, app, http.MethodGet, "/arcade/notice?arcade="+arcadeID, "", nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected list to succeed, got %d", res.StatusCode)
	}

	payload := decodeJSONMap(t, res)
	items, ok := payload["items"].([]any)
	if !ok || len(items) != 0 {
		t.Fatalf("expected expired notice to be excluded, got %#v", payload["items"])
	}

	expiredRec, err = app.FindRecordById("arcade_notice", expiredID)
	if err != nil {
		t.Fatalf("failed to reload expired notice: %v", err)
	}
	if !expiredRec.GetBool("delete") {
		t.Fatal("expected expired notice to be soft-deleted")
	}
}

func TestArcadeNotice_MultipartDocumentRoundTripsAndStoresPhotos(t *testing.T) {
	app := newArcadeTestApp(t)
	arcadeID, _ := seedArcade(t, app, "", arcadeSeed{
		Name:     "Multipart Arcade",
		Address:  "5 Owner St",
		Location: location{Lat: 37.9, Lon: 127.4},
	})

	token, _ := createAuthUserWithGrants(t, app, "moderator")
	headers := map[string]string{"Authorization": "Bearer " + token}

	documentText := "first line\n**second line**"
	body, contentType := buildNoticeMultipart(t, arcadeID, documentText, []uploadTestFile{
		{Filename: "notice-a.png", Content: pngFixtureBytes()},
		{Filename: "notice-b.jpg", Content: jpegFixtureBytes()},
	})
	headers["Content-Type"] = contentType

	res := executeJSONRequest(t, app, http.MethodPost, "/arcade/notice", string(body), headers)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected multipart create to succeed, got %d", res.StatusCode)
	}

	payload := decodeJSONMap(t, res)
	noticeID, _ := payload["id"].(string)
	if noticeID == "" {
		t.Fatalf("expected notice id in response")
	}

	if payload["title"] != "Notice" || payload["display_mode"] != "pinned" {
		t.Fatalf("multipart policy metadata missing: %#v", payload)
	}
	if got := noticeDocumentText(payload["document"]); got != documentText {
		t.Fatalf("expected document to round-trip unchanged, got %v", payload["document"])
	}
	photos, ok := payload["photos"].([]any)
	if !ok || len(photos) != 2 {
		t.Fatalf("expected two photos in response, got %T %#v", payload["photos"], payload["photos"])
	}

	rec, err := app.FindRecordById("arcade_notice", noticeID)
	if err != nil {
		t.Fatalf("failed to load arcade_notice: %v", err)
	}
	if rec.Collection().Fields.GetByName("message") != nil {
		t.Fatal("expected arcade_notice.message to be removed by migration")
	}
	if got := noticeDocumentText(rec.Get("document")); got != documentText {
		t.Fatalf("expected stored document, got %q (%T %#v)", got, rec.Get("document"), rec.Get("document"))
	}
	if got := rec.GetStringSlice("photos"); len(got) != 2 {
		t.Fatalf("expected 2 stored photos, got %#v", got)
	}
}

func seedNotice(tb testing.TB, app *tests.TestApp, arcadeID string) string {
	tb.Helper()

	coll, err := app.FindCollectionByNameOrId("arcade_notice")
	if err != nil {
		tb.Fatalf("failed to load arcade_notice collection: %v", err)
	}

	rec := core.NewRecord(coll)
	rec.Set("arcade", arcadeID)
	rec.Set("type", "alert")
	rec.Set("document", noticeDocument("**seeded**"))
	rec.Set("priority", 1)
	if err := app.Save(rec); err != nil {
		tb.Fatalf("failed to save arcade_notice: %v", err)
	}

	return rec.Id
}

func seedNoticeWithPriority(tb testing.TB, app *tests.TestApp, arcadeID string, priority float64, message string, created time.Time) string {
	tb.Helper()

	coll, err := app.FindCollectionByNameOrId("arcade_notice")
	if err != nil {
		tb.Fatalf("failed to load arcade_notice collection: %v", err)
	}

	rec := core.NewRecord(coll)
	rec.Set("arcade", arcadeID)
	rec.Set("type", "alert")
	rec.Set("document", noticeDocument(message))
	rec.Set("priority", priority)
	if priority > 0 {
		rec.Set("display_mode", "pinned")
	}
	if err := app.Save(rec); err != nil {
		tb.Fatalf("failed to save arcade_notice: %v", err)
	}

	when := created.UTC().Format(types.DefaultDateLayout)
	if _, err := app.NonconcurrentDB().
		NewQuery("UPDATE arcade_notice SET created={:created} WHERE id={:id}").
		Bind(dbx.Params{"created": when, "id": rec.Id}).
		Execute(); err != nil {
		tb.Fatalf("failed to update arcade_notice.created for %s: %v", rec.Id, err)
	}

	return rec.Id
}

func buildNoticeMultipart(tb testing.TB, arcadeID, message string, files []uploadTestFile) ([]byte, string) {
	tb.Helper()

	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)

	if err := writer.WriteField("arcade", arcadeID); err != nil {
		tb.Fatalf("failed to write arcade field: %v", err)
	}
	if err := writer.WriteField("document", noticeDocumentJSON(message)); err != nil {
		tb.Fatalf("failed to write document field: %v", err)
	}
	if err := writer.WriteField("title", "Notice"); err != nil {
		tb.Fatal(err)
	}
	if err := writer.WriteField("display_mode", "pinned"); err != nil {
		tb.Fatal(err)
	}
	if err := writer.WriteField("type", "alert"); err != nil {
		tb.Fatalf("failed to write type field: %v", err)
	}
	if err := writer.WriteField("priority", "2"); err != nil {
		tb.Fatalf("failed to write priority field: %v", err)
	}

	for _, file := range files {
		part, err := writer.CreateFormFile("photos", file.Filename)
		if err != nil {
			tb.Fatalf("failed to create multipart file part: %v", err)
		}
		if _, err := part.Write(file.Content); err != nil {
			tb.Fatalf("failed to write multipart file content: %v", err)
		}
	}

	if err := writer.Close(); err != nil {
		tb.Fatalf("failed to close multipart writer: %v", err)
	}

	return buf.Bytes(), writer.FormDataContentType()
}

func TestArcadeNotice_DeniedRequestsDoNotPersist(t *testing.T) {
	accessfixture.FoundingPeriod(t)
	for _, role := range []string{"", "owner", "season_supporter", "founding_supporter"} {
		t.Run(role, func(t *testing.T) {
			app := newArcadeTestApp(t)
			arcadeID, _ := seedPublicArcade(t, app, "", arcadeSeed{Name: "Protected notice", Address: "1 Test St", Location: location{Lat: 37.5, Lon: 127.0}})
			tags := []string{}
			if role != "" {
				tags = append(tags, role)
			}
			token, _ := createAuthUserWithGrants(t, app, tags...)
			headers := map[string]string{"Authorization": "Bearer " + token}
			noticeID := seedNotice(t, app, arcadeID)
			before, err := app.FindRecordById("arcade_notice", noticeID)
			if err != nil {
				t.Fatal(err)
			}
			original, _ := json.Marshal(before.PublicExport())
			for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
				body := createNoticeBody(arcadeID)
				if method != http.MethodPost {
					body, _ = json.Marshal(map[string]any{"id": noticeID, "document": noticeDocument("attacker replacement")})
				}
				res := executeJSONRequest(t, app, method, "/arcade/notice", string(body), headers)
				res.Body.Close()
				if res.StatusCode != http.StatusForbidden {
					t.Fatalf("%s: expected 403, got %d", method, res.StatusCode)
				}
				records, err := app.FindRecordsByFilter("arcade_notice", "arcade = {:arcade}", "", 0, 0, dbx.Params{"arcade": arcadeID})
				if err != nil {
					t.Fatal(err)
				}
				if len(records) != 1 {
					t.Fatalf("%s: denied request persisted a notice (count %d)", method, len(records))
				}
				after, _ := json.Marshal(records[0].PublicExport())
				if !bytes.Equal(original, after) {
					t.Fatalf("%s: denied request changed persisted notice", method)
				}
			}
		})
	}
}

func TestArcadeNotice_MalformedDocumentDoesNotPersist(t *testing.T) {
	app := newArcadeTestApp(t)
	arcadeID, _ := seedPublicArcade(t, app, "", arcadeSeed{Name: "Safe notice", Address: "1 Test St", Location: location{Lat: 37.5, Lon: 127.0}})
	token, _ := createAuthUserWithGrants(t, app, "moderator")
	headers := map[string]string{"Authorization": "Bearer " + token}
	noticeID := seedNotice(t, app, arcadeID)
	before, err := app.FindRecordById("arcade_notice", noticeID)
	if err != nil {
		t.Fatal(err)
	}
	original, _ := json.Marshal(before.PublicExport())
	for _, method := range []string{http.MethodPost, http.MethodPut} {
		body, _ := json.Marshal(map[string]any{"id": noticeID, "arcade": arcadeID, "title": "Notice", "document": json.RawMessage(`{"type":"doc","content":[{"type":"paragraph","content":{}}]}`)})
		res := executeJSONRequest(t, app, method, "/arcade/notice", string(body), headers)
		res.Body.Close()
		if res.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s: expected 400, got %d", method, res.StatusCode)
		}
		records, err := app.FindRecordsByFilter("arcade_notice", "arcade={:arcade}", "", 0, 0, dbx.Params{"arcade": arcadeID})
		if err != nil {
			t.Fatal(err)
		}
		if len(records) != 1 {
			t.Fatalf("%s: unexpected record count %d", method, len(records))
		}
		after, _ := json.Marshal(records[0].PublicExport())
		if !bytes.Equal(original, after) {
			t.Fatalf("%s: malformed document persisted", method)
		}
	}
}

func TestNoticeEditFlagAndWritesFollowLiveMembership(t *testing.T) {
	app := newArcadeTestApp(t)
	arcadeID, _ := seedPublicArcade(t, app, "", arcadeSeed{Name: "Owned Arcade", Address: "1 Owner St", Location: location{Lat: 37.5, Lon: 127.0}})
	token, user := createAuthUser(t, app)
	accessfixture.Own(t, app, user, arcadeID)
	headers := map[string]string{"Authorization": "Bearer " + token}
	payload, err := json.Marshal(map[string]any{"arcade": arcadeID, "title": "Live", "type": "alert", "document": noticeDocument("**notice**")})
	if err != nil {
		t.Fatal(err)
	}
	created := decodeJSONMap(t, executeJSONRequest(t, app, http.MethodPost, "/arcade/notice", string(payload), headers))
	if created["canEdit"] != true {
		t.Fatal("missing edit grant after create")
	}
	check := func(h map[string]string, expected bool) {
		t.Helper()
		res := executeJSONRequest(t, app, http.MethodGet, "/arcade/notice?arcade="+arcadeID, "", h)
		notices := decodeJSONMap(t, res)["items"].([]any)
		if len(notices) != 1 || notices[0].(map[string]any)["canEdit"] != expected {
			t.Fatalf("canEdit should be %t", expected)
		}
	}
	check(headers, true)
	check(nil, false)
	accessfixture.RevokeMemberships(t, app, user)
	check(headers, false)
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		body, _ := json.Marshal(map[string]any{"id": created["id"], "document": noticeDocument("**denied**")})
		assertContractStatus(t, executeJSONRequest(t, app, method, "/arcade/notice", string(body), headers), http.StatusForbidden)
	}
}
