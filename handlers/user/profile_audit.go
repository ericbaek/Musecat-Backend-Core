package user

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"

	"github.com/ericbaek/musecat-backend-core/service/access"
	"github.com/ericbaek/musecat-backend-core/service/xp"
)

type profileAudit struct {
	User            string        `json:"user"`
	Joined          string        `json:"joined"`
	Withdrawn       bool          `json:"withdrawn"`
	WithdrawnAt     string        `json:"withdrawn_at,omitempty"`
	Restriction     string        `json:"restriction"`
	RestrictedUntil string        `json:"restricted_until,omitempty"`
	FirstEdit       string        `json:"first_edit,omitempty"`
	LastEdit        string        `json:"last_edit,omitempty"`
	EditCount       int           `json:"edit_count"`
	ArcadeCount     int           `json:"arcade_count"`
	Reports         auditReports  `json:"reports"`
	XP              xp.Breakdown  `json:"xp"`
	Arcades         []auditArcade `json:"arcades"`
}

type auditReports struct {
	UserTotal int `db:"user_total" json:"user_total"`
	UserOpen  int `db:"user_open" json:"user_open"`
	EditTotal int `db:"edit_total" json:"edit_total"`
	EditOpen  int `db:"edit_open" json:"edit_open"`
}

type auditArcade struct {
	ID        string `db:"id" json:"id"`
	Name      string `db:"name" json:"name"`
	Public    bool   `db:"public" json:"public"`
	EditCount int    `db:"edits" json:"edit_count"`
	EditXP    int    `db:"xp" json:"contribution_xp"`
	FirstEdit string `db:"first_edit" json:"-"`
	LastEdit  string `db:"last_edit" json:"-"`
}

// GetProfileAudit is mounted under the active, first-party staff guard. Keep
// moderation data separate from every public and self-profile representation.
func GetProfileAudit(re *core.RequestEvent) error {
	re.Response.Header().Set("Cache-Control", "private, no-store")
	id := strings.TrimSpace(re.Request.URL.Query().Get("user"))
	if len(id) != 15 {
		return re.JSON(http.StatusBadRequest, map[string]string{"error": "user id is required"})
	}
	target, err := re.App.FindRecordById(CollectionUser, id)
	if isNotFoundError(err) {
		return re.NotFoundError("User not found.", nil)
	}
	if err != nil {
		return re.JSON(http.StatusBadGateway, map[string]string{"error": "failed to load user"})
	}
	audit, err := loadProfileAudit(re.App, target)
	if err != nil {
		return re.JSON(http.StatusBadGateway, map[string]string{"error": "failed to load profile audit"})
	}
	return re.JSON(http.StatusOK, audit)
}

func loadProfileAudit(app core.App, target *core.Record) (profileAudit, error) {
	data := profileAudit{
		User: target.Id, Joined: target.GetString("created"), Withdrawn: target.GetBool("withdrawn"),
		Restriction: "none", Arcades: []auditArcade{},
	}
	if data.Withdrawn {
		data.WithdrawnAt = target.GetString("withdrawnAt")
	}
	ban, err := access.BanByUserID(app, target.Id)
	if err != nil {
		return data, err
	}
	if ban != nil && access.BanActive(ban.GetString("until"), userBanNow()) {
		data.RestrictedUntil = ban.GetString("until")
		switch {
		case data.RestrictedUntil == "":
			data.Restriction = "permanent"
		case data.Withdrawn && ban.GetString("reason") == withdrawCooldownReason:
			data.Restriction = "cooldown"
		default:
			data.Restriction = "temporary"
		}
	}

	// Count reports received, never reports submitted by this user. A closed
	// review is not necessarily a confirmed violation.
	err = app.DB().NewQuery(`
 SELECT u.user_total, u.user_open, e.edit_total, e.edit_open
 FROM (SELECT COUNT(*) user_total, COUNT(*) FILTER (WHERE status IN ('waiting','processing')) user_open
       FROM user_report WHERE user={:user}) u
 CROSS JOIN (SELECT COUNT(*) edit_total, COUNT(*) FILTER (WHERE status IN ('waiting','processing')) edit_open
       FROM arcade_request_admin WHERE reported_editor={:user} AND kind IN ('edit_report','rollback_report')) e
 `).Bind(dbx.Params{"user": target.Id}).One(&data.Reports)
	if err != nil {
		return data, err
	}

	data.XP, err = xp.LoadBreakdown(app, target.Id)
	if err != nil {
		return data, err
	}
	// A single bound JSON object avoids a query per arcade or a variable limit
	// on prolific accounts. Edits that earned no XP must still be counted.
	amounts, err := json.Marshal(data.XP.ArcadeContributions)
	if err != nil {
		return data, err
	}
	err = app.DB().NewQuery(`
 WITH activity AS (
  SELECT c.arcade, 1 AS edits, 0 AS points, NULLIF(c.created,'') AS stamp
  FROM arcade_changelog c WHERE c."by"={:user} AND ` + userChangelogCategoryFilter + `
  UNION ALL
  SELECT key, 0, value, NULL FROM json_each({:amounts})
 )
 SELECT a.id, COALESCE(b.name,'') name, a.public, SUM(s.edits) edits, SUM(s.points) xp,
        COALESCE(MIN(s.stamp),'') first_edit, COALESCE(MAX(s.stamp),'') last_edit
 FROM activity s JOIN arcade a ON a.id=s.arcade
 LEFT JOIN arcade_basic b ON b.id=a.basic
 GROUP BY a.id ORDER BY xp DESC, edits DESC, a.id`).
		Bind(dbx.Params{"user": target.Id, "amounts": string(amounts)}).All(&data.Arcades)
	if err != nil {
		return data, err
	}
	for _, arcade := range data.Arcades {
		data.EditCount += arcade.EditCount
		if arcade.EditCount > 0 {
			data.ArcadeCount++
		}
		if arcade.FirstEdit != "" && (data.FirstEdit == "" || arcade.FirstEdit < data.FirstEdit) {
			data.FirstEdit = arcade.FirstEdit
		}
		if arcade.LastEdit > data.LastEdit {
			data.LastEdit = arcade.LastEdit
		}
	}
	return data, nil
}
