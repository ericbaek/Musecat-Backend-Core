package access

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/types"
)

const AccountWithdrawnCode = "ACCOUNT_WITHDRAWN"

// ActiveViewer downgrades optional authentication to a guest when an account
// is restricted. Protected routes use RequireActiveUser for a structured 403.
func ActiveViewer(app core.App, user *core.Record) (*core.Record, error) {
	if user == nil || user.Collection().Name != "user" || user.GetBool("withdrawn") {
		return nil, nil
	}
	ban, err := ActiveBan(app, user, time.Now())
	if err != nil || ban != nil {
		return nil, err
	}
	return user, nil
}

func EmailHash(email string) string {
	normalized := strings.ToLower(strings.TrimSpace(email))
	if normalized == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:])
}

func BanActive(until string, now time.Time) bool {
	until = strings.TrimSpace(until)
	if until == "" {
		return true
	}
	end, err := types.ParseDateTime(until)
	return err == nil && !end.IsZero() && end.Time().After(now)
}

// ActiveBan checks both the account and normalized email. Prefer a ban on the
// account itself when both match, to preserve the reason shown at sign-in.
func ActiveBan(app core.App, user *core.Record, now time.Time) (*core.Record, error) {
	if app == nil || user == nil {
		return nil, nil
	}
	return activeBan(app, user.Id, EmailHash(user.Email()), now)
}

// ActiveEmailBan also works before an account exists, during signup and OAuth.
func ActiveEmailBan(app core.App, email string, now time.Time) (*core.Record, error) {
	hash := EmailHash(email)
	if hash == "" {
		return nil, nil
	}
	return activeBan(app, "", hash, now)
}

func activeBan(app core.App, userID, hash string, now time.Time) (*core.Record, error) {
	filter := "id={:id}"
	if hash != "" {
		filter += " || hashed_email={:hash}"
	}
	rows, err := app.FindRecordsByFilter("user_ban", filter, "", 0, 0, dbx.Params{"id": userID, "hash": hash})
	if err != nil {
		return nil, err
	}
	var emailBan *core.Record
	for _, row := range rows {
		if !BanActive(row.GetString("until"), now) {
			continue
		}
		if row.Id == userID {
			return row, nil
		}
		if emailBan == nil || row.GetString("updated") > emailBan.GetString("updated") {
			emailBan = row
		}
	}
	return emailBan, nil
}

// BannedAccounts evaluates the same expiry and normalized email policy for a
// page of DM peers or notification recipients in one query.
func BannedAccounts(app core.App, emails map[string]string, now time.Time) (map[string]bool, error) {
	blocked := map[string]bool{}
	if len(emails) == 0 {
		return blocked, nil
	}
	ids := make([]string, 0, len(emails))
	hashes := make([]string, 0, len(emails))
	byID := make(map[string]string, len(emails))
	for id, email := range emails {
		ids = append(ids, id)
		if hash := EmailHash(email); hash != "" {
			byID[id] = hash
			hashes = append(hashes, hash)
		}
	}
	rawIDs, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rawHashes, err := json.Marshal(hashes)
	if err != nil {
		return nil, err
	}
	var bans []struct {
		ID        string `db:"id"`
		EmailHash string `db:"hashed_email"`
		Until     string `db:"until"`
	}
	err = app.DB().NewQuery(`SELECT id,hashed_email,until FROM user_ban
  WHERE id IN (SELECT value FROM json_each({:ids}))
     OR hashed_email IN (SELECT value FROM json_each({:hashes}))`).
		Bind(dbx.Params{"ids": string(rawIDs), "hashes": string(rawHashes)}).All(&bans)
	if err != nil {
		return nil, err
	}
	blockedHashes := map[string]bool{}
	for _, b := range bans {
		if BanActive(b.Until, now) {
			if _, ok := emails[b.ID]; ok {
				blocked[b.ID] = true
			}
			if b.EmailHash != "" {
				blockedHashes[b.EmailHash] = true
			}
		}
	}
	for id, hash := range byID {
		if blockedHashes[hash] {
			blocked[id] = true
		}
	}
	return blocked, nil
}

// BanByUserID includes expired records for moderation and withdrawal.
func BanByUserID(app core.App, userID string) (*core.Record, error) {
	if userID == "" {
		return nil, nil
	}
	record, err := app.FindRecordById("user_ban", userID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return record, err
}

// UpsertBan keeps the account ID and normalized email joined across manual
// moderation, withdrawal and Passport review. A zero end time is permanent.
func UpsertBan(app core.App, user *core.Record, reason string, until time.Time) (*core.Record, error) {
	if user == nil || user.Id == "" || user.Collection().Name != "user" {
		return nil, errors.New("user required")
	}
	row, err := BanByUserID(app, user.Id)
	if err != nil {
		return nil, err
	}
	if row == nil {
		col, err := app.FindCollectionByNameOrId("user_ban")
		if err != nil {
			return nil, err
		}
		row = core.NewRecord(col)
		row.Id = user.Id
	}
	// Withdrawal saves the original hash before replacing the email. A
	// later moderation decision must never index the anonymous placeholder.
	if !user.GetBool("withdrawn") {
		if hash := EmailHash(user.Email()); hash != "" {
			row.Set("hashed_email", hash)
		}
	}
	row.Set("reason", strings.TrimSpace(reason))
	if until.IsZero() {
		row.Set("until", "")
	} else {
		row.Set("until", until.UTC())
	}
	if err := app.Save(row); err != nil {
		return nil, err
	}
	return row, nil
}
