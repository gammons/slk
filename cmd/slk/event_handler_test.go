package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/cache"
	"github.com/gammons/slk/internal/config"
	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/notify"
	slackclient "github.com/gammons/slk/internal/slack"
	"github.com/gammons/slk/internal/slack/edge"
	"github.com/gammons/slk/internal/ui"
	"github.com/gammons/slk/internal/ui/messages/blockkit"
	"github.com/gammons/slk/internal/ui/sidebar"
	"github.com/slack-go/slack"
)

// TestOnConversationOpened_AppendsAndSends verifies that a new mpdm event
// appends a sidebar.ChannelItem + finder Item to the workspace context and
// mirrors the channelTypes/channelNames maps. db, program, and isActive are
// nil — the handler must guard all three.
func TestOnConversationOpened_AppendsAndSends(t *testing.T) {
	wctx := &WorkspaceContext{
		UserNames:         newUserNameStore(nil),
		UserNamesByHandle: map[string]string{},
		Channels:          []sidebar.ChannelItem{{ID: "C1", Name: "general", Type: "channel"}},
		FinderItems:       []core.ChannelFinderItem{{ID: "C1", Name: "general", Type: "channel", Joined: true}},
	}
	h := &rtmEventHandler{
		wsCtx:        wctx,
		workspaceID:  "T1",
		cfg:          config.Config{},
		channelNames: map[string]string{},
		channelTypes: map[string]string{},
		// db, program, isActive left nil — handler must guard against all three.
	}
	ch := slack.Channel{
		GroupConversation: slack.GroupConversation{
			Conversation: slack.Conversation{ID: "G1", IsMpIM: true},
			Name:         "mpdm-alice--bob-1",
		},
	}
	h.OnConversationOpened(ch)

	if len(wctx.Channels) != 2 {
		t.Errorf("len(Channels) = %d, want 2", len(wctx.Channels))
	}
	if h.channelTypes["G1"] != "group_dm" {
		t.Errorf("channelTypes[G1] = %q, want group_dm", h.channelTypes["G1"])
	}
	if len(wctx.FinderItems) != 2 {
		t.Errorf("len(FinderItems) = %d, want 2", len(wctx.FinderItems))
	}
}

// TestOnConversationOpened_SeedsDMStatusFromCache: a DM opened mid-session
// shows its peer's cached status, as DMs seeded at startup do.
func TestOnConversationOpened_SeedsDMStatusFromCache(t *testing.T) {
	db := newTestDB(t)
	if err := db.UpsertWorkspace(cache.Workspace{ID: "T1", Name: "T1"}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertUser(cache.User{ID: "U1", WorkspaceID: "T1", Name: "alice", StatusEmoji: ":calendar:", StatusText: "In a meeting"}); err != nil {
		t.Fatal(err)
	}
	wctx := &WorkspaceContext{
		UserNames:         newUserNameStore(map[string]string{"U1": "alice"}),
		UserNamesByHandle: map[string]string{},
	}
	h := &rtmEventHandler{
		wsCtx:        wctx,
		db:           db,
		workspaceID:  "T1",
		cfg:          config.Config{},
		channelNames: map[string]string{},
		channelTypes: map[string]string{},
	}
	h.OnConversationOpened(slack.Channel{
		GroupConversation: slack.GroupConversation{
			Conversation: slack.Conversation{ID: "D1", IsIM: true, User: "U1"},
		},
	})

	if len(wctx.Channels) != 1 {
		t.Fatalf("len(Channels) = %d, want 1", len(wctx.Channels))
	}
	if got := wctx.Channels[0].Status; got.Emoji != ":calendar:" || got.Text != "In a meeting" {
		t.Errorf("opened DM status = %+v, want the cached status", got)
	}
}

// TestOnConversationOpened_DedupesByID verifies that a re-delivered event for
// an already-known channel updates the descriptive fields (Name) in place
// instead of double-adding the row. Same-ID Slack events arrive duplicated
// in practice (e.g. im_open followed by im_created on first DM).
//
// Read state used to be mirrored on ChannelItem (UnreadCount, LastReadTS)
// and required explicit preservation across this upsert. Those fields are
// gone -- the read-state DB is the single source of truth -- so there's
// nothing left to assert on that axis here. The descriptive-field
// overwrite and FinderItems dedupe are the only behaviors that remain.
func TestOnConversationOpened_DedupesByID(t *testing.T) {
	wctx := &WorkspaceContext{
		UserNames:         newUserNameStore(nil),
		UserNamesByHandle: map[string]string{"alice": "Alice", "bob": "Bob"},
		Channels: []sidebar.ChannelItem{
			{ID: "G1", Name: "old", Type: "group_dm"},
		},
		// Seed FinderItems so we can assert dedupe doesn't double-add.
		FinderItems: []core.ChannelFinderItem{
			{ID: "G1", Name: "old", Type: "group_dm", Joined: true},
		},
	}
	h := &rtmEventHandler{
		wsCtx:        wctx,
		workspaceID:  "T1",
		cfg:          config.Config{},
		channelNames: map[string]string{},
		channelTypes: map[string]string{},
	}
	ch := slack.Channel{
		GroupConversation: slack.GroupConversation{
			Conversation: slack.Conversation{ID: "G1", IsMpIM: true},
			Name:         "mpdm-alice--bob-1",
		},
	}
	h.OnConversationOpened(ch)

	if len(wctx.Channels) != 1 {
		t.Errorf("len(Channels) = %d, want 1 (deduped on ID)", len(wctx.Channels))
	}
	if wctx.Channels[0].Name != "Alice, Bob" {
		t.Errorf("Name = %q, want %q (updated descriptive field)", wctx.Channels[0].Name, "Alice, Bob")
	}
	if len(wctx.FinderItems) != 1 {
		t.Errorf("len(FinderItems) = %d, want 1 (dedupe must not double-add)", len(wctx.FinderItems))
	}
}

// TestOnConversationOpened_InactiveWorkspace_PersistsContext verifies that
// when the workspace is inactive, the handler still mutates wsCtx.Channels
// (so a workspace switch later picks up the new conversation) and does not
// panic. The program-send half of the gate is verified by code inspection
// of the isActive check; injecting a fake tea.Program for end-to-end
// assertion would require widening the rtmEventHandler abstraction
// beyond the scope of this task.
func TestOnConversationOpened_InactiveWorkspace_PersistsContext(t *testing.T) {
	wctx := &WorkspaceContext{
		UserNames:         newUserNameStore(nil),
		UserNamesByHandle: map[string]string{},
	}
	h := &rtmEventHandler{
		wsCtx:        wctx,
		workspaceID:  "T1",
		cfg:          config.Config{},
		channelNames: map[string]string{},
		channelTypes: map[string]string{},
		isActive:     func() bool { return false },
		// program left nil; isActive=false should not be reached as a
		// panic path even when program is non-nil because the gate
		// returns before Send.
	}
	ch := slack.Channel{
		GroupConversation: slack.GroupConversation{
			Conversation: slack.Conversation{ID: "G1", IsMpIM: true},
			Name:         "mpdm-alice--bob-1",
		},
	}
	h.OnConversationOpened(ch)

	if len(wctx.Channels) != 1 || wctx.Channels[0].ID != "G1" {
		t.Errorf("inactive workspace context not updated: %+v", wctx.Channels)
	}
	if h.channelTypes["G1"] != "group_dm" {
		t.Errorf("channelTypes not mirrored on inactive workspace: %q", h.channelTypes["G1"])
	}
}

// The OnMessage read-state matrix below replaces the pre-Task-10 trio
// (InactiveWorkspace_BumpsChannelUnreadCount, ...ThreadReplyDoesNotBumpChannel,
// ...ThreadBroadcastBumpsChannel), which asserted against the now-removed
// wctx.Channels[i].UnreadCount in-memory bump. The DB-backed assertions
// here exercise the actual contract (UpdateChannelReadState writes).
// The active/inactive channel dimension is kept as a pair because the
// write used to be gated on it; it now runs unconditionally, and the
// focus-gated clear lives in internal/ui (reduceNewMessage).

func TestOnMessage_InactiveChannel_SetsHasUnread(t *testing.T) {
	db := newTestDB(t)
	_ = db.UpsertChannel(cache.Channel{ID: "C1", WorkspaceID: "T1", Name: "general", Type: "channel"})
	h := &rtmEventHandler{
		db:              db,
		wsCtx:           &WorkspaceContext{},
		isActive:        func() bool { return true },
		activeChannelID: func() string { return "C2" }, // viewing a different channel
	}
	h.OnMessage("C1", "U1", "1.001", "hi", "", "", false, false, nil, slack.Blocks{}, nil, "", "")

	s, _ := db.GetChannelReadState("C1")
	if !s.HasUnread {
		t.Errorf("HasUnread = false, want true for inactive-channel message")
	}
}

// The active channel is no longer exempt: whether the user can see it
// depends on terminal focus, which only the UI goroutine knows. The WS
// handler always flags, and reduceNewMessage clears it by marking read
// when focused.
func TestOnMessage_ActiveChannel_StillSetsHasUnread(t *testing.T) {
	db := newTestDB(t)
	_ = db.UpsertChannel(cache.Channel{ID: "C1", WorkspaceID: "T1", Name: "general", Type: "channel"})
	h := &rtmEventHandler{
		db:              db,
		wsCtx:           &WorkspaceContext{},
		isActive:        func() bool { return true },
		activeChannelID: func() string { return "C1" },
	}
	h.OnMessage("C1", "U1", "1.001", "hi", "", "", false, false, nil, slack.Blocks{}, nil, "", "")

	s, _ := db.GetChannelReadState("C1")
	if !s.HasUnread {
		t.Error("HasUnread = false, want true: the UI layer owns the focus-gated clear")
	}
}

// Your own send comes back over the WS like any other message. Nothing
// downstream would ever clear a has_unread set for it -- reduceNewMessage
// returns at its IsSelfSent arm before the read-state tail -- so the dot
// would appear on the channel you just posted in and stick until the
// next channel entry.
func TestOnMessage_SelfMessage_DoesNotSetHasUnread(t *testing.T) {
	db := newTestDB(t)
	_ = db.UpsertChannel(cache.Channel{ID: "C1", WorkspaceID: "T1", Name: "general", Type: "channel"})
	h := &rtmEventHandler{
		db:              db,
		wsCtx:           &WorkspaceContext{},
		isActive:        func() bool { return true },
		activeChannelID: func() string { return "C1" },
		currentUserID:   "USELF",
	}
	h.OnMessage("C1", "USELF", "1.001", "hi", "", "", false, false, nil, slack.Blocks{}, nil, "", "")

	s, _ := db.GetChannelReadState("C1")
	if s.HasUnread {
		t.Error("HasUnread = true, want false: your own message never makes a channel unread")
	}
}

// The author comparison must not treat "no human sender" as "it was me".
// A bot message carries userID == "", and currentUserID is also "" until
// workspace bootstrap wires it -- an unguarded equality would exempt
// every bot message from marking its channel unread.
func TestOnMessage_BotMessage_WithUnsetCurrentUser_SetsHasUnread(t *testing.T) {
	db := newTestDB(t)
	_ = db.UpsertChannel(cache.Channel{ID: "C1", WorkspaceID: "T1", Name: "general", Type: "channel"})
	h := &rtmEventHandler{
		db:              db,
		wsCtx:           &WorkspaceContext{},
		isActive:        func() bool { return true },
		activeChannelID: func() string { return "C2" },
		// currentUserID deliberately left empty, as it is pre-bootstrap
	}
	h.OnMessage("C1", "", "1.001", "beep", "", "", false, false, nil, slack.Blocks{}, nil, "B1", "buildbot")

	s, _ := db.GetChannelReadState("C1")
	if !s.HasUnread {
		t.Error("HasUnread = false, want true: an empty userID is a bot, not the current user")
	}
}

// A change echo (message_changed) re-delivers a message the channel has
// already accounted for. reduceNewMessage returns at its Changed arm
// before the read-state tail, so a flag set here would never clear. It
// holds whether or not Slack says the text was edited: an unfurl landing
// on someone else's message is a change nobody edited.
func TestOnMessage_ChangeEcho_DoesNotSetHasUnread(t *testing.T) {
	for _, edited := range []bool{true, false} {
		t.Run(fmt.Sprintf("edited=%v", edited), func(t *testing.T) {
			db := newTestDB(t)
			_ = db.UpsertChannel(cache.Channel{ID: "C1", WorkspaceID: "T1", Name: "general", Type: "channel"})
			h := &rtmEventHandler{
				db:              db,
				wsCtx:           &WorkspaceContext{},
				isActive:        func() bool { return true },
				activeChannelID: func() string { return "C2" },
				currentUserID:   "USELF",
				channelTypes:    map[string]string{"C1": "channel"},
			}
			// changed=true, from someone else, so only the changed gate
			// can suppress the write.
			h.OnMessage("C1", "U1", "1.001", "hi <@USELF>", "", "", true, edited, nil, slack.Blocks{}, nil, "", "")

			s, _ := db.GetChannelReadState("C1")
			if s.HasUnread {
				t.Error("HasUnread = true, want false: a change does not make a channel unread")
			}
			if n := mentionCount(t, db, "C1"); n != 0 {
				t.Errorf("MentionCount = %d, want 0: a change does not badge a mention", n)
			}
		})
	}
}

// IsEdited on the dispatched item comes from Slack's `edited`, not from
// the message being a change.
func TestOnMessage_DispatchesChangedAndEditedSeparately(t *testing.T) {
	for _, tc := range []struct{ changed, edited bool }{{true, false}, {true, true}, {false, false}} {
		var got []ui.NewMessageMsg
		h := &rtmEventHandler{
			wsCtx:     &WorkspaceContext{},
			userNames: newUserNameStore(nil),
			program: sendFunc(func(msg tea.Msg) {
				if m, ok := msg.(ui.NewMessageMsg); ok {
					got = append(got, m)
				}
			}),
		}
		h.OnMessage("C1", "U1", "1.001", "hi", "", "", tc.changed, tc.edited, nil, slack.Blocks{}, nil, "", "")
		if len(got) != 1 {
			t.Fatalf("changed=%v edited=%v: dispatched %d messages, want 1", tc.changed, tc.edited, len(got))
		}
		if got[0].Changed != tc.changed || got[0].Message.IsEdited != tc.edited {
			t.Errorf("changed=%v edited=%v: dispatched Changed=%v IsEdited=%v",
				tc.changed, tc.edited, got[0].Changed, got[0].Message.IsEdited)
		}
	}
}

// A change echo does not notify again, even for a message that mentions
// the user; the same message as a fresh event does. The notifier runs a
// command that appends the body to a file, so the test can see it. The
// file's path reaches the command through the environment, so a temp dir
// with spaces in it still works.
func TestOnMessage_ChangeEcho_DoesNotNotify(t *testing.T) {
	out := filepath.Join(t.TempDir(), "notified")
	t.Setenv("SLK_TEST_NOTIFY_OUT", out)
	h := &rtmEventHandler{
		workspaceID:     "T1",
		currentUserID:   "USELF",
		userNames:       newUserNameStore(nil),
		channelTypes:    map[string]string{"C1": "channel"},
		channelNames:    map[string]string{"C1": "general"},
		isActive:        func() bool { return false },
		activeChannelID: func() string { return "C2" },
		wsCtx:           &WorkspaceContext{},
		notifier:        notify.New(true, `printf '%s\n' "$SLK_BODY" >> "$SLK_TEST_NOTIFY_OUT"`),
		notifyCfg:       config.Notifications{Enabled: true, OnMention: true},
	}
	h.OnMessage("C1", "U1", "1.001", "<!here> changed", "", "", true, false, nil, slack.Blocks{}, nil, "", "")
	h.OnMessage("C1", "U1", "1.002", "<!here> fresh", "", "", false, false, nil, slack.Blocks{}, nil, "", "")

	body := notifiedOutput(out, "fresh", 5*time.Second)
	if !strings.Contains(body, "fresh") {
		t.Fatalf("a fresh mention did not notify; notified: %q", body)
	}
	if strings.Contains(body, "changed") {
		t.Errorf("a change echo notified: %q", body)
	}
}

// notifiedOutput returns what the notify command wrote to out, once want
// has landed (or after patience runs out). It then waits a little longer,
// so a notification that should not have started has time to show up too.
func notifiedOutput(out, want string, patience time.Duration) string {
	deadline := time.Now().Add(patience)
	for time.Now().Before(deadline) {
		if b, _ := os.ReadFile(out); strings.Contains(string(b), want) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)

	b, _ := os.ReadFile(out)

	return string(b)
}

// With on_thread_reply, only a reply in a thread the user has an active
// subscription to notifies: not the thread's parent, not an unsubscribed
// or tombstoned thread, and not the same thread timestamp in another
// channel. Without the option, nothing does. Every message has its own ts
// because notifyOnce is process-wide, keyed by (channel, ts).
func TestOnMessage_ThreadReply_NotifiesOnlyForSubscribedThread(t *testing.T) {
	const (
		subscribed = "100.000"
		tombstoned = "200.000"
		unknown    = "300.000"
	)

	cases := []struct {
		name          string
		onThreadReply bool
		channel       string
		ts            string
		threadTS      string
		want          bool
	}{
		{"reply in a subscribed thread", true, "C1", "100.001", subscribed, true},
		{"parent of a subscribed thread", true, "C1", subscribed, subscribed, false},
		{"reply in a tombstoned thread", true, "C1", "200.001", tombstoned, false},
		{"reply in an unknown thread", true, "C1", "300.001", unknown, false},
		{"same thread in another channel", true, "C2", "100.002", subscribed, false},
		{"option off", false, "C1", "100.003", subscribed, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := newTestDB(t)
			if err := db.UpsertThreadSubscription("T1", "C1", subscribed, "", true); err != nil {
				t.Fatalf("UpsertThreadSubscription: %v", err)
			}
			if err := db.UpsertThreadSubscription("T1", "C1", tombstoned, "", false); err != nil {
				t.Fatalf("UpsertThreadSubscription: %v", err)
			}

			out := filepath.Join(t.TempDir(), "notified")
			t.Setenv("SLK_TEST_NOTIFY_OUT", out)

			h := &rtmEventHandler{
				db:              db,
				workspaceID:     "T1",
				currentUserID:   "USELF",
				userNames:       newUserNameStore(nil),
				channelTypes:    map[string]string{"C1": "channel", "C2": "channel"},
				channelNames:    map[string]string{"C1": "general", "C2": "random"},
				isActive:        func() bool { return false },
				activeChannelID: func() string { return "C9" },
				wsCtx:           &WorkspaceContext{},
				notifier:        notify.New(true, `printf '%s\n' "$SLK_BODY" >> "$SLK_TEST_NOTIFY_OUT"`),
				notifyCfg:       config.Notifications{Enabled: true, OnThreadReply: tc.onThreadReply},
			}

			h.OnMessage(tc.channel, "U1", tc.ts, "hello", tc.threadTS, "", false, false, nil, slack.Blocks{}, nil, "", "")

			patience := time.Duration(0)
			if tc.want {
				patience = 5 * time.Second
			}

			body := notifiedOutput(out, "hello", patience)
			if got := strings.Contains(body, "hello"); got != tc.want {
				t.Errorf("notified = %v, want %v; output: %q", got, tc.want, body)
			}
		})
	}
}

// A channel_join/leave notice doesn't make the channel unread on Slack
// either. Before this exclusion, every join or leave in any channel
// you're in lit the sidebar dot.
func TestOnMessage_SystemNotice_DoesNotSetHasUnread(t *testing.T) {
	db := newTestDB(t)
	_ = db.UpsertChannel(cache.Channel{ID: "C1", WorkspaceID: "T1", Name: "general", Type: "channel"})
	h := &rtmEventHandler{
		db:              db,
		wsCtx:           &WorkspaceContext{},
		isActive:        func() bool { return true },
		activeChannelID: func() string { return "C2" },
		currentUserID:   "USELF",
	}
	h.OnMessage("C1", "U1", "1.001", "<@U1> has joined the channel", "", "channel_join", false, false, nil, slack.Blocks{}, nil, "", "")

	s, _ := db.GetChannelReadState("C1")
	if s.HasUnread {
		t.Error("HasUnread = true, want false: a join/leave notice does not make a channel unread")
	}
}

// Huddle and canvas system messages are Slackbot-authored but are not
// chat: like join/leave they neither light the unread dot nor badge a
// mention, whatever their text says.
func TestOnMessage_HuddleAndCanvasNotices_DoNotSetHasUnread(t *testing.T) {
	for _, subtype := range []string{"huddle_thread", "tabbed_canvas_updated"} {
		db := newTestDB(t)
		_ = db.UpsertChannel(cache.Channel{ID: "C1", WorkspaceID: "T1", Name: "general", Type: "channel"})
		h := &rtmEventHandler{
			db:              db,
			wsCtx:           &WorkspaceContext{},
			channelTypes:    map[string]string{"C1": "channel"},
			isActive:        func() bool { return true },
			activeChannelID: func() string { return "C2" },
			currentUserID:   "USELF",
		}
		h.OnMessage("C1", "USLACKBOT", "1.001", "", "", subtype, false, false, nil, slack.Blocks{}, nil, "", "")

		s, _ := db.GetChannelReadState("C1")
		if s.HasUnread {
			t.Errorf("%s: HasUnread = true, want false", subtype)
		}
		if s.MentionCount != 0 {
			t.Errorf("%s: MentionCount = %d, want 0", subtype, s.MentionCount)
		}
	}
}

// A huddle message is edited when the huddle ends (message_changed). The
// edit must not drop the subtype from the cached row, or after a restart
// the notice comes back as a Slackbot bubble.
func TestOnMessage_EditedHuddleKeepsSubtypeInCache(t *testing.T) {
	db := newTestDB(t)
	_ = db.UpsertChannel(cache.Channel{ID: "C1", WorkspaceID: "T1", Name: "general", Type: "channel"})
	h := &rtmEventHandler{
		db:              db,
		wsCtx:           &WorkspaceContext{},
		workspaceID:     "T1",
		isActive:        func() bool { return true },
		activeChannelID: func() string { return "C1" },
		currentUserID:   "USELF",
	}
	h.OnMessage("C1", "USLACKBOT", "1.001", "", "", "huddle_thread", false, false, nil, slack.Blocks{}, nil, "", "")
	h.OnMessage("C1", "USLACKBOT", "1.001", "", "", "huddle_thread", true, false, nil, slack.Blocks{}, nil, "", "")

	rows, err := db.GetMessages("C1", 10, "")
	if err != nil || len(rows) != 1 {
		t.Fatalf("GetMessages = %v rows, err %v; want exactly 1 (same ts dedupes)", len(rows), err)
	}
	if rows[0].Subtype != "huddle_thread" {
		t.Errorf("cached subtype = %q, want huddle_thread", rows[0].Subtype)
	}
}

// A message_changed echo of a join or huddle message (an unfurl, or the
// huddle ending) is still a system notice: it keeps its cached subtype and
// neither lights the unread dot nor badges a mention.
func TestOnMessage_NoticeChangeEcho_StaysNoticeAndSkipsUnread(t *testing.T) {
	for _, subtype := range []string{"channel_join", "huddle_thread"} {
		db := newTestDB(t)
		_ = db.UpsertChannel(cache.Channel{ID: "C1", WorkspaceID: "T1", Name: "general", Type: "channel"})
		h := &rtmEventHandler{
			db:              db,
			wsCtx:           &WorkspaceContext{},
			workspaceID:     "T1",
			channelTypes:    map[string]string{"C1": "channel"},
			isActive:        func() bool { return true },
			activeChannelID: func() string { return "C2" },
			currentUserID:   "USELF",
		}
		h.OnMessage("C1", "U1", "1.001", "<@USELF> joined", "", subtype, false, false, nil, slack.Blocks{}, nil, "", "")
		h.OnMessage("C1", "U1", "1.001", "<@USELF> joined", "", subtype, true, true, nil, slack.Blocks{}, nil, "", "")

		rows, err := db.GetMessages("C1", 10, "")
		if err != nil || len(rows) != 1 {
			t.Fatalf("%s: GetMessages = %d rows, err %v; want 1", subtype, len(rows), err)
		}
		if rows[0].Subtype != subtype {
			t.Errorf("cached subtype = %q, want %q", rows[0].Subtype, subtype)
		}
		s, _ := db.GetChannelReadState("C1")
		if s.HasUnread || s.MentionCount != 0 {
			t.Errorf("%s: HasUnread=%v MentionCount=%d, want false and 0", subtype, s.HasUnread, s.MentionCount)
		}
	}
}

func TestOnMessage_InactiveWorkspace_StillSetsHasUnread(t *testing.T) {
	db := newTestDB(t)
	_ = db.UpsertChannel(cache.Channel{ID: "C1", WorkspaceID: "T1", Name: "general", Type: "channel"})
	h := &rtmEventHandler{
		db:              db,
		wsCtx:           &WorkspaceContext{},
		isActive:        func() bool { return false },
		activeChannelID: func() string { return "" },
		workspaceID:     "T1",
	}
	h.OnMessage("C1", "U1", "1.001", "hi", "", "", false, false, nil, slack.Blocks{}, nil, "", "")

	s, _ := db.GetChannelReadState("C1")
	if !s.HasUnread {
		t.Errorf("HasUnread = false, want true (inactive workspace)")
	}
}

func TestOnMessage_ThreadReply_DoesNotSetHasUnread(t *testing.T) {
	db := newTestDB(t)
	_ = db.UpsertChannel(cache.Channel{ID: "C1", WorkspaceID: "T1", Name: "general", Type: "channel"})
	h := &rtmEventHandler{
		db:              db,
		wsCtx:           &WorkspaceContext{},
		isActive:        func() bool { return true },
		activeChannelID: func() string { return "C2" },
	}
	// threadTS != ts and not a broadcast subtype = non-broadcast thread reply.
	h.OnMessage("C1", "U1", "1.002", "reply", "1.001", "", false, false, nil, slack.Blocks{}, nil, "", "")

	s, _ := db.GetChannelReadState("C1")
	if s.HasUnread {
		t.Errorf("HasUnread = true, want false (non-broadcast thread reply)")
	}
}

func TestOnMessage_ThreadBroadcast_SetsHasUnread(t *testing.T) {
	db := newTestDB(t)
	_ = db.UpsertChannel(cache.Channel{ID: "C1", WorkspaceID: "T1", Name: "general", Type: "channel"})
	h := &rtmEventHandler{
		db:              db,
		wsCtx:           &WorkspaceContext{},
		isActive:        func() bool { return true },
		activeChannelID: func() string { return "C2" },
	}
	h.OnMessage("C1", "U1", "1.002", "ALL", "1.001", "thread_broadcast", false, false, nil, slack.Blocks{}, nil, "", "")

	s, _ := db.GetChannelReadState("C1")
	if !s.HasUnread {
		t.Errorf("HasUnread = false, want true (thread_broadcast bumps channel)")
	}
}

// conversations.info results in the shape a live Enterprise Grid
// workspace returned (IDs and names replaced). The im carries no
// is_member at all.
const (
	infoMPIM = `{"id":"G9","name":"mpdm-alice--bob--carol-1","is_channel":true,"is_group":false,"is_im":false,"is_mpim":true,"is_private":true,"is_archived":false,"is_shared":true,"is_org_shared":true,"is_member":true,"is_open":true,"last_read":"0000000000.000000","context_team_id":"E1","updated":1789571345593}`
	infoIM   = `{"id":"D9","is_im":true,"user":"U2","is_archived":false,"is_shared":true,"is_org_shared":true,"is_open":true,"last_read":"1787068717.126069","unread_count":0,"context_team_id":"E1","updated":1787068717149}`
)

func decodeInfo(t *testing.T, raw string) *slack.Channel {
	t.Helper()
	var ch slack.Channel
	if err := json.Unmarshal([]byte(raw), &ch); err != nil {
		t.Fatal(err)
	}
	return &ch
}

type sendFunc func(tea.Msg)

func (f sendFunc) Send(msg tea.Msg) { f(msg) }

// A group DM another user created mid-session: its messages arrived and
// were cached, but it never got a sidebar row.
func TestOnMessage_UnknownConversation_AddsItUnread(t *testing.T) {
	db := newTestDB(t)
	wctx := &WorkspaceContext{
		UserNames:         newUserNameStore(nil),
		UserNamesByHandle: map[string]string{},
	}
	var sent []string
	lookups := 0
	h := &rtmEventHandler{
		// The sidebar reads read state from the DB as soon as the row
		// arrives, and hides a never-opened group DM that is not unread.
		program: sendFunc(func(msg tea.Msg) {
			switch msg.(type) {
			case ui.ConversationOpenedMsg:
				s, _ := db.GetChannelReadState("G9")
				sent = append(sent, fmt.Sprintf("opened unread=%v", s.HasUnread))
			case ui.NewMessageMsg:
				sent = append(sent, "message")
			}
		}),
		db:              db,
		wsCtx:           wctx,
		workspaceID:     "T1",
		currentUserID:   "USELF",
		isActive:        func() bool { return true },
		activeChannelID: func() string { return "C1" },
		channelNames:    map[string]string{},
		channelTypes:    map[string]string{},
		resolveConversation: func(context.Context, string) (*slack.Channel, error) {
			lookups++
			return decodeInfo(t, infoMPIM), nil
		},
	}

	h.OnMessage("G9", "U2", "1.001", "hi", "", "", false, false, nil, slack.Blocks{}, nil, "", "")
	h.OnMessage("G9", "U2", "1.002", "again", "", "", false, false, nil, slack.Blocks{}, nil, "", "")

	if lookups != 1 {
		t.Errorf("lookups = %d, want 1", lookups)
	}
	if len(wctx.Channels) != 1 || wctx.Channels[0].ID != "G9" || wctx.Channels[0].Type != "group_dm" {
		t.Fatalf("Channels = %+v, want the group DM G9", wctx.Channels)
	}
	if want := []string{"opened unread=true", "message", "message"}; !slices.Equal(sent, want) {
		t.Errorf("sent = %q, want %q", sent, want)
	}
}

// A refusal or rate limit waits instead of costing a request per
// message; a network error retries on the very next message, which in a
// short burst may be the only one left.
func TestOnMessage_UnknownConversation_RetryDependsOnFailure(t *testing.T) {
	for _, tc := range []struct {
		name     string
		err      error
		backsOff bool
	}{
		{"timeout", context.DeadlineExceeded, false},
		{"refused", fmt.Errorf("getting conversation D9: %w", slack.SlackErrorResponse{Err: "enterprise_is_restricted"}), true},
		{"rate limited", fmt.Errorf("getting conversation D9: %w", &slack.RateLimitedError{RetryAfter: 30 * time.Second}), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wctx := &WorkspaceContext{
				UserNames:         newUserNameStore(nil),
				UserNamesByHandle: map[string]string{},
			}
			lookups := 0
			h := &rtmEventHandler{
				wsCtx:        wctx,
				workspaceID:  "T1",
				channelNames: map[string]string{},
				channelTypes: map[string]string{},
				resolveConversation: func(context.Context, string) (*slack.Channel, error) {
					lookups++
					if lookups == 1 {
						return nil, tc.err
					}
					return decodeInfo(t, infoIM), nil
				},
			}
			msg := func(ts string) {
				h.OnMessage("D9", "U2", ts, "hi", "", "", false, false, nil, slack.Blocks{}, nil, "", "")
			}

			msg("1.001")
			msg("1.002")
			if !tc.backsOff {
				if lookups != 2 || len(wctx.Channels) != 1 {
					t.Errorf("lookups = %d, Channels = %d; want 2 and the DM", lookups, len(wctx.Channels))
				}
				return
			}
			if lookups != 1 || len(wctx.Channels) != 0 {
				t.Fatalf("within the wait: lookups = %d, Channels = %d; want 1 and none", lookups, len(wctx.Channels))
			}
			h.lookupRetryAt["D9"] = time.Now().Add(-time.Second)
			msg("1.003")
			if lookups != 2 || len(wctx.Channels) != 1 || wctx.Channels[0].Type != "dm" {
				t.Errorf("after the wait: lookups = %d, Channels = %+v; want 2 and the DM D9", lookups, wctx.Channels)
			}
		})
	}
}

// subscribed=true is the case where reconstructing a missing row is
// legitimate: Slack says the user is subscribed, so a row the local
// cache has never seen is a gap in the cache, not a phantom.
func TestOnThreadMarked_AdvancesCursorWithoutTombstoning(t *testing.T) {
	db := newTestDB(t)
	h := &rtmEventHandler{
		db:          db,
		workspaceID: "T1",
		isActive:    func() bool { return true },
	}

	h.OnThreadMarked("C1", "1700000100.000000", "1700000150.000000", true)

	got, err := db.ListActiveThreadSubscriptions("T1")
	if err != nil {
		t.Fatalf("ListActiveThreadSubscriptions: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("want 1 active sub after thread_marked, got %d", len(got))
	}
	if got[0].ChannelID != "C1" || got[0].ThreadTS != "1700000100.000000" ||
		got[0].LastRead != "1700000150.000000" || !got[0].Active {
		t.Fatalf("subscription row mismatch: %+v", got[0])
	}

	// A later cursor move must advance last_read and leave the row
	// active. Writing `active` here used to tombstone the row, making
	// the thread disappear from the Threads list.
	h.OnThreadMarked("C1", "1700000100.000000", "1700000200.000000", true)
	got, err = db.ListActiveThreadSubscriptions("T1")
	if err != nil {
		t.Fatalf("ListActiveThreadSubscriptions: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("thread must stay in the list after being read, got %d active", len(got))
	}
	if got[0].LastRead != "1700000200.000000" {
		t.Errorf("LastRead = %q, want 1700000200.000000", got[0].LastRead)
	}
}

// An empty last_read would erase the read cursor and make the whole
// thread render unread. UpdateThreadLastRead does not reject it, so the
// handler must drop the event outright rather than persist or dispatch.
func TestOnThreadMarked_EmptyLastReadIsIgnored(t *testing.T) {
	db := newTestDB(t)
	if err := db.UpdateThreadLastRead("T1", "C1", "1700000100.000000", "1700000150.000000"); err != nil {
		t.Fatalf("UpdateThreadLastRead: %v", err)
	}
	h := &rtmEventHandler{
		db:          db,
		workspaceID: "T1",
		// The guard returns before the isActive check, which is the
		// first thing on the dispatch path. Failing here pins the
		// "skip the UI dispatch" half of the requirement; a nil
		// program would not, since OnThreadMarked nil-checks it.
		isActive: func() bool {
			t.Fatal("handler must return before reaching the dispatch path")
			return true
		},
	}

	h.OnThreadMarked("C1", "1700000100.000000", "", true)

	lastRead, err := db.GetThreadLastRead("T1", "C1", "1700000100.000000")
	if err != nil {
		t.Fatalf("GetThreadLastRead: %v", err)
	}
	if lastRead != "1700000150.000000" {
		t.Errorf("LastRead = %q, want the cursor left untouched at 1700000150.000000", lastRead)
	}
}

// slk's own subscriptions.thread.mark comes back as a thread_marked
// echo, so opening an unsubscribed thread from the messages pane
// reaches this handler. markThreadRead deliberately writes nothing for
// such a thread; inserting a row here would fabricate the active=1 row
// it refused to create and put a phantom entry in the Threads list.
// `subscribed` (Slack's subscription.active) is the signal that says
// which case this is.
func TestOnThreadMarked_UnsubscribedDoesNotCreateRow(t *testing.T) {
	db := newTestDB(t)
	h := &rtmEventHandler{
		db:          db,
		workspaceID: "T1",
		isActive:    func() bool { return true },
	}

	h.OnThreadMarked("C1", "1700000100.000000", "1700000150.000000", false)

	got, err := db.ListActiveThreadSubscriptions("T1")
	if err != nil {
		t.Fatalf("ListActiveThreadSubscriptions: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("want no active subscription rows for an unsubscribed thread, got %d: %+v", len(got), got)
	}
	// ListActiveThreadSubscriptions filters on active=1, so it would
	// also report 0 for a fabricated row that happened to be
	// tombstoned. Assert on the row itself: no cursor means no row.
	lastRead, err := db.GetThreadLastRead("T1", "C1", "1700000100.000000")
	if err != nil {
		t.Fatalf("GetThreadLastRead: %v", err)
	}
	if lastRead != "" {
		t.Errorf("GetThreadLastRead = %q, want \"\" — no row should have been created at all", lastRead)
	}
}

// The cursor is still the cursor: an existing row advances whether or
// not the event reports the user as subscribed. Only the missing-row
// case turns on `subscribed`.
func TestOnThreadMarked_UnsubscribedAdvancesExistingRow(t *testing.T) {
	db := newTestDB(t)
	if err := db.UpsertThreadSubscription("T1", "C1", "1700000100.000000", "1700000150.000000", true); err != nil {
		t.Fatalf("UpsertThreadSubscription: %v", err)
	}
	h := &rtmEventHandler{
		db:          db,
		workspaceID: "T1",
		isActive:    func() bool { return true },
	}

	h.OnThreadMarked("C1", "1700000100.000000", "1700000200.000000", false)

	got, err := db.ListActiveThreadSubscriptions("T1")
	if err != nil {
		t.Fatalf("ListActiveThreadSubscriptions: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("want the existing row still active, got %d rows", len(got))
	}
	if got[0].LastRead != "1700000200.000000" {
		t.Errorf("LastRead = %q, want 1700000200.000000", got[0].LastRead)
	}
}

// `active` is owned by thread_subscribed / thread_unsubscribed / the
// getView reconcile. Neither cursor writer may resurrect a tombstoned
// row, including the inserting one taken when subscribed=true.
func TestOnThreadMarked_SubscribedLeavesTombstonedRowTombstoned(t *testing.T) {
	db := newTestDB(t)
	if err := db.UpsertThreadSubscription("T1", "C1", "1700000100.000000", "1700000150.000000", false); err != nil {
		t.Fatalf("UpsertThreadSubscription: %v", err)
	}
	h := &rtmEventHandler{
		db:          db,
		workspaceID: "T1",
		isActive:    func() bool { return true },
	}

	h.OnThreadMarked("C1", "1700000100.000000", "1700000200.000000", true)

	got, err := db.ListActiveThreadSubscriptions("T1")
	if err != nil {
		t.Fatalf("ListActiveThreadSubscriptions: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("a tombstoned row must stay tombstoned, got %d active: %+v", len(got), got)
	}
	lastRead, err := db.GetThreadLastRead("T1", "C1", "1700000100.000000")
	if err != nil {
		t.Fatalf("GetThreadLastRead: %v", err)
	}
	if lastRead != "1700000200.000000" {
		t.Errorf("LastRead = %q, want the cursor advanced to 1700000200.000000", lastRead)
	}
}

func TestOnThreadSubscriptionChanged_UpsertsActive(t *testing.T) {
	db := newTestDB(t)
	h := &rtmEventHandler{
		db:          db,
		workspaceID: "T1",
		isActive:    func() bool { return true },
	}

	h.OnThreadSubscriptionChanged("C1", "1700000100.000000", "1700000150.000000", true)

	got, err := db.ListActiveThreadSubscriptions("T1")
	if err != nil {
		t.Fatalf("ListActiveThreadSubscriptions: %v", err)
	}
	if len(got) != 1 || got[0].ChannelID != "C1" || !got[0].Active {
		t.Fatalf("subscription row mismatch: %+v", got)
	}
}

func TestOnThreadSubscriptionChanged_TombstonesOnUnsubscribe(t *testing.T) {
	db := newTestDB(t)
	if err := db.UpsertThreadSubscription("T1", "C1", "1700000100.000000", "1700000150.000000", true); err != nil {
		t.Fatalf("UpsertThreadSubscription: %v", err)
	}
	h := &rtmEventHandler{
		db:          db,
		workspaceID: "T1",
		isActive:    func() bool { return true },
	}

	h.OnThreadSubscriptionChanged("C1", "1700000100.000000", "1700000150.000000", false)

	got, err := db.ListActiveThreadSubscriptions("T1")
	if err != nil {
		t.Fatalf("ListActiveThreadSubscriptions: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected 0 active after unsubscribe, got %d: %+v", len(got), got)
	}
}

// TestOnThreadMarked_PersistsOnInactiveWorkspace guards against the
// "missing unread thread" bug: when slk is connected to multiple
// workspaces and the user is focused on another one, an incoming
// thread_marked event on the inactive workspace must STILL be
// persisted to the local thread_subscriptions cache. Without this,
// switching to the inactive workspace later would show stale read
// state (and, for newly-unread threads, no unread indicator at all
// until the next reconnect-driven reconcile).
//
// This mirrors OnMessage / OnChannelMarked which both persist to the
// cache regardless of active-workspace state and only gate the UI
// dispatch on isActive.
func TestOnThreadMarked_PersistsOnInactiveWorkspace(t *testing.T) {
	db := newTestDB(t)
	h := &rtmEventHandler{
		db:          db,
		workspaceID: "T1",
		isActive:    func() bool { return false }, // inactive workspace
		// program intentionally nil: the handler must not need it to
		// persist the DB row.
	}

	h.OnThreadMarked("C1", "1700000100.000000", "1700000150.000000", true)

	got, err := db.ListActiveThreadSubscriptions("T1")
	if err != nil {
		t.Fatalf("ListActiveThreadSubscriptions: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("inactive workspace must still persist thread_marked; got %d active rows, want 1", len(got))
	}
	if got[0].ChannelID != "C1" || got[0].ThreadTS != "1700000100.000000" ||
		got[0].LastRead != "1700000150.000000" || !got[0].Active {
		t.Fatalf("subscription row mismatch on inactive workspace: %+v", got[0])
	}
}

// TestOnThreadMarked_InactiveWorkspaceRefreshesRail pins the send the
// inactive branch used to skip. The rail's thread half reads the
// last_read this handler just wrote, so a thread read in another
// client while the user is on a different workspace must reach the
// rail, and ReadStateChangedMsg is what notifyReadStateChanged answers
// to (the pattern refreshMutedForActive's inactive case uses). The
// active-only messages must still stay out: there is no list or badge
// on screen for this workspace.
func TestOnThreadMarked_InactiveWorkspaceRefreshesRail(t *testing.T) {
	db := newTestDB(t)
	sender := &captureSender{}
	h := &rtmEventHandler{
		db:          db,
		workspaceID: "T1",
		isActive:    func() bool { return false },
		program:     sender,
	}

	h.OnThreadMarked("C1", "1700000100.000000", "1700000150.000000", true)

	assertOnlyRailRefresh(t, sender.sent)
}

// TestOnThreadSubscriptionChanged_InactiveWorkspaceRefreshesRail is the
// same guard for thread_subscribed / thread_unsubscribed: an
// auto-subscription from an @-mention in an inactive workspace is a new
// subscribed thread the rail may need to light, and an unsubscribe one
// it may need to stop lighting.
func TestOnThreadSubscriptionChanged_InactiveWorkspaceRefreshesRail(t *testing.T) {
	db := newTestDB(t)
	sender := &captureSender{}
	h := &rtmEventHandler{
		db:          db,
		workspaceID: "T1",
		isActive:    func() bool { return false },
		program:     sender,
	}

	h.OnThreadSubscriptionChanged("C1", "1700000100.000000", "1700000150.000000", true)

	assertOnlyRailRefresh(t, sender.sent)
}

// assertOnlyRailRefresh checks that an inactive-workspace thread event
// dispatched exactly one ReadStateChangedMsg for T1 and nothing else.
func assertOnlyRailRefresh(t *testing.T, sent []tea.Msg) {
	t.Helper()
	if len(sent) != 1 {
		t.Fatalf("sent %d messages, want exactly one ReadStateChangedMsg: %+v", len(sent), sent)
	}
	rs, ok := sent[0].(ui.ReadStateChangedMsg)
	if !ok {
		t.Fatalf("sent %T, want ui.ReadStateChangedMsg", sent[0])
	}
	if rs.WorkspaceID != "T1" {
		t.Errorf("ReadStateChangedMsg.WorkspaceID = %q, want T1", rs.WorkspaceID)
	}
}

// TestOnThreadSubscriptionChanged_PersistsOnInactiveWorkspace guards
// against the same class of bug for thread_subscribed /
// thread_unsubscribed events. Without this, a thread the user just
// got @-mentioned in on an inactive workspace would never make it
// into the local thread_subscriptions table, and the threads view
// would silently omit it on next workspace switch.
func TestOnThreadSubscriptionChanged_PersistsOnInactiveWorkspace(t *testing.T) {
	db := newTestDB(t)
	h := &rtmEventHandler{
		db:          db,
		workspaceID: "T1",
		isActive:    func() bool { return false }, // inactive workspace
	}

	h.OnThreadSubscriptionChanged("C1", "1700000100.000000", "1700000150.000000", true)

	got, err := db.ListActiveThreadSubscriptions("T1")
	if err != nil {
		t.Fatalf("ListActiveThreadSubscriptions: %v", err)
	}
	if len(got) != 1 || got[0].ChannelID != "C1" || !got[0].Active {
		t.Fatalf("inactive workspace must still persist thread_subscribed; got %+v, want 1 active row", got)
	}
}

// TestMuteRefreshMsg pins which message a mute change posts: the active
// workspace gets its sidebar list swapped, an inactive one gets the
// read-state signal the rail, title and status hook re-derive from.
// The inactive case is the one that used to post nothing.
func TestMuteRefreshMsg(t *testing.T) {
	channels := []sidebar.ChannelItem{{ID: "C1", IsMuted: true}}

	msg := muteRefreshMsg(true, "T1", channels)
	sr, ok := msg.(ui.SectionsRefreshedMsg)
	if !ok {
		t.Fatalf("active: got %T, want ui.SectionsRefreshedMsg", msg)
	}
	if sr.TeamID != "T1" || len(sr.Channels) != 1 || !sr.Channels[0].IsMuted {
		t.Errorf("active: msg = %+v", sr)
	}
	sr.Channels[0].IsMuted = false
	if !channels[0].IsMuted {
		t.Error("active: the message shares the handler's slice; the App would be mutating wctx.Channels")
	}

	msg = muteRefreshMsg(false, "T1", channels)
	rs, ok := msg.(ui.ReadStateChangedMsg)
	if !ok {
		t.Fatalf("inactive: got %T, want ui.ReadStateChangedMsg", msg)
	}
	if rs.WorkspaceID != "T1" {
		t.Errorf("inactive: WorkspaceID = %q, want T1", rs.WorkspaceID)
	}
}

// capturedMentionAttachmentsJSON: the attachments of Slackbot's "not in
// this channel" ephemeral, captured from the web client (placeholder IDs).
const capturedMentionAttachmentsJSON = `[{"callback_id":"consistentephemeralmentions_U0EXAMPLE01_1791541429559219_0",
 "fallback":"You may want to invite them.","id":1,"actions":[
 {"id":"1","name":"invite","text":"Add Them","type":"button","value":"invite","style":""},
 {"id":"2","name":"ignore","text":"Dismiss","type":"button","value":"ignore","style":""},
 {"id":"3","name":"dont-show-again","text":"Don't Show Again","type":"button","value":"dont-show-again","style":""}]}]`

func ephemeralFixture(t *testing.T) slackclient.EphemeralMessage {
	t.Helper()
	var atts []slack.Attachment
	if err := json.Unmarshal([]byte(capturedMentionAttachmentsJSON), &atts); err != nil {
		t.Fatal(err)
	}
	return slackclient.EphemeralMessage{
		ChannelID: "C1", UserID: "USLACKBOT", BotID: "B01", Username: "slackbot",
		TS: "1791541429.559220", Subtype: "bot_message",
		Text:        "You mentioned <@U0EXAMPLE01>, but they’re not in this private channel.",
		Attachments: atts,
		ActionIDs:   [][]string{{"1", "2", "3"}},
	}
}

// Slack never returns an ephemeral from history: a cached copy would be
// a ghost row, and a moved watermark or unread flag would point at a
// message Slack does not know. It goes to the UI and nowhere else.
func TestOnEphemeralMessage_DisplaysButTouchesNoDurableState(t *testing.T) {
	db := newTestDB(t)
	_ = db.UpsertChannel(cache.Channel{ID: "C1", WorkspaceID: "T1", Name: "general", Type: "channel"})
	var sent []ui.NewMessageMsg
	h := &rtmEventHandler{
		program: sendFunc(func(msg tea.Msg) {
			if m, ok := msg.(ui.NewMessageMsg); ok {
				sent = append(sent, m)
			}
		}),
		db:              db,
		wsCtx:           &WorkspaceContext{},
		workspaceID:     "T1",
		currentUserID:   "USELF",
		isActive:        func() bool { return true },
		activeChannelID: func() string { return "C1" },
		channelNames:    map[string]string{},
		channelTypes:    map[string]string{},
	}

	h.OnEphemeralMessage(ephemeralFixture(t))

	if _, err := db.GetMessage("C1", "1791541429.559220"); err == nil {
		t.Error("the ephemeral was cached")
	}
	if ts := db.GetChannelLatestSyncedTS("C1"); ts != "" {
		t.Errorf("latest_synced_ts = %q, want it untouched", ts)
	}
	if s, _ := db.GetChannelReadState("C1"); s.HasUnread {
		t.Error("has_unread set by an ephemeral")
	}
	if len(sent) != 1 {
		t.Fatalf("sent %d NewMessageMsg, want 1", len(sent))
	}
	item := sent[0].Message
	if sent[0].ChannelID != "C1" || !item.Ephemeral || item.TS != "1791541429.559220" {
		t.Errorf("sent %+v, want an ephemeral item for C1", sent[0])
	}
	if item.BotID != "B01" {
		t.Errorf("BotID = %q, want B01", item.BotID)
	}
	if len(item.LegacyAttachments) != 1 || len(item.LegacyAttachments[0].Actions) != 3 {
		t.Fatalf("legacy attachments = %+v", item.LegacyAttachments)
	}
	if got := item.LegacyAttachments[0].Actions[1]; got.ID != "2" || got.Name != "ignore" {
		t.Errorf("Actions[1] = %+v, want id 2 from the raw frame", got)
	}
}

func TestOnUserTyping_PreservesScope(t *testing.T) {
	var sent []tea.Msg
	h := &rtmEventHandler{
		program:     sendFunc(func(msg tea.Msg) { sent = append(sent, msg) }),
		workspaceID: "T1",
	}
	h.OnUserTyping("C1", "U1", "1791541429.559220")
	h.OnUserTyping("C1", "U1", "")

	want := []ui.UserTypingMsg{
		{ChannelID: "C1", UserID: "U1", WorkspaceID: "T1", ThreadTS: "1791541429.559220"},
		{ChannelID: "C1", UserID: "U1", WorkspaceID: "T1"},
	}
	if len(sent) != len(want) {
		t.Fatalf("sent %d messages, want %d: %+v", len(sent), len(want), sent)
	}
	for i := range want {
		if got, ok := sent[i].(ui.UserTypingMsg); !ok || got != want[i] {
			t.Errorf("sent[%d] = %#v, want %#v", i, sent[i], want[i])
		}
	}
}

// A bot's working indicator reaches the UI tagged with the workspace
// it came from, the empty status that clears it included.
func TestOnAssistantStatus_SendsBotStatus(t *testing.T) {
	var sent []tea.Msg
	h := &rtmEventHandler{
		program:     sendFunc(func(msg tea.Msg) { sent = append(sent, msg) }),
		workspaceID: "T1",
	}
	h.OnAssistantStatus(slackclient.AssistantStatus{ChannelID: "C1", ThreadTS: "100.1", BotUserID: "UBOT", Status: "Thinking..."})
	h.OnAssistantStatus(slackclient.AssistantStatus{ChannelID: "C1", ThreadTS: "100.1", BotUserID: "UBOT"})

	want := []tea.Msg{
		ui.BotStatusMsg{WorkspaceID: "T1", ChannelID: "C1", ThreadTS: "100.1", BotUserID: "UBOT", Status: "Thinking..."},
		ui.BotStatusMsg{WorkspaceID: "T1", ChannelID: "C1", ThreadTS: "100.1", BotUserID: "UBOT"},
	}
	if len(sent) != len(want) {
		t.Fatalf("sent %d messages, want %d: %+v", len(sent), len(want), sent)
	}
	for i := range want {
		if sent[i] != want[i] {
			t.Errorf("sent[%d] = %#v, want %#v", i, sent[i], want[i])
		}
	}
}

// An app slk has never seen must not stay "U… is working...": its
// status asks for its name, which reaches the UI as UserResolvedMsg.
func TestOnAssistantStatus_ResolvesAnUnknownApp(t *testing.T) {
	db := newTestDB(t)
	watch := newResolvedWatch(1, func(m ui.UserResolvedMsg) bool { return m.UserID == "UBOT" })
	batcher := &fakeBatcher{res: []edge.User{edgeUserRecord("UBOT", "atlas", "Atlas", "", "T1", 1, true)}}
	wctx := &WorkspaceContext{TeamID: "T1", UserNames: newUserNameStore(nil)}
	wctx.UserResolver = newUserResolver("T1", nil, db, nil, watch.send, batcher, nil)
	wctx.UserResolver.names = wctx.UserNames
	h := &rtmEventHandler{workspaceID: "T1", wsCtx: wctx, db: db, userNames: wctx.UserNames}

	h.OnAssistantStatus(slackclient.AssistantStatus{ChannelID: "C1", ThreadTS: "100.1", BotUserID: "UBOT", Status: "Thinking..."})

	<-watch.done // no timeout: a resolver never asked hangs, and go test names the test
	for _, m := range watch.messages() {
		if u, ok := m.(ui.UserResolvedMsg); ok && u.UserID == "UBOT" && u.DisplayName != "Atlas" {
			t.Errorf("UBOT resolved as %q, want Atlas", u.DisplayName)
		}
	}
}

func TestOnAssistantStatus_KnownAppIsNotLookedUp(t *testing.T) {
	db := newTestDB(t)
	batcher := &fakeBatcher{}
	wctx := &WorkspaceContext{TeamID: "T1", UserNames: newUserNameStore(map[string]string{"UBOT": "Atlas"})}
	wctx.UserResolver = newUserResolver("T1", nil, db, nil, nil, batcher, nil)
	h := &rtmEventHandler{workspaceID: "T1", wsCtx: wctx, db: db, userNames: wctx.UserNames}

	h.OnAssistantStatus(slackclient.AssistantStatus{ChannelID: "C1", ThreadTS: "100.1", BotUserID: "UBOT", Status: "Thinking..."})

	r := wctx.UserResolver
	r.pendingMu.Lock()
	queued, armed := len(r.pending), r.flushTimer != nil
	r.pendingMu.Unlock()
	if queued != 0 || armed {
		t.Errorf("a named app queued %d lookup(s) (flush armed: %v), want none", queued, armed)
	}
}

func TestOnEphemeralMessage_InactiveWorkspaceDrops(t *testing.T) {
	sent := 0
	h := &rtmEventHandler{
		program:  sendFunc(func(tea.Msg) { sent++ }),
		wsCtx:    &WorkspaceContext{},
		isActive: func() bool { return false },
	}
	h.OnEphemeralMessage(ephemeralFixture(t))
	if sent != 0 {
		t.Errorf("sent %d messages for an inactive workspace, want 0", sent)
	}
}

// Ids are positional and best-effort: a frame with fewer or more ids
// than parsed actions must not panic or shift ids onto the wrong button.
func TestApplyActionIDs_Misaligned(t *testing.T) {
	atts := []blockkit.LegacyAttachment{
		{Actions: []blockkit.LegacyAction{{Name: "a"}, {Name: "b"}}},
		{Actions: []blockkit.LegacyAction{{Name: "c"}}},
	}
	applyActionIDs(atts, [][]string{{"1"}})
	if atts[0].Actions[0].ID != "1" || atts[0].Actions[1].ID != "" || atts[1].Actions[0].ID != "" {
		t.Errorf("short ids: %+v", atts)
	}
	applyActionIDs(atts, [][]string{{"1", "2", "3"}, {"4", "5"}, {"6"}})
	if atts[0].Actions[1].ID != "2" || atts[1].Actions[0].ID != "4" {
		t.Errorf("long ids: %+v", atts)
	}
	applyActionIDs(nil, [][]string{{"1"}}) // must not panic
}
