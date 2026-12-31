package usernotification

import (
	"fmt"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"

	"github.com/ericbaek/musecat-backend-core/service/messaging"
)

type reportSummary struct {
	ID       string `db:"id"`
	Arcade   string `db:"arcade"`
	Game     string `db:"game"`
	Message  string `db:"message"`
	Reaction string `db:"reaction"`
}

func reportSummaries(app core.App, ids []any, locale string) (map[string]reportSummary, error) {
	out := make(map[string]reportSummary, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	var rows []reportSummary
	column := map[string]string{"en": "en", "ja": "jp", "zh-Hans": "cn", "zh-Hant": "tw", "vi": "vi", "id": "idn"}[locale]
	if column == "" {
		column = "kr"
	}
	game := fmt.Sprintf("COALESCE(NULLIF(s.%s,''),NULLIF(s.en,''),s.kr,'') AS game", column)
	err := app.DB().Select("n.id", "COALESCE(b.name,'') AS arcade", game,
		"COALESCE(f.message,'') AS message", "COALESCE(r.reaction,'') AS reaction").
		From("user_notification n").
		LeftJoin("arcade a", dbx.NewExp("a.id=n.arcade")).
		LeftJoin("arcade_basic b", dbx.NewExp("b.id=a.basic")).
		LeftJoin("arcade_flag f", dbx.NewExp("f.id=n.flag")).
		LeftJoin("arcade_game_id g", dbx.NewExp("g.id=f.game_id")).
		LeftJoin("game_series s", dbx.NewExp("s.id=g.series")).
		LeftJoin("arcade_flag_reaction r", dbx.NewExp("r.id=n.reaction_record")).
		Where(dbx.In("n.id", ids...)).All(&rows)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		out[row.ID] = row
	}
	return out, nil
}

func reportItem(row *core.Record, summary reportSummary) map[string]any {
	runes := []rune(summary.Message)
	if len(runes) > 160 {
		runes = runes[:160]
	}
	return map[string]any{
		"id": row.Id, "kind": row.GetString("kind"), "read": row.GetBool("read"), "created": row.GetString("created"),
		"arcadeName": summary.Arcade, "gameName": summary.Game, "message": string(runes), "reaction": summary.Reaction,
		"url": fmt.Sprintf("/arcade/%s?report=%s#report-%s", row.GetString("arcade"), row.GetString("flag"), row.GetString("flag")),
	}
}

// ItemsLocalized hydrates only the already visible page, retaining its order.
// The single-item push adapters below use the same formatting.
func ItemsLocalized(app core.App, rows []*core.Record, locale string) ([]map[string]any, error) {
	var reports, community []any
	var messages []*core.Record
	for _, row := range rows {
		kind := row.GetString("kind")
		switch {
		case kind == "report_created" || kind == "report_reaction":
			reports = append(reports, row.Id)
		case IsCommunity(kind):
			community = append(community, row.Id)
		case kind == "message":
			messages = append(messages, row)
		}
	}
	flags, err := reportSummaries(app, reports, locale)
	if err != nil {
		return nil, err
	}
	posts, err := communitySummaries(app, community)
	if err != nil {
		return nil, err
	}
	previews, err := messaging.NotificationItemsLocalized(app, messages, locale)
	if err != nil {
		return nil, err
	}
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		items = append(items, localizedItem(app, row, locale, flags[row.Id], posts[row.Id], previews[row.Id]))
	}
	return items, nil
}

func localizedItem(app core.App, row *core.Record, locale string, report reportSummary, post communitySummary, preview map[string]any) map[string]any {
	kind := row.GetString("kind")
	switch {
	case IsCommunity(kind):
		return communityItem(row, locale, post)
	case kind == AimeKind:
		return AimeItem(row, locale)
	case kind == AppBetaLevelKind:
		return appBetaLevelItem(row, locale)
	case kind == AnnouncementKind:
		return announcementItem(row, locale)
	case kind == "message":
		return preview
	case kind == ArcadeSetupKind:
		return arcadeSetupItem(app, row)
	default:
		return reportItem(row, report)
	}
}

func Item(app core.App, row *core.Record) map[string]any {
	return ItemLocalized(app, row, "ko")
}

func ItemLocalized(app core.App, row *core.Record, locale string) map[string]any {
	if row.GetString("kind") == "message" {
		return messaging.NotificationItemLocalized(app, row, locale)
	}
	items, err := ItemsLocalized(app, []*core.Record{row}, locale)
	if err != nil {
		app.Logger().Error("load notification details", "error", err)
		return localizedItem(app, row, locale, reportSummary{}, communitySummary{}, nil)
	}
	return items[0]
}
