package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/gammons/slk/internal/demo"
	"github.com/gammons/slk/internal/ui"
)

func TestSchedulePromptQueuesAndListsSlackDraft(t *testing.T) {
	sendAt := time.Now().UTC().Truncate(time.Second).Add(24 * time.Hour)
	var mu sync.Mutex
	var creates, lists int
	var scheduled json.RawMessage
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/api/drafts.create":
			creates++
			if err := r.ParseForm(); err != nil {
				t.Error(err)
			}
			if r.Form.Get("date_scheduled") != strconv.FormatInt(sendAt.Unix(), 10) ||
				r.Form.Get("destinations") != `[{"channel_id":"C0GENERAL"}]` ||
				r.Form.Get("is_from_composer") != "true" || !strings.Contains(r.Form.Get("blocks"), "hello from slk") {
				t.Error("drafts.create did not schedule the composed text for #general at the requested second")
			}
			var err error
			scheduled, err = json.Marshal(map[string]any{
				"id": "DrSLK", "date_scheduled": sendAt.Unix(), "is_from_composer": true,
				"destinations": json.RawMessage(r.Form.Get("destinations")), "blocks": json.RawMessage(r.Form.Get("blocks")),
			})
			if err != nil {
				t.Error(err)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "draft": scheduled})
		case "/api/drafts.list":
			lists++
			other := json.RawMessage(`{"id":"DrSLACK","date_scheduled":1893585845,"is_from_composer":true,"destinations":[{"channel_id":"C0GENERAL"}],"blocks":[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"scheduled in Slack"}]}]}]}`)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "drafts": []json.RawMessage{scheduled, other}})
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	d, err := demo.New("hero", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	app := ui.NewApp()
	d.Install(app)
	deliverDemo(t, app, tea.WindowSizeMsg{Width: 140, Height: 40}, 0)
	var teamID string
	for _, msg := range d.StartupMsgs() {
		if ready, ok := msg.(ui.WorkspaceReadyMsg); ok && ready.InitialActive {
			teamID = ready.TeamID
		}
		deliverDemo(t, app, msg, 0)
	}
	client := newTestClient(t, server)
	router := newWorkspaceRouter()
	router.Add(&WorkspaceContext{TeamID: teamID, Client: client, Drafts: newDraftEngine(client, teamID)})
	// The UI's originating workspace, not the backend's active one, owns the write.
	router.Set(&WorkspaceContext{TeamID: "TOTHER"})
	app.SetDraftService(draftService(router))
	for _, r := range "ihello from slk" {
		app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	app.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	command := func(line string) {
		for _, r := range line {
			app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		}
		deliverDemo(t, app, tea.KeyPressMsg{Code: tea.KeyEnter}, 0)
	}
	command(":schedule " + sendAt.Format(time.RFC3339))
	mu.Lock()
	gotCreates := creates
	mu.Unlock()
	if gotCreates != 1 {
		t.Fatalf("drafts.create requests = %d, want one", gotCreates)
	}
	if frame := ansi.Strip(app.View().Content); !strings.Contains(frame, "Scheduled for ") {
		t.Fatalf("no confirmed scheduling toast:\n%s", frame)
	}
	command(":drafts")
	frame := ansi.Strip(app.View().Content)
	mu.Lock()
	gotLists := lists
	mu.Unlock()
	if gotLists < 2 || !strings.Contains(frame, "hello from slk") || !strings.Contains(frame, "scheduled in Slack") {
		t.Fatalf(":drafts did not show both scheduled rows after refresh:\n%s", frame)
	}
}
