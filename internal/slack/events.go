package slackclient

import (
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/debuglog"
	"github.com/slack-go/slack"
)

// Subscribed is thread_marked's subscription.active flag, carried under
// its true meaning: the user is subscribed to this thread. It is a
// named type rather than a bool so that it cannot be transposed with
// OnThreadSubscriptionChanged's `active` parameter, which is the same
// shape but obliges the receiver to do the opposite thing — write the
// durable `active` column, which OnThreadMarked must never touch.
//
// It is NOT a read/unread signal. See OnThreadMarked.
type Subscribed bool

// PendingEventHandler optionally supplies local work to the WebSocket event
// owner. Producers signal PendingEvents (which must not be closed); the owner
// calls OnPendingEvents serially with all EventHandler callbacks, even when no
// incoming Slack frame arrives. A nil channel disables local work.
type PendingEventHandler interface {
	PendingEvents() <-chan struct{}
	OnPendingEvents()
}

// EventHandler processes real-time events from Slack.
type EventHandler interface {
	// OnMessage delivers a new or changed message. subtype mirrors
	// Slack's `subtype` field; "" for normal messages, "bot_message"
	// for bot posts, "thread_broadcast" for thread replies that the
	// author also sent to the main channel. files carries any file
	// attachments on the message (empty for plain text messages).
	//
	// changed and edited are different facts. changed: this event is a
	// message_changed, a re-delivery of a message already accounted for
	// (an edit, an unfurl added, a preview removed), so it never counts
	// as unread, a mention or a notification. edited: Slack says a human
	// edited the message (the inner message's `edited` object), the only
	// source of the "(edited)" mark. A changed event need not be edited.
	OnMessage(channelID, userID, ts, text, threadTS, subtype string, changed, edited bool, files []slack.File, blocks slack.Blocks, attachments []slack.Attachment, botID, username string)
	// OnEphemeralMessage delivers a message only the current user can
	// see (is_ephemeral): Slackbot's "not in this channel" notice, an
	// app's slash-command reply. Slack never returns these from
	// history, so receivers must not persist them.
	OnEphemeralMessage(m EphemeralMessage)
	// OnViewOpened delivers view_opened: an app opened a modal for the
	// current user, typically in answer to a slash command (bare
	// /giphy) or a button. The frame carries the whole view; a frame
	// without one still names it by ID and title.
	OnViewOpened(v View)
	// OnViewUpdated delivers view_updated for a modal already open.
	// v is nil when Slack sent no inline view: the content must then be
	// fetched with views.get.
	OnViewUpdated(viewID string, v *View)
	OnMessageDeleted(channelID, ts string)
	OnReactionAdded(channelID, ts, userID, emoji string)
	OnReactionRemoved(channelID, ts, userID, emoji string)
	OnPresenceChange(userID, presence string)
	OnUserTyping(channelID, userID, threadTS string)
	// OnAssistantStatus is delivered for ai_assistant_status: an app
	// set or cleared its "working" indicator on a thread.
	OnAssistantStatus(s AssistantStatus)
	OnConnect()
	OnDisconnect()
	OnSelfPresenceChange(presence string)
	OnDNDChange(enabled bool, endUnix int64)
	// OnBadgeCountsUpdated is delivered when Slack pushes
	// badge_counts_updated: the server recomputed the user's unread
	// activity total (a mention arrived, an item was read in any
	// client). activityTotal is the sum of the event's activity_v2
	// map, the same number client.counts reports at boot.
	OnBadgeCountsUpdated(activityTotal int)

	// OnChannelMarked is delivered when Slack pushes a channel_marked /
	// im_marked / group_marked / mpim_marked event (read state changed
	// in another client, or via slk's own MarkChannel/MarkChannelUnread
	// echoing back). ts is the new last_read watermark; unreadCount is
	// the canonical workspace-side unread count for the channel;
	// mentionCount is the canonical unread direct-mention count that
	// drives the sidebar badge.
	//
	// The mention_count field is unverified against a live capture:
	// Slack has never been observed sending it on these events, and the
	// repo's only fixture for them carries unread_count_display alone.
	// An absent field decodes to 0, which zeroes the badge — an
	// undercount that self-corrects at the next client.counts refresh
	// (boot or reconnect), never an overcount.
	OnChannelMarked(channelID, ts string, unreadCount, mentionCount int)
	// OnThreadMarked is delivered when Slack pushes a thread_marked
	// event: the user's read cursor inside a thread moved (in either
	// direction). lastRead is the new cursor.
	//
	// subscribed is the subscription block's `active` flag, and means
	// exactly what it says: the user is subscribed to this thread. It
	// must NEVER be used to derive read/unread — doing so was the
	// reported bug, because replying to a thread auto-subscribes you
	// and so echoes active=true, which slk read as "unread" and used
	// to re-flag the thread the user was looking at. Read/unread is a
	// comparison of lastRead against the thread's newest known reply,
	// nothing else. What subscribed IS good for is telling a receiver
	// whether creating a missing thread_subscriptions row is
	// legitimate; the durable `active` column stays owned by
	// OnThreadSubscriptionChanged and the getView reconcile.
	OnThreadMarked(channelID, threadTS, lastRead string, subscribed Subscribed)

	// OnThreadSubscriptionChanged is delivered for thread_subscribed and
	// thread_unsubscribed WS events. active=true on subscribe,
	// active=false on unsubscribe. lastRead is the per-thread last_read ts
	// the server reports — pass-through to thread_subscriptions.last_read.
	//
	// The payload shape is identical to thread_marked.subscription, but
	// the HANDLING must not be shared: this handler owns the `active`
	// column and is required to write it, while OnThreadMarked is
	// forbidden from writing it — a thread_marked that tombstoned or
	// resurrected a row is a bug slk has already shipped once. Only the
	// last_read pass-through is common. The bool parameters are
	// distinctly typed (Subscribed vs plain bool) so that the two
	// handlers cannot be transposed silently.
	OnThreadSubscriptionChanged(channelID, threadTS, lastRead string, active bool)

	// OnConversationOpened is delivered when a new or previously-closed
	// conversation becomes visible to the user mid-session: mpim_open,
	// im_created, group_joined, or channel_joined. The full slack.Channel
	// payload is forwarded so the receiver can construct a sidebar item
	// without an extra conversations.info round-trip.
	OnConversationOpened(channel slack.Channel)

	// OnChannelSectionUpserted is called for channel_section_upserted
	// WS events: section create, rename, reorder, or emoji change.
	OnChannelSectionUpserted(ev ChannelSectionUpserted)
	// OnChannelSectionDeleted is called for channel_section_deleted.
	OnChannelSectionDeleted(sectionID string)
	// OnChannelSectionChannelsUpserted is called for
	// channel_sections_channels_upserted: one or more channels added
	// to the named section. A channel previously in another section
	// is implicitly moved.
	OnChannelSectionChannelsUpserted(sectionID string, channelIDs []string)
	// OnChannelSectionChannelsRemoved is called for
	// channel_sections_channels_removed.
	OnChannelSectionChannelsRemoved(sectionID string, channelIDs []string)

	// OnPrefChange is called for pref_change WS events. Slack ships these
	// for every user-pref mutation (mute/unmute, highlight words,
	// notifications, etc.); receivers are expected to dispatch on `name`
	// and ignore prefs they don't care about. value is the new pref
	// value as a string — for list-shaped prefs like muted_channels,
	// Slack ships the full updated list, comma-separated.
	OnPrefChange(name, value string)

	// OnMemberJoined is delivered for member_joined_channel WS events:
	// a user joined the conversation. For shared channels this includes
	// external (Slack Connect) users. The receiver should persist the
	// membership and trigger external-user resolution if the user is unknown.
	OnMemberJoined(channelID, userID string)

	// OnMemberLeft is delivered for member_left_channel WS events.
	OnMemberLeft(channelID, userID string)

	// OnUserStatusChange is delivered for user_change and
	// user_status_changed, which carry a full user record. Measured on
	// a real workspace, the socket sends these only for the
	// authenticated user; other users' changes arrive as
	// OnUserInvalidated.
	OnUserStatusChange(userID string, st UserStatus)
	// OnUserInvalidated is delivered for user_invalidated, whose whole
	// payload is a user ID: that user's profile changed, and the
	// receiver must refetch it to learn how.
	OnUserInvalidated(userID string)
	// OnDNDInvalidated is delivered for dnd_invalidated, the ID-only
	// counterpart of OnUserInvalidated for a user's DND state.
	OnDNDInvalidated(userID string)
	// OnUserDNDChange is delivered for a dnd_updated_user event naming
	// a user. Never observed on the socket; handled so that another
	// user's DND can never be mistaken for the authenticated user's.
	OnUserDNDChange(userID string, enabled bool, endUnix int64)
	// OnEmojiChanged is delivered for emoji_changed. Slack documents
	// subtype "add" (name, value) and "remove" (names); the receiver
	// must treat anything else as "the list changed somehow".
	OnEmojiChanged(subtype, name string, names []string, value string)
	// OnStarChanged is delivered for star_added / star_removed when the
	// user stars or un-stars anything (in any client, including this
	// one). change.ItemType says what was starred: a conversation (im,
	// channel, group, mpim) re-sections a sidebar row; a message or
	// file star belongs to Slack's saved-items list, which the receiver
	// may ignore until slk grows a view for it.
	OnStarChanged(change StarChange, starred bool)
}

// StarChange is one star_added / star_removed frame's item: what was
// starred, and the conversation it lives in ("" for a file, which
// carries only a file id).
type StarChange struct {
	ItemType string // im | channel | group | mpim | message | file
	Channel  string
}

// EphemeralMessage is a message only the current user can see. A
// struct rather than OnMessage's positional parameters, which are easy
// to transpose.
type EphemeralMessage struct {
	ChannelID string
	UserID    string
	BotID     string
	Username  string
	TS        string
	ThreadTS  string
	Subtype   string
	Text      string

	Blocks      slack.Blocks
	Attachments []slack.Attachment
	// ActionIDs[i][j] is the "id" of Attachments[i].Actions[j]. slack-go's
	// AttachmentAction does not declare the field, and
	// chat.attachmentAction echoes it back. nil when the frame's ids are
	// absent or not strings.
	ActionIDs [][]string
}

// AssistantStatus is an app's "working" indicator on one thread, from an
// ai_assistant_status event: what the app's assistant.threads.setStatus
// (or agents.sessions.setStatus) call looks like to a client. An empty
// Status clears the indicator. Slack also drops it on its own two
// minutes after it was set.
type AssistantStatus struct {
	ChannelID string
	ThreadTS  string
	BotUserID string
	Status    string
}

// wsEvent is the minimal structure for identifying a WebSocket event type.
type wsEvent struct {
	Type    string `json:"type"`
	SubType string `json:"subtype"`
}

// wsMessageEvent represents a message event from the WebSocket.
type wsMessageEvent struct {
	Type            string             `json:"type"`
	SubType         string             `json:"subtype"`
	Channel         string             `json:"channel"`
	User            string             `json:"user"`
	BotID           string             `json:"bot_id"`   // set on bot_message (no User)
	Username        string             `json:"username"` // bot display name on bot_message
	Text            string             `json:"text"`
	TS              string             `json:"ts"`
	ThreadTS        string             `json:"thread_ts"`
	DeletedTS       string             `json:"deleted_ts"`
	Files           []slack.File       `json:"files"`
	Blocks          slack.Blocks       `json:"blocks"`
	Attachments     []slack.Attachment `json:"attachments"`
	Room            json.RawMessage    `json:"room"`             // huddle_thread; slack-go drops it
	Message         *wsSubMsg          `json:"message"`          // for message_changed
	PreviousMessage *wsSubMsg          `json:"previous_message"` // for message_changed
	IsEphemeral     bool               `json:"is_ephemeral"`
}

// wsSubMsg is the inner message for message_changed events.
type wsSubMsg struct {
	SubType     string             `json:"subtype"`
	User        string             `json:"user"`
	BotID       string             `json:"bot_id"`
	Username    string             `json:"username"`
	Text        string             `json:"text"`
	TS          string             `json:"ts"`
	ThreadTS    string             `json:"thread_ts"`
	Files       []slack.File       `json:"files"`
	Blocks      slack.Blocks       `json:"blocks"`
	Attachments []slack.Attachment `json:"attachments"`
	IsEphemeral bool               `json:"is_ephemeral"`
	// Edited is Slack's `edited` object, present once a human edited the
	// message. A message_changed for an unfurl or a removed preview
	// does not carry it.
	Edited *slack.Edited   `json:"edited"`
	Room   json.RawMessage `json:"room"`
}

// wsActionIDs is a second, narrow decode of a message frame: the "id"
// of every legacy attachment action, which slack-go drops.
type wsActionIDs struct {
	Attachments []struct {
		Actions []struct {
			ID string `json:"id"`
		} `json:"actions"`
	} `json:"attachments"`
}

// legacyActionIDs returns the action ids of a message frame, indexed
// like its attachments and their actions. nil when there are none or
// they are not strings -- ids are best-effort and never block delivery.
func legacyActionIDs(data []byte) [][]string {
	var raw wsActionIDs
	if err := json.Unmarshal(data, &raw); err != nil || len(raw.Attachments) == 0 {
		return nil
	}
	out := make([][]string, len(raw.Attachments))
	for i, a := range raw.Attachments {
		for _, act := range a.Actions {
			out[i] = append(out[i], act.ID)
		}
	}
	return out
}

// dispatchEphemeral routes a message only the current user can see.
// data is the raw frame, decoded again for the action ids.
func dispatchEphemeral(data []byte, msg wsMessageEvent, handler EventHandler) {
	debuglog.WS("ephemeral: channel=%s user=%s ts=%s subtype=%q thread_ts=%s attachments=%d",
		msg.Channel, msg.User, msg.TS, msg.SubType, msg.ThreadTS, len(msg.Attachments))
	handler.OnEphemeralMessage(EphemeralMessage{
		ChannelID:   msg.Channel,
		UserID:      msg.User,
		BotID:       msg.BotID,
		Username:    msg.Username,
		TS:          msg.TS,
		ThreadTS:    msg.ThreadTS,
		Subtype:     msg.SubType,
		Text:        msg.Text,
		Blocks:      msg.Blocks,
		Attachments: msg.Attachments,
		ActionIDs:   legacyActionIDs(data),
	})
}

// wsReactionEvent represents a reaction_added or reaction_removed event.
type wsReactionEvent struct {
	Type     string `json:"type"`
	User     string `json:"user"`
	Reaction string `json:"reaction"`
	Item     struct {
		Channel string `json:"channel"`
		TS      string `json:"ts"`
	} `json:"item"`
}

// wsPresenceEvent represents a presence_change event. Slack sends either
// a single-user form ("user") or, on batch_presence_aware connections, a
// batched form ("users") carrying several user IDs that share the same
// presence value. Both are parsed.
type wsPresenceEvent struct {
	Type     string   `json:"type"`
	User     string   `json:"user"`
	Users    []string `json:"users"`
	Presence string   `json:"presence"`
}

// wsTypingEvent represents a user_typing event.
type wsTypingEvent struct {
	Type     string `json:"type"`
	Channel  string `json:"channel"`
	User     string `json:"user"`
	ThreadTS string `json:"thread_ts"`
}

// wsAssistantStatusEvent represents an ai_assistant_status event. Its
// status_type ("banner" in every capture so far) is not decoded: slk
// draws every status the same way.
type wsAssistantStatusEvent struct {
	ChannelID string `json:"channel_id"`
	ThreadTS  string `json:"thread_ts"`
	BotUserID string `json:"bot_user_id"`
	Status    string `json:"status"`
}

// wsMemberChannelEvent represents member_joined_channel /
// member_left_channel. Both events share the same shape.
type wsMemberChannelEvent struct {
	Type    string `json:"type"`
	Channel string `json:"channel"`
	User    string `json:"user"`
	Team    string `json:"team"`
}

// wsManualPresenceEvent represents a manual_presence_change event,
// emitted when the authenticated user's own presence flips.
type wsManualPresenceEvent struct {
	Type     string `json:"type"`
	Presence string `json:"presence"`
}

// wsDNDStatusInner mirrors the dnd_status payload Slack ships with
// dnd_updated and dnd_updated_user events.
type wsDNDStatusInner struct {
	Enabled        bool  `json:"dnd_enabled"`
	SnoozeEnabled  bool  `json:"snooze_enabled"`
	SnoozeEndTime  int64 `json:"snooze_endtime"`
	NextDNDStartTS int64 `json:"next_dnd_start_ts"`
	NextDNDEndTS   int64 `json:"next_dnd_end_ts"`
}

// wsDNDUpdatedEvent represents a dnd_updated or dnd_updated_user event.
// User is set only on dnd_updated_user, which is about another user.
type wsDNDUpdatedEvent struct {
	Type      string           `json:"type"`
	User      string           `json:"user"`
	DNDStatus wsDNDStatusInner `json:"dnd_status"`
}

// wsUserChangeEvent represents user_change and user_status_changed.
// The payload is a full user record; only the status fields slk
// renders are modelled.
type wsUserChangeEvent struct {
	Type string `json:"type"`
	User struct {
		ID      string     `json:"id"`
		Profile UserStatus `json:"profile"`
	} `json:"user"`
}

// UserStatus is the part of a user's profile that renders next to their
// name. Its JSON tags are the profile keys, so a user_change profile
// decodes straight into it.
type UserStatus struct {
	Emoji      string `json:"status_emoji"`
	Text       string `json:"status_text"`
	Expiration int64  `json:"status_expiration"`
	// HuddleState is "in_a_huddle" while the user is in a huddle and
	// "default_unset" otherwise.
	HuddleState      string `json:"huddle_state"`
	HuddleExpiration int64  `json:"huddle_state_expiration_ts"`
}

// wsUserInvalidatedEvent represents user_invalidated and
// dnd_invalidated. Measured on a real workspace, the whole payload is
// {type, event_ts, user:{id}}.
type wsUserInvalidatedEvent struct {
	Type string `json:"type"`
	User struct {
		ID string `json:"id"`
	} `json:"user"`
}

// wsChannelMarkedEvent represents a channel_marked / im_marked /
// group_marked / mpim_marked event. Slack uses the same payload
// shape across all four — the type field disambiguates.
type wsChannelMarkedEvent struct {
	Type               string `json:"type"`
	Channel            string `json:"channel"`
	TS                 string `json:"ts"`
	UnreadCountDisplay int    `json:"unread_count_display"`
	// MentionCount drives the sidebar mention badge. Absent on payloads
	// that omit it, which decodes to 0 and clears the badge rather than
	// dropping the event.
	MentionCount int `json:"mention_count"`
}

// wsConversationOpenedEvent is the shared shape for mpim_open, im_created,
// group_joined, and channel_joined events. All four carry a top-level
// `channel` field with the full conversation object.
type wsConversationOpenedEvent struct {
	Type    string        `json:"type"`
	Channel slack.Channel `json:"channel"`
}

// wsPrefChangeEvent represents a pref_change WS event. Slack ships
// these for every user-pref mutation. The `value` field is polymorphic
// across prefs — string for scalar prefs (muted_channels is a
// comma-separated string), array for list prefs (highlight_words),
// object for nested prefs. Stored as a raw message and converted to a
// canonical string by stringValue() so the EventHandler interface can
// stay simple (most consumers only care about a couple of scalar
// prefs).
type wsPrefChangeEvent struct {
	Type  string          `json:"type"`
	Name  string          `json:"name"`
	Value json.RawMessage `json:"value"`
}

// stringValue returns the pref value coerced to a string. JSON strings
// are returned with quotes stripped. Arrays of strings are joined with
// commas to mirror Slack's own scalar-string convention for
// list-shaped prefs (muted_channels). Anything else is returned as the
// raw JSON, which preserves enough information that a future receiver
// can reparse if needed.
func (e wsPrefChangeEvent) stringValue() string {
	if len(e.Value) == 0 {
		return ""
	}
	// String form: "..."
	var s string
	if err := json.Unmarshal(e.Value, &s); err == nil {
		return s
	}
	// Array of strings: ["a","b"]
	var arr []string
	if err := json.Unmarshal(e.Value, &arr); err == nil {
		return strings.Join(arr, ",")
	}
	// Fallback: raw JSON.
	return string(e.Value)
}

// wsThreadMarkedEvent represents a thread_marked event from Slack's
// browser-protocol WebSocket. The subscription block carries the
// channel/thread and the new last-read ts. It also carries an `active`
// flag, which means "subscribed for unread updates" — the same meaning
// it has in wsThreadSubscribedEvent — and is NOT a read/unread signal.
type wsThreadMarkedEvent struct {
	Type         string `json:"type"`
	Subscription struct {
		Channel  string `json:"channel"`
		ThreadTS string `json:"thread_ts"`
		LastRead string `json:"last_read"`
		Active   bool   `json:"active"`
	} `json:"subscription"`
}

// wsThreadSubscribedEvent represents thread_subscribed and
// thread_unsubscribed events from Slack's browser-protocol
// WebSocket. The subscription block has the same shape as
// wsThreadMarkedEvent.subscription.
type wsThreadSubscribedEvent struct {
	Type         string `json:"type"`
	Subscription struct {
		Channel  string `json:"channel"`
		ThreadTS string `json:"thread_ts"`
		LastRead string `json:"last_read"`
		Active   bool   `json:"active"`
	} `json:"subscription"`
}

// topLevelFields renders a WS event's top-level keys, sorted, as
// key=value with objects and arrays abbreviated to {…} / […]. It is for
// the debug log only: wsMessageEvent drops every field it does not
// declare, so this is the one place an undeclared marker (such as
// whatever flags a Slackbot ephemeral) can be seen. Text is quoted and
// clipped so one long message cannot flood the line.
func topLevelFields(data []byte) string {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return "unparseable: " + err.Error()
	}
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(' ')
		}
		v := fields[k]
		switch {
		case len(v) > 0 && v[0] == '{':
			v = json.RawMessage("{…}")
		case len(v) > 0 && v[0] == '[':
			v = json.RawMessage("[…]")
		case len(v) > 80:
			v = append(v[:80:80], "…"...)
		}
		b.WriteString(k)
		b.WriteByte('=')
		b.Write(v)
	}
	return b.String()
}

// offerRoom hands a frame's `room` object to a handler that implements
// RoomObserver. A frame without one, or a handler without the interface,
// is a no-op.
func offerRoom(handler EventHandler, channelID, ts string, room json.RawMessage) {
	if !isJSONObject(room) {
		return
	}
	obs, ok := handler.(RoomObserver)
	if !ok {
		return
	}
	LogHuddleRoom(ts, room)
	obs.OnMessageRoom(channelID, ts, room)
}

// MessageFrameDrivesOnMessage reports whether a message frame with
// this subtype and ephemeral flags reaches EventHandler.OnMessage in
// dispatchWebSocketEvent: the plain and renderable subtypes when not
// ephemeral, and message_changed when neither the frame nor the
// embedded message is ephemeral. message_deleted and ephemerals do
// not. A system-notice subtype folds onto "" first, exactly as the
// message arm does. The message arm of dispatchWebSocketEvent below
// enumerates the same rules; consumers that must mirror the
// dispatcher's reach (the grid event gate's discovery hook) use this
// predicate so the two cannot drift silently - when a subtype is
// added here, it moves there too.
func MessageFrameDrivesOnMessage(subtype string, frameEphemeral, hasEmbedded, embeddedEphemeral bool) bool {
	if core.IsSystemNoticeSubtype(subtype) {
		subtype = ""
	}
	switch subtype {
	case "", "bot_message", "thread_broadcast", "file_share", "me_message":
		return !frameEphemeral
	case "message_changed":
		return hasEmbedded && !frameEphemeral && !embeddedEphemeral
	}
	return false
}

// dispatchWebSocketEvent parses a raw JSON WebSocket message and routes it
// to the appropriate EventHandler method.
func dispatchWebSocketEvent(data []byte, handler EventHandler) {
	var evt wsEvent
	if err := json.Unmarshal(data, &evt); err != nil {
		return
	}

	switch evt.Type {
	case "message":
		var msg wsMessageEvent
		if err := json.Unmarshal(data, &msg); err != nil {
			return
		}
		if debuglog.Enabled() {
			debuglog.WS("message raw fields: %s", topLevelFields(data))
		}
		// A system notice is delivered like an ordinary message, with its
		// subtype preserved; fold it onto "" for the switch below.
		kind := msg.SubType
		if core.IsSystemNoticeSubtype(kind) {
			kind = ""
		}
		switch kind {
		case "", "bot_message", "thread_broadcast", "file_share", "me_message":
			if msg.IsEphemeral {
				dispatchEphemeral(data, msg, handler)
				break
			}
			// thread_broadcast is a thread reply that the author also
			// posted to the main channel; render it like a regular
			// message but with the subtype preserved so the UI can
			// label it. file_share is a regular message that has one
			// or more files attached (Slack's V2 upload flow uses
			// this subtype). me_message is a /me line; the UI renders it
			// in italics. A system notice (see core.IsSystemNoticeSubtype) renders
			// as a muted line, keyed off subtype.
			debuglog.WS("message: channel=%s user=%s ts=%s subtype=%q thread_ts=%s files=%d",
				msg.Channel, msg.User, msg.TS, msg.SubType, msg.ThreadTS, len(msg.Files))
			offerRoom(handler, msg.Channel, msg.TS, msg.Room)
			handler.OnMessage(msg.Channel, msg.User, msg.TS, msg.Text, msg.ThreadTS, msg.SubType, false, false, msg.Files, msg.Blocks, msg.Attachments, msg.BotID, msg.Username)
		case "message_changed":
			if msg.Message == nil {
				break
			}
			if msg.IsEphemeral || msg.Message.IsEphemeral {
				// An app replacing its ephemeral (e.g. /giphy's Shuffle).
				// OnMessage would cache it; Part A has nowhere to apply
				// it, so it is dropped.
				debuglog.WS("message_changed: channel=%s ts=%s ephemeral=true decision=dropped",
					msg.Channel, msg.Message.TS)
				break
			}
			edited := msg.Message.Edited != nil
			debuglog.WS("message_changed: channel=%s user=%s ts=%s thread_ts=%s edited=%v",
				msg.Channel, msg.Message.User, msg.Message.TS, msg.Message.ThreadTS, edited)
			// An edited system notice (a huddle message is edited when the
			// huddle ends) keeps its subtype, or the cached row would turn
			// back into a chat bubble. Other edits keep reporting "".
			editSubtype := ""
			if core.IsSystemNoticeSubtype(msg.Message.SubType) {
				editSubtype = msg.Message.SubType
			}
			room := msg.Message.Room
			if !isJSONObject(room) {
				room = msg.Room
			}
			offerRoom(handler, msg.Channel, msg.Message.TS, room)
			handler.OnMessage(msg.Channel, msg.Message.User, msg.Message.TS, msg.Message.Text, msg.Message.ThreadTS, editSubtype, true, edited, msg.Message.Files, msg.Message.Blocks, msg.Message.Attachments, msg.Message.BotID, msg.Message.Username)
		case "message_deleted":
			debuglog.WS("message_deleted: channel=%s deleted_ts=%s", msg.Channel, msg.DeletedTS)
			handler.OnMessageDeleted(msg.Channel, msg.DeletedTS)
		}

	case "reaction_added":
		var evt wsReactionEvent
		if err := json.Unmarshal(data, &evt); err != nil {
			return
		}
		debuglog.WS("reaction_added: channel=%s ts=%s user=%s emoji=%q",
			evt.Item.Channel, evt.Item.TS, evt.User, evt.Reaction)
		handler.OnReactionAdded(evt.Item.Channel, evt.Item.TS, evt.User, evt.Reaction)

	case "reaction_removed":
		var evt wsReactionEvent
		if err := json.Unmarshal(data, &evt); err != nil {
			return
		}
		debuglog.WS("reaction_removed: channel=%s ts=%s user=%s emoji=%q",
			evt.Item.Channel, evt.Item.TS, evt.User, evt.Reaction)
		handler.OnReactionRemoved(evt.Item.Channel, evt.Item.TS, evt.User, evt.Reaction)

	case "presence_change":
		var evt wsPresenceEvent
		if err := json.Unmarshal(data, &evt); err != nil {
			return
		}
		if len(evt.Users) > 0 {
			for _, uid := range evt.Users {
				debuglog.WS("presence_change (batch): user=%s presence=%q", uid, evt.Presence)
				handler.OnPresenceChange(uid, evt.Presence)
			}
		} else if evt.User != "" {
			debuglog.WS("presence_change: user=%s presence=%q", evt.User, evt.Presence)
			handler.OnPresenceChange(evt.User, evt.Presence)
		}

	case "manual_presence_change":
		var evt wsManualPresenceEvent
		if err := json.Unmarshal(data, &evt); err != nil {
			return
		}
		handler.OnSelfPresenceChange(evt.Presence)

	case "view_opened":
		v, err := parseViewOpened(data)
		if err != nil {
			debuglog.WS("view_opened: parse failed: %v", err)
			return
		}
		debuglog.WS("view_opened: id=%q title=%q blocks=%d", v.ID, v.Title, len(v.Blocks.BlockSet))
		handler.OnViewOpened(*v)

	case "view_updated":
		var evt viewUpdatedEvent
		if err := json.Unmarshal(data, &evt); err != nil {
			return
		}
		var v *View
		if len(evt.View) > 0 && string(evt.View) != "null" {
			parsed, err := decodeView(evt.View)
			if err != nil {
				debuglog.WS("view_updated: parse failed: %v", err)
			} else {
				if parsed.ID == "" {
					parsed.ID = evt.ViewID
				}
				v = parsed
			}
		}
		viewID := evt.ViewID
		if viewID == "" && v != nil {
			viewID = v.ID
		}
		debuglog.WS("view_updated: id=%q inline=%v", viewID, v != nil)
		handler.OnViewUpdated(viewID, v)

	case "dnd_updated":
		var evt wsDNDUpdatedEvent
		if err := json.Unmarshal(data, &evt); err != nil {
			return
		}
		isDND, end := computeDNDState(evt.DNDStatus, time.Now().Unix())
		handler.OnDNDChange(isDND, end)

	case "dnd_updated_user":
		// About another user. Routing it into OnDNDChange would flip
		// slk's own DND segment, so one naming no user is dropped.
		var evt wsDNDUpdatedEvent
		if err := json.Unmarshal(data, &evt); err != nil || evt.User == "" {
			return
		}
		isDND, end := computeDNDState(evt.DNDStatus, time.Now().Unix())
		debuglog.WS("dnd_updated_user: user=%s dnd=%v end=%d", evt.User, isDND, end)
		handler.OnUserDNDChange(evt.User, isDND, end)

	case "user_change", "user_status_changed":
		var evt wsUserChangeEvent
		if err := json.Unmarshal(data, &evt); err != nil || evt.User.ID == "" {
			return
		}
		debuglog.WS("%s: user=%s huddle_state=%q", evt.Type, evt.User.ID, evt.User.Profile.HuddleState)
		handler.OnUserStatusChange(evt.User.ID, evt.User.Profile)

	case "user_invalidated", "dnd_invalidated":
		var evt wsUserInvalidatedEvent
		if err := json.Unmarshal(data, &evt); err != nil || evt.User.ID == "" {
			return
		}
		debuglog.WS("%s: user=%s", evt.Type, evt.User.ID)
		if evt.Type == "user_invalidated" {
			handler.OnUserInvalidated(evt.User.ID)
		} else {
			handler.OnDNDInvalidated(evt.User.ID)
		}

	case "channel_marked", "im_marked", "group_marked", "mpim_marked":
		var evt wsChannelMarkedEvent
		if err := json.Unmarshal(data, &evt); err != nil {
			return
		}
		debuglog.WS("%s: channel=%s ts=%s unread_count=%d mention_count=%d",
			evt.Type, evt.Channel, evt.TS, evt.UnreadCountDisplay, evt.MentionCount)
		handler.OnChannelMarked(evt.Channel, evt.TS, evt.UnreadCountDisplay, evt.MentionCount)

	case "mpim_open", "im_created", "im_open", "group_joined", "channel_joined":
		var evt wsConversationOpenedEvent
		if err := json.Unmarshal(data, &evt); err != nil {
			return
		}
		if evt.Channel.ID != "" {
			handler.OnConversationOpened(evt.Channel)
		}

	case "thread_marked":
		var evt wsThreadMarkedEvent
		if err := json.Unmarshal(data, &evt); err != nil {
			return
		}
		debuglog.WS("thread_marked: channel=%s thread_ts=%s last_read=%s active=%t",
			evt.Subscription.Channel, evt.Subscription.ThreadTS,
			evt.Subscription.LastRead, evt.Subscription.Active)
		// Active is forwarded as `subscribed`, a subscription signal
		// only. See OnThreadMarked's doc for why it must never reach a
		// read/unread decision.
		handler.OnThreadMarked(evt.Subscription.Channel, evt.Subscription.ThreadTS,
			evt.Subscription.LastRead, Subscribed(evt.Subscription.Active))

	case "thread_subscribed", "thread_unsubscribed":
		var evt wsThreadSubscribedEvent
		if err := json.Unmarshal(data, &evt); err != nil {
			return
		}
		// thread_unsubscribed events should be treated as active=false
		// regardless of what the server marks the inner flag as; the
		// outer event type is authoritative.
		active := evt.Subscription.Active
		if evt.Type == "thread_unsubscribed" {
			active = false
		}
		debuglog.WS("%s: channel=%s thread_ts=%s last_read=%s active=%v",
			evt.Type, evt.Subscription.Channel, evt.Subscription.ThreadTS, evt.Subscription.LastRead, active)
		handler.OnThreadSubscriptionChanged(
			evt.Subscription.Channel,
			evt.Subscription.ThreadTS,
			evt.Subscription.LastRead,
			active,
		)

	case "user_typing":
		var evt wsTypingEvent
		if err := json.Unmarshal(data, &evt); err != nil {
			return
		}
		debuglog.WS("user_typing: channel=%s user=%s", evt.Channel, evt.User)
		handler.OnUserTyping(evt.Channel, evt.User, evt.ThreadTS)

	case "ai_assistant_status":
		var evt wsAssistantStatusEvent
		if err := json.Unmarshal(data, &evt); err != nil {
			return
		}
		debuglog.WS("ai_assistant_status: channel=%s thread=%s bot=%s status=%q",
			evt.ChannelID, evt.ThreadTS, evt.BotUserID, evt.Status)
		handler.OnAssistantStatus(AssistantStatus(evt))

	case "member_joined_channel":
		var evt wsMemberChannelEvent
		if err := json.Unmarshal(data, &evt); err != nil {
			return
		}
		debuglog.WS("member_joined_channel: channel=%s user=%s", evt.Channel, evt.User)
		handler.OnMemberJoined(evt.Channel, evt.User)

	case "member_left_channel":
		var evt wsMemberChannelEvent
		if err := json.Unmarshal(data, &evt); err != nil {
			return
		}
		debuglog.WS("member_left_channel: channel=%s user=%s", evt.Channel, evt.User)
		handler.OnMemberLeft(evt.Channel, evt.User)

	case "channel_section_upserted":
		var raw wsChannelSectionUpserted
		if err := json.Unmarshal(data, &raw); err != nil {
			return
		}
		handler.OnChannelSectionUpserted(raw.toUpserted())

	case "channel_section_deleted":
		var raw wsChannelSectionDeleted
		if err := json.Unmarshal(data, &raw); err != nil {
			return
		}
		handler.OnChannelSectionDeleted(raw.ID)

	case "channel_sections_channels_upserted":
		var raw wsChannelSectionsChannelsDelta
		if err := json.Unmarshal(data, &raw); err != nil {
			return
		}
		handler.OnChannelSectionChannelsUpserted(raw.SectionID, raw.ChannelIDs)

	case "channel_sections_channels_removed":
		var raw wsChannelSectionsChannelsDelta
		if err := json.Unmarshal(data, &raw); err != nil {
			return
		}
		handler.OnChannelSectionChannelsRemoved(raw.SectionID, raw.ChannelIDs)

	case "pref_change":
		var evt wsPrefChangeEvent
		if err := json.Unmarshal(data, &evt); err != nil {
			return
		}
		handler.OnPrefChange(evt.Name, evt.stringValue())

	case "emoji_changed":
		var evt struct {
			Subtype string   `json:"subtype"`
			Name    string   `json:"name"`
			Names   []string `json:"names"`
			Value   string   `json:"value"`
		}
		if err := json.Unmarshal(data, &evt); err != nil {
			return
		}
		handler.OnEmojiChanged(evt.Subtype, evt.Name, evt.Names, evt.Value)

	case "star_added", "star_removed":
		// Slack echoes a star change to every client of the user,
		// including the one that made it (observed on a live grid: the
		// frame carries the user and item). Every item kind is
		// forwarded; the handler decides which ones it acts on.
		var evt struct {
			Type string `json:"type"`
			Item struct {
				Type    string `json:"type"`
				Channel string `json:"channel"`
			} `json:"item"`
		}
		if err := json.Unmarshal(data, &evt); err != nil {
			return
		}
		handler.OnStarChanged(StarChange{ItemType: evt.Item.Type, Channel: evt.Item.Channel}, evt.Type == "star_added")

	case "badge_counts_updated":
		// The server's own Activity-badge recalculation: Slack pushes
		// it whenever the unread-activity total changes (a new mention
		// arrives, an activity item is read elsewhere). activity_v2 is
		// the same per-category map client.counts returns, so the
		// summed total is directly comparable with the boot value.
		var evt struct {
			ActivityV2 map[string]int `json:"activity_v2"`
		}
		if err := json.Unmarshal(data, &evt); err != nil {
			return
		}
		handler.OnBadgeCountsUpdated(sumActivityV2(evt.ActivityV2))

	case "hello":
		debuglog.WS("hello: connected")
		handler.OnConnect()

	case "reconnect_url":
		// Could store for reconnection; ignoring for now

	default:
		// Ignore other event types. When debug logging is on, dump them
		// to the [ws] category so we can reverse-engineer undocumented
		// events (e.g. sidebar-section updates).
		if debuglog.Enabled() {
			payload := data
			if len(payload) > 4096 {
				payload = payload[:4096]
			}
			debuglog.WS("unknown event type=%q raw=%s", evt.Type, string(payload))
		}
	}
}

// DNDStateFromStatus is computeDNDState for a dnd.info or dnd.teamInfo
// result, which slack-go decodes into its own type.
func DNDStateFromStatus(st slack.DNDStatus, now int64) (bool, int64) {
	return computeDNDState(wsDNDStatusInner{
		Enabled:        st.Enabled,
		SnoozeEnabled:  st.SnoozeEnabled,
		SnoozeEndTime:  int64(st.SnoozeEndTime),
		NextDNDStartTS: int64(st.NextStartTimestamp),
		NextDNDEndTS:   int64(st.NextEndTimestamp),
	}, now)
}

// computeDNDState evaluates whether the user is currently in DND from
// Slack's dnd_status payload, and returns the relevant end timestamp.
//
// Slack reports dnd_enabled=true whenever a notification schedule is
// configured for the user, regardless of whether the current time is
// inside the next scheduled window. The actual "currently in DND" state
// is therefore derived from:
//
//   - manual snooze: SnoozeEnabled && SnoozeEndTime > now
//   - active scheduled window: Enabled && NextDNDStartTS <= now < NextDNDEndTS
//
// When neither holds, the user is between sessions (or has no DND set)
// and computeDNDState returns (false, 0).
//
// `now` is supplied as a parameter to keep the function pure for tests.
func computeDNDState(s wsDNDStatusInner, now int64) (bool, int64) {
	if s.SnoozeEnabled && s.SnoozeEndTime > now {
		return true, s.SnoozeEndTime
	}
	if s.Enabled && s.NextDNDStartTS > 0 && s.NextDNDStartTS <= now && now < s.NextDNDEndTS {
		return true, s.NextDNDEndTS
	}
	return false, 0
}
