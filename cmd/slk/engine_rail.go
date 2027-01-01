package main

import (
	"slices"
	"sync"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/ui"
	"github.com/gammons/slk/internal/ui/workspace"
)

// railMerger builds the one workspace rail from every engine's entries,
// in engine order. An engine reports its own entries alone (a
// WorkspacesChangedMsg replaces the whole rail), so each engine's
// messages go through sender, which swaps its entries in and sends the
// merged rail instead.
type railMerger struct {
	mu    sync.Mutex
	parts [][]workspace.WorkspaceItem
}

func newRailMerger(engines int) *railMerger {
	return &railMerger{parts: make([][]workspace.WorkspaceItem, engines)}
}

// set records engine i's entries without sending anything, for the rail
// the App starts with.
func (m *railMerger) set(i int, items []workspace.WorkspaceItem) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.mergeLocked(i, items)
}

// mergeLocked records engine i's entries and returns the merged rail, a
// new slice the caller may hand to the UI.
func (m *railMerger) mergeLocked(i int, items []workspace.WorkspaceItem) []workspace.WorkspaceItem {
	m.parts[i] = slices.Clone(items)
	return slices.Concat(m.parts...)
}

// sender wraps send for engine i: its rail changes become the merged
// rail; every other message passes through. The merged rail is sent
// under the lock: each one replaces the last, so an older merge arriving
// second would drop another engine's new entries.
func (m *railMerger) sender(i int, send func(tea.Msg)) func(tea.Msg) {
	return func(msg tea.Msg) {
		if wc, ok := msg.(ui.WorkspacesChangedMsg); ok {
			m.mu.Lock()
			defer m.mu.Unlock()
			msg = ui.WorkspacesChangedMsg{Items: m.mergeLocked(i, wc.Items)}
		}
		send(msg)
	}
}
