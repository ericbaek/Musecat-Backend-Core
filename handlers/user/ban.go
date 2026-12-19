package user

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	validation "github.com/go-ozzo/ozzo-validation/v4"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/hook"

	"github.com/ericbaek/musecat-backend-core/service/access"
)

const (
	AccountWithdrawnCode    = access.AccountWithdrawnCode
	AccountBannedCode       = "ACCOUNT_BANNED"
	withdrawCooldownReason  = "withdraw_cooldown"
	userBanBlockedErrorText = "account banned"
)

var userBanNow = func() time.Time {
	return time.Now().UTC()
}

var arcadeWriteProtectedCollections = []string{
	"arcade",
	"arcade_basic",
	"arcade_hour",
	"arcade_sns",
	"arcade_sns_atoms",
	"arcade_gtk",
	"arcade_gtk_atoms",
	"arcade_photo",
	"arcade_photo_atoms",
	"arcade_flag",
	"arcade_flag_reaction",
	"arcade_ticket_request",
	"arcade_changelog",
}

func RegisterHooks(app core.App) {
	registerUserBanHooks(app)
}

func registerUserBanHooks(app core.App) {
	app.OnRecordCreate(CollectionUser).Bind(&hook.Handler[*core.RecordEvent]{
		Id: "blockBannedUserAuthCreate",
		Func: func(e *core.RecordEvent) error {
			banRec, err := access.ActiveEmailBan(e.App, e.Record.Email(), userBanNow())
			if err != nil {
				return fmt.Errorf("failed to check user ban: %w", err)
			}
			if banRec != nil {
				return validation.Errors{
					"email": validation.NewError("validation_banned_email", "This email is blocked."),
				}
			}

			return e.Next()
		},
	})

	app.OnRecordAuthWithOAuth2Request(CollectionUser).Bind(&hook.Handler[*core.RecordAuthWithOAuth2RequestEvent]{
		Id: "blockBannedUserOAuth2Auth",
		Func: func(e *core.RecordAuthWithOAuth2RequestEvent) error {
			email := ""
			if e.OAuth2User != nil {
				email = e.OAuth2User.Email
			}

			banRec, err := access.ActiveEmailBan(e.App, email, userBanNow())
			if err != nil {
				return e.JSON(http.StatusBadGateway, map[string]any{
					"error":   "failed to check user ban",
					"details": err.Error(),
				})
			}

			if banRec == nil {
				var targetUser *core.Record
				if e.Record != nil {
					targetUser = e.Record
				} else if email != "" {
					targetUser, err = e.App.FindAuthRecordByEmail(CollectionUser, email)
					if err != nil && !isNotFoundError(err) {
						return e.JSON(http.StatusBadGateway, map[string]any{
							"error":   "failed to check user ban",
							"details": err.Error(),
						})
					}
				}
				if targetUser != nil {
					banRec, err = access.ActiveBan(e.App, targetUser, userBanNow())
					if err != nil {
						return e.JSON(http.StatusBadGateway, map[string]any{
							"error":   "failed to check user ban",
							"details": err.Error(),
						})
					}
				}
			}

			if banRec != nil {
				return e.JSON(http.StatusBadRequest, buildBanAuthResponse(banRec))
			}

			return e.Next()
		},
	})

	app.OnRecordAuthWithPasswordRequest(CollectionUser).Bind(&hook.Handler[*core.RecordAuthWithPasswordRequestEvent]{
		Id: "blockBannedUserPasswordAuth",
		Func: func(e *core.RecordAuthWithPasswordRequestEvent) error {
			if e.Record != nil {
				banRec, err := access.ActiveBan(e.App, e.Record, userBanNow())
				if err != nil {
					return e.JSON(http.StatusBadGateway, map[string]any{
						"error":   "failed to check user ban",
						"details": err.Error(),
					})
				}
				if banRec != nil {
					return e.JSON(http.StatusBadRequest, buildBanAuthResponse(banRec))
				}
			}
			return e.Next()
		},
	})

	app.OnRecordAuthRefreshRequest(CollectionUser).Bind(&hook.Handler[*core.RecordAuthRefreshRequestEvent]{
		Id: "blockBannedUserAuthRefresh",
		Func: func(e *core.RecordAuthRefreshRequestEvent) error {
			if e.Record != nil {
				banRec, err := access.ActiveBan(e.App, e.Record, userBanNow())
				if err != nil {
					return e.JSON(http.StatusBadGateway, map[string]any{
						"error":   "failed to check user ban",
						"details": err.Error(),
					})
				}
				if banRec != nil {
					return e.JSON(http.StatusBadRequest, buildBanAuthResponse(banRec))
				}
			}
			return e.Next()
		},
	})

	app.OnRecordCreateRequest(CollectionUser).Bind(&hook.Handler[*core.RecordRequestEvent]{
		Id: "blockRestrictedUserFieldsOnCreateRequest",
		Func: func(e *core.RecordRequestEvent) error {
			if e.HasSuperuserAuth() {
				return e.Next()
			}
			reqInfo, _ := e.RequestInfo()
			if reqInfo != nil && reqInfo.Body != nil {
				restricted := []string{"tag", "tags", "owns", "name_badges", "name_badge_picks", "capabilities", "withdrawn", "withdrawnAt", "withdrawReason", "verified"}
				var errs validation.Errors
				for _, field := range restricted {
					if _, exists := reqInfo.Body[field]; exists {
						if errs == nil {
							errs = validation.Errors{}
						}
						errs[field] = validation.NewError("validation_not_allowed", field+" cannot be set on user creation")
					}
				}
				if len(errs) > 0 {
					return errs
				}
			}
			return e.Next()
		},
	})

	// Passport visibility is consent: only /user/visit-visibility, which
	// checks the notice, may set it. The record API (create is open to the
	// owner, update is superuser-only) cannot.
	for _, bind := range []func(...string) *hook.TaggedHook[*core.RecordRequestEvent]{app.OnRecordCreateRequest, app.OnRecordUpdateRequest} {
		bind(CollectionUserInfo).Bind(&hook.Handler[*core.RecordRequestEvent]{
			Id: "blockVisitVisibilityViaRecordAPI",
			Func: func(e *core.RecordRequestEvent) error {
				if e.HasSuperuserAuth() {
					return e.Next()
				}
				reqInfo, _ := e.RequestInfo()
				if reqInfo != nil && reqInfo.Body != nil {
					var errs validation.Errors
					for _, field := range []string{"visit_visibility", "visit_visibility_confirmed_at", "visit_visibility_notice"} {
						if _, exists := reqInfo.Body[field]; exists {
							if errs == nil {
								errs = validation.Errors{}
							}
							errs[field] = validation.NewError("validation_not_allowed", field+" is set through /user/visit-visibility")
						}
					}
					if len(errs) > 0 {
						return errs
					}
				}
				return e.Next()
			},
		})
	}

	app.OnRecordCreateRequest(arcadeWriteProtectedCollections...).Bind(&hook.Handler[*core.RecordRequestEvent]{
		Id:   "blockRestrictedArcadeCreateRequests",
		Func: enforceArcadeWriteAllowed,
	})
	app.OnRecordUpdateRequest(arcadeWriteProtectedCollections...).Bind(&hook.Handler[*core.RecordRequestEvent]{
		Id:   "blockRestrictedArcadeUpdateRequests",
		Func: enforceArcadeWriteAllowed,
	})
	app.OnRecordDeleteRequest(arcadeWriteProtectedCollections...).Bind(&hook.Handler[*core.RecordRequestEvent]{
		Id:   "blockRestrictedArcadeDeleteRequests",
		Func: enforceArcadeWriteAllowed,
	})
}

func enforceArcadeWriteAllowed(re *core.RecordRequestEvent) error {
	if re.Auth == nil || re.Auth.Collection().Name != CollectionUser {
		return re.Next()
	}

	errText, code, err := checkArcadeWriteRestriction(re.App, re.Auth, userBanNow())
	if err != nil {
		return re.JSON(http.StatusBadGateway, map[string]any{
			"error":   "failed to verify account restriction",
			"details": err.Error(),
		})
	}
	if code != "" {
		return re.JSON(http.StatusForbidden, map[string]any{
			"error": errText,
			"code":  code,
		})
	}

	return re.Next()
}

func checkArcadeWriteRestriction(app core.App, authRec *core.Record, now time.Time) (string, string, error) {
	_, code, err := checkAccountRestrictionWithBan(app, authRec, now)
	if err != nil {
		return "", "", err
	}
	if code == AccountWithdrawnCode {
		return "account withdrawn", code, nil
	}
	if code == AccountBannedCode {
		return userBanBlockedErrorText, code, nil
	}
	return "", "", nil
}

func checkAccountRestrictionWithBan(app core.App, authRec *core.Record, now time.Time) (*core.Record, string, error) {
	if authRec == nil {
		return nil, "", nil
	}

	if authRec.GetBool("withdrawn") {
		return nil, AccountWithdrawnCode, nil
	}

	banRec, err := access.ActiveBan(app, authRec, now)
	if err != nil {
		return nil, "", err
	}
	if banRec != nil {
		return banRec, AccountBannedCode, nil
	}

	return nil, "", nil
}

func buildBanAuthResponse(banRec *core.Record) map[string]any {
	until := ""
	permanent := true
	reason := ""

	if banRec != nil {
		until = strings.TrimSpace(banRec.GetString("until"))
		reason = strings.TrimSpace(banRec.GetString("reason"))
		permanent = until == ""
	}

	return map[string]any{
		"error":     userBanBlockedErrorText,
		"code":      AccountBannedCode,
		"reason":    reason,
		"until":     until,
		"permanent": permanent,
	}
}

func ListUserBans(re *core.RequestEvent) error {
	recs, err := re.App.FindRecordsByFilter(
		CollectionUserBan,
		"",
		"-created",
		0,
		0,
	)
	if err != nil {
		return re.JSON(http.StatusBadGateway, map[string]any{
			"error":   "failed to list user bans",
			"details": err.Error(),
		})
	}

	items := make([]map[string]any, 0, len(recs))
	for _, rec := range recs {
		until := strings.TrimSpace(rec.GetString("until"))
		username := ""
		if user, err := re.App.FindRecordById(CollectionUser, rec.Id); err == nil && user != nil {
			username = user.GetString("username")
		}
		items = append(items, map[string]any{
			"id":        rec.Id,
			"user":      rec.Id,
			"username":  username,
			"reason":    rec.GetString("reason"),
			"until":     until,
			"permanent": until == "",
			"created":   rec.GetString("created"),
			"updated":   rec.GetString("updated"),
		})
	}

	return re.JSON(http.StatusOK, map[string]any{
		"items": items,
		"total": len(items),
	})
}

type BanMutationBody struct {
	User   string `json:"user"`
	Reason string `json:"reason"`
	Until  string `json:"until"`
}

func CreateOrUpdateUserBan(re *core.RequestEvent) error {
	var body BanMutationBody
	if err := json.NewDecoder(re.Request.Body).Decode(&body); err != nil {
		return re.JSON(http.StatusBadRequest, map[string]any{
			"error":   "invalid JSON body",
			"details": err.Error(),
		})
	}
	body.User = strings.TrimSpace(body.User)
	body.Reason = strings.TrimSpace(body.Reason)
	body.Until = strings.TrimSpace(body.Until)
	if len(body.User) != 15 {
		return re.JSON(http.StatusBadRequest, map[string]any{
			"error":   "validation failed",
			"details": "user must be a valid user id",
		})
	}
	if body.Reason == "" {
		return re.JSON(http.StatusBadRequest, map[string]any{
			"error":   "validation failed",
			"details": "reason is required",
		})
	}

	var untilTime time.Time
	if body.Until != "" {
		var err error
		untilTime, err = time.Parse(time.RFC3339, body.Until)
		if err != nil || !untilTime.After(userBanNow()) {
			return re.JSON(http.StatusBadRequest, map[string]any{
				"error":   "validation failed",
				"details": "until must be a future RFC3339 timestamp",
			})
		}
	}

	user, err := re.App.FindRecordById(CollectionUser, body.User)
	if err != nil {
		return re.JSON(http.StatusNotFound, map[string]any{
			"error": "user not found",
		})
	}

	banRec, err := access.UpsertBan(re.App, user, body.Reason, untilTime)
	if err != nil {
		return re.JSON(http.StatusBadGateway, map[string]any{
			"error":   "failed to save user ban",
			"details": err.Error(),
		})
	}

	until := strings.TrimSpace(banRec.GetString("until"))
	return re.JSON(http.StatusOK, map[string]any{
		"id":        banRec.Id,
		"user":      banRec.Id,
		"username":  user.GetString("username"),
		"reason":    banRec.GetString("reason"),
		"until":     until,
		"permanent": until == "",
		"created":   banRec.GetString("created"),
		"updated":   banRec.GetString("updated"),
	})
}

func DeleteUserBan(re *core.RequestEvent) error {
	userID := strings.TrimSpace(re.Request.URL.Query().Get("user"))
	if userID == "" {
		var body struct {
			User string `json:"user"`
		}
		_ = json.NewDecoder(re.Request.Body).Decode(&body)
		userID = strings.TrimSpace(body.User)
	}
	if len(userID) != 15 {
		return re.JSON(http.StatusBadRequest, map[string]any{
			"error":   "validation failed",
			"details": "user must be a valid user id",
		})
	}

	banRec, err := access.BanByUserID(re.App, userID)
	if err != nil || banRec == nil {
		return re.JSON(http.StatusNotFound, map[string]any{
			"error": "user ban not found",
		})
	}

	if err := re.App.Delete(banRec); err != nil {
		return re.JSON(http.StatusBadGateway, map[string]any{
			"error":   "failed to delete user ban",
			"details": err.Error(),
		})
	}

	return re.JSON(http.StatusOK, map[string]any{
		"user":    userID,
		"deleted": true,
	})
}

// AccountRestricted reports whether a user is withdrawn or under an active ban,
// for public surfaces that must disappear with the account.
func AccountRestricted(app core.App, user *core.Record) (bool, error) {
	_, code, err := checkAccountRestrictionWithBan(app, user, userBanNow())
	return code != "", err
}
