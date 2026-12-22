package main

import (
	"sync"
	"time"

	"github.com/gammons/slk/internal/cache"
	"github.com/gammons/slk/internal/debuglog"
	slackclient "github.com/gammons/slk/internal/slack"
	"github.com/gammons/slk/internal/ui"
)

// deleteRecheckDelay lets a burst of deletes share one client.counts call.
const deleteRecheckDelay = time.Second

// unreadRecheck re-reads unread state from client.counts after a message
// is deleted: Slack sends no *_marked event for that, and the cache may
// not hold every unread message, so it cannot answer by itself.
type unreadRecheck struct {
	counts reconnectClient // nil disables the recheck
	delay  time.Duration

	mu      sync.Mutex
	pending map[string]bool // channel IDs for the next request
	running bool
}

// recheckUnread queues channelID after deletedTS was deleted from it,
// unless that message cannot have been what makes it unread.
func (h *rtmEventHandler) recheckUnread(channelID, deletedTS string) {
	if h.recheck.counts == nil {
		return
	}
	state, err := h.db.GetChannelReadState(channelID)
	if err != nil || !state.HasUnread || deletedTS < state.LastReadTS {
		return
	}
	h.queueUnreadRecheck(channelID)
}

func (h *rtmEventHandler) queueUnreadRecheck(channelIDs ...string) {
	u := &h.recheck
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.pending == nil {
		u.pending = map[string]bool{}
	}
	for _, id := range channelIDs {
		u.pending[id] = true
	}
	if !u.running {
		u.running = true
		go h.runUnreadRecheck()
	}
}

// runUnreadRecheck sends one request per delay until nothing is queued.
func (h *rtmEventHandler) runUnreadRecheck() {
	u := &h.recheck
	for {
		time.Sleep(u.delay)
		u.mu.Lock()
		ids := u.pending
		u.pending = nil
		u.running = len(ids) > 0
		u.mu.Unlock()
		if len(ids) == 0 {
			return
		}
		h.queueUnreadRecheck(h.applyUnreadCounts(ids)...)
	}
}

// applyUnreadCounts asks client.counts about the channels in ids that are
// still unread and writes its answer. It returns the channels whose read
// state changed while the request ran: the answer may predate the change,
// so they need a new one.
func (h *rtmEventHandler) applyUnreadCounts(ids map[string]bool) (overtaken []string) {
	before := map[string]cache.ReadState{}
	for id := range ids {
		if state, err := h.db.GetChannelReadState(id); err == nil && state.HasUnread {
			before[id] = state
		}
	}
	if len(before) == 0 {
		return nil
	}

	unreads, _, _, err := h.recheck.counts.GetUnreadCounts()
	if err != nil {
		debuglog.Cache("delete recheck: team=%s counts err=%v", h.workspaceID, err)
		return nil
	}
	answer := make(map[string]slackclient.UnreadInfo, len(unreads))
	for _, c := range unreads {
		answer[c.ChannelID] = c
	}

	wrote := false
	for id, old := range before {
		c, named := answer[id]
		if !named {
			// Not named means read, but only for this workspace's own
			// channels, as in ReplaceWorkspaceReadState: on a grid this
			// socket also delivers events for a sibling's channels.
			if ch, err := h.db.GetChannel(id); err != nil || ch.WorkspaceID != h.workspaceID {
				continue
			}
		}
		ok, err := h.db.ReplaceChannelReadState(id, old, c.HasUnread, c.MentionCount)
		switch {
		case err != nil:
			debuglog.Cache("delete recheck: team=%s channel=%s write err=%v", h.workspaceID, id, err)
		case ok:
			wrote = true
		default:
			overtaken = append(overtaken, id)
		}
	}
	if wrote && h.program != nil {
		h.program.Send(ui.ReadStateChangedMsg{WorkspaceID: h.workspaceID})
	}
	return overtaken
}
