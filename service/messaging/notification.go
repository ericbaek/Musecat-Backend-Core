package messaging

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"

	"github.com/ericbaek/musecat-backend-core/service/access"
	"github.com/ericbaek/musecat-backend-core/service/access/roles"
	"github.com/ericbaek/musecat-backend-core/service/displayname"
)

func conversationAudience(app core.App, c *core.Record) ([]string, error) {
	if c.GetString("kind") == "dm" {
		rows, err := app.FindRecordsByFilter(Parties, "conversation={:c} && party_type='user'", "", 3, 0, dbx.Params{"c": c.Id})
		if err != nil {
			return nil, err
		}
		ids := []string{}
		for _, r := range rows {
			ids = append(ids, r.GetString("party_id"))
		}
		return ids, nil
	}
	q, err := inquiry(app, c.Id)
	if err != nil {
		return nil, err
	}
	ids := []string{}
	if requesterType(q) == "user" {
		ids = append(ids, q.GetString("requester"))
	}
	staffAccess := q.GetString("inbox_type") == "team"
	if !staffAccess {
		invited, err := mentionedConversations(app, []string{c.Id})
		if err != nil {
			return nil, err
		}
		staffAccess = invited[c.Id]
	}
	arcadeID := ""
	if q.GetString("inbox_type") == "arcade" {
		arcadeID = q.GetString("inbox_id")
	}
	rows, err := roles.Responders(app, arcadeID, staffAccess, 201)
	if err != nil {
		return nil, err
	}
	if len(rows) > 200 {
		return nil, fmt.Errorf("inquiry responder audience exceeds transaction bound")
	}
	for _, u := range rows {
		if u.Id != q.GetString("requester") {
			ids = append(ids, u.Id)
		}
	}
	return ids, nil
}

// Personal SSE and notification inboxes include requesters and official responders.
// Platform staff join after an explicit mention; dashboard management is separate.
func notifyMessageTx(app core.App, c, m *core.Record, audience []string) error {
	users, err := activeRecipients(app, audience)
	if err != nil {
		return err
	}
	recipients := []string{}
	var q *core.Record
	if c.GetString("kind") == "inquiry" {
		q, err = inquiry(app, c.Id)
		if err != nil {
			return err
		}
	}
	var grants map[string]roles.Assignments
	if q != nil {
		grants, err = roles.LoadMany(app, audience)
		if err != nil {
			return err
		}
	}
	for _, id := range audience {
		u := users[id]
		if u == nil || id == m.GetString("sender_user") || slices.Contains(recipients, id) {
			continue
		}
		notify := notificationRecipient(u, q, grants[id], m)
		if notify {
			recipients = append(recipients, id)
		}
	}
	if len(recipients) == 0 {
		return nil
	}
	raw, _ := json.Marshal(recipients)
	collection, err := app.FindCollectionByNameOrId("user_notification_device")
	if err != nil {
		return err
	}
	devices := []*core.Record{}
	// Keep the existing maximum of 20 devices per recipient in one bounded query.
	err = app.RecordQuery(collection).AndWhere(dbx.NewExp(`id IN (SELECT id FROM (SELECT id, ROW_NUMBER() OVER (PARTITION BY user ORDER BY id) position FROM user_notification_device WHERE user IN (SELECT value FROM json_each({:ids}))) WHERE position<=20)`, dbx.Params{"ids": string(raw)})).All(&devices)
	if err != nil {
		return err
	}
	byUser := map[string][]*core.Record{}
	for _, d := range devices {
		byUser[d.GetString("user")] = append(byUser[d.GetString("user")], d)
	}
	for _, id := range recipients {
		n, err := record(app, "user_notification", map[string]any{"user": id, "actor": m.GetString("sender_user"), "kind": "message", "event_key": "message:" + m.Id, "conversation": c.Id, "message": m.Id})
		if err != nil {
			return err
		}
		for _, d := range byUser[id] {
			if _, err = record(app, "user_notification_delivery", map[string]any{"notification": n.Id, "device": d.Id}); err != nil {
				return err
			}
		}
	}
	return nil
}

// NotificationDeliverable rechecks the current recipient policy for queued pushes.
// NotificationVisible deliberately remains access-only for existing inbox history.
func NotificationDeliverable(app core.App, user, row *core.Record) bool {
	if user == nil || row.GetString("user") != user.Id {
		return false
	}
	c, current, err := openConversation(app, Principal{UserID: user.Id}, row.GetString("conversation"))
	if err != nil {
		return false
	}
	m, err := app.FindRecordById(Messages, row.GetString("message"))
	if err != nil || m.GetString("conversation") != c.Id {
		return false
	}
	var q *core.Record
	if c.GetString("kind") == "inquiry" {
		q, err = inquiry(app, c.Id)
		if err != nil {
			return false
		}
	}
	if row.GetBool("read") {
		return false
	}
	read, err := app.FindRecordsByFilter(Reads, "conversation={:c} && user={:u} && last_read_sequence>={:s}", "", 1, 0, dbx.Params{"c": c.Id, "u": user.Id, "s": m.GetInt("sequence")})
	return err == nil && len(read) == 0 && notificationRecipient(current.User, q, current.grants, m)
}
func notificationRecipient(u, q *core.Record, a roles.Assignments, m *core.Record) bool {
	if u == nil || u.Id == m.GetString("sender_user") {
		return false
	}
	if q == nil {
		return true
	}
	notify := false
	if m.GetString("acting_type") != "user" && m.GetString("acting_type") != "guest" {
		notify = u.Id == q.GetString("requester")
	} else if u.Id != q.GetString("requester") {
		notify = (q.GetString("inbox_type") == "team" && a.Staff()) || (q.GetString("inbox_type") == "arcade" && a.Owns(q.GetString("inbox_id")))
	}
	return notify || (q.GetString("inbox_type") == "arcade" && slices.Contains(m.GetStringSlice("mentions"), "musecat") && a.Staff())
}

// Resolve account and email bans together, never once per notification recipient.
func activeRecipients(app core.App, ids []string) (map[string]*core.Record, error) {
	out := map[string]*core.Record{}
	if len(ids) == 0 {
		return out, nil
	}
	users, err := app.FindRecordsByIds("user", ids)
	if err != nil {
		return nil, err
	}
	emails := make(map[string]string, len(users))
	for _, u := range users {
		emails[u.Id] = u.Email()
	}
	banned, err := access.BannedAccounts(app, emails, time.Now())
	if err != nil {
		return nil, err
	}
	for _, u := range users {
		if !u.GetBool("withdrawn") && !banned[u.Id] {
			out[u.Id] = u
		}
	}
	return out, nil
}
func NotificationVisible(app core.App, user, row *core.Record) bool {
	if user == nil || row.GetString("user") != user.Id {
		return false
	}
	viewer, err := (Principal{UserID: user.Id}).resolve(app)
	if err != nil {
		return false
	}
	acl, params := accountConversationSQL(viewer.ID, viewer.grants, true)
	params["conversation"] = row.GetString("conversation")
	var visible bool
	err = app.DB().NewQuery("SELECT EXISTS(SELECT 1 FROM messaging_conversation c WHERE c.id={:conversation} AND (" + acl + "))").Bind(params).Row(&visible)
	return err == nil && visible
}

// NotificationInboxFilter applies the same personal visibility policy as
// NotificationVisible, then keeps only the highest received sequence. This
// grouping must happen before applying a page cursor or filtering on read.
// Rank the account's received messages once instead of searching for a
// higher sequence separately for every event in a busy conversation.
func NotificationInboxFilter(user string, grants roles.Assignments) dbx.Expression {
	acl, params := accountConversationSQL(user, grants, true)
	return dbx.NewExp(`user_notification.kind='message'
		AND EXISTS(SELECT 1 FROM messaging_conversation c
			WHERE c.id=user_notification.conversation AND (`+acl+`))
		AND user_notification.id IN (
			SELECT id FROM (
				SELECT received.id, ROW_NUMBER() OVER (
					PARTITION BY received.conversation ORDER BY m.sequence DESC, received.id DESC
				) AS position
				FROM user_notification received LEFT JOIN messaging_message m
					ON m.id=received.message AND m.conversation=received.conversation
				WHERE received.user={:user} AND received.kind='message'
			) WHERE position=1
		)`, params)
}

func NotificationItem(app core.App, row *core.Record) map[string]any {
	return NotificationItemLocalized(app, row, "ko")
}

func NotificationItemLocalized(app core.App, row *core.Record, locale string) map[string]any {
	items, err := NotificationItemsLocalized(app, []*core.Record{row}, locale)
	if err != nil {
		app.Logger().Error("load message notification", "error", err)
		return notificationItem(row, nil, nil, false, "", locale)
	}
	return items[row.Id]
}

// NotificationItemsLocalized loads message previews, display identities and
// inquiry destinations once for the already authorized page.
func NotificationItemsLocalized(app core.App, rows []*core.Record, locale string) (map[string]map[string]any, error) {
	out := make(map[string]map[string]any, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	ids := make([]string, 0, len(rows))
	conversations := make([]any, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.GetString("message"))
		conversations = append(conversations, row.GetString("conversation"))
	}
	messages, err := app.FindRecordsByIds(Messages, ids)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]*core.Record, len(messages))
	var users []string
	var other []Identity
	for _, m := range messages {
		byID[m.Id] = m
		as := messageIdentity(m)
		if as.Type == "user" {
			users = append(users, as.ID)
		} else {
			other = append(other, as)
		}
	}
	// Notification titles need the visible name, never the operator's
	// private identity, full role set, avatar, or message attachments.
	names, err := displayname.Load(app, users)
	if err != nil {
		return nil, err
	}
	parties, err := loadParties(app, other)
	if err != nil {
		return nil, err
	}
	inquiries, err := app.FindAllRecords(Inquiries, dbx.In("conversation", conversations...))
	if err != nil {
		return nil, err
	}
	byConversation := make(map[string]*core.Record, len(inquiries))
	var arcades []string
	for _, q := range inquiries {
		if q.GetString("inbox_type") == "arcade" {
			id := q.GetString("conversation")
			byConversation[id] = q
			arcades = append(arcades, id)
		}
	}
	var invited map[string]bool
	if len(arcades) > 0 {
		invited, err = mentionedConversations(app, arcades)
		if err != nil {
			return nil, err
		}
	}
	for _, row := range rows {
		id := row.GetString("conversation")
		m := byID[row.GetString("message")]
		name := ""
		if m != nil && m.GetString("conversation") == id {
			as := messageIdentity(m)
			if as.Type == "user" {
				name = names.Lookup(as.ID).Nickname
			} else {
				name = parties[as.Type+":"+as.ID].Name
			}
		} else {
			m = nil
		}
		out[row.Id] = notificationItem(row, m, byConversation[id], invited[id], name, locale)
	}
	return out, nil
}

func notificationItem(row, m, arcadeInquiry *core.Record, invited bool, name, locale string) map[string]any {
	target := "/messages?conversation=" + row.GetString("conversation")
	if arcadeInquiry != nil && arcadeInquiry.GetString("requester") != row.GetString("user") && !invited {
		target = "/arcade/" + url.PathEscape(arcadeInquiry.GetString("inbox_id"))
	}
	preview := ""
	if m != nil {
		if m.GetString("acting_type") == "team" {
			if v := map[string]string{"zh-Hans": "Musecat 团队", "zh-Hant": "Musecat 團隊", "vi": "Đội ngũ Musecat", "id": "Tim Musecat"}[locale]; v != "" {
				name = v
			} else if locale == "en" {
				name = "Musecat Team"
			} else if locale == "ja" {
				name = "Musecatチーム"
			}
		}
		runes := []rune(strings.Join(strings.Fields(m.GetString("text")), " "))
		if len(runes) > 160 {
			runes = append(runes[:160], '…')
		}
		preview = string(runes)
		if preview == "" && (len(m.GetStringSlice("photos")) > 0 || len(m.GetStringSlice("legacy_photos")) > 0) {
			preview = "사진을 보냈습니다"
			if v := map[string]string{"zh-Hans": "发送了照片", "zh-Hant": "傳送了相片", "vi": "Đã gửi ảnh", "id": "Mengirim foto"}[locale]; v != "" {
				preview = v
			} else if locale == "en" {
				preview = "Sent a photo"
			} else if locale == "ja" {
				preview = "写真を送信しました"
			}
		}
	}
	return map[string]any{"id": row.Id, "kind": "message", "read": row.GetBool("read"), "created": row.GetString("created"), "arcadeName": name, "title": name, "gameName": "", "reaction": "", "message": preview, "conversationId": row.GetString("conversation"), "url": target}
}
