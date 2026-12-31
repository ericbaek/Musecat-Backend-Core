package usernotification

import (
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

// AppBetaLevelKind tells a user who asked to be alerted that they reached the
// level required to register interest in the native app beta.
const AppBetaLevelKind = "app_beta_level"

// AppBetaURL is the web page the notice opens; locale prefixes are added by the client.
const AppBetaURL = "/app-beta"

func appBetaLevelEvent(userID string) string { return "app_beta_level:" + userID }

// EnsureAppBetaLevelNoticeTx inserts the notice once per account, with device
// deliveries, in the caller's transaction.
func EnsureAppBetaLevelNoticeTx(app core.App, userID string) error {
	user, err := app.FindRecordById("user", userID)
	if err != nil || user.GetBool("withdrawn") {
		return nil
	}
	event := appBetaLevelEvent(userID)
	rows, err := app.FindRecordsByFilter(Inbox, "user={:user} && event_key={:event}", "", 1, 0, dbx.Params{"user": userID, "event": event})
	if err != nil {
		return err
	}
	if len(rows) > 0 {
		return nil
	}
	col, err := app.FindCollectionByNameOrId(Inbox)
	if err != nil {
		return err
	}
	row := core.NewRecord(col)
	row.Set("user", userID)
	row.Set("kind", AppBetaLevelKind)
	row.Set("event_key", event)
	if err := app.Save(row); err != nil {
		return err
	}
	return enqueueDevicesTx(app, row, userID)
}

// AppBetaLevelCopy is shared by the inbox item and the push payload.
func AppBetaLevelCopy(locale string) (title, body string) {
	if v, ok := Language(locale); ok {
		return v.Beta, v.BetaBody
	}
	switch locale {
	case "en":
		return "You reached level 15", "You can now register interest in the Musecat app beta."
	case "ja":
		return "レベル15を達成しました", "Musecatアプリのベータテストに参加希望を登録できます。"
	default:
		return "레벨 15 달성!", "이제 뮤즈캣 앱 베타 관심 등록을 할 수 있어요."
	}
}

func appBetaLevelItem(row *core.Record, locale string) map[string]any {
	title, body := AppBetaLevelCopy(locale)
	return map[string]any{"id": row.Id, "kind": AppBetaLevelKind, "read": row.GetBool("read"), "created": row.GetString("created"), "title": title, "message": body, "arcadeName": "", "gameName": "", "reaction": "", "url": AppBetaURL}
}
