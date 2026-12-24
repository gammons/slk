package main

import (
	"errors"
	"testing"
	"time"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ui"
)

func TestDraftService_RoutesByWorkspace(t *testing.T) {
	api := &fakeDraftAPI{}
	router := newWorkspaceRouter()
	router.Add(&WorkspaceContext{TeamID: "T1", Drafts: newDraftEngine(api, "T1")})
	svc := draftService(router)
	res, err := svc.Save(core.DraftKey{TeamID: "T1", ChannelID: "C1"}, "hi", time.Time{}, nil)
	if err != nil || res.Draft.ID != "Dr1" {
		t.Fatalf("save = %+v, %v", res, err)
	}
	if _, err := svc.Load("T9"); err == nil {
		t.Error("unknown workspace loaded")
	}
	if err := svc.Discard(core.DraftKey{TeamID: "T9"}); err == nil {
		t.Error("unknown workspace discarded")
	}
}

func TestDraftService_SchedulesAndDiscardsOnlyAttachedDraftInOriginWorkspace(t *testing.T) {
	const attached = `{"id":"DrAttached","last_updated_ts":"1893456000.0","destinations":[{"channel_id":"C1","thread_ts":"10.5"}]}`
	const scheduled = `{"id":"DrScheduled","is_from_composer":true,"date_scheduled":1893528245,"destinations":[{"channel_id":"C1","thread_ts":"10.5","broadcast":true}]}`
	const remote = `{"id":"DrSlackUI","is_from_composer":true,"date_scheduled":1893528245,"destinations":[{"channel_id":"C1","thread_ts":"10.5"}]}`
	origin := newFakeSlack(t, map[string]string{
		"/api/drafts.create": `{"ok":true,"draft":` + scheduled + `}`,
		"/api/drafts.list":   `{"ok":true,"drafts":[` + attached + `,` + scheduled + `,` + remote + `]}`,
		"/api/drafts.delete": `{"ok":true}`,
	})
	other := newFakeSlack(t, nil)
	router := newWorkspaceRouter()
	c := newTestClient(t, origin.Server)
	router.Add(&WorkspaceContext{TeamID: "T1", Client: c, Drafts: newDraftEngine(c, "T1")})
	active := &WorkspaceContext{TeamID: "T2", Client: newTestClient(t, other.Server)}
	router.Add(active)
	router.Set(active)
	key := core.DraftKey{TeamID: "T1", ChannelID: "C1", ThreadTS: "10.5"}
	svc := draftService(router)
	at := time.Unix(1893528245, 0)
	dr, err := svc.Schedule(key, "hello", at, true)
	if err != nil || dr.ID != "DrScheduled" || dr.Key != key || !dr.Scheduled.Equal(at) || dr.Writable() {
		t.Fatalf("schedule = %+v, %v", dr, err)
	}
	rows, err := svc.Load("T1")
	if err != nil || len(rows) != 3 || rows[2].ID != "DrSlackUI" {
		t.Fatalf("refresh = %+v, %v", rows, err)
	}
	cleanup := core.DraftCleanup{ScheduledID: dr.ID, ObservedID: rows[0].ID, ObservedRevision: rows[0].Revision}
	if _, err := svc.CleanScheduledDraft(key, cleanup); err != nil {
		t.Fatal(err)
	}
	if len(origin.reqs) != 4 || len(other.reqs) != 0 {
		t.Fatalf("requests: %d origin, %d active workspace; want 4 and 0", len(origin.reqs), len(other.reqs))
	}
	create := origin.requestTo(t, "/api/drafts.create").form
	if create.Get("_x_reason") != "schedule-draft" || create.Get("date_scheduled") != "1893528245" ||
		create.Get("destinations") != `[{"channel_id":"C1","thread_ts":"10.5","broadcast":true}]` {
		t.Errorf("schedule form = %v", create)
	}
	discard := origin.requestTo(t, "/api/drafts.delete").form
	if discard.Get("draft_id") != "DrAttached" || discard.Get("_x_reason") != "MessageInput:updateDraft" {
		t.Errorf("delete form = %v, want only attached draft deleted", discard)
	}
	if _, err := svc.Schedule(core.DraftKey{TeamID: "T9", ChannelID: "C1"}, "hello", at, false); err == nil {
		t.Error("scheduled to a workspace that is not present")
	}
}

func TestDraftService_ScheduleReportsSlackRefusal(t *testing.T) {
	srv := newFakeSlack(t, map[string]string{"/api/drafts.create": `{"ok":false,"error":"time_too_far"}`})
	router := newWorkspaceRouter()
	c := newTestClient(t, srv.Server)
	router.Add(&WorkspaceContext{TeamID: "T1", Client: c, Drafts: newDraftEngine(c, "T1")})
	_, err := draftService(router).Schedule(core.DraftKey{TeamID: "T1", ChannelID: "C1"}, "hello", time.Unix(1893528245, 0), false)
	var refusal *core.DraftScheduleRefusedError
	if !errors.As(err, &refusal) || refusal.Code != "time_too_far" {
		t.Fatalf("schedule refusal = %v", err)
	}
}

func TestOnConnect_AsksForDrafts(t *testing.T) {
	sender := &captureSender{}
	h := &rtmEventHandler{program: sender, workspaceID: "T1",
		wsCtx: &WorkspaceContext{TeamID: "T1", Drafts: newDraftEngine(&fakeDraftAPI{}, "T1")}}
	h.askForDrafts()
	found := false
	for _, m := range sender.sent {
		if m == (ui.DraftsStaleMsg{TeamID: "T1"}) {
			found = true
		}
	}
	if !found {
		t.Errorf("sent %v, want DraftsStaleMsg{T1}", sender.sent)
	}
	off := &captureSender{}
	(&rtmEventHandler{program: off, workspaceID: "T1", wsCtx: &WorkspaceContext{TeamID: "T1"}}).askForDrafts()
	if len(off.sent) != 0 {
		t.Errorf("sync off sent %v", off.sent)
	}
}
