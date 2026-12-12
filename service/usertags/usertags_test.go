package usertags_test

import (
	"testing"

	"github.com/pocketbase/pocketbase/core"

	"github.com/ericbaek/musecat-backend-core/service/usertags"
)

func TestTagsFromBothFields(t *testing.T) {
	col := core.NewBaseCollection("user")
	col.Fields.Add(&core.JSONField{Name: "tag"}, &core.JSONField{Name: "tags"})
	rec := core.NewRecord(col)
	rec.Set("tag", []string{" Developer "})
	rec.Set("tags", []string{"designer", "developer"})
	if got := usertags.Normalized(rec); len(got) != 2 || got[0] != "developer" || got[1] != "designer" {
		t.Fatalf("Normalized = %v", got)
	}
	if !usertags.IsStaff(rec) || !usertags.Has(rec, "DESIGNER") || usertags.Has(rec, "moderator") {
		t.Fatal("Has/IsStaff mismatch")
	}
	if usertags.Has(nil, "developer") {
		t.Fatal("nil user has no tags")
	}
}
