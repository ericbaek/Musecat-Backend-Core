package developerapp_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/hook"
	"github.com/pocketbase/pocketbase/tools/security"

	"github.com/ericbaek/musecat-backend-core/developerapp"
	"github.com/ericbaek/musecat-backend-core/explorer"
	"github.com/ericbaek/musecat-backend-core/testutil/accessfixture"
)

// Both unfinished launches and issued one-use codes live in explorer_request.
func (f *fixture) pendingSelection(client developerapp.PickerClient, issued bool) {
	f.t.Helper()
	col, err := f.app.FindCollectionByNameOrId(explorer.Requests)
	if err != nil {
		f.t.Fatal(err)
	}
	row := core.NewRecord(col)
	row.Set("client", client.ID)
	row.Set("epoch", client.Epoch)
	row.Set("handle", security.RandomString(43))
	row.Set("state", strings.Repeat("S", 32))
	row.Set("challenge", strings.Repeat("c", 43))
	row.Set("callback", callback)
	row.Set("expires", time.Now().UTC().Add(time.Minute))
	if issued {
		row.Set("venue", "selected")
		row.Set("account", client.OwnerID)
		row.Set("account_key", strings.Repeat("x", 43))
	}
	if err := f.app.Save(row); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) expectPending(clientID string, want int64) {
	f.t.Helper()
	if n, err := f.app.CountRecords(explorer.Requests, dbx.HashExp{"client": clientID}); err != nil || n != want {
		f.t.Fatalf("pending selections = %d, want %d (%v)", n, want, err)
	}
}

func TestPausePickInvalidatesOnlySelectionsAndKeepsLogin(t *testing.T) {
	f := fixtureApp(t)
	form := sample()
	form.Scopes = []string{"openid", "games:read"}
	app := f.reviewed(form)
	other := f.reviewed(sample())
	before, err := developerapp.AuthenticatePicker(f.app, app.App.ClientID, app.Secret, callback)
	if err != nil {
		t.Fatal(err)
	}
	unrelated, err := developerapp.AuthenticatePicker(f.app, other.App.ClientID, other.Secret, callback)
	if err != nil {
		t.Fatal(err)
	}
	f.pendingSelection(before, false)
	f.pendingSelection(before, true)
	f.pendingSelection(unrelated, true)
	bearer := token(t, f.app, f.m, before.ID, f.owner)
	path := reviewPath + "/" + app.App.ID
	pause := payload{"version": 4, "note": "Check high request volume"}
	f.check(f.staff.token, "POST", path+"/pause-pick", payload{"version": 4, "note": "  "}, 400)
	f.check(f.staff.token, "POST", path+"/pause-pick", payload{"version": 3, "note": "stale"}, 409)
	f.check(f.tester.token, "POST", path+"/pause-pick", pause, 403)
	accessfixture.Grant(t, f.app, f.owner.record, "admin")
	f.check(f.owner.token, "POST", path+"/pause-pick", pause, 403)
	f.check(f.staff.token, "POST", path+"/resume-pick", payload{"version": 4}, 409)
	f.expectPending(before.ID, 2)

	paused := f.check(f.staff.token, "POST", path+"/pause-pick", pause, 200).App
	if !paused.PickPaused || paused.Status != "approved" || paused.Version != 5 || paused.Events[0].Kind != "pick_paused" || paused.Events[0].Note != pause["note"] {
		t.Fatal("missing pause state, reason or version")
	}
	if !f.check(f.owner.token, "GET", ownerPath+"/"+app.App.ID, nil, 200).App.PickPaused {
		t.Fatal("owner cannot see the pause")
	}
	if _, err := developerapp.AuthenticatePicker(f.app, before.ID, app.Secret, callback); err == nil {
		t.Fatal("issued launch while paused")
	}
	if _, err := developerapp.ResolvePicker(f.app, before.ID, before.Epoch, ""); err == nil {
		t.Fatal("resolved a request while paused")
	}
	if _, err := developerapp.ResolvePicker(f.app, unrelated.ID, unrelated.Epoch, f.owner.record.Id); err != nil {
		t.Fatal("unrelated picker stopped", err)
	}
	if _, _, err := f.m.ResolveAccess(f.app, bearer, "games:read"); err != nil {
		t.Fatal("picker pause invalidated OAuth", err)
	}
	if _, _, err := f.manager().ResolveAccess(f.app, bearer, "games:read"); err != nil {
		t.Fatal("picker pause invalidated OAuth on restart", err)
	}
	f.expectPending(before.ID, 0)
	f.expectPending(unrelated.ID, 1)
	f.check(f.staff.token, "POST", path+"/pause-pick", payload{"version": 5, "note": "duplicate"}, 409)
	f.check(f.owner.token, "POST", path+"/resume-pick", payload{"version": 5}, 403)
	resumed := f.check(f.staff.token, "POST", path+"/resume-pick", payload{"version": 5}, 200).App
	if resumed.PickPaused || resumed.Version != 6 || resumed.Events[0].Kind != "pick_resumed" {
		t.Fatal("bad resume state")
	}
	f.expectPending(before.ID, 0)
	if _, err := developerapp.ResolvePicker(f.app, before.ID, before.Epoch, f.owner.record.Id); err == nil {
		t.Fatal("resume revived old selection")
	}
	if _, err := developerapp.AuthenticatePicker(f.app, before.ID, app.Secret, callback); err != nil {
		t.Fatal("resume did not accept existing secret", err)
	}
	if _, _, err := f.m.ResolveAccess(f.app, bearer, "games:read"); err != nil {
		t.Fatal("picker resume invalidated OAuth", err)
	}
}

func TestPausePickRequiresApprovalAndSurvivesReviewAndSuspension(t *testing.T) {
	f := fixtureApp(t)
	draft := f.check(f.owner.token, "POST", ownerPath, payload{"form": sample()}, 200).App
	f.check(f.staff.token, "POST", reviewPath+"/"+draft.ID+"/pause-pick", payload{"version": 1, "note": "unapproved"}, 409)
	form := sample()
	form.ExplorerPick = false
	form.Scopes = []string{"openid"}
	login := f.reviewed(form)
	f.check(f.staff.token, "POST", reviewPath+"/"+login.App.ID+"/pause-pick", payload{"version": 4, "note": "login only"}, 409)

	app := f.reviewed(sample())
	review := reviewPath + "/" + app.App.ID
	path := ownerPath + "/" + app.App.ID
	f.check(f.owner.token, "PUT", path, payload{"version": 4, "form": sample()}, 200)
	f.check(f.owner.token, "POST", path+"/submit", payload{"version": 5}, 200)
	f.check(f.staff.token, "POST", review+"/reject", payload{"version": 6, "note": "Please revise"}, 200)
	paused := f.check(f.staff.token, "POST", review+"/pause-pick", payload{"version": 7, "note": "selection hold"}, 200).App
	if paused.ReviewNote != "Please revise" || !paused.PickPaused {
		t.Fatal("pause overwrote rejection feedback")
	}
	f.check(f.owner.token, "POST", path+"/submit", payload{"version": 8}, 200)
	f.check(f.staff.token, "POST", review+"/approve", payload{"version": 9}, 200)
	rotated := f.check(f.owner.token, "POST", path+"/secret", payload{"version": 10}, 200)
	if !rotated.App.PickPaused {
		t.Fatal("approval or rotation cleared the pause")
	}
	f.check(f.staff.token, "POST", review+"/suspend", payload{"version": 11, "note": "global hold"}, 200)
	f.check(f.staff.token, "POST", review+"/resume-pick", payload{"version": 12}, 409)
	restored := f.check(f.staff.token, "POST", review+"/reinstate", payload{"version": 12}, 200).App
	if !restored.PickPaused || restored.Status != "approved" {
		t.Fatal("reinstate cleared picker pause")
	}
	if _, err := developerapp.AuthenticatePicker(f.app, app.App.ClientID, rotated.Secret, callback); err == nil {
		t.Fatal("new secret bypassed picker pause")
	}
	f.check(f.staff.token, "POST", review+"/resume-pick", payload{"version": 13, "note": "resolved"}, 200)
	if _, err := developerapp.AuthenticatePicker(f.app, app.App.ClientID, rotated.Secret, callback); err != nil {
		t.Fatal(err)
	}
}

func TestPausePickRollsBackRequestPurgeWithFailedEvent(t *testing.T) {
	f := fixtureApp(t)
	app := f.reviewed(sample())
	client, err := developerapp.AuthenticatePicker(f.app, app.App.ClientID, app.Secret, callback)
	if err != nil {
		t.Fatal(err)
	}
	f.pendingSelection(client, true)
	f.app.OnRecordCreate(developerapp.Events).Bind(&hook.Handler[*core.RecordEvent]{Id: "abortPause", Func: func(*core.RecordEvent) error { return errors.New("event unavailable") }})
	f.check(f.staff.token, "POST", reviewPath+"/"+app.App.ID+"/pause-pick", payload{"version": 4, "note": "failed"}, 503)
	f.expectPending(client.ID, 1)
	if _, err := developerapp.ResolvePicker(f.app, client.ID, client.Epoch, f.owner.record.Id); err != nil {
		t.Fatal("failed pause changed picker epoch", err)
	}
}
