package developerapp

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"slices"
	"strings"

	"github.com/pocketbase/pocketbase/core"

	"github.com/ericbaek/musecat-backend-core/service/access"
)

// PickerClient is for trusted server code. OwnerID and Epoch must never be sent to a partner.
type PickerClient struct {
	ID          string
	OwnerID     string
	Name        string
	Epoch       string
	Development bool
}

func hashSecret(raw string) string {
	digest := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(digest[:])
}

func activeUser(app core.App, id string) (*core.Record, error) {
	rec, err := app.FindRecordById("user", id)
	if err != nil || strings.TrimSpace(rec.GetString("username")) == "" {
		return nil, errForbidden
	}
	if active, err := access.ActiveViewer(app, rec); err != nil || active == nil {
		return nil, errForbidden
	}
	return rec, nil
}

// AuthenticatePicker authenticates the confidential partner before starting a request.
func AuthenticatePicker(app core.App, clientID, secret, redirectURI string) (PickerClient, error) {
	if len(secret) < 32 || len(secret) > 256 || redirectURI == "" {
		return PickerClient{}, errForbidden
	}
	c, row, f, err := pickerRegistration(app, clientID)
	if err != nil || subtle.ConstantTimeCompare([]byte(hashSecret(secret)), []byte(row.GetString("secret_hash"))) != 1 || !slices.Contains(f.RedirectURIs, redirectURI) {
		return PickerClient{}, errForbidden
	}
	return c, nil
}

// ResolvePicker checks the current server-side registration on every step.
// The preview can pass an empty user ID. Confirmation must pass the signed-in user's ID.
func ResolvePicker(app core.App, clientID, epoch, userID string) (PickerClient, error) {
	c, row, f, err := pickerRegistration(app, clientID)
	if err != nil || epoch == "" || c.Epoch != epoch {
		return PickerClient{}, errForbidden
	}
	if userID != "" {
		if _, err := activeUser(app, userID); err != nil {
			return PickerClient{}, errForbidden
		}
		if f.Development && userID != c.OwnerID {
			testers, err := audience(row)
			if err != nil || !slices.Contains(testers, userID) {
				return PickerClient{}, errForbidden
			}
		}
	}
	return c, nil
}

func pickerRegistration(app core.App, clientID string) (PickerClient, *core.Record, *Form, error) {
	id, ok := strings.CutPrefix(clientID, "mc_")
	if !ok || !appID.MatchString(id) {
		return PickerClient{}, nil, nil, errForbidden
	}
	row, err := app.FindRecordById(Applications, id)
	if err != nil || row.GetString("status") == Suspended || row.GetBool("pick_paused") || row.GetString("epoch") == "" || len(row.GetString("secret_hash")) != 64 {
		return PickerClient{}, nil, nil, errForbidden
	}
	f, testing, err := activeForm(row)
	if err != nil || f == nil || !f.ExplorerPick {
		return PickerClient{}, nil, nil, errForbidden
	}
	if _, err := activeUser(app, row.GetString("owner")); err != nil || testing && checkTestKey(app, row.GetString("owner"), id) != nil {
		return PickerClient{}, nil, nil, errForbidden
	}
	return PickerClient{ID: clientID, OwnerID: row.GetString("owner"), Name: f.Name, Epoch: row.GetString("epoch"), Development: f.Development}, row, f, nil
}
