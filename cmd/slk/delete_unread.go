package main

import (
	"sync"
	"time"

	"github.com/gammons/slk/internal/cache"
	"github.com/gammons/slk/internal/debuglog"
	"github.com/gammons/slk/internal/ui"
)

// deleteRecheckDelay lets a burst of deletes share one client.counts call.
const deleteRecheckDelay = time.Second

// unreadRecheck re-reads unread state from client.counts after a message
// is deleted: Slack sends no *_marked event for that, and the cache may
// not hold every unread message, so it cannot answer by itself.
type unreadRecheck struct {
	mu       sync.Mutex
	pending  map[string]bool // waiting for the next request
	inflight map[string]bool // covered by the request now running
	running  bool
}

// superseded is called before writing newer read state for channelID, so a
// request already in flight cannot overwrite it. The channel is asked about
// again.
func (u *unreadRecheck) superseded(channelID string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.inflight[channelID] {
		delete(u.inflight, channelID)
		u.pending[channelID] = true
	}
}

// recheckUnread queues channelID if the cache shows it unread.
func (h *rtmEventHandler) recheckUnread(channelID string) {
	if h.counts == nil {
		return
	}
	state, err := h.db.GetChannelReadState(channelID)
	if err != nil || !state.HasUnread {
		return
	}
	u := &h.recheck
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.pending == nil {
		u.pending = map[string]bool{}
	}
	u.pending[channelID] = true
	if !u.running {
		u.running = true
		go h.runUnreadRecheck()
	}
}

func (h *rtmEventHandler) runUnreadRecheck() {
	u := &h.recheck
	for {
		time.Sleep(h.recheckDelay)
		u.mu.Lock()
		u.inflight, u.pending = u.pending, map[string]bool{}
		u.mu.Unlock()

		unreads, _, _, err := h.counts.GetUnreadCounts()

		u.mu.Lock()
		var changed []string
		switch {
		case err != nil:
			debuglog.Cache("delete recheck: team=%s counts err=%v", h.workspaceID, err)
		case len(unreads) > 0: // an empty snapshot says nothing
			// A channel the snapshot does not name is read, the same
			// contract ReplaceWorkspaceReadState relies on.
			fresh := map[string]cache.ChannelReadStateUpdate{}
			for _, c := range unreads {
				fresh[c.ChannelID] = cache.ChannelReadStateUpdate{HasUnread: c.HasUnread, MentionCount: c.MentionCount}
			}
			var updates []cache.ChannelReadStateUpdate
			for id := range u.inflight {
				// Read while the request ran: leave it read.
				if state, err := h.db.GetChannelReadState(id); err != nil || !state.HasUnread {
					continue
				}
				up := fresh[id]
				up.ChannelID = id
				updates = append(updates, up)
				changed = append(changed, id)
			}
			if err := h.db.BatchUpdateChannelReadState(updates); err != nil {
				debuglog.Cache("delete recheck: team=%s write err=%v", h.workspaceID, err)
				changed = nil
			}
		}
		u.inflight = nil
		done := len(u.pending) == 0
		u.running = !done
		u.mu.Unlock()

		if h.program != nil {
			for _, id := range changed {
				h.program.Send(ui.ReadStateChangedMsg{WorkspaceID: h.workspaceID, ChannelID: id})
			}
		}
		if done {
			return
		}
	}
}
