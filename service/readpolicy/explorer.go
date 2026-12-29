package readpolicy

import (
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
)

// Explorer is a first-party browser surface. Attribution must be authenticated
// and the deployment must enforce limits. Never infer this from client_id.
type ExplorerPolicy struct {
	Summaries Policy
	Select    func(*core.RequestEvent, string, string, string) error
}

const explorerKey = "musecat.explorerPolicy"

func RegisterExplorer(app core.App, policy ExplorerPolicy) { app.Store().Set(explorerKey, policy) }

func MarkExplorer(re *core.RequestEvent) error {
	p, ok := re.App.Store().Get(explorerKey).(ExplorerPolicy)
	if !ok || p.Summaries == nil || p.Select == nil {
		return apis.NewApiError(503, "Explorer protection unavailable.", nil)
	}
	re.Set(explorerKey, p)
	return nil
}
func IsExplorer(re *core.RequestEvent) bool {
	_, ok := re.Get(explorerKey).(ExplorerPolicy)
	return ok
}
func CheckSummaries(re *core.RequestEvent, items []map[string]any) error {
	p, ok := re.Get(explorerKey).(ExplorerPolicy)
	if !ok || len(items) == 0 {
		return nil
	}
	ids := make([]string, 0, len(items))
	for _, item := range items {
		id, ok := item["id"].(string)
		if !ok || id == "" {
			return re.InternalServerError("Missing arcade ID.", nil)
		}
		ids = append(ids, id)
	}
	return p.Summaries(re, ids)
}
func CheckSelection(re *core.RequestEvent, client, owner, arcade string) error {
	p, ok := re.Get(explorerKey).(ExplorerPolicy)
	if !ok {
		return re.ForbiddenError("Explorer session required.", nil)
	}
	return p.Select(re, client, owner, arcade)
}
