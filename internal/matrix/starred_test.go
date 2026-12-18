//go:build goolm && sqlite_fts5

package matrix

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	tea "charm.land/bubbletea/v2"
	"go.mau.fi/gomuks/pkg/hicli/database"
	"go.mau.fi/gomuks/pkg/hicli/jsoncmd"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"github.com/gammons/slk/internal/ids"
	"github.com/gammons/slk/internal/ui"
	"github.com/gammons/slk/internal/ui/sidebar"
)

func starTagContent(starred bool) json.RawMessage {
	tags := event.Tags{}
	if starred {
		tags[event.RoomTagFavourite] = event.TagMetadata{Order: json.Number("0.5")}
	}
	raw, err := json.Marshal(event.TagEventContent{Tags: tags})
	if err != nil {
		panic(err)
	}
	return raw
}

func TestStarredRoomsPersistAndLoad(t *testing.T) {
	b := spacesBackend(t)
	ctx := context.Background()
	if err := b.cli.DB.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.cli.DB.Close() })
	if err := b.ensureStarredTable(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := b.cli.DB.Exec(ctx,
		`INSERT OR IGNORE INTO `+starredTable+` (room_id) VALUES (?)`, "!home"); err != nil {
		t.Fatal(err)
	}
	if err := b.loadStarred(ctx); err != nil {
		t.Fatal(err)
	}
	if !b.isStarred("!home") {
		t.Fatal("expected !home to be starred")
	}
	if b.isStarred("!general") {
		t.Fatal("expected !general not to be starred")
	}
	item, ok := b.channelItem(b.rooms["!home"])
	if !ok || !item.IsStarred {
		t.Fatalf("channel item = %+v, ok=%v; want starred", item, ok)
	}
}

func TestStarredLoadFromTagsAndLiveSync(t *testing.T) {
	b := spacesBackend(t)
	ctx := context.Background()
	if err := b.cli.DB.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.cli.DB.Close() })
	if err := b.ensureStarredTable(ctx); err != nil {
		t.Fatal(err)
	}
	if err := b.cli.DB.Room.CreateRow(ctx, "!home"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.cli.DB.AccountData.PutRoom(ctx, testMe, "!home",
		event.AccountDataRoomTags, starTagContent(true)); err != nil {
		t.Fatal(err)
	}
	b.loadStarredFromTags(ctx)
	if !b.isStarred("!home") {
		t.Fatal("m.favourite in hicli account data was not loaded")
	}

	var mu sync.Mutex
	var sent []tea.Msg
	b.SetSender(func(msg tea.Msg) {
		mu.Lock()
		sent = append(sent, msg)
		mu.Unlock()
	})
	syncTag := func(starred bool) []sidebar.ChannelItem {
		t.Helper()
		mu.Lock()
		sent = nil
		mu.Unlock()
		b.handleSync(&jsoncmd.SyncComplete{Rooms: map[id.RoomID]*jsoncmd.SyncRoom{
			"!home": {
				Meta: b.rooms["!home"],
				AccountData: map[event.Type]*database.AccountData{
					event.AccountDataRoomTags: {
						RoomID:  "!home",
						Type:    event.AccountDataRoomTags.Type,
						Content: starTagContent(starred),
					},
				},
			},
		}})
		mu.Lock()
		defer mu.Unlock()
		for _, m := range sent {
			if r, ok := m.(ui.SectionsRefreshedMsg); ok {
				return r.Channels
			}
		}
		return nil
	}
	if got := syncTag(true); got != nil {
		t.Errorf("unchanged star refreshed the sidebar: %v", got)
	}
	got := syncTag(false)
	if len(got) != 1 || got[0].ID != "!home" || got[0].IsStarred {
		t.Errorf("unstar: refreshed with %+v, want !home unstarred", got)
	}
	got = syncTag(true)
	if len(got) != 1 || !got[0].IsStarred {
		t.Errorf("star from another client: refreshed with %+v", got)
	}
}

func TestSetStarredWritesMatrixTag(t *testing.T) {
	b := spacesBackend(t)
	ctx := context.Background()
	if err := b.cli.DB.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.cli.DB.Close() })
	if err := b.ensureStarredTable(ctx); err != nil {
		t.Fatal(err)
	}

	type tagRequest struct{ method, path string }
	reqs := make(chan tagRequest, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		reqs <- tagRequest{method: r.Method, path: r.URL.Path}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{}"))
	}))
	defer srv.Close()
	cli, err := mautrix.NewClient(srv.URL, testMe, "token")
	if err != nil {
		t.Fatal(err)
	}
	cli.DefaultHTTPRetries = 0
	b.cli.Client = cli

	msg := b.setStarred(ids.TeamID(testMe), ids.ChannelID("!home"), true)()
	gotMsg, ok := msg.(ui.ChannelStarSetMsg)
	if !ok || gotMsg.Err != nil {
		t.Fatalf("star result = %T %+v", msg, msg)
	}
	if gotMsg.ChannelID != "!home" || !gotMsg.Starred {
		t.Errorf("star result = %+v", gotMsg)
	}
	req := <-reqs
	if req.method != http.MethodPut || !strings.HasSuffix(req.path, "/rooms/!home/tags/m.favourite") {
		t.Errorf("star request = %s %s", req.method, req.path)
	}
	if !b.isStarred("!home") {
		t.Fatal("room not starred locally")
	}

	msg = b.setStarred(ids.TeamID(testMe), ids.ChannelID("!home"), false)()
	if gotMsg, ok := msg.(ui.ChannelStarSetMsg); !ok || gotMsg.Err != nil {
		t.Fatalf("unstar result = %T %+v", msg, msg)
	}
	req = <-reqs
	if req.method != http.MethodDelete || !strings.HasSuffix(req.path, "/rooms/!home/tags/m.favourite") {
		t.Errorf("unstar request = %s %s", req.method, req.path)
	}
	if b.isStarred("!home") {
		t.Fatal("room still starred locally")
	}
}
