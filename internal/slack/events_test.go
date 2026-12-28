package slackclient

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/slack-go/slack"
)

type dndChangeRecord struct {
	enabled bool
	endUnix int64
}

type typingEventRecord struct {
	channelID string
	userID    string
	threadTS  string
}

type mockEventHandler struct {
	messages            []string
	ephemerals          []EphemeralMessage
	subtypes            []string
	changed             []bool
	edited              []bool
	deletedMessages     []string
	reactions           []string
	presenceChanges     []string
	typingEvents        []typingEventRecord
	assistantStatuses   []AssistantStatus
	selfPresenceChanges []string
	dndChanges          []dndChangeRecord
	badgeCounts         []int
	lastBlocks          slack.Blocks
	lastAttachments     []slack.Attachment
	lastUserID          string
	lastBotID           string
	lastUsername        string

	channelMarks     []channelMarkRecord
	threadMarks      []threadMarkRecord
	threadSubChanges []threadSubChangeRecord

	lastConversationOpenedID string
	lastConversationOpenedCh slack.Channel

	sectionUpserted               *ChannelSectionUpserted
	sectionDeletedID              string
	sectionChannelsAddedSection   string
	sectionChannelsAdded          []string
	sectionChannelsRemovedSection string
	sectionChannelsRemoved        []string

	prefChanges []prefChangeRecord

	emojiChanges []emojiChangeRecord
	starChanges  []starChangeRecord

	memberJoined []memberEventRecord
	memberLeft   []memberEventRecord

	userStatusChanges []userStatusRecord
	userInvalidated   []string
	dndInvalidated    []string
	userDNDChanges    []userDNDRecord
	viewsOpened       []string
	viewsUpdated      []string
	viewUpdatedNil    []bool
}

type userStatusRecord struct {
	userID string
	status UserStatus
}

type userDNDRecord struct {
	userID  string
	enabled bool
	endUnix int64
}

type emojiChangeRecord struct {
	subtype, name string
	names         []string
	value         string
}

type starChangeRecord struct {
	change  StarChange
	starred bool
}

type prefChangeRecord struct {
	name, value string
}

type memberEventRecord struct {
	channelID string
	userID    string
}

type channelMarkRecord struct {
	channelID    string
	ts           string
	unreadCount  int
	mentionCount int
}

type threadMarkRecord struct {
	channelID, threadTS, lastRead string
	subscribed                    bool
}

type threadSubChangeRecord struct {
	channelID, threadTS, lastRead string
	active                        bool
}

func (m *mockEventHandler) OnMessage(channelID, userID, ts, text, threadTS, subtype string, changed, edited bool, files []slack.File, blocks slack.Blocks, attachments []slack.Attachment, botID, username string) {
	m.messages = append(m.messages, text)
	m.changed = append(m.changed, changed)
	m.edited = append(m.edited, edited)
	m.subtypes = append(m.subtypes, subtype)
	m.lastBlocks = blocks
	m.lastAttachments = attachments
	m.lastUserID = userID
	m.lastBotID = botID
	m.lastUsername = username
}

func (m *mockEventHandler) OnEphemeralMessage(msg EphemeralMessage) {
	m.ephemerals = append(m.ephemerals, msg)
}

func (m *mockEventHandler) OnViewOpened(v View) {
	m.viewsOpened = append(m.viewsOpened, v.Title)
}

func (m *mockEventHandler) OnViewUpdated(viewID string, v *View) {
	m.viewsUpdated = append(m.viewsUpdated, viewID)
	m.viewUpdatedNil = append(m.viewUpdatedNil, v == nil)
}

func (m *mockEventHandler) OnMessageDeleted(channelID, ts string) {
	m.deletedMessages = append(m.deletedMessages, ts)
}

func (m *mockEventHandler) OnReactionAdded(channelID, ts, userID, emoji string) {
	m.reactions = append(m.reactions, emoji)
}

func (m *mockEventHandler) OnReactionRemoved(channelID, ts, userID, emoji string) {}
func (m *mockEventHandler) OnPresenceChange(userID, presence string) {
	m.presenceChanges = append(m.presenceChanges, userID+":"+presence)
}
func (m *mockEventHandler) OnUserTyping(channelID, userID, threadTS string) {
	m.typingEvents = append(m.typingEvents, typingEventRecord{channelID: channelID, userID: userID, threadTS: threadTS})
}
func (m *mockEventHandler) OnAssistantStatus(s AssistantStatus) {
	m.assistantStatuses = append(m.assistantStatuses, s)
}
func (m *mockEventHandler) OnConnect()    {}
func (m *mockEventHandler) OnDisconnect() {}
func (m *mockEventHandler) OnSelfPresenceChange(presence string) {
	m.selfPresenceChanges = append(m.selfPresenceChanges, presence)
}
func (m *mockEventHandler) OnDNDChange(enabled bool, endUnix int64) {
	m.dndChanges = append(m.dndChanges, dndChangeRecord{enabled, endUnix})
}
func (m *mockEventHandler) OnBadgeCountsUpdated(activityTotal int) {
	m.badgeCounts = append(m.badgeCounts, activityTotal)
}

func (m *mockEventHandler) OnChannelMarked(channelID, ts string, unreadCount, mentionCount int) {
	m.channelMarks = append(m.channelMarks, channelMarkRecord{channelID, ts, unreadCount, mentionCount})
}

func (m *mockEventHandler) OnThreadMarked(channelID, threadTS, lastRead string, subscribed Subscribed) {
	m.threadMarks = append(m.threadMarks, threadMarkRecord{channelID, threadTS, lastRead, bool(subscribed)})
}

func (m *mockEventHandler) OnThreadSubscriptionChanged(channelID, threadTS, lastRead string, active bool) {
	m.threadSubChanges = append(m.threadSubChanges, threadSubChangeRecord{channelID, threadTS, lastRead, active})
}

func (m *mockEventHandler) OnConversationOpened(ch slack.Channel) {
	m.lastConversationOpenedID = ch.ID
	m.lastConversationOpenedCh = ch
}

func (m *mockEventHandler) OnChannelSectionUpserted(ev ChannelSectionUpserted) {
	m.sectionUpserted = &ev
}
func (m *mockEventHandler) OnChannelSectionDeleted(sectionID string) {
	m.sectionDeletedID = sectionID
}
func (m *mockEventHandler) OnChannelSectionChannelsUpserted(sectionID string, channelIDs []string) {
	m.sectionChannelsAddedSection = sectionID
	m.sectionChannelsAdded = channelIDs
}
func (m *mockEventHandler) OnChannelSectionChannelsRemoved(sectionID string, channelIDs []string) {
	m.sectionChannelsRemovedSection = sectionID
	m.sectionChannelsRemoved = channelIDs
}
func (m *mockEventHandler) OnPrefChange(name, value string) {
	m.prefChanges = append(m.prefChanges, prefChangeRecord{name, value})
}

func (m *mockEventHandler) OnEmojiChanged(subtype, name string, names []string, value string) {
	m.emojiChanges = append(m.emojiChanges, emojiChangeRecord{subtype, name, names, value})
}

func (m *mockEventHandler) OnStarChanged(change StarChange, starred bool) {
	m.starChanges = append(m.starChanges, starChangeRecord{change, starred})
}

func (m *mockEventHandler) OnMemberJoined(channelID, userID string) {
	m.memberJoined = append(m.memberJoined, memberEventRecord{channelID, userID})
}
func (m *mockEventHandler) OnMemberLeft(channelID, userID string) {
	m.memberLeft = append(m.memberLeft, memberEventRecord{channelID, userID})
}
func (m *mockEventHandler) OnUserStatusChange(userID string, st UserStatus) {
	m.userStatusChanges = append(m.userStatusChanges, userStatusRecord{userID, st})
}
func (m *mockEventHandler) OnUserInvalidated(userID string) {
	m.userInvalidated = append(m.userInvalidated, userID)
}
func (m *mockEventHandler) OnDNDInvalidated(userID string) {
	m.dndInvalidated = append(m.dndInvalidated, userID)
}
func (m *mockEventHandler) OnUserDNDChange(userID string, enabled bool, endUnix int64) {
	m.userDNDChanges = append(m.userDNDChanges, userDNDRecord{userID, enabled, endUnix})
}

func TestEventHandlerInterface(t *testing.T) {
	handler := &mockEventHandler{}
	var _ EventHandler = handler

	handler.OnMessage("C1", "U1", "123.456", "hello", "", "", false, false, nil, slack.Blocks{}, nil, "", "")
	if len(handler.messages) != 1 || handler.messages[0] != "hello" {
		t.Error("expected message to be recorded")
	}
}

func TestDispatchWebSocketMessageEvent(t *testing.T) {
	handler := &mockEventHandler{}

	data := []byte(`{"type":"message","channel":"C1","user":"U1","text":"hello world","ts":"123.456"}`)
	dispatchWebSocketEvent(data, handler)

	if len(handler.messages) != 1 {
		t.Fatalf("expected 1 message, got %d", len(handler.messages))
	}
	if handler.messages[0] != "hello world" {
		t.Errorf("expected 'hello world', got %q", handler.messages[0])
	}
}

func TestDispatchWebSocketBotMessageEvent(t *testing.T) {
	handler := &mockEventHandler{}

	data := []byte(`{"type":"message","subtype":"bot_message","channel":"C1","text":"bot says hi","ts":"123.456","bot_id":"B123","username":"Deploybot"}`)
	dispatchWebSocketEvent(data, handler)

	if len(handler.messages) != 1 {
		t.Fatalf("expected 1 message, got %d", len(handler.messages))
	}
	if handler.messages[0] != "bot says hi" {
		t.Errorf("expected 'bot says hi', got %q", handler.messages[0])
	}
	// bot_message has no user; the bot_id + username must flow through so
	// the handler can key identity/avatar on the bot.
	if handler.lastUserID != "" {
		t.Errorf("expected empty userID on bot_message, got %q", handler.lastUserID)
	}
	if handler.lastBotID != "B123" {
		t.Errorf("expected bot_id B123, got %q", handler.lastBotID)
	}
	if handler.lastUsername != "Deploybot" {
		t.Errorf("expected username Deploybot, got %q", handler.lastUsername)
	}
}

func TestDispatchWebSocketReactionAddedEvent(t *testing.T) {
	handler := &mockEventHandler{}

	data := []byte(`{"type":"reaction_added","user":"U1","reaction":"thumbsup","item":{"channel":"C1","ts":"123.456"}}`)
	dispatchWebSocketEvent(data, handler)

	if len(handler.reactions) != 1 {
		t.Fatalf("expected 1 reaction, got %d", len(handler.reactions))
	}
	if handler.reactions[0] != "thumbsup" {
		t.Errorf("expected 'thumbsup', got %q", handler.reactions[0])
	}
}

func TestDispatchWebSocketPresenceChangeEvent(t *testing.T) {
	handler := &mockEventHandler{}

	data := []byte(`{"type":"presence_change","user":"U1","presence":"active"}`)
	dispatchWebSocketEvent(data, handler)

	if len(handler.presenceChanges) != 1 {
		t.Fatalf("expected 1 presence change, got %d", len(handler.presenceChanges))
	}
	if handler.presenceChanges[0] != "U1:active" {
		t.Errorf("expected 'U1:active', got %q", handler.presenceChanges[0])
	}
}

func TestDispatchWebSocketPresenceChangeBatch(t *testing.T) {
	handler := &mockEventHandler{}

	// batch_presence_aware connections deliver a "users" array sharing one
	// presence value instead of a single "user" — each must be dispatched.
	data := []byte(`{"type":"presence_change","users":["U1","U2","U3"],"presence":"away"}`)
	dispatchWebSocketEvent(data, handler)

	want := []string{"U1:away", "U2:away", "U3:away"}
	if len(handler.presenceChanges) != len(want) {
		t.Fatalf("expected %d presence changes, got %d (%v)", len(want), len(handler.presenceChanges), handler.presenceChanges)
	}
	for i, w := range want {
		if handler.presenceChanges[i] != w {
			t.Errorf("presenceChanges[%d] = %q, want %q", i, handler.presenceChanges[i], w)
		}
	}
}

func TestDispatchWebSocketMessageDeletedEvent(t *testing.T) {
	handler := &mockEventHandler{}

	data := []byte(`{"type":"message","subtype":"message_deleted","channel":"C1","deleted_ts":"123.456"}`)
	dispatchWebSocketEvent(data, handler)

	if len(handler.deletedMessages) != 1 {
		t.Fatalf("expected 1 deleted message, got %d", len(handler.deletedMessages))
	}
	if handler.deletedMessages[0] != "123.456" {
		t.Errorf("expected '123.456', got %q", handler.deletedMessages[0])
	}
}

func TestDispatchWebSocketMessageChangedEvent(t *testing.T) {
	handler := &mockEventHandler{}

	data := []byte(`{"type":"message","subtype":"message_changed","channel":"C1","message":{"user":"U1","text":"edited text","ts":"123.456"},"previous_message":{"text":"original"}}`)
	dispatchWebSocketEvent(data, handler)

	if len(handler.messages) != 1 {
		t.Fatalf("expected 1 message, got %d", len(handler.messages))
	}
	if handler.messages[0] != "edited text" {
		t.Errorf("expected 'edited text', got %q", handler.messages[0])
	}
	// No `edited` object: Slack sends this for an unfurl or a removed
	// preview. It is a change, but nobody edited the text.
	if !handler.changed[0] || handler.edited[0] {
		t.Errorf("changed=%v edited=%v, want changed only", handler.changed[0], handler.edited[0])
	}
}

func TestDispatchWebSocketMessageChangedWithEditedObject(t *testing.T) {
	handler := &mockEventHandler{}

	data := []byte(`{"type":"message","subtype":"message_changed","channel":"C1","message":{"user":"U1","text":"edited text","ts":"123.456","edited":{"user":"U1","ts":"124.000"}}}`)
	dispatchWebSocketEvent(data, handler)

	if len(handler.changed) != 1 || !handler.changed[0] || !handler.edited[0] {
		t.Errorf("changed=%v edited=%v, want both true", handler.changed, handler.edited)
	}
}

func TestDispatchWebSocketPlainMessageIsNeitherChangedNorEdited(t *testing.T) {
	handler := &mockEventHandler{}

	dispatchWebSocketEvent([]byte(`{"type":"message","channel":"C1","user":"U1","text":"hi","ts":"123.456"}`), handler)

	if len(handler.changed) != 1 || handler.changed[0] || handler.edited[0] {
		t.Errorf("changed=%v edited=%v, want both false", handler.changed, handler.edited)
	}
}

// TestDispatchWebSocketThreadBroadcastEvent asserts that a
// thread_broadcast subtype is forwarded as a regular OnMessage call
// with the subtype preserved so the UI can render the
// "replied to a thread" label.
func TestDispatchWebSocketThreadBroadcastEvent(t *testing.T) {
	handler := &mockEventHandler{}

	data := []byte(`{"type":"message","subtype":"thread_broadcast","channel":"C1","user":"U1","text":"broadcast","ts":"200.0","thread_ts":"100.0"}`)
	dispatchWebSocketEvent(data, handler)

	if len(handler.messages) != 1 {
		t.Fatalf("expected 1 message, got %d", len(handler.messages))
	}
	if handler.messages[0] != "broadcast" {
		t.Errorf("expected 'broadcast', got %q", handler.messages[0])
	}
	if handler.subtypes[0] != "thread_broadcast" {
		t.Errorf("expected subtype 'thread_broadcast', got %q", handler.subtypes[0])
	}
}

// channel_join/channel_leave (public channels) and group_join/
// group_leave (private channels/mpims) must forward like any other
// message, not get dropped by the subtype switch.
func TestDispatchWebSocketChannelJoinLeaveEvents(t *testing.T) {
	for _, subtype := range []string{"channel_join", "channel_leave", "group_join", "group_leave"} {
		handler := &mockEventHandler{}

		data := []byte(`{"type":"message","subtype":"` + subtype + `","channel":"C1","user":"U1","text":"<@U1> has joined the channel","ts":"200.0"}`)
		dispatchWebSocketEvent(data, handler)

		if len(handler.messages) != 1 {
			t.Fatalf("subtype %q: expected 1 message, got %d", subtype, len(handler.messages))
		}
		if handler.subtypes[0] != subtype {
			t.Errorf("subtype %q: expected subtype preserved, got %q", subtype, handler.subtypes[0])
		}
	}
}

// A huddle starting and a canvas update arrive as top-level messages from
// the system bot with empty text; they must reach OnMessage with the
// subtype, and a message_changed edit of one must keep it.
func TestDispatchWebSocketHuddleAndCanvasEvents(t *testing.T) {
	for _, subtype := range []string{"huddle_thread", "tabbed_canvas_updated"} {
		handler := &mockEventHandler{}
		data := []byte(`{"type":"message","subtype":"` + subtype + `","channel":"C000","user":"USLACKBOT","text":"","ts":"200.0"}`)
		dispatchWebSocketEvent(data, handler)
		if len(handler.messages) != 1 || handler.subtypes[0] != subtype {
			t.Fatalf("subtype %q: messages=%d subtypes=%v, want one delivery with the subtype", subtype, len(handler.messages), handler.subtypes)
		}

		handler = &mockEventHandler{}
		data = []byte(`{"type":"message","subtype":"message_changed","channel":"C000","message":{"subtype":"` + subtype + `","user":"USLACKBOT","text":"","ts":"200.0"}}`)
		dispatchWebSocketEvent(data, handler)
		if len(handler.messages) != 1 || handler.subtypes[0] != subtype {
			t.Errorf("subtype %q edit: subtypes=%v, want the subtype kept", subtype, handler.subtypes)
		}
	}

	// An ordinary edit still reports no subtype.
	handler := &mockEventHandler{}
	dispatchWebSocketEvent([]byte(`{"type":"message","subtype":"message_changed","channel":"C000","message":{"subtype":"thread_broadcast","user":"U000","text":"x","ts":"1.0"}}`), handler)
	if len(handler.subtypes) != 1 || handler.subtypes[0] != "" {
		t.Errorf("ordinary edit subtypes = %v, want [\"\"]", handler.subtypes)
	}
}

func TestDispatchWebSocketUserTypingEvent(t *testing.T) {
	handler := &mockEventHandler{}
	dispatchWebSocketEvent([]byte(`{"type":"user_typing","channel":"C1","user":"U1","thread_ts":"1791541429.559220"}`), handler)
	dispatchWebSocketEvent([]byte(`{"type":"user_typing","channel":"C1","user":"U1"}`), handler)

	want := []typingEventRecord{
		{channelID: "C1", userID: "U1", threadTS: "1791541429.559220"},
		{channelID: "C1", userID: "U1"},
	}
	if !slices.Equal(handler.typingEvents, want) {
		t.Errorf("typing events = %#v, want %#v", handler.typingEvents, want)
	}
}

// The two frames a bot's "working" indicator produced on a real
// workspace (2026-10-13 capture): Atlas set "Thinking..." on the thread
// under the user's mention, then cleared it with an empty status just
// before posting its reply.
func TestDispatchWebSocketAIAssistantStatusEvent(t *testing.T) {
	handler := &mockEventHandler{}

	set := []byte(`{"type":"ai_assistant_status","channel_id":"C0B1PMJJULE","status":"Thinking...","bot_user_id":"U0AQYKDUF5G","thread_ts":"1791884373.622309","status_type":"banner","event_ts":"1791884374.000700","ts":"1791884374.000700"}`)
	clear := []byte(`{"type":"ai_assistant_status","channel_id":"C0B1PMJJULE","status":"","bot_user_id":"U0AQYKDUF5G","thread_ts":"1791884373.622309","status_type":"banner","event_ts":"1791884378.000800","ts":"1791884378.000800"}`)
	dispatchWebSocketEvent(set, handler)
	dispatchWebSocketEvent(clear, handler)

	want := []AssistantStatus{
		{ChannelID: "C0B1PMJJULE", ThreadTS: "1791884373.622309", BotUserID: "U0AQYKDUF5G", Status: "Thinking..."},
		{ChannelID: "C0B1PMJJULE", ThreadTS: "1791884373.622309", BotUserID: "U0AQYKDUF5G", Status: ""},
	}
	if len(handler.assistantStatuses) != len(want) {
		t.Fatalf("got %d assistant statuses, want %d: %+v", len(handler.assistantStatuses), len(want), handler.assistantStatuses)
	}
	for i := range want {
		if handler.assistantStatuses[i] != want[i] {
			t.Errorf("status %d = %+v, want %+v", i, handler.assistantStatuses[i], want[i])
		}
	}
}

func TestDispatchWebSocketManualPresenceChangeEvent(t *testing.T) {
	handler := &mockEventHandler{}
	data := []byte(`{"type":"manual_presence_change","presence":"away"}`)
	dispatchWebSocketEvent(data, handler)
	if len(handler.selfPresenceChanges) != 1 {
		t.Fatalf("expected 1 self presence change, got %d", len(handler.selfPresenceChanges))
	}
	if handler.selfPresenceChanges[0] != "away" {
		t.Errorf("expected 'away', got %q", handler.selfPresenceChanges[0])
	}
}

func TestDispatchWebSocketBadgeCountsUpdatedEvent(t *testing.T) {
	handler := &mockEventHandler{}
	data := []byte(`{"type":"badge_counts_updated","activity_v2":{"at_user":2,"at_channel":4,"thread_v2":1},"event_ts":"1792759813.009500"}`)
	dispatchWebSocketEvent(data, handler)
	if len(handler.badgeCounts) != 1 {
		t.Fatalf("expected 1 badge count update, got %d", len(handler.badgeCounts))
	}
	if handler.badgeCounts[0] != 7 {
		t.Errorf("expected summed activity total 7, got %d", handler.badgeCounts[0])
	}
}

func TestSumActivityV2Map(t *testing.T) {
	if got := sumActivityV2(nil); got != 0 {
		t.Errorf("sumActivityV2(nil) = %d, want 0", got)
	}
	if got := sumActivityV2(map[string]int{}); got != 0 {
		t.Errorf("sumActivityV2(empty) = %d, want 0", got)
	}
	// The live capture's shape: several categories, some zero. Every
	// value sums as-is rather than being clamped - the map is Slack's
	// own accounting.
	if got := sumActivityV2(map[string]int{"at_channel": 44, "bot_dm_bundle": 4, "at_user": 2, "thread_v2": 2, "channel": 1, "saved_reminder": 0}); got != 53 {
		t.Errorf("sumActivityV2 = %d, want 53", got)
	}
}

func TestDispatchWebSocketDNDUpdatedEvent_ActiveSnooze(t *testing.T) {
	// Snooze is currently active (end is 1h in the future). User is in DND.
	end := time.Now().Add(time.Hour).Unix()
	handler := &mockEventHandler{}
	data := []byte(fmt.Sprintf(
		`{"type":"dnd_updated","dnd_status":{"dnd_enabled":true,"snooze_enabled":true,"snooze_endtime":%d,"next_dnd_start_ts":0,"next_dnd_end_ts":0}}`,
		end))
	dispatchWebSocketEvent(data, handler)
	if len(handler.dndChanges) != 1 {
		t.Fatalf("expected 1 dnd change, got %d", len(handler.dndChanges))
	}
	got := handler.dndChanges[0]
	if !got.enabled {
		t.Error("expected enabled=true (snooze active)")
	}
	if got.endUnix != end {
		t.Errorf("expected endUnix=%d (snooze_endtime), got %d", end, got.endUnix)
	}
}

func TestDispatchWebSocketDNDUpdatedEvent_NoDNDActive(t *testing.T) {
	// Neither snooze nor schedule active.
	handler := &mockEventHandler{}
	data := []byte(`{"type":"dnd_updated","dnd_status":{"dnd_enabled":false,"snooze_enabled":false,"next_dnd_start_ts":0,"next_dnd_end_ts":0}}`)
	dispatchWebSocketEvent(data, handler)
	if len(handler.dndChanges) != 1 {
		t.Fatalf("expected 1 dnd change, got %d", len(handler.dndChanges))
	}
	got := handler.dndChanges[0]
	if got.enabled {
		t.Error("expected enabled=false")
	}
	if got.endUnix != 0 {
		t.Errorf("expected endUnix=0, got %d", got.endUnix)
	}
}

// dnd_updated_user is about another user. It must reach OnUserDNDChange
// and never OnDNDChange, which would flip slk's own DND segment.
func TestDispatchWebSocketDNDUpdatedUserEvent_RoutesToPeerNotSelf(t *testing.T) {
	end := time.Now().Add(time.Hour).Unix()
	handler := &mockEventHandler{}
	data := []byte(fmt.Sprintf(
		`{"type":"dnd_updated_user","user":"U2","dnd_status":{"dnd_enabled":true,"snooze_enabled":true,"snooze_endtime":%d,"next_dnd_start_ts":0,"next_dnd_end_ts":0}}`,
		end))
	dispatchWebSocketEvent(data, handler)
	if len(handler.dndChanges) != 0 {
		t.Errorf("dnd_updated_user reached OnDNDChange %d times; it is about another user", len(handler.dndChanges))
	}
	if len(handler.userDNDChanges) != 1 {
		t.Fatalf("expected 1 peer dnd change, got %d", len(handler.userDNDChanges))
	}
	if got := handler.userDNDChanges[0]; got.userID != "U2" || !got.enabled || got.endUnix != end {
		t.Errorf("peer dnd change = %+v; want U2 enabled until %d", got, end)
	}
}

func TestDispatchWebSocketDNDUpdatedUserEvent_WithoutUserIsDropped(t *testing.T) {
	handler := &mockEventHandler{}
	dispatchWebSocketEvent([]byte(`{"type":"dnd_updated_user","dnd_status":{"dnd_enabled":false}}`), handler)
	if len(handler.dndChanges) != 0 || len(handler.userDNDChanges) != 0 {
		t.Errorf("a dnd_updated_user naming no user must be dropped; got self=%d peer=%d", len(handler.dndChanges), len(handler.userDNDChanges))
	}
}

func TestDispatchWebSocketUserChangeEvent_DeliversStatus(t *testing.T) {
	for _, typ := range []string{"user_change", "user_status_changed"} {
		handler := &mockEventHandler{}
		data := []byte(`{"type":"` + typ + `","user":{"id":"U1","name":"alice","updated":1700000000,"profile":{"display_name":"Alice","status_emoji":":calendar:","status_text":"In a meeting","status_expiration":1700003600,"huddle_state":"in_a_huddle","huddle_state_expiration_ts":1700000900}},"cache_ts":1,"event_ts":"1.0"}`)
		dispatchWebSocketEvent(data, handler)
		if len(handler.userStatusChanges) != 1 {
			t.Fatalf("%s: expected 1 status change, got %d", typ, len(handler.userStatusChanges))
		}
		want := userStatusRecord{"U1", UserStatus{
			Emoji: ":calendar:", Text: "In a meeting", Expiration: 1700003600,
			HuddleState: "in_a_huddle", HuddleExpiration: 1700000900,
		}}
		if got := handler.userStatusChanges[0]; got != want {
			t.Errorf("%s: got %+v, want %+v", typ, got, want)
		}
	}
}

// user_invalidated and dnd_invalidated carry only the user's ID, so the
// handler receives the ID and nothing that could pass for new state.
func TestDispatchWebSocketInvalidationEvents(t *testing.T) {
	handler := &mockEventHandler{}
	dispatchWebSocketEvent([]byte(`{"type":"user_invalidated","user":{"id":"U1"},"event_ts":"1.0"}`), handler)
	dispatchWebSocketEvent([]byte(`{"type":"dnd_invalidated","user":{"id":"U2"},"event_ts":"2.0"}`), handler)
	dispatchWebSocketEvent([]byte(`{"type":"user_invalidated","user":{},"event_ts":"3.0"}`), handler)
	if len(handler.userInvalidated) != 1 || handler.userInvalidated[0] != "U1" {
		t.Errorf("userInvalidated = %v; want [U1]", handler.userInvalidated)
	}
	if len(handler.dndInvalidated) != 1 || handler.dndInvalidated[0] != "U2" {
		t.Errorf("dndInvalidated = %v; want [U2]", handler.dndInvalidated)
	}
	if len(handler.userStatusChanges) != 0 || len(handler.dndChanges) != 0 || len(handler.userDNDChanges) != 0 {
		t.Error("invalidation events carry no state and must not be delivered as a change")
	}
}

func TestDNDStateFromStatus_MatchesComputeDNDState(t *testing.T) {
	now := time.Now().Unix()
	var snoozed slack.DNDStatus
	snoozed.SnoozeEnabled = true
	snoozed.SnoozeEndTime = int(now + 600)
	if on, end := DNDStateFromStatus(snoozed, now); !on || end != now+600 {
		t.Errorf("snoozed: got (%v, %d); want (true, %d)", on, end, now+600)
	}
	scheduled := slack.DNDStatus{Enabled: true, NextStartTimestamp: int(now + 3600), NextEndTimestamp: int(now + 7200)}
	if on, end := DNDStateFromStatus(scheduled, now); on || end != 0 {
		t.Errorf("schedule configured but not in window: got (%v, %d); want (false, 0)", on, end)
	}
}

func TestDispatchWebSocketDNDUpdatedEvent_InScheduledWindow(t *testing.T) {
	// User is currently inside the scheduled DND window.
	now := time.Now().Unix()
	start := now - 600 // 10 min ago
	end := now + 3600  // 1h from now
	handler := &mockEventHandler{}
	data := []byte(fmt.Sprintf(
		`{"type":"dnd_updated","dnd_status":{"dnd_enabled":true,"snooze_enabled":false,"snooze_endtime":0,"next_dnd_start_ts":%d,"next_dnd_end_ts":%d}}`,
		start, end))
	dispatchWebSocketEvent(data, handler)
	got := handler.dndChanges[0]
	if !got.enabled {
		t.Error("expected enabled=true (inside scheduled window)")
	}
	if got.endUnix != end {
		t.Errorf("expected endUnix=%d (next_dnd_end_ts), got %d", end, got.endUnix)
	}
}

func TestDispatchWebSocketDNDUpdatedEvent_BetweenSchedules(t *testing.T) {
	// User has a DND schedule configured, but the current time is BEFORE
	// the next scheduled window starts. dnd_enabled=true is just "schedule
	// exists" — must NOT be interpreted as "currently in DND".
	now := time.Now().Unix()
	start := now + 3600 // 1h from now
	end := now + 7200   // 2h from now
	handler := &mockEventHandler{}
	data := []byte(fmt.Sprintf(
		`{"type":"dnd_updated","dnd_status":{"dnd_enabled":true,"snooze_enabled":false,"snooze_endtime":0,"next_dnd_start_ts":%d,"next_dnd_end_ts":%d}}`,
		start, end))
	dispatchWebSocketEvent(data, handler)
	got := handler.dndChanges[0]
	if got.enabled {
		t.Errorf("expected enabled=false (between scheduled windows), got enabled=true endUnix=%d", got.endUnix)
	}
	if got.endUnix != 0 {
		t.Errorf("expected endUnix=0 when not in DND, got %d", got.endUnix)
	}
}

func TestDispatchMessageForwardsBlocks(t *testing.T) {
	handler := &mockEventHandler{}
	payload := []byte(`{
		"type": "message",
		"channel": "C1",
		"user": "U1",
		"ts": "1700000000.000000",
		"text": "hi",
		"blocks": [
			{ "type": "section", "text": {"type": "mrkdwn", "text": "*hello*"} }
		],
		"attachments": [
			{ "color": "good", "title": "T" }
		]
	}`)
	dispatchWebSocketEvent(payload, handler)

	if len(handler.lastBlocks.BlockSet) != 1 {
		t.Errorf("expected 1 block forwarded; got %d", len(handler.lastBlocks.BlockSet))
	}
	if len(handler.lastAttachments) != 1 {
		t.Errorf("expected 1 attachment forwarded; got %d", len(handler.lastAttachments))
	}
	if handler.lastAttachments[0].Color != "good" {
		t.Errorf("attachment Color = %q, want \"good\"", handler.lastAttachments[0].Color)
	}
}

func TestDispatchWebSocketDNDUpdatedEvent_ExpiredSnooze(t *testing.T) {
	// snooze_enabled=true but snooze_endtime is in the past — Slack hasn't
	// updated yet. Must NOT be reported as in DND.
	end := time.Now().Add(-time.Hour).Unix()
	handler := &mockEventHandler{}
	data := []byte(fmt.Sprintf(
		`{"type":"dnd_updated","dnd_status":{"dnd_enabled":true,"snooze_enabled":true,"snooze_endtime":%d,"next_dnd_start_ts":0,"next_dnd_end_ts":0}}`,
		end))
	dispatchWebSocketEvent(data, handler)
	got := handler.dndChanges[0]
	if got.enabled {
		t.Errorf("expected enabled=false (expired snooze), got enabled=true endUnix=%d", got.endUnix)
	}
}

func TestDispatch_ChannelMarked_CallsHandler(t *testing.T) {
	handler := &mockEventHandler{}
	data := []byte(`{"type":"channel_marked","channel":"C123","ts":"1700000000.000100","unread_count_display":3}`)
	dispatchWebSocketEvent(data, handler)

	if len(handler.channelMarks) != 1 {
		t.Fatalf("expected 1 channelMark, got %d", len(handler.channelMarks))
	}
	got := handler.channelMarks[0]
	if got.channelID != "C123" || got.ts != "1700000000.000100" || got.unreadCount != 3 {
		t.Errorf("unexpected: %+v", got)
	}
}

func TestDispatch_IMMarked_CallsHandler(t *testing.T) {
	handler := &mockEventHandler{}
	data := []byte(`{"type":"im_marked","channel":"D1","ts":"1.0","unread_count_display":1}`)
	dispatchWebSocketEvent(data, handler)

	if len(handler.channelMarks) != 1 {
		t.Fatalf("expected 1 channelMark, got %d", len(handler.channelMarks))
	}
	if handler.channelMarks[0].channelID != "D1" {
		t.Errorf("channel: %q", handler.channelMarks[0].channelID)
	}
}

func TestDispatch_GroupMarked_CallsHandler(t *testing.T) {
	handler := &mockEventHandler{}
	data := []byte(`{"type":"group_marked","channel":"G1","ts":"1.0","unread_count_display":0}`)
	dispatchWebSocketEvent(data, handler)

	if len(handler.channelMarks) != 1 {
		t.Fatalf("expected 1 channelMark, got %d", len(handler.channelMarks))
	}
	if handler.channelMarks[0].unreadCount != 0 {
		t.Errorf("unreadCount: %d", handler.channelMarks[0].unreadCount)
	}
}

func TestDispatch_MPIMMarked_CallsHandler(t *testing.T) {
	handler := &mockEventHandler{}
	data := []byte(`{"type":"mpim_marked","channel":"G2","ts":"1.0","unread_count_display":2}`)
	dispatchWebSocketEvent(data, handler)

	if len(handler.channelMarks) != 1 {
		t.Fatalf("expected 1 channelMark, got %d", len(handler.channelMarks))
	}
}

func TestDispatch_ChannelMarked_MalformedJSON_NoCall(t *testing.T) {
	handler := &mockEventHandler{}
	data := []byte(`{"type":"channel_marked","channel":`) // truncated
	dispatchWebSocketEvent(data, handler)

	if len(handler.channelMarks) != 0 {
		t.Errorf("expected 0 calls on malformed JSON, got %d", len(handler.channelMarks))
	}
}

func TestDispatch_ThreadMarked_PassesCursorThrough(t *testing.T) {
	handler := &mockEventHandler{}
	data := []byte(`{"type":"thread_marked","subscription":{"channel":"C1","thread_ts":"1700000000.000100","last_read":"1700000000.000200","active":true}}`)
	dispatchWebSocketEvent(data, handler)

	if len(handler.threadMarks) != 1 {
		t.Fatalf("expected 1 threadMark, got %d", len(handler.threadMarks))
	}
	got := handler.threadMarks[0]
	if got.channelID != "C1" || got.threadTS != "1700000000.000100" || got.lastRead != "1700000000.000200" {
		t.Errorf("unexpected: %+v", got)
	}
	if !got.subscribed {
		t.Errorf("subscribed = false, want true for active:true")
	}
}

// `active` means "subscribed", never "read". The dispatcher forwards it
// as `subscribed` so the handler can decide whether inserting a
// subscription row is legitimate; the cursor it forwards must be the
// one the event carried either way, so that no downstream read/unread
// decision can be derived from the flag.
func TestDispatch_ThreadMarked_InactiveSubscriptionStillPassesCursor(t *testing.T) {
	handler := &mockEventHandler{}
	data := []byte(`{"type":"thread_marked","subscription":{"channel":"C1","thread_ts":"P1","last_read":"R5","active":false}}`)
	dispatchWebSocketEvent(data, handler)

	if len(handler.threadMarks) != 1 {
		t.Fatalf("expected 1 threadMark, got %d", len(handler.threadMarks))
	}
	if handler.threadMarks[0].lastRead != "R5" {
		t.Errorf("lastRead = %q, want R5", handler.threadMarks[0].lastRead)
	}
	if handler.threadMarks[0].subscribed {
		t.Errorf("subscribed = true, want false for active:false")
	}
}

func TestDispatch_ThreadMarked_MalformedJSON_NoCall(t *testing.T) {
	handler := &mockEventHandler{}
	data := []byte(`{"type":"thread_marked","subscription":{`)
	dispatchWebSocketEvent(data, handler)

	if len(handler.threadMarks) != 0 {
		t.Errorf("expected 0 calls on malformed JSON, got %d", len(handler.threadMarks))
	}
}

func TestDispatch_MPIMOpen(t *testing.T) {
	h := &mockEventHandler{}
	payload := []byte(`{"type":"mpim_open","channel":{"id":"G1","is_mpim":true,"name":"mpdm-alice--bob-1"}}`)
	dispatchWebSocketEvent(payload, h)
	if h.lastConversationOpenedID != "G1" {
		t.Errorf("OnConversationOpened not called or wrong ID; got %q", h.lastConversationOpenedID)
	}
}

func TestDispatch_IMCreated(t *testing.T) {
	h := &mockEventHandler{}
	payload := []byte(`{"type":"im_created","channel":{"id":"D1","is_im":true,"user":"U1"}}`)
	dispatchWebSocketEvent(payload, h)
	if h.lastConversationOpenedID != "D1" {
		t.Errorf("OnConversationOpened not called or wrong ID; got %q", h.lastConversationOpenedID)
	}
}

func TestDispatch_IMOpen(t *testing.T) {
	h := &mockEventHandler{}
	payload := []byte(`{"type":"im_open","channel":{"id":"D2","is_im":true,"user":"U2"}}`)
	dispatchWebSocketEvent(payload, h)
	if h.lastConversationOpenedID != "D2" {
		t.Errorf("OnConversationOpened not called or wrong ID; got %q", h.lastConversationOpenedID)
	}
}

func TestDispatch_GroupJoined(t *testing.T) {
	h := &mockEventHandler{}
	payload := []byte(`{"type":"group_joined","channel":{"id":"G2","is_group":true,"name":"private-room"}}`)
	dispatchWebSocketEvent(payload, h)
	if h.lastConversationOpenedID != "G2" {
		t.Errorf("OnConversationOpened not called or wrong ID; got %q", h.lastConversationOpenedID)
	}
}

func TestDispatch_ChannelJoined(t *testing.T) {
	h := &mockEventHandler{}
	payload := []byte(`{"type":"channel_joined","channel":{"id":"C1","is_channel":true,"name":"general"}}`)
	dispatchWebSocketEvent(payload, h)
	if h.lastConversationOpenedID != "C1" {
		t.Errorf("OnConversationOpened not called or wrong ID; got %q", h.lastConversationOpenedID)
	}
}

func TestDispatch_ChannelSectionUpserted(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "ws_section_upserted.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	h := &mockEventHandler{}
	dispatchWebSocketEvent(data, h)
	if h.sectionUpserted == nil {
		t.Fatalf("handler not called")
	}
	if h.sectionUpserted.ID != "L0B12LBBCTD" || h.sectionUpserted.Type != "standard" {
		t.Errorf("got %+v", h.sectionUpserted)
	}
}

func TestDispatch_ChannelSectionDeleted(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "ws_section_deleted.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	h := &mockEventHandler{}
	dispatchWebSocketEvent(data, h)
	if h.sectionDeletedID != "L0B12L90PLK" {
		t.Errorf("sectionDeletedID = %q", h.sectionDeletedID)
	}
}

func TestDispatch_ChannelsUpserted(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "ws_channels_upserted.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	h := &mockEventHandler{}
	dispatchWebSocketEvent(data, h)
	if h.sectionChannelsAddedSection != "L0B1709V0LE" {
		t.Errorf("section = %q", h.sectionChannelsAddedSection)
	}
	if len(h.sectionChannelsAdded) != 1 || h.sectionChannelsAdded[0] != "D09R4P6G6QL" {
		t.Errorf("channels = %v", h.sectionChannelsAdded)
	}
}

func TestDispatch_ChannelsRemoved(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "ws_channels_removed.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	h := &mockEventHandler{}
	dispatchWebSocketEvent(data, h)
	if h.sectionChannelsRemovedSection != "L0B1709V0LE" {
		t.Errorf("section = %q", h.sectionChannelsRemovedSection)
	}
	if len(h.sectionChannelsRemoved) != 1 || h.sectionChannelsRemoved[0] != "C0AR3C3HMJT" {
		t.Errorf("channels = %v", h.sectionChannelsRemoved)
	}
}

func TestDispatch_PrefChange_StringValue(t *testing.T) {
	h := &mockEventHandler{}
	dispatchWebSocketEvent([]byte(`{"type":"pref_change","name":"muted_channels","value":"C1,C2"}`), h)
	if len(h.prefChanges) != 1 {
		t.Fatalf("prefChanges len = %d, want 1", len(h.prefChanges))
	}
	if h.prefChanges[0].name != "muted_channels" || h.prefChanges[0].value != "C1,C2" {
		t.Errorf("got %+v, want {muted_channels C1,C2}", h.prefChanges[0])
	}
}

func TestDispatch_PrefChange_ArrayValueJoinedWithCommas(t *testing.T) {
	h := &mockEventHandler{}
	dispatchWebSocketEvent([]byte(`{"type":"pref_change","name":"highlight_words","value":["alert","oncall"]}`), h)
	if len(h.prefChanges) != 1 {
		t.Fatalf("prefChanges len = %d, want 1", len(h.prefChanges))
	}
	if h.prefChanges[0].value != "alert,oncall" {
		t.Errorf("value = %q, want alert,oncall (array joined)", h.prefChanges[0].value)
	}
}

func TestDispatch_PrefChange_EmptyValue(t *testing.T) {
	h := &mockEventHandler{}
	dispatchWebSocketEvent([]byte(`{"type":"pref_change","name":"muted_channels","value":""}`), h)
	if len(h.prefChanges) != 1 {
		t.Fatalf("prefChanges len = %d, want 1", len(h.prefChanges))
	}
	if h.prefChanges[0].value != "" {
		t.Errorf("value = %q, want empty", h.prefChanges[0].value)
	}
}

func TestDispatch_EmojiChanged(t *testing.T) {
	tests := []struct {
		name string
		data string
		want emojiChangeRecord
	}{
		{
			"add",
			`{"type":"emoji_changed","subtype":"add","name":"parrot","value":"https://example.test/p.gif","event_ts":"1.2"}`,
			emojiChangeRecord{subtype: "add", name: "parrot", value: "https://example.test/p.gif"},
		},
		{
			"remove",
			`{"type":"emoji_changed","subtype":"remove","names":["a","b"],"event_ts":"1.2"}`,
			emojiChangeRecord{subtype: "remove", names: []string{"a", "b"}},
		},
		{
			"unknown subtype still reaches the handler",
			`{"type":"emoji_changed","subtype":"rename","old_name":"a","new_name":"b","value":"https://example.test/b.png"}`,
			emojiChangeRecord{subtype: "rename", value: "https://example.test/b.png"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := &mockEventHandler{}
			dispatchWebSocketEvent([]byte(tt.data), h)
			if len(h.emojiChanges) != 1 {
				t.Fatalf("emojiChanges len = %d, want 1", len(h.emojiChanges))
			}
			got := h.emojiChanges[0]
			if got.subtype != tt.want.subtype || got.name != tt.want.name || got.value != tt.want.value || !slices.Equal(got.names, tt.want.names) {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestDispatchMemberJoinedChannel(t *testing.T) {
	handler := &mockEventHandler{}
	data := []byte(`{"type":"member_joined_channel","channel":"C1","user":"U_NEW","team":"T1"}`)
	dispatchWebSocketEvent(data, handler)
	if len(handler.memberJoined) != 1 {
		t.Fatalf("expected 1 join, got %d", len(handler.memberJoined))
	}
	rec := handler.memberJoined[0]
	if rec.channelID != "C1" || rec.userID != "U_NEW" {
		t.Errorf("got %+v, want {C1 U_NEW}", rec)
	}
}

func TestDispatchMemberLeftChannel(t *testing.T) {
	handler := &mockEventHandler{}
	data := []byte(`{"type":"member_left_channel","channel":"C1","user":"U_GONE","team":"T1"}`)
	dispatchWebSocketEvent(data, handler)
	if len(handler.memberLeft) != 1 {
		t.Fatalf("expected 1 leave, got %d", len(handler.memberLeft))
	}
	rec := handler.memberLeft[0]
	if rec.channelID != "C1" || rec.userID != "U_GONE" {
		t.Errorf("got %+v, want {C1 U_GONE}", rec)
	}
}

// *_marked payloads carry mention_count alongside unread_count_display.
// It is the live correction channel for the sidebar mention badge: reading
// a channel elsewhere zeroes it, a remote mark-unread restores it.
func TestDispatch_ChannelMarked_CarriesMentionCount(t *testing.T) {
	handler := &mockEventHandler{}
	data := []byte(`{"type":"channel_marked","channel":"C123","ts":"1700000000.000100","unread_count_display":9,"mention_count":4}`)
	dispatchWebSocketEvent(data, handler)

	if len(handler.channelMarks) != 1 {
		t.Fatalf("expected 1 channelMark, got %d", len(handler.channelMarks))
	}
	got := handler.channelMarks[0]
	if got.mentionCount != 4 {
		t.Errorf("mentionCount = %d, want 4", got.mentionCount)
	}
	if got.unreadCount != 9 {
		t.Errorf("unreadCount = %d, want 9", got.unreadCount)
	}
}

// A payload without mention_count must decode to 0 rather than fail, so an
// older or narrower Slack response degrades to "no badge" instead of
// dropping the event.
func TestDispatch_ChannelMarked_AbsentMentionCountIsZero(t *testing.T) {
	handler := &mockEventHandler{}
	data := []byte(`{"type":"channel_marked","channel":"C123","ts":"1.0","unread_count_display":2}`)
	dispatchWebSocketEvent(data, handler)

	if len(handler.channelMarks) != 1 {
		t.Fatalf("expected 1 channelMark, got %d", len(handler.channelMarks))
	}
	if got := handler.channelMarks[0].mentionCount; got != 0 {
		t.Errorf("mentionCount = %d, want 0", got)
	}
}

// topLevelFields feeds the "message raw fields" WS debug line, which
// exists to surface whatever marks a message ephemeral. That marker can
// sit after kilobytes of blocks, so every top-level key must appear
// regardless of position, with nested values abbreviated.
func TestTopLevelFields_ListsEveryKeyAndAbbreviatesNested(t *testing.T) {
	data := []byte(`{"type":"message","attachments":[{"id":1}],"blocks":[],"user":"USLACKBOT","is_ephemeral":true,"n":3,"meta":{"a":1}}`)
	got := topLevelFields(data)
	want := `attachments=[…] blocks=[…] is_ephemeral=true meta={…} n=3 type="message" user="USLACKBOT"`
	if got != want {
		t.Errorf("topLevelFields =\n  %s\nwant\n  %s", got, want)
	}
}

// capturedMentionEphemeral is Slackbot's "not in this channel" frame as
// captured from the Slack web client (IDs replaced with placeholders).
const capturedMentionEphemeral = `{"type":"message","subtype":"bot_message","channel":"C0EXAMPLE01",
 "text":"You mentioned <@U0EXAMPLE01>, but they’re not in this private channel.",
 "blocks":[{"type":"rich_text","block_id":"amnwN","elements":[{"type":"rich_text_section","elements":[
   {"type":"text","text":"You mentioned "},{"type":"user","user_id":"U0EXAMPLE01"},
   {"type":"text","text":", but they’re not in this private channel."}]}]}],
 "username":"slackbot","user":"USLACKBOT","bot_id":"B01","ts":"1791541429.559220",
 "attachments":[{"callback_id":"consistentephemeralmentions_U0EXAMPLE01_1791541429559219_0",
   "fallback":"You may want to invite them.","id":1,"actions":[
   {"id":"1","name":"invite","text":"Add Them","type":"button","value":"invite","style":"",
    "confirm":{"text":"New members will be able to see all of the channel's history, including any files that have been shared in the channel.",
               "title":"Are you sure you want to add them?","ok_text":"Add","dismiss_text":"Cancel"}},
   {"id":"2","name":"ignore","text":"Dismiss","type":"button","value":"ignore","style":""},
   {"id":"3","name":"dont-show-again","text":"Don't Show Again","type":"button","value":"dont-show-again","style":""}]}],
 "is_ephemeral":true,"event_ts":"1791541429.004800"}`

func TestDispatchEphemeralMessage_RoutesToOnEphemeralMessage(t *testing.T) {
	h := &mockEventHandler{}
	dispatchWebSocketEvent([]byte(capturedMentionEphemeral), h)

	if len(h.messages) != 0 {
		t.Fatalf("OnMessage called %d times, want 0: an ephemeral must not take the cached path", len(h.messages))
	}
	if len(h.ephemerals) != 1 {
		t.Fatalf("OnEphemeralMessage called %d times, want 1", len(h.ephemerals))
	}
	got := h.ephemerals[0]
	if got.ChannelID != "C0EXAMPLE01" || got.UserID != "USLACKBOT" || got.BotID != "B01" ||
		got.Username != "slackbot" || got.TS != "1791541429.559220" || got.Subtype != "bot_message" {
		t.Errorf("identity fields = %+v", got)
	}
	if len(got.Attachments) != 1 || got.Attachments[0].ID != 1 || len(got.Attachments[0].Actions) != 3 {
		t.Fatalf("attachments not decoded: %+v", got.Attachments)
	}
	want := [][]string{{"1", "2", "3"}}
	if fmt.Sprint(got.ActionIDs) != fmt.Sprint(want) {
		t.Errorf("ActionIDs = %v, want %v", got.ActionIDs, want)
	}
}

func TestDispatchMessageWithoutEphemeralFlag_StillRoutesToOnMessage(t *testing.T) {
	h := &mockEventHandler{}
	frame := strings.Replace(capturedMentionEphemeral, `"is_ephemeral":true,`, "", 1)
	dispatchWebSocketEvent([]byte(frame), h)
	if len(h.ephemerals) != 0 || len(h.messages) != 1 {
		t.Errorf("ephemerals=%d messages=%d, want 0 and 1", len(h.ephemerals), len(h.messages))
	}
}

// A non-string action id must not lose the message: ids are best-effort.
func TestDispatchEphemeralMessage_NumericActionIDs(t *testing.T) {
	h := &mockEventHandler{}
	frame := `{"type":"message","channel":"C0EXAMPLE01","user":"USLACKBOT","ts":"1.000000","is_ephemeral":true,
	  "attachments":[{"id":1,"actions":[{"id":7,"name":"x","text":"X","type":"button"}]}]}`
	dispatchWebSocketEvent([]byte(frame), h)
	if len(h.ephemerals) != 1 {
		t.Fatalf("OnEphemeralMessage called %d times, want 1", len(h.ephemerals))
	}
	if got := h.ephemerals[0]; got.ActionIDs != nil || len(got.Attachments) != 1 {
		t.Errorf("ActionIDs = %v (want nil), attachments = %d (want 1)", got.ActionIDs, len(got.Attachments))
	}
}

// An edit of an ephemeral (Slack replacing an app's preview) must not
// reach OnMessage, which would cache it. Part A drops it.
func TestDispatchEphemeralMessageChanged_IsDropped(t *testing.T) {
	for name, frame := range map[string]string{
		"flag on event": `{"type":"message","subtype":"message_changed","channel":"C1","is_ephemeral":true,
		  "message":{"user":"U1","text":"shuffled","ts":"1.000000"}}`,
		"flag on inner message": `{"type":"message","subtype":"message_changed","channel":"C1",
		  "message":{"user":"U1","text":"shuffled","ts":"1.000000","is_ephemeral":true}}`,
	} {
		t.Run(name, func(t *testing.T) {
			h := &mockEventHandler{}
			dispatchWebSocketEvent([]byte(frame), h)
			if len(h.messages) != 0 || len(h.ephemerals) != 0 {
				t.Errorf("messages=%d ephemerals=%d, want both 0", len(h.messages), len(h.ephemerals))
			}
		})
	}
}

func TestDispatchViewOpened_CapturedFrame(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "ws_view_opened.json"))
	if err != nil {
		t.Fatal(err)
	}
	h := &mockEventHandler{}
	dispatchWebSocketEvent(data, h)
	if len(h.viewsOpened) != 1 || h.viewsOpened[0] != "Giphy" {
		t.Fatalf("viewsOpened = %v, want [Giphy]", h.viewsOpened)
	}
}

func TestDispatchViewOpened_FallsBackToTheViewTitle(t *testing.T) {
	h := &mockEventHandler{}
	dispatchWebSocketEvent([]byte(`{"type":"view_opened","view":{"title":{"type":"plain_text","text":"Polly"}}}`), h)
	if len(h.viewsOpened) != 1 || h.viewsOpened[0] != "Polly" {
		t.Fatalf("viewsOpened = %v, want [Polly]", h.viewsOpened)
	}
}

func TestDispatchViewUpdated_InlineView(t *testing.T) {
	h := &mockEventHandler{}
	dispatchWebSocketEvent([]byte(`{"type":"view_updated","view_id":"V1",
	  "view":{"id":"V1","title":{"type":"plain_text","text":"AI Budget Support"},
	          "blocks":[{"type":"section","text":{"type":"mrkdwn","text":"Your AI Budget"}}]}}`), h)
	if len(h.viewsUpdated) != 1 || h.viewsUpdated[0] != "V1" {
		t.Fatalf("viewsUpdated = %v, want [V1]", h.viewsUpdated)
	}
	if len(h.viewUpdatedNil) != 1 || h.viewUpdatedNil[0] {
		t.Fatalf("viewUpdatedNil = %v, want [false]", h.viewUpdatedNil)
	}
}

// Slack sends view_updated with view:null when the client should fetch
// the content itself; the ID must still reach the handler.
func TestDispatchViewUpdated_NoInlineView(t *testing.T) {
	h := &mockEventHandler{}
	dispatchWebSocketEvent([]byte(`{"type":"view_updated","view_id":"V2","view":null}`), h)
	if len(h.viewsUpdated) != 1 || h.viewsUpdated[0] != "V2" {
		t.Fatalf("viewsUpdated = %v, want [V2]", h.viewsUpdated)
	}
	if len(h.viewUpdatedNil) != 1 || !h.viewUpdatedNil[0] {
		t.Fatalf("viewUpdatedNil = %v, want [true]", h.viewUpdatedNil)
	}
}

// A live /me line used to be dropped: the message switch passed only
// "", bot_message, thread_broadcast and file_share to OnMessage.
func TestDispatchMeMessage_CapturedFrame(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "ws_me_message.json"))
	if err != nil {
		t.Fatal(err)
	}
	h := &mockEventHandler{}
	dispatchWebSocketEvent(data, h)
	if len(h.messages) != 1 || h.messages[0] != "waves" || h.subtypes[0] != "me_message" {
		t.Fatalf("messages = %v subtypes = %v, want [waves] [me_message]", h.messages, h.subtypes)
	}
}
func TestMessageFrameDrivesOnMessage_MatchesDispatcher(t *testing.T) {
	// The lockstep guard AGENTS.md asks for: the predicate and the
	// message arm of dispatchWebSocketEvent must agree on which frames
	// reach OnMessage. Each case builds a frame, runs it through the
	// dispatcher with a recording handler, and checks OnMessage fired
	// exactly when the predicate says it should.
	cases := []struct {
		name          string
		frame         string
		wantOnMessage bool
	}{
		{"plain", `{"type":"message","channel":"C1","ts":"1.1","text":"hi"}`, true},
		{"bot_message", `{"type":"message","subtype":"bot_message","channel":"C1","ts":"1.1"}`, true},
		{"thread_broadcast", `{"type":"message","subtype":"thread_broadcast","channel":"C1","ts":"1.1"}`, true},
		{"file_share", `{"type":"message","subtype":"file_share","channel":"C1","ts":"1.1"}`, true},
		{"me_message", `{"type":"message","subtype":"me_message","channel":"C1","ts":"1.1"}`, true},
		{"ephemeral plain", `{"type":"message","channel":"C1","ts":"1.1","is_ephemeral":true}`, false},
		{"ephemeral bot", `{"type":"message","subtype":"bot_message","channel":"C1","ts":"1.1","is_ephemeral":true}`, false},
		{"changed", `{"type":"message","subtype":"message_changed","channel":"C1","message":{"ts":"1.0","text":"new"}}`, true},
		{"changed no embedded", `{"type":"message","subtype":"message_changed","channel":"C1"}`, false},
		{"changed frame ephemeral", `{"type":"message","subtype":"message_changed","channel":"C1","is_ephemeral":true,"message":{"ts":"1.0"}}`, false},
		{"changed embedded ephemeral", `{"type":"message","subtype":"message_changed","channel":"C1","message":{"ts":"1.0","is_ephemeral":true}}`, false},
		{"deleted", `{"type":"message","subtype":"message_deleted","channel":"C1","deleted_ts":"1.0"}`, false},
		{"system notice subtype", `{"type":"message","subtype":"channel_join","channel":"C1"}`, true},
		{"unknown subtype", `{"type":"message","subtype":"channel_leave_forever","channel":"C1"}`, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			handler := &mockEventHandler{}
			dispatchWebSocketEvent([]byte(tc.frame), handler)
			got := len(handler.messages) > 0
			var evt struct {
				Type        string `json:"type"`
				SubType     string `json:"subtype"`
				IsEphemeral bool   `json:"is_ephemeral"`
				Message     *struct {
					IsEphemeral bool `json:"is_ephemeral"`
				} `json:"message"`
			}
			if err := json.Unmarshal([]byte(tc.frame), &evt); err != nil {
				t.Fatalf("decode: %v", err)
			}
			want := MessageFrameDrivesOnMessage(evt.SubType, evt.IsEphemeral,
				evt.Message != nil, evt.Message != nil && evt.Message.IsEphemeral)
			if got != tc.wantOnMessage {
				t.Errorf("OnMessage fired = %v; the case expects %v", got, tc.wantOnMessage)
			}
			if got != want {
				t.Errorf("OnMessage fired = %v; predicate says %v", got, want)
			}
		})
	}
}

// TestDispatch_StarChanged covers the star_added / star_removed echo
// (observed on a live grid; Slack sends it to every client of the
// user). Every item kind is forwarded; the handler decides which ones
// it acts on.
func TestDispatch_StarChanged(t *testing.T) {
	tests := []struct {
		name string
		data string
		want starChangeRecord
	}{
		{
			"star_added im",
			`{"type":"star_added","user":"U1","item":{"type":"im","channel":"D1","date_create":1},"event_ts":"1.2"}`,
			starChangeRecord{change: StarChange{ItemType: "im", Channel: "D1"}, starred: true},
		},
		{
			"star_added channel",
			`{"type":"star_added","user":"U1","item":{"type":"channel","channel":"C1","date_create":1},"event_ts":"1.2"}`,
			starChangeRecord{change: StarChange{ItemType: "channel", Channel: "C1"}, starred: true},
		},
		{
			"star_removed group",
			`{"type":"star_removed","user":"U1","item":{"type":"group","channel":"G1","date_create":1},"event_ts":"1.2"}`,
			starChangeRecord{change: StarChange{ItemType: "group", Channel: "G1"}, starred: false},
		},
		{
			"message star forwards its item",
			`{"type":"star_added","user":"U1","item":{"type":"message","channel":"C1","message":{"ts":"1.1"}}}`,
			starChangeRecord{change: StarChange{ItemType: "message", Channel: "C1"}, starred: true},
		},
		{
			"file star forwards its item",
			`{"type":"star_added","user":"U1","item":{"type":"file","file":"F1"}}`,
			starChangeRecord{change: StarChange{ItemType: "file"}, starred: true},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := &mockEventHandler{}
			dispatchWebSocketEvent([]byte(tt.data), h)
			if len(h.starChanges) != 1 || h.starChanges[0] != tt.want {
				t.Fatalf("starChanges = %+v, want [%+v]", h.starChanges, tt.want)
			}
		})
	}
}
