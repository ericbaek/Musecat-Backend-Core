package messaging

import (
	"encoding/json"
	"errors"
	"fmt"
	userhandler "github.com/ericbaek/musecat-backend-core/handlers/user"
	"github.com/ericbaek/musecat-backend-core/nativeauth"
	"github.com/ericbaek/musecat-backend-core/service/messaging"
	"github.com/ericbaek/musecat-backend-core/service/supportfeedback"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/hook"
	"github.com/pocketbase/pocketbase/tools/router"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const MaxBodyBytes = 3*15_000_000 + (1 << 20)

func RegisterRoutes(se *core.ServeEvent, nativeClients ...nativeauth.Client) {
	var firstPartyAuth []*hook.Handler[*core.RequestEvent]
	if len(nativeClients) > 0 {
		firstPartyAuth = append(firstPartyAuth, nativeauth.FirstPartyAuthentication(nativeClients))
	}
	review := se.Router.Group("/moderation/messages/reports").Bind(apis.RequireAuth("user"), userhandler.RequireActiveUser())
	review.GET("", ReviewReports).Bind(firstPartyAuth...)
	review.GET("/{id}", ReviewReport).Bind(firstPartyAuth...)
	review.GET("/{id}/attachments/{file}", ReviewPhoto).Bind(firstPartyAuth...)
	guest := se.Router.Group("/guest").BindFunc(func(re *core.RequestEvent) error {
		if supportfeedback.GuestKeyHash(re.Request.Header.Get(supportfeedback.GuestHeader)) == "" {
			return re.UnauthorizedError("Inquiry credentials required.", nil)
		}
		re.Auth = nil
		return re.Next()
	})
	guest.GET("/messaging/session", func(re *core.RequestEvent) error {
		out, err := messaging.ViewerIdentity(re.App, requestPrincipal(re))
		return reply(re, 200, out, err)
	})
	guest.GET("/inquiry-preview", InquiryPreview)
	guest.GET("/conversations", List)
	guest.POST("/conversations", Create).Bind(apis.BodyLimit(MaxBodyBytes))
	guest.GET("/conversations/{id}", Get)
	guest.GET("/conversations/{id}/messages", History)
	guest.POST("/conversations/{id}/messages", Send).Bind(apis.BodyLimit(MaxBodyBytes))
	guest.PUT("/conversations/{id}/read", Read).Bind(apis.BodyLimit(4096))
	guest.PATCH("/conversations/{id}/inquiry", Status).Bind(apis.BodyLimit(4096))
	guest.GET("/conversations/{id}/attachments/{messageId}/{file}", Photo)
	api := se.Router.Group("/user").Bind(apis.RequireAuth("user"), userhandler.RequireActiveUser())
	api.GET("/inquiry-preview", InquiryPreview).Bind(firstPartyAuth...)
	api.GET("/conversations", List).Bind(firstPartyAuth...)
	api.POST("/conversations", Create).Bind(firstPartyAuth...).Bind(apis.BodyLimit(MaxBodyBytes))
	api.GET("/conversations/{id}", Get).Bind(firstPartyAuth...)
	api.GET("/conversations/{id}/messages", History).Bind(firstPartyAuth...)
	api.POST("/conversations/{id}/messages", Send).Bind(firstPartyAuth...).Bind(apis.BodyLimit(MaxBodyBytes))
	api.PUT("/conversations/{id}/read", Read).Bind(firstPartyAuth...).Bind(apis.BodyLimit(4096))
	api.PATCH("/conversations/{id}/inquiry", Status).Bind(firstPartyAuth...).Bind(apis.BodyLimit(4096))
	api.GET("/conversations/{id}/attachments/{messageId}/{file}", Photo).Bind(firstPartyAuth...)
	api.GET("/inquiry-bots/arcade/{id}", GetArcadeBot).Bind(firstPartyAuth...)
	api.PUT("/inquiry-bots/arcade/{id}", SetArcadeBot).Bind(firstPartyAuth...).Bind(apis.BodyLimit(65536))
	api.GET("/messaging/preferences", Preferences).Bind(firstPartyAuth...)
	api.PUT("/messaging/preferences", SetPreferences).Bind(firstPartyAuth...).Bind(apis.BodyLimit(4096))
	api.GET("/messaging/blocks", Blocks).Bind(firstPartyAuth...)
	api.PUT("/messaging/blocks/{userId}", Block).Bind(firstPartyAuth...)
	api.DELETE("/messaging/blocks/{userId}", Unblock).Bind(firstPartyAuth...)
	api.GET("/messaging/recipients", Recipients).Bind(firstPartyAuth...)
	api.POST("/messages/{messageId}/report", Report).Bind(firstPartyAuth...).Bind(apis.BodyLimit(8192))
	api.GET("/events", func(re *core.RequestEvent) error { return eventsWithNative(re, nativeClients) }).Bind(firstPartyAuth...)
	if se.App.Store().Get("messaging.hooks") == nil {
		messaging.RegisterEvents(se.App)
		se.App.Store().Set("messaging.hooks", true)
	}
}
func reply(re *core.RequestEvent, status int, v any, err error) error {
	re.Response.Header().Set("Cache-Control", "private, no-store")
	if err != nil {
		var api *router.ApiError
		if errors.As(err, &api) && api.Status == 429 {
			re.Response.Header().Set("Retry-After", "60")
		}
		return err
	}
	return re.JSON(status, v)
}
func requestPrincipal(re *core.RequestEvent) messaging.Principal {
	if re.Auth != nil {
		return messaging.Principal{UserID: re.Auth.Id}
	}
	return messaging.Principal{GuestKey: re.Request.Header.Get(supportfeedback.GuestHeader)}
}
func List(re *core.RequestEvent) error {
	out, err := messaging.ListFor(re.App, requestPrincipal(re), re.Request.URL.Query())
	return reply(re, 200, out, err)
}
func Get(re *core.RequestEvent) error {
	out, err := messaging.GetFor(re.App, requestPrincipal(re), re.Request.PathValue("id"))
	return reply(re, 200, out, err)
}
func parseSend(re *core.RequestEvent) (messaging.SendInput, error) {
	var in messaging.SendInput
	if !strings.HasPrefix(strings.ToLower(re.Request.Header.Get("Content-Type")), "multipart/form-data") {
		return in, re.BindBody(&in)
	}
	if err := re.Request.ParseMultipartForm(1 << 20); err != nil {
		return in, err
	}
	in.Text = re.Request.FormValue("text")
	in.ClientMessageID = re.Request.FormValue("clientMessageId")
	if v := re.Request.FormValue("actingAs"); v != "" {
		if err := json.Unmarshal([]byte(v), &in.ActingAs); err != nil {
			return in, err
		}
	}
	if v := re.Request.FormValue("mentions"); v != "" {
		if err := json.Unmarshal([]byte(v), &in.Mentions); err != nil {
			return in, err
		}
	}
	if v := re.Request.FormValue("botChoice"); v != "" {
		if err := json.Unmarshal([]byte(v), &in.BotChoice); err != nil {
			return in, err
		}
	}
	files, err := re.FindUploadedFiles("photos")
	if errors.Is(err, http.ErrMissingFile) {
		err = nil
	}
	in.Photos = files
	return in, err
}
func cleanup(re *core.RequestEvent) {
	if re.Request.MultipartForm != nil {
		_ = re.Request.MultipartForm.RemoveAll()
	}
}
func Create(re *core.RequestEvent) error {
	var in messaging.CreateInput
	var err error
	if strings.HasPrefix(strings.ToLower(re.Request.Header.Get("Content-Type")), "multipart/form-data") {
		in.InitialMessage, err = parseSend(re)
		in.Kind = re.Request.FormValue("kind")
		in.InquiryContext = re.Request.FormValue("inquiryContext")
		in.BotRevision = re.Request.FormValue("botRevision")
		in.InitialChoice = re.Request.FormValue("initialChoice")
		in.PeerUserID = re.Request.FormValue("peerUserId")
		in.Inbox = messaging.Identity{Type: re.Request.FormValue("inboxType"), ID: re.Request.FormValue("inboxId")}
	} else {
		err = re.BindBody(&in)
	}
	defer cleanup(re)
	if err != nil {
		return re.BadRequestError("Invalid conversation.", err)
	}
	out, replay, err := messaging.CreateFor(re.App, requestPrincipal(re), in)
	status := 201
	if in.Kind == "dm" || replay {
		status = 200
	}
	return reply(re, status, out, err)
}
func Send(re *core.RequestEvent) error {
	in, err := parseSend(re)
	defer cleanup(re)
	if err != nil {
		return re.BadRequestError("Invalid message.", err)
	}
	out, replay, err := messaging.SendFor(re.App, requestPrincipal(re), re.Request.PathValue("id"), in)
	status := 201
	if replay {
		status = 200
	}
	return reply(re, status, out, err)
}
func History(re *core.RequestEvent) error {
	q := re.Request.URL.Query()
	before, after, limit := 0, -1, 50
	var err error
	if q.Has("beforeSequence") && q.Has("afterSequence") {
		return re.BadRequestError("Choose one pagination direction.", nil)
	}
	for key, dest := range map[string]*int{"beforeSequence": &before, "afterSequence": &after, "limit": &limit} {
		if q.Has(key) {
			*dest, err = strconv.Atoi(q.Get(key))
			if err != nil || *dest < 0 {
				return re.BadRequestError("Invalid pagination.", nil)
			}
		}
	}
	out, err := messaging.HistoryFor(re.App, requestPrincipal(re), re.Request.PathValue("id"), before, after, limit)
	return reply(re, 200, out, err)
}
func Read(re *core.RequestEvent) error {
	var in struct {
		ThroughSequence *int `json:"throughSequence"`
	}
	if err := re.BindBody(&in); err != nil || in.ThroughSequence == nil {
		return re.BadRequestError("Invalid read cursor.", nil)
	}
	out, err := messaging.SetReadFor(re.App, requestPrincipal(re), re.Request.PathValue("id"), *in.ThroughSequence)
	return reply(re, 200, out, err)
}
func Status(re *core.RequestEvent) error {
	var in struct {
		Status string `json:"status"`
	}
	if err := re.BindBody(&in); err != nil {
		return re.BadRequestError("Invalid status.", nil)
	}
	out, err := messaging.SetStatusFor(re.App, requestPrincipal(re), re.Request.PathValue("id"), in.Status)
	return reply(re, 200, out, err)
}
func dmPolicyReply(re *core.RequestEvent, status int, body any, err error) error {
	var apiErr *router.ApiError
	if err != nil && !errors.As(err, &apiErr) {
		err = re.InternalServerError("Could not process DM settings.", err)
	}
	if status == http.StatusNoContent && err == nil {
		re.Response.Header().Set("Cache-Control", "private, no-store")
		return re.NoContent(status)
	}
	return reply(re, status, body, err)
}

func Preferences(re *core.RequestEvent) error {
	receive, err := messaging.ReceivePreference(re.App, re.Auth.Id)
	return dmPolicyReply(re, 200, map[string]any{"receive": receive}, err)
}
func SetPreferences(re *core.RequestEvent) error {
	var in struct {
		Receive string `json:"receive"`
	}
	if err := re.BindBody(&in); err != nil {
		return re.BadRequestError("Invalid preferences.", nil)
	}
	err := messaging.Preference(re.App, re.Auth.Id, in.Receive)
	return dmPolicyReply(re, 200, in, err)
}
func Blocks(re *core.RequestEvent) error {
	items, err := messaging.BlockList(re.App, re.Auth.Id)
	return dmPolicyReply(re, 200, map[string]any{"items": items}, err)
}
func Block(re *core.RequestEvent) error {
	return dmPolicyReply(re, 204, nil, messaging.Block(re.App, re.Auth.Id, re.Request.PathValue("userId"), false))
}
func Unblock(re *core.RequestEvent) error {
	return dmPolicyReply(re, 204, nil, messaging.Block(re.App, re.Auth.Id, re.Request.PathValue("userId"), true))
}
func Recipients(re *core.RequestEvent) error {
	limit := 10
	var err error
	if q := re.Request.URL.Query().Get("limit"); q != "" {
		limit, err = strconv.Atoi(q)
		if err != nil {
			return re.BadRequestError("Invalid limit.", nil)
		}
	}
	items, err := messaging.Recipients(re.App, re.Auth.Id, re.Request.URL.Query().Get("q"), limit)
	return reply(re, 200, map[string]any{"items": items}, err)
}
func Report(re *core.RequestEvent) error {
	var in struct {
		Reason string `json:"reason"`
	}
	if err := re.BindBody(&in); err != nil {
		return re.BadRequestError("Invalid report.", nil)
	}
	id, exists, err := messaging.Report(re.App, re.Auth.Id, re.Request.PathValue("messageId"), in.Reason)
	status := 201
	if exists {
		status = 200
	}
	return reply(re, status, map[string]any{"id": id}, err)
}
func Photo(re *core.RequestEvent) error {
	storage, filename, err := messaging.AttachmentPathFor(re.App, requestPrincipal(re), re.Request.PathValue("id"), re.Request.PathValue("messageId"), re.Request.PathValue("file"))
	if err != nil {
		return err
	}
	fs, err := re.App.NewFilesystem()
	if err != nil {
		return err
	}
	defer fs.Close()
	re.Response.Header().Set("Cache-Control", "private, no-store")
	re.Response.Header().Set("X-Content-Type-Options", "nosniff")
	return fs.Serve(re.Response, re.Request, storage, filename)
}
func Events(re *core.RequestEvent) error { return eventsWithNative(re, nil) }

func eventsWithNative(re *core.RequestEvent, nativeClients []nativeauth.Client) error {
	hub := messaging.Events(re.App)
	sub := hub.Subscribe(re.Auth.Id)
	if sub == nil {
		re.Response.Header().Set("Retry-After", "15")
		return router.NewApiError(429, "Too many streams.", nil)
	}
	defer hub.Unsubscribe(sub)
	re.Response.Header().Set("Content-Type", "text/event-stream")
	re.Response.Header().Set("Cache-Control", "private, no-store")
	re.Response.Header().Set("X-Accel-Buffering", "no")
	re.Response.Header().Set("Connection", "keep-alive")
	controller := http.NewResponseController(re.Response)
	write := func(event messaging.Event) error {
		_ = controller.SetWriteDeadline(time.Now().Add(10 * time.Second))
		raw, _ := json.Marshal(event)
		if _, err := fmt.Fprintf(re.Response, "event: %s\ndata: %s\n\n", event.Name, raw); err != nil {
			return err
		}
		return controller.Flush()
	}
	token := strings.TrimPrefix(re.Request.Header.Get("Authorization"), "Bearer ")
	nativeSession, _ := re.Get(nativeauth.SessionContextKey).(string)
	valid := func() bool {
		var u *core.Record
		var err error
		if nativeSession != "" {
			u, _, err = (nativeauth.Service{Clients: nativeClients}).AuthenticateSession(re.App, token)
			if err != nil && !errors.Is(err, nativeauth.ErrInvalid) {
				// Close on a transient storage failure without telling the device
				// to discard credentials that may still be valid.
				re.App.Logger().Error("native stream session lookup failed", "error", err)
				return false
			}
		} else {
			u, err = re.App.FindAuthRecordByToken(token, core.TokenTypeAuth)
		}
		if err == nil && u.Id == re.Auth.Id {
			_, err = messaging.ActiveUser(re.App, u.Id)
			if err == nil {
				return true
			}
			var denied *router.ApiError
			if !errors.As(err, &denied) || denied.Status != http.StatusForbidden {
				re.App.Logger().Error("stream account lookup failed", "error", err)
				return false
			}
		}
		_ = write(messaging.Event{Name: "session.expired"})
		return false
	}
	if !valid() {
		return nil
	}
	if err := write(messaging.Event{Name: "ready"}); err != nil {
		return nil
	}
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	lifetime := time.NewTimer(25 * time.Minute)
	defer lifetime.Stop()
	for {
		select {
		case <-re.Request.Context().Done():
			return nil
		case <-lifetime.C:
			return nil
		case <-sub.Overflow:
			if !valid() {
				return nil
			}
			_ = write(messaging.Event{Name: "resync"})
			return nil
		case <-heartbeat.C:
			if !valid() {
				return nil
			}
			_ = controller.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if _, err := fmt.Fprint(re.Response, ": heartbeat\n\n"); err != nil {
				return nil
			}
			if err := controller.Flush(); err != nil {
				return nil
			}
		case event := <-sub.Events:
			if !valid() {
				return nil
			}
			if event.ID != "" {
				if _, _, err := messaging.Access(re.App, re.Auth.Id, event.ID); err != nil {
					continue
				}
			}
			if err := write(event); err != nil {
				return nil
			}
		}
	}
}

func InquiryPreview(re *core.RequestEvent) error {
	query := re.Request.URL.Query()
	in := messaging.CreateInput{Kind: "inquiry", InquiryContext: query.Get("context"), Inbox: messaging.Identity{Type: query.Get("inboxType"), ID: query.Get("inboxId")}}
	out, err := messaging.PreviewInquiry(re.App, requestPrincipal(re), in)
	return reply(re, 200, out, err)
}

// GetArcadeBot and SetArcadeBot share the current ownership policy across transports.
func GetArcadeBot(re *core.RequestEvent) error {
	out, err := messaging.GetArcadeBot(re.App, re.Auth.Id, re.Request.PathValue("id"))
	return reply(re, 200, out, err)
}

func SetArcadeBot(re *core.RequestEvent) error {
	var in messaging.BotConfig
	if err := re.BindBody(&in); err != nil {
		return re.BadRequestError("Invalid automatic replies.", err)
	}
	out, err := messaging.SetArcadeBot(re.App, re.Auth.Id, re.Request.PathValue("id"), in)
	return reply(re, 200, out, err)
}
