// internal/ui/reducer_activity.go
//
// Activity-view reducer for App.Update. Modeled on reducer_threads.go's
// ThreadsView arms — the Activity view mirrors the Threads view. Six arms:
//
//	ActivityViewActivatedMsg  - user opened the Activity view (sidebar
//	                            row or :activity): switch view + focus,
//	                            mark the sidebar Activity row active,
//	                            and kick a feed fetch.
//	ActivityListLoadedMsg     - feed fetch returned: push items into
//	                            the view, refresh the sidebar unread
//	                            badge, and kick
//	                            a second fetch to hydrate message bodies
//	                            (activity.feed returns refs only).
//	ActivityBodiesLoadedMsg   - messages.list hydration returned: install
//	                            the bodies (team-guarded) via SetBodies so
//	                            rows show what the activity actually was.
//	ActivityToggleUnreadMsg   - flip the unread-only filter and re-fetch
//	                            with the new flag (the server filters).
//	ActivityReadSetMsg        - Slack answered a read-state change: send
//	                            the newest state if the user changed it
//	                            meanwhile; on error, undo to the state
//	                            Slack holds and toast.
//	ActivityClearedMsg        - Slack answered a clear: on error, put the
//	                            item and the badge back and toast.
//	ActivitySelectedMsg       - user pressed Enter on a row: open the
//	                            underlying thread (ThreadTS set) or the
//	                            channel message (jump to TS), reusing
//	                            the existing thread-open / permalink-jump
//	                            helpers. An item with no channel is
//	                            marked read and explained with a toast.
package ui

import (
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ids"
)

// activityRefs groups a page of activity items' (channel, ts) refs by
// channel for a single batched messages.list hydration. Items with no
// channel or ts are skipped; duplicate ts within a channel are de-duped.
func activityRefs(items []core.ActivityItem) map[string][]string {
	seen := map[string]map[string]bool{}
	refs := map[string][]string{}
	for _, it := range items {
		if it.ChannelID == "" || it.TS == "" {
			continue
		}
		if seen[it.ChannelID] == nil {
			seen[it.ChannelID] = map[string]bool{}
		}
		if seen[it.ChannelID][it.TS] {
			continue
		}
		seen[it.ChannelID][it.TS] = true
		refs[it.ChannelID] = append(refs[it.ChannelID], it.TS)
	}
	return refs
}

// activityFeedPageLimit is the number of items requested per
// activity.feed page. Matches the desktop client's default page size.
const activityFeedPageLimit = 50

// fetchActivity requests teamID's Activity list under the view's current
// filter. Requests are numbered because Slack may answer them in any
// order.
func (a *App) fetchActivity(teamID string) tea.Cmd {
	a.activityRequests++
	activity, unreadOnly, request := a.activity, a.activityView.UnreadOnly(), a.activityRequests
	return func() tea.Msg {
		msg := activity.Fetch(ids.TeamID(teamID), activityFeedPageLimit, unreadOnly)
		if list, ok := msg.(ActivityListLoadedMsg); ok {
			list.request = request
			return list
		}
		return msg
	}
}

// clearedActivity is an Activity item the user cleared.
type clearedActivity struct {
	feedTS string
	// confirmed is set once Slack accepted the clear, and lastRequest is
	// the newest list request made by then: only the answers up to it can
	// be from before the clear.
	confirmed   bool
	lastRequest int
}

// activityRead tracks one Activity item's read-state requests to Slack.
// At most one is in flight per item: two concurrent requests could reach
// Slack in either order and leave it holding the older state.
type activityRead struct {
	team      ids.TeamID // the workspace the item belongs to
	item      core.ActivityItem
	want      bool // the read state the user asked for last
	confirmed bool // the read state Slack holds, as far as we know
	inFlight  bool
}

// activityReadKey scopes an Activity item key to its workspace.
func activityReadKey(teamID, itemKey string) string {
	return teamID + "\x00" + itemKey
}

// setActivityItemRead applies an Activity item's new read state at once
// (its dot and the sidebar badge) and returns the command that asks
// Slack for it, or nil when a request for the item is already in flight:
// the ActivityReadSetMsg arm sends the newest state when that returns,
// and undoes the change if Slack refuses.
func (a *App) setActivityItemRead(it core.ActivityItem, read bool) tea.Cmd {
	if a.activeTeamID == "" {
		return nil
	}
	a.activityView.SetItemRead(it.Key, read)
	a.adjustActivityBadge(a.activeTeamID, read)

	k := activityReadKey(a.activeTeamID, it.Key)
	r := a.activityReads[k]
	if r == nil {
		if a.activityReads == nil {
			a.activityReads = map[string]*activityRead{}
		}
		r = &activityRead{team: ids.TeamID(a.activeTeamID), item: it, confirmed: !it.IsUnread}
		a.activityReads[k] = r
	}
	r.want = read
	if r.inFlight {
		return nil
	}
	return a.sendActivityRead(r)
}

// adjustActivityBadge nudges teamID's Activity badge by one item in the
// direction of read: the badge shows the workspace's total unread
// activity, so reading an item must drop it by one (and un-reading
// restore it) without waiting for the server's badge_counts_updated
// recalculation to echo the new total. Workspaces with no stored total
// (grid-restricted members, whose counts call fails) keep their zero
// badge: there is no number to adjust.
func (a *App) adjustActivityBadge(teamID string, read bool) {
	if _, ok := a.activityBadgeTotals[teamID]; !ok {
		return
	}
	if read {
		a.activityBadgeTotals[teamID]--
	} else {
		a.activityBadgeTotals[teamID]++
	}
	if teamID == a.activeTeamID {
		a.sidebar.SetActivityUnreadCount(a.activityBadgeTotals[teamID])
	}
}

// sendActivityRead starts r's request for its wanted state, in r's own
// workspace whichever one is on screen.
func (a *App) sendActivityRead(r *activityRead) tea.Cmd {
	r.inFlight = true
	activity := a.activity
	team, it, read := r.team, r.item, r.want
	return func() tea.Msg { return activity.SetRead(team, it, read) }
}

// clearSelectedActivity takes the selected item off the list and the
// badge at once and asks Slack to clear it; the ActivityClearedMsg arm
// undoes that if Slack refuses.
func (a *App) clearSelectedActivity() tea.Cmd {
	it, ok := a.activityView.SelectedItem()
	if !ok || a.activeTeamID == "" {
		return nil
	}
	cmd := teaCmd(a.activity.Clear(ids.TeamID(a.activeTeamID), it))
	if cmd == nil {
		return toastWithClear(a, "Clearing activity is not available here", 3*time.Second)
	}
	k := activityReadKey(a.activeTeamID, it.Key)
	if a.activityCleared == nil {
		a.activityCleared = map[string]clearedActivity{}
	}
	a.activityCleared[k] = clearedActivity{feedTS: it.FeedTS}
	// Clearing also marks the item read, so a read change still under way
	// has nothing left to undo if it fails.
	delete(a.activityReads, k)
	a.activityView.RemoveItem(it.Key)
	if it.IsUnread {
		a.adjustActivityBadge(a.activeTeamID, true)
	}
	return cmd
}

// dropClearedActivity returns list's items without the ones the user has
// cleared since Slack may have put it together. The feed_ts must match: new
// activity brings a cleared item back under the same key. A list requested
// after Slack confirmed a clear is right about that item, so the clear is
// forgotten.
func (a *App) dropClearedActivity(list ActivityListLoadedMsg) []core.ActivityItem {
	for k, c := range a.activityCleared {
		if c.confirmed && list.request > c.lastRequest {
			delete(a.activityCleared, k)
		}
	}
	if len(a.activityCleared) == 0 {
		return list.Items
	}
	return slices.DeleteFunc(slices.Clone(list.Items), func(it core.ActivityItem) bool {
		c, ok := a.activityCleared[activityReadKey(list.TeamID, it.Key)]
		return ok && c.feedTS == it.FeedTS
	})
}

// activateUnopenableActivity is Enter on an item with no conversation (a
// Slack reminder, or a type slk does not know): there is nothing to
// open, so acknowledge it by marking it read, and say why nothing
// opened.
func (a *App) activateUnopenableActivity(it core.ActivityItem) tea.Cmd {
	text := "slk can't open this activity item yet"
	if it.Type == "saved_reminder" {
		text = "Reminder: open Slack to see it"
	}
	toast := toastWithClear(a, text, 3*time.Second)
	if !it.IsUnread {
		return toast
	}
	return tea.Batch(a.setActivityItemRead(it, true), toast)
}

var reduceActivity reducerFunc = func(a *App, msg tea.Msg) (tea.Cmd, bool) {
	switch m := msg.(type) {
	case ActivityViewActivatedMsg:
		a.view = ViewActivity
		a.sidebar.SetActivityActive()
		if !m.KeepFocus {
			a.focusedPanel = PanelMessages
		}
		if a.activeTeamID == "" {
			return nil, true
		}
		// Activation is a single event -- fire the fetch immediately so
		// the feed populates without artificial delay. The unread-only
		// flag lives on the view; the server does the filtering.
		return a.fetchActivity(a.activeTeamID), true

	case ActivityToggleUnreadMsg:
		_ = m
		// Flip the unread-only filter and re-fetch so the server
		// re-filters. The view only tracks the flag; it does no
		// client-side filtering.
		a.activityView.ToggleUnreadOnly()
		if a.activeTeamID == "" {
			return nil, true
		}
		return a.fetchActivity(a.activeTeamID), true

	case ActivityListLoadedMsg:
		if m.TeamID != a.activeTeamID {
			return nil, true
		}
		if m.request < a.activityShown {
			return nil, true
		}
		a.activityShown = m.request
		a.activityView.SetItems(a.dropClearedActivity(m))
		// No badge write here: the badge is the workspace's total
		// unread activity (ActivityBadgeUpdatedMsg), not the loaded
		// page's unread count - the page holds only the newest items,
		// so its count undercounts and jumps whenever the unread
		// filter re-fetches with a different page.
		// activity.feed returns refs only. Kick a second fetch to hydrate
		// the message bodies (mention text, reply, reacted-to message, DM)
		// so rows show what the activity actually was.
		refs := activityRefs(m.Items)
		if len(refs) == 0 {
			return nil, true
		}
		activity := a.activity
		team := ids.TeamID(a.activeTeamID)
		return func() tea.Msg { return activity.Hydrate(team, refs) }, true

	case ActivityBadgeUpdatedMsg:
		if a.activityBadgeTotals == nil {
			a.activityBadgeTotals = make(map[string]int)
		}
		// slk's own reads adjust the total before Slack echoes it, so a
		// different total is a change the list on screen does not show.
		changed := a.activityBadgeTotals[m.TeamID] != m.Total
		a.activityBadgeTotals[m.TeamID] = m.Total
		if m.TeamID != a.activeTeamID {
			return nil, true
		}
		a.sidebar.SetActivityUnreadCount(m.Total)
		if !changed || a.view != ViewActivity {
			return nil, true
		}
		activity, unreadOnly := a.activity, a.activityView.UnreadOnly()
		return func() tea.Msg {
			return activity.Fetch(ids.TeamID(m.TeamID), activityFeedPageLimit, unreadOnly)
		}, true

	case ActivityBodiesLoadedMsg:
		if m.TeamID != a.activeTeamID {
			return nil, true
		}
		a.activityView.SetBodies(m.Bodies)
		return nil, true

	case ActivityReadSetMsg:
		k := activityReadKey(m.TeamID, m.Key)
		r := a.activityReads[k]
		if r == nil {
			return nil, true
		}
		r.inFlight = false
		if m.Err == nil {
			r.confirmed = m.Read
		}
		if r.want == r.confirmed {
			delete(a.activityReads, k)
			return nil, true
		}
		if m.Err == nil {
			// The user changed it again while this was in flight. Send
			// it even if another workspace is on screen now.
			return a.sendActivityRead(r), true
		}
		delete(a.activityReads, k)
		// The badge rollback runs for EVERY workspace's failure: the
		// optimistic change adjusted that workspace's stored total, and
		// a failed request changes nothing on the server, so no
		// badge_counts_updated will ever correct it. Leaving it to the
		// active-workspace check below would strand a switched-away
		// workspace's total one off until some other event recomputed
		// it. adjustActivityBadge only touches the sidebar for the
		// workspace on screen, so this is safe either way.
		a.adjustActivityBadge(m.TeamID, r.confirmed)
		// Another workspace's view is not on screen, so there is no dot
		// to undo; its feed reloads from Slack when the user returns.
		if m.TeamID != a.activeTeamID {
			return nil, true
		}
		a.activityView.SetItemRead(m.Key, r.confirmed)
		state := "unread"
		if m.Read {
			state = "read"
		}
		return toastWithClear(a, "Couldn't mark activity item "+state+": "+m.Err.Error(), 3*time.Second), true

	case ActivityClearedMsg:
		// A newer clear of the same key, after new activity brought it
		// back, waits for its own answer.
		k := activityReadKey(m.TeamID, m.Item.Key)
		c, ok := a.activityCleared[k]
		current := ok && c.feedTS == m.Item.FeedTS
		if m.Err == nil {
			if current {
				c.confirmed, c.lastRequest = true, a.activityRequests
				a.activityCleared[k] = c
			}
			return nil, true
		}
		if current {
			delete(a.activityCleared, k)
		}
		if m.Item.IsUnread {
			// For any workspace, as in the ActivityReadSetMsg arm.
			a.adjustActivityBadge(m.TeamID, false)
		}
		if m.TeamID != a.activeTeamID {
			return nil, true
		}
		if m.Item.IsUnread || !a.activityView.UnreadOnly() {
			a.activityView.RestoreItem(m.Item)
		}
		return toastWithClear(a, "Couldn't clear activity item: "+m.Err.Error(), 3*time.Second), true

	case ActivitySelectedMsg:
		// A switch landed between the selection and its delivery: the
		// item belongs to the workspace no longer on screen.
		if m.TeamID != a.activeTeamID {
			return nil, true
		}
		it := m.Item
		if it.ChannelID == "" {
			return a.activateUnopenableActivity(it), true
		}
		// Thread target: open the thread panel directly, reusing the
		// permalink helper (builds the parent from the pane buffer or
		// thread cache, else a stub the replies-loaded handler
		// backfills). The Activity view stays visible behind the
		// thread panel, mirroring the Threads view.
		if it.ThreadTS != "" {
			return a.openThreadForPermalink(it.ChannelID, it.ThreadTS, it.TS != "" && it.TS != it.ThreadTS), true
		}
		// Channel message target: reuse the in-app permalink-jump
		// machinery. Set the pending nav so the ChannelSelectedMsg /
		// MessagesLoadedMsg arms select (or FetchAround) the target ts,
		// then switch to the channel.
		if it.TS != "" {
			a.pendingLinkNav = &pendingLinkNav{Location: Location{
				TeamID:    ids.TeamID(a.activeTeamID),
				ChannelID: ids.ChannelID(it.ChannelID),
				MessageTS: ids.MessageTS(it.TS),
			}}
		}
		name, chType, _ := a.channels.Lookup(ids.ChannelID(it.ChannelID))
		// Already viewing the channel: the loaded buffer is as good as
		// it gets, so complete the jump authoritatively right now.
		if it.ChannelID == a.activeChannelID && a.pendingLinkNav != nil {
			return a.completePendingLinkNav(a.activeChannelID, true), true
		}
		id := it.ChannelID
		return func() tea.Msg {
			return ChannelSelectedMsg{ID: id, Name: name, Type: chType}
		}, true
	}
	return nil, false
}
