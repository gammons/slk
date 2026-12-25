//go:build goolm && sqlite_fts5

package matrix

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/rs/zerolog"
	"go.mau.fi/gomuks/pkg/hicli/database"
	"go.mau.fi/gomuks/pkg/hicli/jsoncmd"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"github.com/gammons/slk/internal/ids"
	"github.com/gammons/slk/internal/ui"
)

func TestChannelItemCarriesRoomTopic(t *testing.T) {
	b := spacesBackend(t)
	t.Cleanup(func() { _ = b.cli.DB.Close() })
	topic := "Ship the release"
	b.rooms["!general"].Topic = &topic
	spaceTopic := "Space topic"
	b.rooms["!slack"].Topic = &spaceTopic

	byID := map[string]string{}
	for _, it := range b.channelList("") {
		byID[it.ID] = it.Topic
	}
	if got := byID["!general"]; got != topic {
		t.Errorf("!general topic = %q, want %q", got, topic)
	}
	if got := byID["!home"]; got != "" {
		t.Errorf("!home topic = %q, want empty", got)
	}
	if _, ok := byID["!slack"]; ok {
		t.Error("space !slack listed as a channel")
	}
}

func TestLiveTopicSyncEmitsUpdatedItem(t *testing.T) {
	b := spacesBackend(t)
	t.Cleanup(func() { _ = b.cli.DB.Close() })
	oldTopic := "Old topic"
	b.rooms["!home"].Topic = &oldTopic
	spaceTopic := "Old space topic"
	b.rooms["!slack"].Topic = &spaceTopic

	var mu sync.Mutex
	var sent []tea.Msg
	b.SetSender(func(msg tea.Msg) {
		mu.Lock()
		sent = append(sent, msg)
		mu.Unlock()
	})

	updatedHome := *b.rooms["!home"]
	newTopic := "New topic"
	updatedHome.Topic = &newTopic
	updatedSpace := *b.rooms["!slack"]
	newSpaceTopic := "New space topic"
	updatedSpace.Topic = &newSpaceTopic
	b.handleSync(&jsoncmd.SyncComplete{Rooms: map[id.RoomID]*jsoncmd.SyncRoom{
		"!home":  {Meta: &updatedHome},
		"!slack": {Meta: &updatedSpace},
	}})

	mu.Lock()
	defer mu.Unlock()
	var opened []ui.ConversationOpenedMsg
	for _, msg := range sent {
		if o, ok := msg.(ui.ConversationOpenedMsg); ok {
			opened = append(opened, o)
		}
	}
	if len(opened) != 1 {
		t.Fatalf("got %d ConversationOpenedMsgs, want 1: %+v", len(opened), opened)
	}
	if opened[0].Item.ID != "!home" || opened[0].Item.Topic != newTopic {
		t.Errorf("opened item = %+v, want !home with topic %q", opened[0].Item, newTopic)
	}
}

func TestFinderItemsCarryRoomTopic(t *testing.T) {
	b := spacesBackend(t)
	t.Cleanup(func() { _ = b.cli.DB.Close() })
	// !general is in !slack; the active workspace defaults to Home.
	topic := "Finder room topic"
	b.rooms["!general"].Topic = &topic

	b.mu.Lock()
	finder := b.finderItemsLocked()
	b.mu.Unlock()
	byID := map[string]string{}
	for _, it := range finder {
		byID[it.ID] = it.Topic
	}
	if got := byID["!general"]; got != topic {
		t.Errorf("finder !general topic = %q, want %q", got, topic)
	}
}

// A topic change in a room outside the active space must still refresh
// the finder row and any open header, without adding it to the sidebar.
func TestLiveTopicSyncUpdatesFinderItemOutsideActiveSpace(t *testing.T) {
	b := spacesBackend(t)
	t.Cleanup(func() { _ = b.cli.DB.Close() })
	oldTopic := "Old topic"
	b.rooms["!general"].Topic = &oldTopic

	var mu sync.Mutex
	var sent []tea.Msg
	b.SetSender(func(msg tea.Msg) {
		mu.Lock()
		sent = append(sent, msg)
		mu.Unlock()
	})

	updatedGeneral := *b.rooms["!general"]
	newTopic := "New topic outside active space"
	updatedGeneral.Topic = &newTopic
	b.handleSync(&jsoncmd.SyncComplete{Rooms: map[id.RoomID]*jsoncmd.SyncRoom{
		"!general": {Meta: &updatedGeneral},
	}})

	mu.Lock()
	defer mu.Unlock()
	var updates []ui.ChannelFinderItemUpdatedMsg
	for _, msg := range sent {
		if _, ok := msg.(ui.ConversationOpenedMsg); ok {
			t.Errorf("room outside the active workspace must not open into the sidebar: %T", msg)
		}
		if u, ok := msg.(ui.ChannelFinderItemUpdatedMsg); ok {
			updates = append(updates, u)
		}
	}
	if len(updates) != 1 {
		t.Fatalf("got %d ChannelFinderItemUpdatedMsgs, want 1: %+v", len(updates), updates)
	}
	if updates[0].Item.ID != "!general" || updates[0].Item.Topic != newTopic {
		t.Errorf("updated finder item = %+v, want !general with topic %q", updates[0].Item, newTopic)
	}
}

func TestRoomInfo(t *testing.T) {
	b, err := Open(filepath.Join(t.TempDir(), "matrix.db"), make([]byte, 32), zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.cli.DB.Close() })
	ctx := context.Background()
	if err := b.cli.DB.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	b.cli.Account = &database.Account{UserID: testMe}
	if err := b.cli.DB.Room.CreateRow(ctx, "!room"); err != nil {
		t.Fatal(err)
	}
	name, topic := "general", "Ship <v2> & tell <https://example.com|label>"
	b.rooms["!room"] = &database.Room{ID: "!room", Name: &name, Topic: &topic}

	addState := func(evtID id.EventID, user id.UserID, typ event.Type, stateKey string, at time.Time, content any, membership event.Membership) {
		t.Helper()
		raw, err := json.Marshal(content)
		if err != nil {
			t.Fatal(err)
		}
		key := stateKey
		evt := database.MautrixToEvent(&event.Event{
			ID: evtID, RoomID: "!room", Sender: user, Type: typ, StateKey: &key,
			Timestamp: at.UnixMilli(), Content: event.Content{VeryRaw: raw},
		})
		rowID, err := b.cli.DB.Event.Upsert(ctx, evt)
		if err != nil {
			t.Fatal(err)
		}
		if err := b.cli.DB.CurrentState.Set(ctx, "!room", typ, stateKey, rowID, membership); err != nil {
			t.Fatal(err)
		}
	}
	created := time.Date(2024, 1, 2, 12, 0, 0, 0, time.UTC)
	addState("$create", testMe, event.StateCreate, "", created, map[string]any{"creator": testMe}, "")
	for _, member := range []id.UserID{testMe, "@bob:example.com"} {
		addState(id.EventID("$join-"+member), member, event.StateMember, string(member), created.Add(time.Second),
			map[string]any{"membership": "join"}, event.MembershipJoin)
	}
	addState("$left", "@gone:example.com", event.StateMember, "@gone:example.com", created.Add(time.Second),
		map[string]any{"membership": "leave"}, event.MembershipLeave)

	got, err := b.roomInfo(ctx, ids.TeamID(testMe), ids.ChannelID("!room"))
	if err != nil {
		t.Fatal(err)
	}
	// ChannelInfo.Topic is Slack mrkdwn; literal &, < and > must be
	// wire-escaped so the info dialog renders them unchanged.
	wantTopic := "Ship &lt;v2&gt; &amp; tell &lt;https://example.com|label&gt;"
	if got.Topic != wantTopic {
		t.Errorf("Topic = %q, want %q", got.Topic, wantTopic)
	}
	if got.Members != 2 {
		t.Errorf("Members = %d, want 2", got.Members)
	}
	if !got.Created.Equal(created) {
		t.Errorf("Created = %v, want %v", got.Created, created)
	}
	if _, err := b.roomInfo(ctx, ids.TeamID(testMe), ids.ChannelID("!missing")); err == nil {
		t.Error("missing room returned no error")
	}
	space := &database.Room{ID: "!space", Topic: &topic, CreationContent: &event.CreateEventContent{Type: event.RoomTypeSpace}}
	b.rooms["!space"] = space
	if _, err := b.roomInfo(ctx, ids.TeamID(testMe), ids.ChannelID("!space")); err == nil {
		t.Error("space returned info")
	}
}
