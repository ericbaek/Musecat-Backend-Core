// Package explorer implements one deliberately selected public venue per request.
// It does not grant account access, search capabilities or OAuth tokens.
package explorer

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"time"

	"github.com/ericbaek/musecat-backend-core/delegation"
	"github.com/ericbaek/musecat-backend-core/developerapp"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/security"
)

const Requests = "explorer_request"
const lifetime = 10 * time.Minute
const exchangeTTL = 60 * time.Second

var errDenied = errors.New("selection unavailable")

func EnsureSchema(app core.App) error {
	c := core.NewBaseCollection(Requests)
	for name, maxLen := range map[string]int{"handle": 43, "client": 128, "epoch": 128, "callback": 2048, "state": 128, "challenge": 43, "session": 43, "account": 128, "account_key": 43, "venue": 128} {
		c.Fields.Add(&core.TextField{Name: name, Max: maxLen, Hidden: true, Required: name != "session" && name != "account" && name != "venue" && name != "account_key"})
	}
	c.Fields.Add(&core.DateField{Name: "expires", Hidden: true, Required: true})
	c.AddIndex("idx_explorer_handle", true, "handle", "")
	c.AddIndex("idx_explorer_expiry", false, "expires", "")
	usage := core.NewBaseCollection("explorer_usage")
	usage.Fields.Add(&core.TextField{Name: "client", Required: true, Max: 128}, &core.TextField{Name: "day", Required: true, Max: 10}, &core.NumberField{Name: "requests", OnlyInt: true}, &core.NumberField{Name: "exchanges", OnlyInt: true})
	usage.AddIndex("idx_explorer_usage_day", true, "client, day", "")
	return app.RunInTransaction(func(tx core.App) error {
		if err := delegation.EnsureLockedCollection(tx, c); err != nil {
			return err
		}
		return delegation.EnsureLockedCollection(tx, usage)
	})
}

var errCapacity = errors.New("picker request limit")

func recordUsage(tx core.App, client string, launch bool) error {
	requests, exchanges := 0, 1
	if launch {
		requests, exchanges = 1, 0
	}
	result, err := tx.DB().NewQuery(`INSERT INTO explorer_usage (id,client,day,requests,exchanges)
 VALUES ({:id},{:client},{:day},{:requests},{:exchanges})
 ON CONFLICT(client,day) DO UPDATE SET requests=requests+excluded.requests,exchanges=exchanges+excluded.exchanges
 WHERE excluded.requests=0 OR requests<300`).Bind(dbx.Params{"id": security.RandomString(15), "client": client, "day": time.Now().UTC().Format("2006-01-02"), "requests": requests, "exchanges": exchanges}).Execute()
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n != 1 {
		return errCapacity
	}
	return err
}

func RegisterCleanup(app core.App) {
	app.Cron().MustAdd("explorer-expiry", "*/5 * * * *", func() {
		_, err := app.DB().NewQuery("DELETE FROM explorer_request WHERE id IN (SELECT id FROM explorer_request WHERE expires <= {:now} ORDER BY expires LIMIT 5000)").Bind(dbx.Params{"now": time.Now().UTC().Format("2006-01-02 15:04:05.000Z")}).Execute()
		if err != nil {
			app.Logger().Warn("Explorer cleanup failed")
		}
	})
}
func nonce() string {
	var b [32]byte
	rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}
func digest(s string) string {
	h := sha256.Sum256([]byte(s))
	return base64.RawURLEncoding.EncodeToString(h[:])
}
func issue(app core.App, c developerapp.PickerClient, in launch) (string, error) {
	col, err := app.FindCollectionByNameOrId(Requests)
	if err != nil {
		return "", err
	}
	handle := nonce()
	row := core.NewRecord(col)
	row.Set("client", c.ID)
	row.Set("epoch", c.Epoch)
	row.Set("callback", in.Callback)
	row.Set("state", in.State)
	row.Set("challenge", in.Challenge)
	row.Set("handle", digest(handle))
	row.Set("expires", time.Now().Add(lifetime))
	return handle, app.RunInTransaction(func(tx core.App) error {
		// An owner may withdraw or the reviewer may pause selection while
		// the client credentials are being checked. Never recreate their data.
		if _, err := developerapp.ResolvePicker(tx, c.ID, c.Epoch, ""); err != nil {
			return errDenied
		}
		if err := recordUsage(tx, c.ID, true); err != nil {
			return err
		}
		return tx.Save(row)
	})
}
func lookup(app core.App, h string) (*core.Record, error) {
	if !opaque.MatchString(h) {
		return nil, errDenied
	}
	r, err := app.FindFirstRecordByFilter(Requests, "handle={:h}", dbx.Params{"h": digest(h)})
	if err != nil || !r.GetDateTime("expires").Time().After(time.Now()) {
		return nil, errDenied
	}
	return r, nil
}
func resolve(app core.App, in browser, uid string) (*core.Record, developerapp.PickerClient, error) {
	r, err := lookup(app, in.Request)
	if err != nil || !opaque.MatchString(in.Session) || r.GetString("session") != digest(in.Session) || r.GetString("venue") != "" {
		return nil, developerapp.PickerClient{}, errDenied
	}
	c, err := developerapp.ResolvePicker(app, r.GetString("client"), r.GetString("epoch"), uid)
	if err != nil {
		return nil, c, errDenied
	}
	return r, c, nil
}

type venue struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	URL  string `json:"url"`
}

func available(app core.App, id string) (venue, error) {
	if !recordID.MatchString(id) {
		return venue{}, errDenied
	}
	r, err := app.FindRecordById("arcade", id)
	if err != nil || !r.GetBool("public") || r.GetBool("closed") {
		return venue{}, errDenied
	}
	basic, err := app.FindRecordById("arcade_basic", r.GetString("basic"))
	if err != nil || basic.GetString("arcade") != id || basic.GetString("name") == "" {
		return venue{}, errDenied
	}
	return venue{id, basic.GetString("name"), "https://musecat.app/arcade/" + id}, nil
}
