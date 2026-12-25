package usernotification

import (
	"encoding/json"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"

	"github.com/ericbaek/musecat-backend-core/service/access/roles"
	"github.com/ericbaek/musecat-backend-core/service/messaging"
)

// InboxFilter resolves current grants once per request. The count and page
// share this exact predicate, including source visibility and group selection.
// The count never needs to materialize every unread notification in Go.
func InboxFilter(app core.App, auth *core.Record, locale string) (dbx.Expression, error) {
	if auth == nil || auth.Id == "" || auth.GetBool("withdrawn") {
		return dbx.NewExp("0=1"), nil
	}
	user, err := messaging.ActiveUser(app, auth.Id)
	if err != nil {
		return nil, err
	}
	grants, err := roles.Load(app, user)
	if err != nil {
		return nil, err
	}
	return dbx.And(
		dbx.HashExp{"user_notification.user": user.Id},
		dbx.Or(
			dbx.In("user_notification.kind", AimeKind, AppBetaLevelKind),
			dbx.NewExp("user_notification.kind={:setup} AND {:official}=1", dbx.Params{"setup": ArcadeSetupKind, "official": grants.Official()}),
			dbx.NewExp(`user_notification.kind={:announcement}
				AND EXISTS(SELECT 1 FROM announcement a
					WHERE a.id=user_notification.announcement AND a.status='published')
				AND json_type(CASE WHEN json_valid(user_notification.announcement_copy)
					THEN user_notification.announcement_copy ELSE '{}' END, {:locale}) IS NOT NULL`,
				dbx.Params{"announcement": AnnouncementKind, "locale": "$." + announcementLocale(locale)}),
			dbx.NewExp("user_notification.kind IN "+communityKindsSQL+" AND "+latestCommunitySQL()),
			messaging.NotificationInboxFilter(user.Id, grants),
			reportInboxFilter(grants),
		),
	), nil
}

func reportInboxFilter(grants roles.Assignments) dbx.Expression {
	// Report-created events require current management access. Reactions are
	// visible on public arcades too. External reporting suppresses both kinds.
	owned, _ := json.Marshal(grants.OwnedArcades)
	return dbx.NewExp(`user_notification.kind IN ('report_created','report_reaction') AND EXISTS (
		SELECT 1 FROM arcade a WHERE a.id=user_notification.arcade
		AND ((user_notification.kind='report_reaction' AND a.public=true)
			OR {:reportStaff}=1 OR a.id IN (SELECT value FROM json_each({:reportOwned})))
		AND NOT EXISTS (
			SELECT 1 FROM json_each(CASE WHEN json_valid(a.report_settings)
				THEN a.report_settings ELSE '{}' END) setting
			WHERE lower(setting.key)='mode' AND setting.value='external'
		)
	)`, dbx.Params{"reportStaff": grants.Staff(), "reportOwned": string(owned)})
}
