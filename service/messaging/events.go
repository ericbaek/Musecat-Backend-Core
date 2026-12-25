package messaging

import (
	"reflect"
	"slices"
	"sync"

	"github.com/pocketbase/pocketbase/core"

	"github.com/ericbaek/musecat-backend-core/service/access/roles"
	"github.com/ericbaek/musecat-backend-core/service/awards"
)

type Event struct {
	Audience         []string `json:"-"`
	Name             string   `json:"-"`
	ID               string   `json:"id,omitempty"`
	LatestSequence   int      `json:"latestSequence,omitempty"`
	LastReadSequence int      `json:"lastReadSequence,omitempty"`
	Reason           string   `json:"reason,omitempty"`
	UserID           string   `json:"-"`
}
type Subscription struct {
	User     string
	Events   chan Event
	Overflow chan struct{}
}
type Hub struct {
	mu      sync.Mutex
	clients map[*Subscription]bool
	pending map[invalidation]map[string]bool
}

type invalidation struct {
	tx   *core.TxAppInfo
	name string
}

var hubInit sync.Mutex

func Events(app core.App) *Hub {
	hubInit.Lock()
	defer hubInit.Unlock()
	if h, ok := app.Store().Get("messaging.events").(*Hub); ok {
		return h
	}
	h := &Hub{clients: map[*Subscription]bool{}, pending: map[invalidation]map[string]bool{}}
	app.Store().Set("messaging.events", h)
	return h
}
func (h *Hub) Subscribe(user string) *Subscription {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for s := range h.clients {
		if s.User == user {
			n++
		}
	}
	if n >= 4 || len(h.clients) >= 1024 {
		return nil
	}
	s := &Subscription{User: user, Events: make(chan Event, 32), Overflow: make(chan struct{}, 1)}
	h.clients[s] = true
	return s
}
func (h *Hub) Unsubscribe(s *Subscription) { h.mu.Lock(); delete(h.clients, s); h.mu.Unlock() }
func (h *Hub) Publish(event Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.clients {
		if event.ID != "" && event.UserID == "" && !slices.Contains(event.Audience, s.User) {
			continue
		}
		if event.UserID != "" && event.UserID != s.User {
			continue
		}
		s.enqueue(event)
	}
}

func (s *Subscription) enqueue(event Event) {
	select {
	case s.Events <- event:
	default:
		select {
		case s.Overflow <- struct{}{}:
		default:
		}
	}
}

// Account invalidations carry no payload. Merge repeated changes across nested
// transactions, then visit connected devices just once after the outer commit.
func invalidateAfterCommit(app core.App, name string, users ...string) {
	hub := Events(app)
	key := invalidation{tx: app.TxInfo(), name: name}
	hub.mu.Lock()
	targets, queued := hub.pending[key]
	if !queued {
		targets = map[string]bool{}
		hub.pending[key] = targets
	}
	for _, id := range users {
		if id != "" {
			targets[id] = true
		}
	}
	hub.mu.Unlock()
	if queued {
		return
	}
	done := func(err error) error {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		delete(hub.pending, key)
		if err == nil {
			for sub := range hub.clients {
				if targets[sub.User] {
					sub.enqueue(Event{Name: name, UserID: sub.User})
				}
			}
		}
		return nil
	}
	if key.tx != nil {
		key.tx.OnComplete(done)
	} else {
		_ = done(nil)
	}
}

func afterCommit(app core.App, event Event) {
	hub := Events(app)
	if tx := app.TxInfo(); tx != nil {
		tx.OnComplete(func(err error) error {
			if err == nil {
				hub.Publish(event)
			}
			return nil
		})
	} else {
		hub.Publish(event)
	}
}

// RegisterEvents only invalidates committed notification/account changes. It
// never manufactures notifications from raw message saves during Full backfill.
func RegisterEvents(app core.App) {
	// A role transfer, additional membership or revocation can change inbox
	// access even when the displayed name badges are identical.
	grants := []string{roles.StaffRole, roles.ArcadeMember}
	refreshGrants := func(e *core.RecordEvent) error {
		if err := e.Next(); err != nil {
			return err
		}
		for _, id := range roles.AffectedUsers(e.Record) {
			Events(e.App).Publish(Event{Name: "resync", UserID: id})
		}
		return nil
	}
	app.OnRecordAfterCreateSuccess(grants...).BindFunc(refreshGrants)
	app.OnRecordAfterUpdateSuccess(grants...).BindFunc(refreshGrants)
	app.OnRecordAfterDeleteSuccess(grants...).BindFunc(refreshGrants)
	publishNotification := func(e *core.RecordEvent) error {
		Events(e.App).Publish(Event{Name: "notifications.changed", UserID: e.Record.GetString("user")})
		return e.Next()
	}
	app.OnRecordAfterCreateSuccess("user_notification").BindFunc(publishNotification)
	app.OnRecordAfterUpdateSuccess("user_notification").BindFunc(publishNotification)
	// Shared names, inbox configuration and email-based bans can affect many
	// viewers. Credential-only updates affect the account's own devices, while
	// unrelated arcade changes (e.g. hours) do not change messaging or inboxes.
	resyncAll := func(e *core.RecordEvent) error {
		Events(e.App).Publish(Event{Name: "resync"})
		return e.Next()
	}
	app.OnRecordAfterUpdateSuccess("user").BindFunc(func(e *core.RecordEvent) error {
		if changesAny(e.Record, "username", "withdrawn", "email", awards.FieldNameBadges) {
			return resyncAll(e)
		}
		Events(e.App).Publish(Event{Name: "resync", UserID: e.Record.Id})
		return e.Next()
	})
	app.OnRecordAfterUpdateSuccess("arcade").BindFunc(func(e *core.RecordEvent) error {
		if changesAny(e.Record, "basic", "createdBy", "public", "closed", "report_settings", "inquiry_settings", "inquiry_bot") {
			return resyncAll(e)
		}
		return e.Next()
	})
	app.OnRecordAfterDeleteSuccess("user", "user_ban", "arcade").BindFunc(resyncAll)
	app.OnRecordAfterCreateSuccess("user_ban").BindFunc(resyncAll)
	app.OnRecordAfterUpdateSuccess("user_ban").BindFunc(resyncAll)
}

func changesAny(record *core.Record, fields ...string) bool {
	original := record.Original()
	if original.Id == "" {
		return true
	}
	for _, field := range fields {
		if !reflect.DeepEqual(original.GetRaw(field), record.GetRaw(field)) {
			return true
		}
	}
	return false
}
