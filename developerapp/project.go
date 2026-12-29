package developerapp

import (
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

type usageDay struct {
	ExplorerRequests  int    `json:"explorer_requests" db:"explorer_requests"`
	ExplorerExchanges int    `json:"explorer_exchanges" db:"explorer_exchanges"`
	Day               string `json:"day" db:"day"`
	API               int    `json:"api" db:"requests"`
	Codes             int    `json:"codes" db:"codes"`
	Refreshes         int    `json:"refreshes" db:"refreshes"`
	Errors            int    `json:"errors" db:"errors"`
}
type event struct {
	Version int    `json:"version"`
	Kind    string `json:"kind"`
	At      string `json:"at"`
	Note    string `json:"note"`
}

type application struct {
	ID              string     `json:"id"`
	ClientID        string     `json:"client_id"`
	Version         int        `json:"version"`
	Status          string     `json:"status"`
	Form            *Form      `json:"form"`
	ApprovedForm    *Form      `json:"approved_form"`
	TesterUsernames []string   `json:"tester_usernames"`
	HasSecret       bool       `json:"has_secret"`
	PickPaused      bool       `json:"pick_paused"`
	ReviewNote      string     `json:"review_note"`
	Usage           []usageDay `json:"usage"`
	Events          []event    `json:"events"`
	IsOwner         bool       `json:"is_owner"`
	OwnerUsername   string     `json:"owner_username"`
}

type result struct {
	App    application `json:"app"`
	Secret string      `json:"secret,omitempty"`
}

type page struct {
	Items   []application `json:"items"`
	HasMore bool          `json:"has_more"`
}

func list(app core.App, actor string, review bool, number int) (page, error) {
	filter, params := "owner={:owner}", dbx.Params{"owner": actor}
	if review {
		filter, params = "", nil
	}
	rows, err := app.FindRecordsByFilter(Applications, filter, "-updated,id", pageSize+1, (number-1)*pageSize, params)
	if err != nil {
		return page{}, err
	}
	items, err := projectRows(app, rows[:min(len(rows), pageSize)], actor)
	return page{Items: items, HasMore: len(rows) > pageSize}, err
}

// Resolve only public names in one query for the whole page. A withdrawn user's
// username becomes their internal record ID and must never reach this API.
func projectRows(app core.App, rows []*core.Record, actor string) ([]application, error) {
	out := make([]application, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	testers := make([][]string, len(rows))
	ids := make([]any, 0, len(rows)*(maxTesters+1))
	for i, row := range rows {
		form, err := readForm(row, "form")
		if err != nil || form == nil {
			return nil, errUnavailable
		}
		live, err := readForm(row, "approved_form")
		if err != nil {
			return nil, err
		}
		testers[i], err = audience(row)
		if err != nil {
			return nil, err
		}
		owner := row.GetString("owner")
		hasSecret := row.GetString("secret_hash") != ""
		if live == nil && hasSecret {
			if err := checkTestKey(app, owner, row.Id); err == errForbidden {
				hasSecret = false
			} else if err != nil {
				return nil, err
			}
		}
		ids = append(ids, owner)
		for _, id := range testers[i] {
			ids = append(ids, id)
		}
		out[i] = application{
			ID: row.Id, ClientID: "mc_" + row.Id, Version: row.GetInt("version"), Status: row.GetString("status"),
			Form: form, ApprovedForm: live, TesterUsernames: []string{}, ReviewNote: row.GetString("review_note"),
			HasSecret: hasSecret, PickPaused: row.GetBool("pick_paused"),
			Usage: []usageDay{}, Events: []event{}, IsOwner: owner == actor,
		}
	}
	var users []struct {
		ID       string `db:"id"`
		Username string `db:"username"`
	}
	err := app.DB().Select("id", "username").From("user").Where(dbx.And(dbx.In("id", ids...), dbx.HashExp{"withdrawn": false})).All(&users)
	if err != nil {
		return nil, err
	}
	names := make(map[string]string, len(users))
	for _, user := range users {
		names[user.ID] = user.Username
	}
	for i, row := range rows {
		out[i].OwnerUsername = names[row.GetString("owner")]
		for _, id := range testers[i] {
			if name := names[id]; name != "" {
				out[i].TesterUsernames = append(out[i].TesterUsernames, name)
			}
		}
	}
	return out, nil
}

func detail(app core.App, row *core.Record, actor string) (application, error) {
	items, err := projectRows(app, []*core.Record{row}, actor)
	if err != nil {
		return application{}, err
	}
	out := items[0]
	events, err := app.FindRecordsByFilter(Events, "application={:app}", "-version", 25, 0, dbx.Params{"app": row.Id})
	if err != nil {
		return out, err
	}
	for _, e := range events {
		out.Events = append(out.Events, event{Version: e.GetInt("version"), Kind: e.GetString("kind"), At: e.GetDateTime("created").Time().UTC().Format(time.RFC3339), Note: e.GetString("note")})
	}
	out.Usage, err = loadUsage(app, out.ClientID)
	return out, err
}

func loadUsage(app core.App, clientID string) ([]usageDay, error) {
	now := time.Now().UTC()
	start := now.AddDate(0, 0, -13)
	var rows []usageDay
	err := app.DB().NewQuery(`
		SELECT day, sum(requests) AS requests, sum(codes) AS codes, sum(refreshes) AS refreshes,
		       sum(errors) AS errors, sum(explorer_requests) AS explorer_requests, sum(explorer_exchanges) AS explorer_exchanges
		FROM (
		    SELECT day, CASE WHEN kind='api' THEN requests ELSE 0 END AS requests,
		           CASE WHEN kind='code' THEN requests ELSE 0 END AS codes,
		           CASE WHEN kind='refresh' THEN requests ELSE 0 END AS refreshes,
		           errors, 0 AS explorer_requests, 0 AS explorer_exchanges
		    FROM oauth_client_usage WHERE client={:client} AND day BETWEEN {:start} AND {:end}
		    UNION ALL
		    SELECT day, 0, 0, 0, 0, requests, exchanges
		    FROM explorer_usage WHERE client={:client} AND day BETWEEN {:start} AND {:end}
		)
		GROUP BY day ORDER BY day
	`).Bind(dbx.Params{"client": clientID, "start": start.Format(time.DateOnly), "end": now.Format(time.DateOnly)}).All(&rows)
	if err != nil {
		return nil, err
	}
	days := make([]usageDay, 14)
	for i := range days {
		days[i].Day = start.AddDate(0, 0, i).Format(time.DateOnly)
		for _, row := range rows {
			if row.Day == days[i].Day {
				days[i] = row
				break
			}
		}
	}
	return days, nil
}
