package arcade_test

import (
	"net/http"
	"testing"

	"github.com/ericbaek/musecat-backend-core/testutil/accessfixture"
)

func TestBulkUpdateArcadeGameVersionRequiresAdminAccess(t *testing.T) {
	accessfixture.FoundingPeriod(t)
	app := newArcadeTestApp(t)

	for _, role := range []string{"admin", "moderator"} {
		t.Run(role+"_allowed", func(t *testing.T) {
			token, _ := createAuthUserWithGrants(t, app, role)
			res := executeJSONRequest(t, app, http.MethodPost, "/arcade/game/bulk_version", `{}`, map[string]string{
				"Authorization": "Bearer " + token,
			})
			defer res.Body.Close()
			if res.StatusCode != http.StatusBadRequest {
				t.Fatalf("expected %s to pass authorization and fail validation with 400, got %d", role, res.StatusCode)
			}
		})
	}

	for _, role := range []string{"season_supporter", "founding_supporter"} {
		t.Run(role, func(t *testing.T) {
			token, user := createAuthUserWithGrants(t, app, role)
			seedUserLevelExp(t, app, user.Id, 300)
			res := executeJSONRequest(t, app, http.MethodPost, "/arcade/game/bulk_version", `{}`, map[string]string{
				"Authorization": "Bearer " + token,
			})
			defer res.Body.Close()
			if res.StatusCode != http.StatusForbidden {
				t.Fatalf("expected %s at level 30 to receive 403, got %d", role, res.StatusCode)
			}
		})
	}

	t.Run("member_at_level_30", func(t *testing.T) {
		token, user := createAuthUser(t, app)
		seedUserLevelExp(t, app, user.Id, 300)
		res := executeJSONRequest(t, app, http.MethodPost, "/arcade/game/bulk_version", `{}`, map[string]string{
			"Authorization": "Bearer " + token,
		})
		defer res.Body.Close()
		if res.StatusCode != http.StatusForbidden {
			t.Fatalf("expected member at level 30 to receive 403, got %d", res.StatusCode)
		}
	})
}
