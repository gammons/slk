package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/demo"
	slackclient "github.com/gammons/slk/internal/slack"
	"github.com/gammons/slk/internal/slackhttp"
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

func TestScheduledCleanupAfterLostAutosave(t *testing.T) {
	for _, tt := range []struct {
		name                                 string
		quit, remote, retry, early, sameText bool
		olderCreation, differentClient, skew bool
		sameSecondEdit, saveOnQuit           bool
	}{
		{name: "busy refresh before lost response"},
		{name: "quit before response or refresh", quit: true},
		{name: "quit saves newer text before queued cleanup runs", saveOnQuit: true},
		{name: "tick before any refresh", early: true},
		{name: "newer remote revision", remote: true},
		{name: "newer revision with the same text", remote: true, sameText: true},
		{name: "unrelated draft edited during lost response", remote: true, sameText: true, olderCreation: true},
		{name: "another client created the same text in the same second", remote: true, sameText: true, differentClient: true},
		{name: "another client edited the draft within its creation second", remote: true, sameText: true, sameSecondEdit: true},
		{name: "server clock ahead of client", skew: true},
		{name: "failed refresh and cleanup", retry: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				at := time.Now().Truncate(time.Second).Add(time.Hour)
				var attached, scheduled json.RawMessage
				var failList, failDelete bool
				var schedules, saves, deletes int
				allowSaveResponse := make(chan struct{})
				released := false
				releaseSave := func() {
					if !released {
						close(allowSaveResponse)
						released = true
					}
				}
				defer releaseSave()
				handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if err := r.ParseForm(); err != nil {
						t.Error(err)
					}
					switch r.URL.Path {
					case "/api/drafts.create":
						row := map[string]any{
							"destinations": json.RawMessage(r.Form.Get("destinations")),
							"blocks":       json.RawMessage(r.Form.Get("blocks")),
						}
						if r.Form.Get("date_scheduled") == "" {
							saves++
							if !strings.Contains(r.Form.Get("blocks"), `"user_id":"U1234"`) {
								t.Error("autosave did not translate the mention to Slack wire form")
							}
							row["id"] = "DrAutosave"
							row["client_msg_id"] = r.Form.Get("client_msg_id")
							row["date_created"] = time.Now().Unix()
							row["last_updated_ts"] = fmt.Sprintf("%d.%06d", time.Now().Unix(), time.Now().Nanosecond()/1000)
							if tt.skew {
								row["date_created"] = time.Now().Unix() + 30
								row["last_updated_ts"] = fmt.Sprintf("%d.123456", time.Now().Unix()+30)
							}
							attached, _ = json.Marshal(row)
							<-allowSaveResponse
							fmt.Fprint(w, `{"ok":`) // Slack committed the write, but the client cannot read the response.
							return
						}
						schedules++
						row["id"], row["is_from_composer"], row["date_scheduled"] = "DrScheduled", true, at.Unix()
						scheduled, _ = json.Marshal(row)
						_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "draft": scheduled})
					case "/api/drafts.update":
						if !tt.saveOnQuit || r.Form.Get("draft_id") != "DrAutosave" {
							t.Error("unexpected draft update")
							return
						}
						var row map[string]json.RawMessage
						if err := json.Unmarshal(attached, &row); err != nil {
							t.Error(err)
							return
						}
						row["blocks"] = json.RawMessage(r.Form.Get("blocks"))
						row["last_updated_ts"] = json.RawMessage(`"1900000000.123456"`)
						attached, _ = json.Marshal(row)
						_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "draft": attached})
					case "/api/drafts.list":
						if failList {
							failList = false
							fmt.Fprint(w, `{"ok":false,"error":"internal_error"}`)
							return
						}
						var rows []json.RawMessage
						for _, dr := range []json.RawMessage{scheduled, attached} {
							if dr != nil {
								rows = append(rows, dr)
							}
						}
						_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "drafts": rows})
					case "/api/drafts.delete":
						deletes++
						if r.Form.Get("draft_id") != "DrAutosave" || tt.remote {
							t.Errorf("unexpected draft deletion: %q", r.Form.Get("draft_id"))
						}
						if failDelete {
							failDelete = false
							fmt.Fprint(w, `{"ok":false,"error":"internal_error"}`)
							return
						}
						attached = nil
						fmt.Fprint(w, `{"ok":true}`)
					default:
						t.Errorf("unexpected request: %s", r.URL.Path)
						http.NotFound(w, r)
					}
				})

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
				client := slackclient.NewClient("xoxc-test", "d-cookie")
				client.HTTPClient().Transport.(*slackhttp.BrowserTransport).Inner = handlerTransport{handler}
				router := newWorkspaceRouter()
				router.Add(&WorkspaceContext{TeamID: teamID, Client: client, Drafts: newDraftEngine(client, teamID)})
				app.SetDraftService(draftService(router))
				app.SetUserNames(map[string]string{"U1234": "Ada"})
				for _, r := range "ihello from lost autosave @Ada" {
					app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
				}
				app.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
				app.Update(tea.KeyPressMsg{Code: tea.KeyEscape})

				_, load := app.Update(ui.DraftsStaleMsg{TeamID: teamID})
				_, tick := app.Update(load())
				_, tick = app.Update(tick())
				_, batch := app.Update(tick())
				cmds := batch().(tea.BatchMsg)
				saved := make(chan tea.Msg, 1)
				go func() { saved <- cmds[0]() }()
				synctest.Wait()
				nextTick := cmds[1]
				if saves != 1 || attached == nil {
					t.Fatal("first autosave did not reach Slack")
				}

				for _, r := range ":schedule " + at.Format(time.RFC3339) {
					app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
				}
				_, schedule := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
				_, refresh := app.Update(schedule())
				if tt.remote {
					// Slack kept the same ID but another device wrote a newer revision.
					var row map[string]json.RawMessage
					if err := json.Unmarshal(attached, &row); err != nil {
						t.Fatal(err)
					}
					if tt.differentClient {
						row["client_msg_id"] = json.RawMessage(`"00000000-0000-4000-8000-000000000009"`)
					} else if tt.sameSecondEdit {
						row["client_last_updated_ts"] = json.RawMessage(fmt.Sprintf(`"%d.000000"`, time.Now().UnixMilli()+1))
						row["last_updated_ts"] = json.RawMessage(fmt.Sprintf(`"%d.123456"`, time.Now().Unix()))
					} else if tt.olderCreation {
						row["date_created"] = json.RawMessage(strconv.FormatInt(time.Now().Unix()-10, 10))
					} else {
						row["last_updated_ts"] = json.RawMessage(fmt.Sprintf(`"%d.123456"`, time.Now().Unix()+1))
					}
					if !tt.sameText {
						row["blocks"] = json.RawMessage(`[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"newer remote draft"}]}]}]`)
					}
					attached, _ = json.Marshal(row)
				}
				if tt.quit {
					changes := app.UnsyncedDrafts()
					flushed := make(chan struct{})
					go func() {
						flushDrafts(t.Context(), router, changes)
						close(flushed)
					}()
					synctest.Wait()
					releaseSave()
					<-flushed
					<-saved
				} else {
					if !tt.early {
						failList = tt.retry
						app.Update(refresh().(tea.BatchMsg)[0]()) // The second command expires the toast.
					}
					releaseSave()
					app.Update(<-saved)
					var lateLoad tea.Msg
					if !tt.early {
						// Read again after the old save stopped blocking restoration.
						_, reload := app.Update(ui.DraftsStaleMsg{TeamID: teamID})
						app.Update(reload())
						if frame := ansi.Strip(app.View().Content); strings.Contains(frame, "hello from lost autosave") {
							t.Error("refresh restored the scheduled text into the composer")
						}
						if tt.saveOnQuit {
							_, tickBatch := app.Update(nextTick())
							queuedCleanup := tickBatch().(tea.BatchMsg)[0]
							for _, r := range "ikeep this newer draft" {
								app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
							}
							flushDrafts(t.Context(), router, app.UnsyncedDrafts())
							if !strings.Contains(string(attached), "keep this newer draft") {
								t.Fatal("quit did not save the new text")
							}
							queuedCleanup()
							if deletes != 0 || !strings.Contains(string(attached), "keep this newer draft") {
								t.Fatal("delayed cleanup deleted the new revision saved at quit")
							}
							return
						}
						if !tt.remote {
							_, outstanding := app.Update(ui.DraftsStaleMsg{TeamID: teamID})
							lateLoad = outstanding()
						}
					}
					// Also make the cleanup's own recheck fail once, independent of the UI load.
					failList, failDelete = tt.retry, tt.retry
					tickMsg := nextTick()
					for range 9 {
						_, next := app.Update(tickMsg)
						tickMsg = next()
						if cmds, ok := tickMsg.(tea.BatchMsg); ok {
							for _, cmd := range cmds[:len(cmds)-1] {
								app.Update(cmd())
							}
							tickMsg = cmds[len(cmds)-1]()
						}
					}
					if lateLoad != nil {
						app.Update(lateLoad)
						if frame := ansi.Strip(app.View().Content); strings.Contains(frame, "hello from lost autosave") {
							t.Error("late listing restored the cleaned autosave")
						}
					}
				}
				if schedules != 1 || saves != 1 || scheduled == nil {
					t.Errorf("writes = %d schedules, %d autosaves; want one of each", schedules, saves)
				}
				if tt.remote {
					if deletes != 0 || attached == nil {
						t.Fatal("cleanup failed to preserve the newer remote draft")
					}
				} else if attached != nil || deletes == 0 || (tt.retry && deletes < 2) {
					t.Errorf("attached autosave remains or cleanup did not retry: %d deletes, attached=%t", deletes, attached != nil)
				}
			})
		})
	}
}

func TestScheduledCleanupAfterLostUpdate(t *testing.T) {
	const draft = `{"id":"DrAttached","last_updated_ts":"1700000000.000100","destinations":[{"channel_id":"C1"}],"blocks":[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"hello"}]}]}]}`
	for _, tt := range []struct {
		name, clientEdit string
		delete           bool
	}{
		{"own update", "1700000000123.000000", true},
		{"different edit within the same second", "1700000000124.000000", false},
		{"unknown revision", "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var row slackclient.Draft
			if err := json.Unmarshal([]byte(draft), &row); err != nil {
				t.Fatal(err)
			}
			deleted := false
			api := &fakeDraftAPI{
				list: func() ([]slackclient.Draft, error) { return []slackclient.Draft{row}, nil },
				update: func(_ string, _ slackclient.DraftWrite) (slackclient.Draft, error) {
					if err := json.Unmarshal([]byte(`{"client_last_updated_ts":"`+tt.clientEdit+`","last_updated_ts":"1700000000.200000"}`), &row); err != nil {
						t.Fatal(err)
					}
					return slackclient.Draft{}, context.DeadlineExceeded
				},
				delete: func(id string) error { deleted = id == row.ID; return nil },
			}
			engine := newDraftEngine(api, "T1")
			engine.now = func() time.Time { return time.UnixMilli(1700000000200) }
			if _, err := engine.Load(t.Context()); err != nil {
				t.Fatal(err)
			}
			if _, err := engine.Save(t.Context(), c1, "hello", time.UnixMilli(1700000000123), nil); err == nil {
				t.Fatal("expected a lost response")
			}
			remaining, err := engine.CleanScheduledDraft(t.Context(), c1, core.DraftCleanup{ScheduledID: "DrScheduled"})
			if err != nil || deleted != tt.delete || (remaining.ID == row.ID) == tt.delete {
				t.Errorf("cleanup: deleted=%v, remaining=%q, err=%v; want delete=%v", deleted, remaining.ID, err, tt.delete)
			}
		})
	}
}
