// Package developerfixture creates isolated reviewed registrations for contract tests.
package developerfixture

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/security"

	"github.com/ericbaek/musecat-backend-core/developerapp"
)

// Picker creates a development-only selector. The owner is the sole tester.
func Picker(t testing.TB, app core.App, ownerID, redirectURI string) (developerapp.PickerClient, string) {
	t.Helper()
	col, err := app.FindCollectionByNameOrId(developerapp.Applications)
	if err != nil {
		t.Fatal(err)
	}
	row := core.NewRecord(col)
	secret := security.RandomString(48)
	digest := sha256.Sum256([]byte(secret))
	form := developerapp.Form{Name: "Test Picker", Description: "Test selecting a venue", ContactEmail: "test@example.org", RedirectURIs: []string{redirectURI}, Scopes: []string{}, ExplorerPick: true, Development: true}
	row.Set("owner", ownerID)
	row.Set("version", 1)
	row.Set("status", developerapp.Approved)
	row.Set("form", form)
	row.Set("approved_form", form)
	row.Set("testers", []string{})
	row.Set("epoch", security.RandomString(43))
	row.Set("secret_hash", hex.EncodeToString(digest[:]))
	if err := app.Save(row); err != nil {
		t.Fatal(err)
	}
	client, err := developerapp.AuthenticatePicker(app, "mc_"+row.Id, secret, redirectURI)
	if err != nil {
		t.Fatal(err)
	}
	return client, secret
}
