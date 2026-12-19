package usernotification

import (
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"

	"github.com/ericbaek/musecat-backend-core/service/access"
	"github.com/ericbaek/musecat-backend-core/service/access/roles"
)

const ArcadeSetupKind = "arcade_setup"
const ArcadeSetupEvent = "arcade_dashboard_setup:v1"

// EnsureArcadeSetupNoticeTx inserts the one-time account notice and canonical
// device deliveries in the caller's transaction. Reruns never change read state.
func EnsureArcadeSetupNoticeTx(app core.App, user *core.Record) error {
	if user == nil {
		return nil
	}
	current, err := app.FindRecordById("user", user.Id)
	if err != nil {
		return err
	}
	active, err := activeSetupOwner(app, current)
	if err != nil || !active {
		return err
	}
	return CreateArcadeSetupNoticeTx(app, current.Id)
}

// CreateArcadeSetupNoticeTx persists the deduplicated notice for a verified
// recipient. Full's earlier onboarding migration predates arcade_member and
// verifies the historical recipient in its own transaction.
func CreateArcadeSetupNoticeTx(app core.App, userID string) error {
	rows, err := app.FindRecordsByFilter(Inbox, "user={:user} && event_key={:event}", "", 1, 0, dbx.Params{"user": userID, "event": ArcadeSetupEvent})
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
	row.Set("kind", ArcadeSetupKind)
	row.Set("event_key", ArcadeSetupEvent)
	if err := app.Save(row); err != nil {
		return err
	}
	return enqueueDevicesTx(app, row, userID)
}

func activeSetupOwner(app core.App, user *core.Record) (bool, error) {
	a, err := roles.Load(app, user)
	if err != nil || !a.Official() {
		return false, err
	}
	ban, err := access.ActiveBan(app, user, time.Now())
	return err == nil && ban == nil, err
}

func arcadeSetupItem(app core.App, row *core.Record) map[string]any {
	destination := "/account/arcade-dashboard/setup"
	// Resolve against current ownership, as the existing onboarding endpoint does.
	// Keep the event account-scoped so arcade removal cannot erase its identity.
	user, err := app.FindRecordById("user", row.GetString("user"))
	if err == nil {
		if a, err := roles.Load(app, user); err == nil && a.Official() {
			destination = "/arcade/" + a.OwnedArcades[0] + "?setup=dashboard"
		}
	}

	return map[string]any{"id": row.Id, "kind": ArcadeSetupKind, "read": row.GetBool("read"), "created": row.GetString("created"), "arcadeName": "", "gameName": "", "message": "새 관리자 대시보드를 설정해주세요", "reaction": "", "url": destination}
}
