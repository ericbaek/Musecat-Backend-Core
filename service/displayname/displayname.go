// Package displayname projects public account names without loading access, badges, or profile details.
package displayname

import (
	"encoding/json"
	"strings"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

const Withdrawn = "탈퇴한 사용자"

// Name is the public attribution shared by profile, photo and message views.
type Name struct {
	Username string `json:"username"`
	Nickname string `json:"nickname"`
}

func hiddenName() Name {
	return Name{Username: Withdrawn, Nickname: Withdrawn}
}

// FromProfile applies the same fallback and masking to full and delegated profiles.
func FromProfile(account, info *core.Record) Name {
	if account == nil || account.GetBool("withdrawn") {
		return hiddenName()
	}
	var nickname string
	if info != nil {
		nickname = info.GetString("nickname")
	}
	return displayName(account.GetString("username"), nickname)
}

func displayName(username, nickname string) Name {
	username = strings.TrimSpace(username)
	nickname = strings.TrimSpace(nickname)
	if nickname == "" {
		nickname = username
	}
	return Name{Username: username, Nickname: nickname}
}

// Index omits unavailable accounts. Callers use Lookup to mask both
// deleted and withdrawn authors without exposing raw account identifiers.
type Index map[string]Name

func (names Index) Lookup(id string) Name {
	if n, ok := names[id]; ok {
		return n
	}
	return hiddenName()
}

// Load fetches just the two name fields for the selected accounts in one read.
func Load(app core.App, ids []string) (Index, error) {
	names := Index{}
	if len(ids) == 0 {
		return names, nil
	}
	data, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		ID       string `db:"id"`
		Username string `db:"username"`
		Nickname string `db:"nickname"`
	}
	err = app.DB().NewQuery(`SELECT u.id, COALESCE(u.username,'') AS username, COALESCE(i.nickname,'') AS nickname
		FROM user u LEFT JOIN user_info i ON i.id=u.id
		WHERE u.withdrawn=false AND u.id IN (SELECT value FROM json_each({:ids}))`).
		Bind(dbx.Params{"ids": string(data)}).All(&rows)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		names[row.ID] = displayName(row.Username, row.Nickname)
	}
	return names, nil
}
