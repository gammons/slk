package main

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/gammons/slk/internal/core"
	slackclient "github.com/gammons/slk/internal/slack"
)

// recordingSaver counts SavePendingTheme calls and hands out drafts.
type recordingSaver struct {
	saves  int
	drafts []core.DraftChange
	finish func(context.Context)
}

func (r *recordingSaver) SavePendingTheme() { r.saves++ }
func (r *recordingSaver) FinishPendingSchedules(ctx context.Context) {
	if r.finish != nil {
		r.finish(ctx)
	}
}
func (r *recordingSaver) UnsyncedDrafts() []core.DraftChange { return r.drafts }

// A slow schedule must not consume the flush deadline. Other unsynced
// drafts are saved after the wait, on a fresh budget.
func TestShutdown_SlowScheduleLeavesTheFlushItsOwnDeadline(t *testing.T) {
	prevWait, prevFlush := shutdownScheduleWait, shutdownFlushBudget
	shutdownScheduleWait = 30 * time.Millisecond
	shutdownFlushBudget = 2 * time.Second
	t.Cleanup(func() {
		shutdownScheduleWait = prevWait
		shutdownFlushBudget = prevFlush
	})

	api := &fakeDraftAPI{}
	eng := newDraftEngine(api, "T1")
	router := newWorkspaceRouter()
	router.Add(&WorkspaceContext{TeamID: "T1", Drafts: eng})
	app := &recordingSaver{drafts: []core.DraftChange{{
		Key:    core.DraftKey{TeamID: "T1", ChannelID: "C2"},
		Text:   "typed elsewhere",
		Edited: time.UnixMilli(7),
	}}}
	app.finish = func(ctx context.Context) { <-ctx.Done() }

	start := time.Now()
	shutdown(app, router)
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("shutdown took %v, want the short schedule wait plus a fast flush", elapsed)
	}
	want := "[create C2 typed elsewhere]"
	if got := fmt.Sprint(api.Calls()); got != want {
		t.Errorf("calls = %s, want %s", got, want)
	}
}

// TestShutdown_SavesPendingTheme pins the exit flush: a theme cycle
// saves only after a pause, so shutdown must save one still pending.
func TestShutdown_SavesPendingTheme(t *testing.T) {
	app := &recordingSaver{}
	shutdown(app, newWorkspaceRouter())
	if app.saves != 1 {
		t.Errorf("SavePendingTheme called %d times, want 1", app.saves)
	}
}

func TestFlushDrafts_SavesAndDiscardsThroughEachWorkspace(t *testing.T) {
	api := &fakeDraftAPI{}
	eng := newDraftEngine(api, "T1")
	_, _ = eng.Save(context.Background(), draftDest{channelID: "C2"}, "old", time.Time{}, nil)
	router := newWorkspaceRouter()
	router.Add(&WorkspaceContext{TeamID: "T1", Drafts: eng})
	flushDrafts(context.Background(), router, []core.DraftChange{
		{Key: core.DraftKey{TeamID: "T1", ChannelID: "C1"}, Text: "typed", Edited: time.UnixMilli(7)},
		{Key: core.DraftKey{TeamID: "T1", ChannelID: "C2"}},
		{Key: core.DraftKey{TeamID: "T9", ChannelID: "C1"}, Text: "unknown workspace"},
	})
	want := "[create C2 old create C1 typed delete Dr1]"
	if got := fmt.Sprint(api.Calls()); got != want {
		t.Errorf("calls = %s, want %s", got, want)
	}
}

// The quit flush must not wait out a save already in flight for the same
// conversation (that save runs under its own, much longer draftTimeout):
// flushDrafts's own ctx deadline bounds it instead.
func TestFlushDrafts_BoundedByDeadlineWhenASaveIsInFlight(t *testing.T) {
	release := make(chan struct{})
	entered := make(chan struct{})
	api := &fakeDraftAPI{}
	api.create = func(w slackclient.DraftWrite) (slackclient.Draft, error) {
		close(entered)
		<-release
		return attached("Dr1", w.ChannelID, w.ThreadTS, "1.0"), nil
	}
	eng := newDraftEngine(api, "T1")
	router := newWorkspaceRouter()
	router.Add(&WorkspaceContext{TeamID: "T1", Drafts: eng})

	done := make(chan struct{})
	go func() {
		_, _ = eng.Save(context.Background(), draftDest{channelID: "C1"}, "in flight", time.Time{}, nil)
		close(done)
	}()
	<-entered

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	flushDrafts(ctx, router, []core.DraftChange{
		{Key: core.DraftKey{TeamID: "T1", ChannelID: "C1"}, Text: "typed at quit", Edited: time.UnixMilli(7)},
	})
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("flushDrafts took %v, want bounded by its ctx deadline, not the in-flight save", elapsed)
	}

	close(release)
	<-done
}

// A UI Load holding the engine's load semaphore in the middle of its
// ListDrafts call must not make the quit flush wait out that call: the
// flush reaches reload too, through create's attached_draft_exists
// recovery (called while holding the conversation's lock), and the
// wait for the load semaphore must honour flushDrafts's own short
// deadline the same way the per-conversation lock does.
func TestFlushDrafts_BoundedByDeadlineWhileALoadHoldsTheListLock(t *testing.T) {
	release := make(chan struct{})
	entered := make(chan struct{})
	api := &fakeDraftAPI{}
	api.list = func() ([]slackclient.Draft, error) {
		close(entered)
		<-release
		return nil, nil
	}
	api.create = func(w slackclient.DraftWrite) (slackclient.Draft, error) {
		return slackclient.Draft{}, rejected("attached_draft_exists")
	}
	eng := newDraftEngine(api, "T1")
	router := newWorkspaceRouter()
	router.Add(&WorkspaceContext{TeamID: "T1", Drafts: eng})

	loadDone := make(chan struct{})
	go func() {
		_, _ = eng.Load(context.Background())
		close(loadDone)
	}()
	<-entered // the Load now holds the load semaphore, blocked in ListDrafts

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	flushDrafts(ctx, router, []core.DraftChange{
		{Key: core.DraftKey{TeamID: "T1", ChannelID: "C1"}, Text: "typed at quit", Edited: time.UnixMilli(7)},
	})
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("flushDrafts took %v, want bounded by its ctx deadline, not the Load's ListDrafts call", elapsed)
	}

	close(release)
	<-loadDone
}
