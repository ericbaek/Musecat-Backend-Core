package usernotification

import (
	"fmt"
	"strings"
	"time"

	"github.com/ericbaek/musecat-backend-core/service/communitymention"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

const CommunityMention = "community_mention"

const CommunityLike = "community_like"
const CommunityComment = "community_comment"
const CommunityReply = "community_reply"

func IsCommunity(kind string) bool {
	return kind == CommunityMention || kind == CommunityLike || kind == CommunityComment || kind == CommunityReply
}

// communityLiveSQL excludes retracted events before grouping and pagination.
// Only likes require an achievement. Use the current post and reply target
// so edits, removals and changes of flair apply to both inbox and delivery.
func communityLiveSQL(alias string) string {
	return fmt.Sprintf(`EXISTS (
		SELECT 1 FROM community_post p
		WHERE p.id=%[1]s.community_post AND p.status='active' AND (
			(%[1]s.kind='community_mention' AND EXISTS (
				SELECT 1 FROM json_each(p.mentions) m
				WHERE json_extract(m.value,'$.kind')='user' AND json_extract(m.value,'$.id')=%[1]s.user
			)) OR
			(%[1]s.kind='community_like' AND p.flair='achievement' AND p.author=%[1]s.user AND EXISTS (
				SELECT 1 FROM community_post_like l WHERE l.post=p.id AND l.author=%[1]s.actor
			)) OR
			(%[1]s.kind IN ('community_comment','community_reply') AND EXISTS (
				SELECT 1 FROM community_comment c
				WHERE c.id=%[1]s.community_comment AND c.post=p.id AND c.status='active' AND (
					(%[1]s.kind='community_comment' AND p.author=%[1]s.user) OR
					(%[1]s.kind='community_reply' AND c.reply_to=%[1]s.community_thread AND EXISTS (
						SELECT 1 FROM community_comment target
						WHERE target.id=%[1]s.community_thread AND target.post=p.id
						AND target.status='active' AND target.author=%[1]s.user
					))
				)
			))
		)
	)`, alias)
}

const communityKindsSQL = "('community_like','community_comment','community_reply','community_mention')"

// CommunityInboxFilter keeps only the latest live event in each logical inbox item.
// Event identities remain durable, so unlike/re-like never creates a new alert.
func CommunityInboxFilter() string {
	return "(user_notification.kind NOT IN " + communityKindsSQL + " OR (" + latestCommunitySQL() + "))"
}

func latestCommunitySQL() string {
	return communityLiveSQL("user_notification") + ` AND NOT EXISTS (
		SELECT 1 FROM user_notification newer WHERE newer.community_post!=''
		AND newer.user=user_notification.user AND newer.kind=user_notification.kind
		AND newer.community_post=user_notification.community_post
		AND newer.community_thread=user_notification.community_thread
		AND (newer.created>user_notification.created OR
			(newer.created=user_notification.created AND newer.id>user_notification.id))
		AND ` + communityLiveSQL("newer") + ")"
}

func CommunityViewing(app core.App, userID, postID string, now time.Time) (bool, error) {
	rows, err := app.FindRecordsByFilter(CommunityViews, "user={:user} && post={:post} && expires>{:now}", "", 1, 0, dbx.Params{"user": userID, "post": postID, "now": now.UTC()})
	return len(rows) > 0, err
}

// NotifyCommunityTx runs in the same transaction as the source mutation.
func NotifyCommunityTx(app core.App, post, comment *core.Record, actor string) error {
	if post.GetString("status") != "active" || (comment == nil && post.GetString("flair") != "achievement") {
		return nil
	}
	kind, userID, thread, event := CommunityLike, post.GetString("author"), "", "community-like:"+post.Id+":"+actor
	if comment != nil {
		kind = CommunityComment
		event = "community-comment:" + comment.Id
		if target := comment.GetString("reply_to"); target != "" {
			parent, err := app.FindRecordById("community_comment", target)
			if err != nil {
				return err
			}
			kind = CommunityReply
			userID = parent.GetString("author")
			thread = target
		}
	}
	if userID == "" || userID == actor {
		return nil
	}
	user, err := app.FindRecordById("user", userID)
	if err != nil || user.GetBool("withdrawn") {
		return nil
	}
	old, err := app.FindRecordsByFilter(Inbox, "user={:user} && event_key={:event}", "", 1, 0, dbx.Params{"user": userID, "event": event})
	if err != nil || len(old) > 0 {
		return err
	}
	col, err := app.FindCollectionByNameOrId(Inbox)
	if err != nil {
		return err
	}
	row := core.NewRecord(col)
	row.Set("user", userID)
	row.Set("actor", actor)
	row.Set("kind", kind)
	row.Set("event_key", event)
	row.Set("community_post", post.Id)
	row.Set("community_thread", thread)
	if comment != nil {
		row.Set("community_comment", comment.Id)
	}
	viewing, err := CommunityViewing(app, userID, post.Id, time.Now().UTC())
	if err != nil {
		return err
	}
	row.Set("read", viewing)
	if err := app.Save(row); err != nil {
		return err
	}
	if kind == CommunityLike || viewing {
		return nil
	}
	return enqueueDevicesTx(app, row, userID)
}

func communityVisible(app core.App, user, row *core.Record, requireUnread bool) bool {
	if user == nil || user.GetBool("withdrawn") || row.GetString("user") != user.Id {
		return false
	}
	// Check the stored recipient and source together. The same predicate also
	// determines which event represents a group after a comment is deleted.
	var visible int
	err := app.DB().NewQuery(`SELECT EXISTS (
		SELECT 1 FROM user_notification n
		WHERE n.id={:id} AND n.user={:user} AND (NOT {:unread} OR n.read=0)
		AND ` + communityLiveSQL("n") + `)`).
		Bind(dbx.Params{"id": row.Id, "user": user.Id, "unread": requireUnread}).Row(&visible)
	return err == nil && visible != 0
}

// CommunityPushDeliverable rechecks reads and live viewing immediately before delivery.
func CommunityPushDeliverable(app core.App, user, row *core.Record, now time.Time) (bool, error) {
	if row.GetString("kind") == CommunityLike || row.GetBool("read") || !communityVisible(app, user, row, true) {
		return false, nil
	}
	viewing, err := CommunityViewing(app, user.Id, row.GetString("community_post"), now)
	return !viewing, err
}

type communitySummary struct {
	Flair string `db:"flair"`
	ID    string `db:"id"`
	Name  string `db:"name"`
	Total int    `db:"total"`
}

func communitySummaries(app core.App, ids []any) (map[string]communitySummary, error) {
	out := make(map[string]communitySummary, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	var rows []communitySummary
	err := app.DB().Select("selected.id", "COALESCE(actor.username, '') AS name", "COUNT(n.id) AS total", "COALESCE(post.flair, '') AS flair").
		From("user_notification selected").
		LeftJoin("community_post post", dbx.NewExp("post.id=selected.community_post")).
		LeftJoin("user actor", dbx.NewExp("actor.id=selected.actor")).
		LeftJoin("user_notification n", dbx.NewExp(`n.community_post!='' AND n.user=selected.user AND n.kind=selected.kind
			AND n.community_post=selected.community_post AND n.community_thread=selected.community_thread
			AND `+communityLiveSQL("n"))).
		Where(dbx.In("selected.id", ids...)).GroupBy("selected.id").All(&rows)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		out[row.ID] = row
	}
	return out, nil
}

func communityItem(row *core.Record, locale string, group communitySummary) map[string]any {
	kind := row.GetString("kind")
	title, message := communityText(group.Flair, kind, group.Name, locale, group.Total)
	link := "/community/" + row.GetString("community_post")
	if comment := row.GetString("community_comment"); comment != "" {
		link += "?comment=" + comment + "#comment-" + comment
	}
	return map[string]any{"groupKey": kind + ":" + row.GetString("community_post") + ":" + row.GetString("community_thread"), "id": row.Id, "kind": kind, "read": row.GetBool("read"), "created": row.GetString("created"), "title": title, "message": strings.TrimSpace(message), "arcadeName": "", "gameName": "", "reaction": "", "url": link}
}

// Use the stored flair label even when the feed groups tips and news together.
func feedNotificationTitles(flair string) (ko, en, ja string) {
	switch flair {
	case "chitchat":
		return "잡담", "Chat", "雑談"
	case "news":
		return "소식", "News", "ニュース"
	case "tip":
		return "팁", "Tip", "攻略"
	case "event":
		return "모집·이벤트", "Meetups & events", "募集・イベント"
	case "art":
		return "창작", "Creation", "創作"
	default:
		return "피드", "Feed", "フィード"
	}
}

func communityText(flair, kind, name, locale string, total int) (string, string) {
	if v, ok := Language(locale); ok {
		return v.community(flair, kind, name, total)
	}
	if flair == "achievement" {
		return achievementText(kind, name, locale, total)
	}
	question := flair == "question"
	ko, en, ja := feedNotificationTitles(flair)
	var title, message, unit string
	switch locale {
	case "en":
		title, message, unit = en, name+" commented on your post.", "comments"
		if question {
			title, message, unit = "Question", name+" answered your question.", "answers"
		}
		switch kind {
		case CommunityReply:
			message, unit = name+" replied to your comment.", "replies"
		case CommunityMention:
			if question {
				return title, name + " mentioned you in a question."
			}
			return title, name + " mentioned you in a post."
		}
		if total > 1 {
			message += fmt.Sprintf(" (%d %s)", total, unit)
		}
	case "ja":
		title, message, unit = ja, name+"さんが投稿にコメントしました。", "コメント"
		if question {
			title, message, unit = "質問", name+"さんが質問に回答しました。", "回答"
		}
		switch kind {
		case CommunityReply:
			message, unit = name+"さんがコメントに返信しました。", "返信"
		case CommunityMention:
			if question {
				return title, name + "さんが質問であなたをメンションしました。"
			}
			return title, name + "さんが投稿であなたをメンションしました。"
		}
		if total > 1 {
			message += fmt.Sprintf("（%s%d件）", unit, total)
		}
	default:
		title, message, unit = ko, name+"님이 내 글에 댓글을 남겼습니다.", "댓글"
		if question {
			title, message, unit = "질문", name+"님이 내 질문에 답변을 남겼습니다.", "답변"
		}
		switch kind {
		case CommunityReply:
			message, unit = name+"님이 내 댓글에 답글을 남겼습니다.", "답글"
		case CommunityMention:
			if question {
				return title, name + "님이 질문에서 나를 언급했습니다."
			}
			return title, name + "님이 글에서 나를 언급했습니다."
		}
		if total > 1 {
			message += fmt.Sprintf(" (%s %d개)", unit, total)
		}
	}
	return title, message
}

func achievementText(kind, name, locale string, total int) (string, string) {
	title, message := "성과", name+"님이 내 성과에 댓글을 남겼습니다."
	if kind == CommunityLike {
		message = name + "님이 내 성과를 좋아합니다."
		if total > 1 {
			message = fmt.Sprintf("%s님 외 %d명이 내 성과를 좋아합니다.", name, total-1)
		}
	} else if kind == CommunityReply {
		message = name + "님이 내 댓글에 답글을 남겼습니다."
	}
	if locale == "en" {
		title = "Achievements"
		message = name + " commented on your achievement."
		if kind == CommunityReply {
			message = name + " replied to your comment."
		}
		if kind == CommunityLike {
			message = name + " liked your achievement."
			if total > 1 {
				message = fmt.Sprintf("%s and %d others liked your achievement.", name, total-1)
			}
		}
	} else if locale == "ja" {
		title = "実績"
		message = name + "さんが実績にコメントしました。"
		if kind == CommunityReply {
			message = name + "さんがコメントに返信しました。"
		}
		if kind == CommunityLike {
			message = name + "さんが実績にいいねしました。"
			if total > 1 {
				message = fmt.Sprintf("%sさんと他%d人が実績にいいねしました。", name, total-1)
			}
		}
	}
	if kind != CommunityLike && total > 1 {
		if locale == "en" {
			message += fmt.Sprintf(" (%d comments)", total)
		} else if locale == "ja" {
			message += fmt.Sprintf("（%d件）", total)
		} else {
			message += fmt.Sprintf(" (%d개)", total)
		}
	}
	if kind == CommunityMention {
		switch locale {
		case "en":
			message = name + " mentioned you in an achievement."
		case "ja":
			message = name + "さんが実績であなたをメンションしました。"
		default:
			message = name + "님이 성과에서 나를 멘션했습니다."
		}
	}
	return title, message
}

// RetractCommunityLikeTx retires the original alert without removing its durable
// identity. Re-adding an unread-then-canceled like cannot resurrect an unread badge.
func RetractCommunityLikeTx(app core.App, postID, actor string) error {
	rows, err := app.FindRecordsByFilter(Inbox, "kind='community_like' && community_post={:post} && actor={:actor} && read=false", "", 1, 0, dbx.Params{"post": postID, "actor": actor})
	if err != nil {
		return err
	}
	for _, row := range rows {
		row.Set("read", true)
		if err := app.Save(row); err != nil {
			return err
		}
	}
	return nil
}

// NotifyMentionsTx shares the source transaction and keeps one durable event per post/user.
func NotifyMentionsTx(app core.App, post *core.Record, actor string) error {
	if post.GetString("status") != "active" {
		return nil
	}
	seen := map[string]bool{}
	for _, mention := range communitymention.Read(post) {
		if mention.Kind != "user" || mention.ID == actor || seen[mention.ID] {
			continue
		}
		seen[mention.ID] = true
		user, err := app.FindRecordById("user", mention.ID)
		if err != nil || user.GetBool("withdrawn") {
			continue
		}
		event := "community-mention:" + post.Id + ":" + mention.ID
		old, err := app.FindRecordsByFilter(Inbox, "user={:u} && event_key={:e}", "", 1, 0, dbx.Params{"u": mention.ID, "e": event})
		if err != nil {
			return err
		}
		if len(old) > 0 {
			continue
		}
		col, err := app.FindCollectionByNameOrId(Inbox)
		if err != nil {
			return err
		}
		row := core.NewRecord(col)
		row.Set("user", mention.ID)
		row.Set("actor", actor)
		row.Set("kind", CommunityMention)
		row.Set("event_key", event)
		row.Set("community_post", post.Id)
		viewing, err := CommunityViewing(app, mention.ID, post.Id, time.Now().UTC())
		if err != nil {
			return err
		}
		row.Set("read", viewing)
		if err := app.Save(row); err != nil {
			return err
		}
		if !viewing {
			if err := enqueueDevicesTx(app, row, mention.ID); err != nil {
				return err
			}
		}
	}
	return nil
}
