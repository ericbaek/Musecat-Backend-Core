package arcade_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/pocketbase/pocketbase/core"

	"github.com/ericbaek/musecat-backend-core/service/awards"
	"github.com/ericbaek/musecat-backend-core/testutil/accessfixture"
)

func TestSupporterReview(t *testing.T) {
	accessfixture.FoundingPeriod(t)
	app := newArcadeTestApp(t)
	applicantToken, applicant := createOtherOwner(t, app)
	moderatorToken, _ := createAuthUserWithGrants(t, app, "moderator")
	supporterToken, _ := createAuthUserWithGrants(t, app, "founding_supporter")
	headers := map[string]string{"Authorization": "Bearer " + moderatorToken}
	coll, err := app.FindCollectionByNameOrId("supporter_request")
	if err != nil {
		t.Fatal(err)
	}
	request := core.NewRecord(coll)
	request.Set("user", applicant.Id)
	request.Set("createdBy", applicant.Id)
	request.Set("status", "pending")
	if err := app.Save(request); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/moderation/supporter/requests", "/moderation/supporter/request?id=" + request.Id} {
		assertContractStatus(t, executeJSONRequest(t, app, http.MethodGet, path, "", nil), http.StatusUnauthorized)
		for _, token := range []string{applicantToken, supporterToken} {
			assertContractStatus(t, executeJSONRequest(t, app, http.MethodGet, path, "", map[string]string{"Authorization": "Bearer " + token}), http.StatusForbidden)
		}
		assertContractStatus(t, executeJSONRequest(t, app, http.MethodGet, path, "", headers), http.StatusOK)
	}
	detail := decodeJSONMap(t, executeJSONRequest(t, app, http.MethodGet, "/moderation/supporter/request?id="+request.Id, "", headers))
	if detail["joined"] != applicant.GetString("created") || detail["edit_count"] != float64(0) || detail["score"] == nil || detail["arcades"] == nil {
		t.Fatal("applicant details missing")
	}
	body := fmt.Sprintf(`{"id":%q,"status":"approved","reason":"Verified edits"}`, request.Id)
	assertContractStatus(t, executeJSONRequest(t, app, http.MethodPut, "/moderation/supporter/request", body, map[string]string{"Authorization": "Bearer " + supporterToken}), http.StatusForbidden)
	assertContractStatus(t, executeJSONRequest(t, app, http.MethodPut, "/moderation/supporter/request", body, headers), http.StatusOK)
	saved := mustFindRecord(t, app, "user", applicant.Id)
	if grants := accessfixture.Access(t, app, saved); !grants.Perks.Active || !grants.Official() {
		t.Fatal("approval did not preserve ownership and grant founding supporter")
	}
	if mustFindRecord(t, app, "supporter_request", request.Id).GetString("status") != "approved" {
		t.Fatal("approval not persisted")
	}
	assertContractStatus(t, executeJSONRequest(t, app, http.MethodPut, "/moderation/supporter/request", body, headers), http.StatusConflict)
}

func TestSupporterRejectionAndAtomicApproval(t *testing.T) {
	accessfixture.FoundingPeriod(t)
	for _, tc := range []struct {
		name, status string
		grants       []string
		expected     int
	}{
		{"reject", "rejected", nil, http.StatusOK},
		{"existing award", "approved", []string{"founding_supporter"}, http.StatusOK},
		{"unrelated assignments do not limit approval", "approved", []string{"admin", "moderator", "designer"}, http.StatusOK},
		{"revoked award", "approved", []string{"founding_supporter"}, http.StatusConflict},
		{"applications closed", "approved", nil, http.StatusGone},
		{"failed award rolls back", "approved", nil, http.StatusBadGateway},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := newArcadeTestApp(t)
			_, applicant := createAuthUserWithGrants(t, app, tc.grants...)
			token, _ := createAuthUserWithGrants(t, app, "admin")
			coll, _ := app.FindCollectionByNameOrId("supporter_request")
			request := core.NewRecord(coll)
			request.Set("user", applicant.Id)
			request.Set("createdBy", applicant.Id)
			request.Set("status", "pending")
			if err := app.Save(request); err != nil {
				t.Fatal(err)
			}
			switch tc.expected {
			case http.StatusConflict:
				accessfixture.RevokeGrants(t, app, applicant)
			case http.StatusGone:
				t.Setenv(awards.PreviewEnv, "1")
			case http.StatusBadGateway:
				app.OnRecordCreate("user_award").BindFunc(func(e *core.RecordEvent) error { return fmt.Errorf("award failure") })
			}
			body := fmt.Sprintf(`{"id":%q,"status":%q,"reason":"Review"}`, request.Id, tc.status)
			assertContractStatus(t, executeJSONRequest(t, app, http.MethodPut, "/moderation/supporter/request", body, map[string]string{"Authorization": "Bearer " + token}), tc.expected)
			saved := mustFindRecord(t, app, "user", applicant.Id)
			want := 0
			if tc.status == "approved" && tc.expected == http.StatusOK {
				want = 1
			}
			if count := accessfixture.ActiveRows(t, app, saved, "user_award"); count != want {
				t.Fatalf("got %d awards, want %d", count, want)
			}
			if tc.expected != http.StatusOK && mustFindRecord(t, app, "supporter_request", request.Id).GetString("status") != "pending" {
				t.Fatal("failed award write still approved the request")
			}
		})
	}
}
