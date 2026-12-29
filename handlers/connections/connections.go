package connections

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/ericbaek/musecat-backend-core/connections"
	"github.com/ericbaek/musecat-backend-core/handlers/user"
	"github.com/ericbaek/musecat-backend-core/service/messaging"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/router"
)

const bodyLimit = 16 << 10

func private(re *core.RequestEvent) error {
	re.Response.Header().Set("Cache-Control", "private, no-store")
	re.Response.Header().Set("Referrer-Policy", "no-referrer")
	return re.Next()
}

func actor(re *core.RequestEvent) connections.Actor {
	parts := strings.Fields(re.Request.Header.Get("Authorization"))
	token := ""
	if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") && len(re.Request.Header.Values("Authorization")) == 1 {
		token = parts[1]
	}
	return connections.Actor{UserID: re.Auth.Id, Session: token, Check: func(app core.App) error {
		fresh, err := app.FindAuthRecordByToken(token, core.TokenTypeAuth)
		if err != nil || fresh.Collection().Name != "user" || fresh.Id != re.Auth.Id || fresh.GetString("username") == "" {
			return apis.NewUnauthorizedError("A current user session is required.", nil)
		}
		return user.CheckActiveUser(app, fresh)
	}}
}

type target struct {
	ID      string `json:"id"`
	Version string `json:"version"`
}
type serviceTarget struct {
	target
	Service string `json:"service"`
}
type publication struct {
	serviceTarget
	Visibility string   `json:"visibility"`
	Fields     []string `json:"fields"`
}

func RegisterRoutes(se *core.ServeEvent, m *connections.Manager) {
	if m == nil {
		return
	}
	group := se.Router.Group("/user/connections").BindFunc(private).Bind(apis.RequireAuth("user"), user.RequireActiveUser(), apis.BodyLimit(bodyLimit))
	group.GET("", func(re *core.RequestEvent) error {
		if re.Request.URL.RawQuery != "" {
			return failure(re, connections.ErrInvalid)
		}
		list, err := m.List(re.App, actor(re))
		if err != nil {
			return failure(re, err)
		}
		return re.JSON(200, list)
	})
	group.POST("/start", post(func(re *core.RequestEvent, a connections.Actor, in connections.StartInput) (any, error) {
		return m.Start(re.App, a, in)
	}))
	group.POST("/complete", post(func(re *core.RequestEvent, a connections.Actor, in connections.CompleteInput) (any, error) {
		_, err := m.Complete(re.Request.Context(), re.App, a, in)
		return nil, err
	}))
	group.POST("/refresh", post(func(re *core.RequestEvent, a connections.Actor, in serviceTarget) (any, error) {
		return nil, m.Refresh(re.Request.Context(), re.App, a, in.ID, in.Version, in.Service)
	}))
	group.POST("/visibility", post(func(re *core.RequestEvent, a connections.Actor, in publication) (any, error) {
		return nil, m.SetVisibility(re.App, a, in.ID, in.Version, in.Service, in.Visibility, in.Fields)
	}))
	group.POST("/disconnect", post(func(re *core.RequestEvent, a connections.Actor, in target) (any, error) {
		return nil, m.Disconnect(re.App, a, in.ID, in.Version)
	}))
	group.POST("/maishift", post(func(re *core.RequestEvent, a connections.Actor, in connections.MaiCommand) (any, error) {
		return m.Maishift(re.Request.Context(), re.App, a, in)
	}))
	se.Router.GET("/user/records/maishift", func(re *core.RequestEvent) error {
		q, err := url.ParseQuery(re.Request.URL.RawQuery)
		uid := q.Get("user")
		if err != nil || len(q["user"]) != 1 || !userID.MatchString(uid) || len(q) > 2 || len(q) == 2 && len(q["chart"]) != 1 {
			return failure(re, connections.ErrInvalid)
		}
		var chart *int64
		if q.Has("chart") {
			val, err := strconv.ParseInt(q.Get("chart"), 10, 32)
			if err != nil || val < 1 || strconv.FormatInt(val, 10) != q.Get("chart") {
				return failure(re, connections.ErrInvalid)
			}
			chart = &val
		}
		if !visible(re, uid) {
			return re.NotFoundError("Profile not available.", nil)
		}
		out, err := m.PublicMaishift(re.Request.Context(), re.App, uid, chart)
		if err != nil {
			return failure(re, err)
		}
		return re.JSON(http.StatusOK, out)
	}).BindFunc(private)
	se.Router.GET("/user/records", func(re *core.RequestEvent) error {
		q, err := url.ParseQuery(re.Request.URL.RawQuery)
		uid := q.Get("user")
		if err != nil || len(q) != 1 || len(q["user"]) != 1 || !userID.MatchString(uid) {
			return failure(re, connections.ErrInvalid)
		}
		if !visible(re, uid) {
			return re.NotFoundError("Profile not available.", nil)
		}
		items, err := m.PublicRecords(re.App, uid)
		if err != nil {
			return failure(re, err)
		}
		return re.JSON(200, map[string]any{"items": items})
	}).BindFunc(private)
}

var userID = regexp.MustCompile(`^[a-zA-Z0-9_-]{15}$`)

func visible(re *core.RequestEvent, uid string) bool {
	target, err := re.App.FindRecordById("user", uid)
	if err != nil || target.GetString("username") == "" || user.CheckActiveUser(re.App, target) != nil {
		return false
	}
	if re.Auth == nil {
		return len(re.Request.Header.Values("Authorization")) == 0
	}
	if re.Auth.Collection().Name != "user" || user.CheckActiveUser(re.App, re.Auth) != nil {
		return false
	}
	if re.Auth.Id == uid {
		return true
	}
	_, err = re.App.FindFirstRecordByFilter(messaging.Blocks,
		"(user={:a}&&blocked_user={:b})||(user={:b}&&blocked_user={:a})",
		dbx.Params{"a": uid, "b": re.Auth.Id})
	return errors.Is(err, sql.ErrNoRows)
}

func post[T any](fn func(*core.RequestEvent, connections.Actor, T) (any, error)) func(*core.RequestEvent) error {
	return func(re *core.RequestEvent) error {
		typ, _, err := mime.ParseMediaType(re.Request.Header.Get("Content-Type"))
		if err != nil || typ != "application/json" || re.Request.URL.RawQuery != "" {
			return failure(re, connections.ErrInvalid)
		}
		data, err := io.ReadAll(io.LimitReader(re.Request.Body, bodyLimit+1))
		if err != nil || len(data) > bodyLimit {
			return failure(re, connections.ErrInvalid)
		}
		var in T
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&in) != nil || decoder.Decode(new(any)) != io.EOF {
			return failure(re, connections.ErrInvalid)
		}
		out, err := fn(re, actor(re), in)
		if err != nil {
			return failure(re, err)
		}
		if out == nil {
			return re.JSON(200, map[string]bool{"ok": true})
		}
		return re.JSON(200, out)
	}
}

func failure(re *core.RequestEvent, err error) error {
	var apiError *router.ApiError
	switch {
	case errors.Is(err, connections.ErrInvalid):
		return re.BadRequestError("Invalid or expired connection request.", nil)
	case errors.Is(err, connections.ErrConflict):
		return re.JSON(409, map[string]string{"error": "connection_conflict"})
	case errors.Is(err, connections.ErrProvider):
		return re.JSON(http.StatusBadGateway, map[string]string{"error": "provider_unavailable"})
	case errors.Is(err, connections.ErrUnavailable):
		return re.JSON(503, map[string]string{"error": "service_unavailable"})
	case errors.Is(err, connections.ErrRate):
		return re.JSON(429, map[string]string{"error": "rate_limited"})
	case errors.Is(err, sql.ErrNoRows):
		return re.NotFoundError("Connection not found.", nil)
	case errors.As(err, &apiError):
		return err
	default:
		return re.InternalServerError("Connection operation failed.", nil)
	}
}
