package developerapp

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/hook"

	"github.com/ericbaek/musecat-backend-core/delegation"
	"github.com/ericbaek/musecat-backend-core/handlers/user"
	"github.com/ericbaek/musecat-backend-core/service/access"
)

const maxBody = 32 << 10

// RegisterRoutes exposes only account-authenticated management endpoints. A
// delegated access token, a picker code and a bot key cannot administer clients.
func RegisterRoutes(se *core.ServeEvent, m *delegation.Manager) {
	for _, review := range []bool{false, true} {
		path := "/developer/apps"
		if review {
			path = "/moderation/developer/apps"
		}
		group := se.Router.Group(path).Bind(
			&hook.Handler[*core.RequestEvent]{Id: "developerConsoleHeaders", Func: private},
			apis.RequireAuth("user"), user.RequireActiveUser(), apis.BodyLimit(maxBody),
		)
		if review {
			group.Bind(access.RequireStaff())
		} else {
			group.BindFunc(func(re *core.RequestEvent) error {
				if err := requireMember(re.App, re.Auth.Id); err != nil {
					return respond(re, nil, err)
				}
				return re.Next()
			})
		}
		group.GET("", func(re *core.RequestEvent) error {
			q := re.Request.URL.Query()
			number := 1
			if len(q) > 0 {
				i, err := strconv.Atoi(q.Get("page"))
				if err != nil || len(q) != 1 || len(q["page"]) != 1 || i < 1 || i > 1000000 {
					return respond(re, nil, errInvalid)
				}
				number = i
			}
			items, err := list(re.App, re.Auth.Id, review, number)
			return respond(re, items, err)
		})
		group.GET("/{id}", func(re *core.RequestEvent) error {
			row, err := getRow(re.App, re.Request.PathValue("id"), re.Auth.Id, review)
			if err != nil {
				return respond(re, nil, err)
			}
			item, err := detail(re.App, row, re.Auth.Id)
			return respond(re, result{App: item}, err)
		})
		if review {
			group.POST("/{id}/approve", write(m, approve))
			group.POST("/{id}/reject", write(m, reject))
			group.POST("/{id}/suspend", write(m, suspend))
			group.POST("/{id}/reinstate", write(m, reinstate))
			group.POST("/{id}/pause-pick", write(m, pausePick))
			group.POST("/{id}/resume-pick", write(m, resumePick))
		} else {
			group.POST("", write(m, create))
			group.PUT("/{id}", write(m, update))
			group.PUT("/{id}/testers", write(m, setTesters))
			group.POST("/{id}/submit", write(m, submit))
			group.POST("/{id}/secret", write(m, rotate))
		}
	}
}

func private(re *core.RequestEvent) error {
	re.Response.Header().Set("Cache-Control", "private, no-store")
	re.Response.Header().Set("Referrer-Policy", "no-referrer")
	re.Response.Header().Set("Pragma", "no-cache")
	if len(re.Request.Header.Values("Authorization")) != 1 || re.Auth == nil || re.Auth.Collection().Name != "user" {
		return re.JSON(401, map[string]string{"error": "authentication_required"})
	}
	if strings.TrimSpace(re.Auth.GetString("username")) == "" {
		return respond(re, nil, errForbidden)
	}
	return re.Next()
}

func write(m *delegation.Manager, op operation) func(*core.RequestEvent) error {
	return func(re *core.RequestEvent) error {
		change, err := decode(re, op)
		if err != nil {
			return respond(re, nil, errInvalid)
		}
		out, err := mutate(re.App, m, re.Auth.Id, change)
		return respond(re, out, err)
	}
}

func decode(re *core.RequestEvent, op operation) (change, error) {
	c := change{id: re.Request.PathValue("id"), op: op}
	mt, _, err := mime.ParseMediaType(re.Request.Header.Get("Content-Type"))
	if err != nil || mt != "application/json" || re.Request.URL.RawQuery != "" {
		return c, errInvalid
	}
	raw, err := io.ReadAll(io.LimitReader(re.Request.Body, maxBody+1))
	if err != nil || len(raw) > maxBody {
		return c, errInvalid
	}
	// Every operation has its own shape. In particular the client cannot supply
	// status, owner, approved scopes, epoch, hashes or a replacement secret.
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil {
		return c, errInvalid
	}
	if op != create {
		if json.Unmarshal(body["version"], &c.version) != nil || c.version < 1 {
			return c, errInvalid
		}
		delete(body, "version")
	}
	switch {
	case op == create || op == update:
		if !validFormFields(body["form"]) || json.Unmarshal(body["form"], &c.form) != nil {
			return c, errInvalid
		}
		delete(body, "form")
	case op == setTesters:
		if json.Unmarshal(body["usernames"], &c.testers) != nil || c.testers == nil {
			return c, errInvalid
		}
		delete(body, "usernames")
	case op.review():
		if note, ok := body["note"]; ok {
			if bytes.Equal(note, []byte("null")) || json.Unmarshal(note, &c.note) != nil {
				return c, errInvalid
			}
			delete(body, "note")
		}
	}
	if len(body) != 0 {
		return c, errInvalid
	}
	return c, nil
}

// In particular, omitting development must never silently request production.
func validFormFields(raw json.RawMessage) bool {
	var fields map[string]json.RawMessage
	keys := []string{"name", "description", "contact_email", "redirect_uris", "policy_uri", "scopes", "explorer_pick", "development"}
	if json.Unmarshal(raw, &fields) != nil || len(fields) != len(keys) {
		return false
	}
	for _, key := range keys {
		if value, ok := fields[key]; !ok || bytes.Equal(value, []byte("null")) {
			return false
		}
	}
	return true
}

func respond(re *core.RequestEvent, out any, err error) error {
	if err == nil {
		return re.JSON(http.StatusOK, out)
	}
	status := http.StatusServiceUnavailable
	switch {
	case errors.Is(err, errInvalid):
		status = http.StatusBadRequest
	case errors.Is(err, errMissing):
		status = http.StatusNotFound
	case errors.Is(err, errConflict):
		status = http.StatusConflict
	case errors.Is(err, errForbidden):
		status = http.StatusForbidden
	default:
		err = errUnavailable
	}
	return re.JSON(status, map[string]string{"error": err.Error()})
}
