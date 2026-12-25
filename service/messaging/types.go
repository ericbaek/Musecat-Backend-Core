package messaging

import "github.com/ericbaek/musecat-backend-core/service/awards"

import "github.com/pocketbase/pocketbase/tools/filesystem"

type Party struct {
	staff     bool
	Type      string   `json:"type"`
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	AvatarURL *string  `json:"avatarUrl"`
	RoleTags  []string `json:"roleTags"`
	// NameBadges are the badges shown next to a user's name.
	NameBadges []awards.NameBadge `json:"nameBadges,omitempty"`
}
type Identity struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}
type Attachment struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}
type InquiryStatusChange struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type Message struct {
	StatusChange    *InquiryStatusChange `json:"statusChange,omitempty"`
	BotCanRestart   bool                 `json:"botCanRestart"`
	Automated       bool                 `json:"automated"`
	BotChoices      []BotChoice          `json:"botChoices"`
	ID              string               `json:"id"`
	ConversationID  string               `json:"conversationId"`
	Sequence        int                  `json:"sequence"`
	SenderUserID    string               `json:"senderUserId"`
	Sender          Party                `json:"sender"`
	ActingAs        Party                `json:"actingAs"`
	ClientMessageID string               `json:"clientMessageId"`
	Text            string               `json:"text"`
	Mentions        []string             `json:"mentions"`
	Photos          []Attachment         `json:"photos"`
	CreatedAt       string               `json:"createdAt"`
}
type Summary struct {
	ID                       string     `json:"id"`
	Kind                     string     `json:"kind"`
	Counterpart              Party      `json:"counterpart"`
	Inbox                    *Party     `json:"inbox"`
	Requester                *Party     `json:"requester"`
	Status                   *string    `json:"status"`
	GuestChat                bool       `json:"guestChat"`
	LegacyFeedbackID         *string    `json:"legacyFeedbackId"`
	LatestSequence           int        `json:"latestSequence"`
	LastMessage              *Message   `json:"lastMessage"`
	LastMessageAt            *string    `json:"lastMessageAt"`
	UnreadCount              int        `json:"unreadCount"`
	LastReadSequence         int        `json:"lastReadSequence"`
	CounterpartReadSequence  *int       `json:"counterpartReadSequence"`
	CanSend                  bool       `json:"canSend"`
	CanManageStatus          bool       `json:"canManageStatus"`
	AllowedSenderIdentities  []Identity `json:"allowedSenderIdentities"`
	AllowedStatusTransitions []string   `json:"allowedStatusTransitions"`
	CreatedAt                string     `json:"createdAt"`
}
type List struct {
	Items      []Summary `json:"items"`
	NextCursor *string   `json:"nextCursor"`
}
type MessagePage struct {
	Items              []Message `json:"items"`
	LatestSequence     int       `json:"latestSequence"`
	NextBeforeSequence *int      `json:"nextBeforeSequence"`
	NextAfterSequence  *int      `json:"nextAfterSequence"`
}
type SendInput struct {
	BotChoice       *BotSelection      `json:"botChoice,omitempty"`
	LegacyOriginal  bool               `json:"-"`
	Text            string             `json:"text"`
	Mentions        []string           `json:"mentions,omitempty"`
	ClientMessageID string             `json:"clientMessageId"`
	ActingAs        *Identity          `json:"actingAs,omitempty"`
	Photos          []*filesystem.File `json:"-"`
}
type CreateInput struct {
	BotRevision    string    `json:"botRevision,omitempty"`
	InitialChoice  string    `json:"initialChoice,omitempty"`
	InquiryContext string    `json:"inquiryContext,omitempty"`
	Kind           string    `json:"kind"`
	PeerUserID     string    `json:"peerUserId"`
	Inbox          Identity  `json:"inbox"`
	InitialMessage SendInput `json:"initialMessage"`
}

func ptr[T any](v T) *T { return &v }
