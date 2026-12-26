// internal/ui/reducer_new_message.go
//
// Reducer for the new-message picker lifecycle:
//
//	EnterNewMessageMsg     - user pressed Ctrl+N: seed the picker
//	                         with current workspace users, open it,
//	                         enter ModeNewMessage.
//	userSearchDebounceMsg  - picker typing paused: issue one
//	                         users/search for the query.
//	RemoteUsersFoundMsg    - that search answered: merge the people
//	                         it found into the picker.
//	NewMessageOpenedMsg    - conversations.open succeeded: validate
//	                         RequestID against the in-flight counter
//	                         and the cancelled flag, then close the
//	                         modal, switch to the opened channel,
//	                         and enter ModeInsert (so the cursor
//	                         lands in compose ready to type).
//	NewMessageFailedMsg    - conversations.open failed: log and
//	                         keep the modal open so the user can
//	                         retry or cancel.
//
// Cache hydration for AlreadyOpen=false is implemented in Task 12;
// this task emits ChannelSelectedMsg directly without inserting a
// channel record. Task 12 adds that insert.
//
// Named reduceNewMessagePicker to avoid colliding with
// reduceNewMessage in reducer_send.go (which handles the WS
// NewMessageMsg event family — unrelated to the new-DM picker).
package ui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/debuglog"
	"github.com/gammons/slk/internal/ui/newmessagepicker"
	"github.com/gammons/slk/internal/ui/sidebar"
)

var reduceNewMessagePicker reducerFunc = func(a *App, msg tea.Msg) (tea.Cmd, bool) {
	switch m := msg.(type) {
	case EnterNewMessageMsg:
		// The picker supersedes an open still in flight (an @mention
		// link's, a /msg's): its reply would close this picker.
		if a.openingConversation() {
			a.newMessageCancelled = true
			a.abandonMsgPrefill()
		}
		a.seedNewMessagePicker()
		a.newMessagePicker.SetFinder(false)
		a.newMessagePicker.Open()
		a.pendingUserSearchGen++ // drop a search the last session left pending
		a.SetMode(ModeNewMessage)
		return nil, true

	case userSearchDebounceMsg:
		if m.gen != a.pendingUserSearchGen || m.query == "" || !a.newMessagePicker.IsVisible() {
			return nil, true
		}
		channels := a.channels
		team, gen, query, current := a.activeTeamID, m.gen, m.query, a.activeChannelID
		top := a.topDMPeers()
		return func() tea.Msg {
			return RemoteUsersFoundMsg{
				TeamID: team,
				Query:  query,
				Gen:    gen,
				Users:  channels.SearchUsers(query, current, top),
			}
		}, true

	case RemoteUsersFoundMsg:
		if m.TeamID != a.activeTeamID || m.Gen != a.pendingUserSearchGen {
			return nil, true
		}
		hidden := a.hiddenUsers()
		users := make([]newmessagepicker.User, 0, len(m.Users))
		for _, u := range m.Users {
			if hidden[u.ID] {
				continue
			}
			users = append(users, newmessagepicker.User{
				ID:          u.ID,
				DisplayName: u.DisplayName,
				Username:    u.Username,
				IsExternal:  u.IsExternal,
			})
		}
		a.newMessagePicker.AddRemote(m.Query, users)
		return nil, true

	case NewMessageOpenedMsg:
		if !newMessageResultIsCurrent(a, m.RequestID) {
			debuglog.General("new-message: dropping stale/cancelled NewMessageOpenedMsg req=%d inflight=%d cancelled=%v", m.RequestID, a.newMessageInFlightID, a.newMessageCancelled)
			return nil, true
		}
		a.newMessagePicker.Close()
		a.newMessageInFlightID = 0
		a.newMessageCancelled = false
		prefill := a.newMessagePrefill.text
		stayNormal := a.newMessagePrefill.stayNormal
		a.newMessagePrefill = msgPrefill{}
		var keptDraft tea.Cmd
		if prefill != "" && !a.compose.OfferDraft(a.activeTeamID, m.ChannelID, "", prefill) {
			keptDraft = func() tea.Msg {
				return ToastMsg{Text: "Kept your existing draft there; the /msg text was not added"}
			}
		}
		// An action dialog may already be up (it opened when /msg
		// cleared the composer): leave it be and let it hand the user
		// back to insert mode, in the opened conversation, when it
		// closes.
		var focus tea.Cmd
		switch {
		case stayNormal: // a link opens it like a channel: no focused composer
		case a.shownPrompt != nil:
			a.shownPromptInsert, a.shownPromptThread = true, false
		default:
			a.SetMode(ModeInsert)
			focus = a.compose.Focus()
		}

		channelType := "dm"
		if len(m.UserIDs) > 1 {
			channelType = "group_dm"
		}
		if !m.AlreadyOpen {
			a.hydrateNewConversation(m.ChannelID, channelType, m.UserIDs)
		}

		channelID := m.ChannelID
		emitSelected := func() tea.Msg {
			return ChannelSelectedMsg{ID: channelID, Type: channelType}
		}
		return tea.Batch(emitSelected, focus, keptDraft), true

	case NewMessageFailedMsg:
		if !newMessageResultIsCurrent(a, m.RequestID) {
			return nil, true
		}
		debuglog.General("new-message: OpenConversation failed: %v", m.Err)
		// Clear the in-flight so a follow-up submit gets a fresh ID.
		// From the picker, stay in ModeNewMessage with the modal
		// visible; from /msg there is no modal, so give the typed
		// command back to its composer. Surface the error via a toast
		// (the existing app-wide notification channel) so the user
		// knows the submit didn't go through.
		a.newMessageInFlightID = 0
		a.abandonMsgPrefill()
		errText := m.Err.Error()
		return func() tea.Msg { return ToastMsg{Text: "Open DM failed: " + errText} }, true
	}
	return nil, false
}

// maxTopUsers caps the frecency hint sent with a people search. 50 is
// the size of the official client's list in every capture.
const maxTopUsers = 50

// topDMPeers returns the people the user has one-to-one DMs with,
// most recently visited first: slk's closest thing to the top_users
// list the official client sends with users/search. Ties (DMs never
// visited among them) are broken by user ID, so two searches with
// the same history send the same hint.
func (a *App) topDMPeers() []string {
	// Items returns a copy, so it is filtered and sorted in place.
	items := slices.DeleteFunc(a.channelFinder.Items(), func(it core.ChannelFinderItem) bool {
		return it.Type != "dm" || it.DMUserID == "" || it.DMUserID == a.currentUserID
	})
	slices.SortFunc(items, func(x, y core.ChannelFinderItem) int {
		return cmp.Or(cmp.Compare(y.LastVisited, x.LastVisited), cmp.Compare(x.DMUserID, y.DMUserID))
	})
	ids := make([]string, min(len(items), maxTopUsers))
	for i := range ids {
		ids[i] = items[i].DMUserID
	}
	return ids
}

// hydrateNewConversation inserts a minimal sidebar.ChannelItem for a
// freshly-opened DM or MPIM so the channel-switch path has a record
// to render against. The full channel metadata is filled in by the
// existing RTM event handlers (mpim_open / im_created) and the
// membership.Manager.
func (a *App) hydrateNewConversation(channelID, channelType string, userIDs []string) {
	item := sidebar.ChannelItem{
		ID:   channelID,
		Type: channelType,
		Name: a.deriveConversationName(channelType, userIDs),
	}
	if channelType == "dm" && len(userIDs) == 1 {
		item.DMUserID = userIDs[0]
	}
	a.sidebar.UpsertItem(item)
}

// deriveConversationName builds a display name for a freshly-opened
// DM/MPIM. For DMs we use the peer's display name. For MPIMs we
// join up to 3 names with ", " and append "+N" for the rest.
func (a *App) deriveConversationName(channelType string, userIDs []string) string {
	const previewLimit = 3
	names := make([]string, 0, len(userIDs))
	for _, id := range userIDs {
		if name, ok := a.userNames[id]; ok && name != "" {
			names = append(names, name)
		} else {
			names = append(names, id)
		}
	}
	if channelType == "dm" {
		return names[0]
	}
	if len(names) <= previewLimit {
		return strings.Join(names, ", ")
	}
	preview := strings.Join(names[:previewLimit], ", ")
	return fmt.Sprintf("%s +%d", preview, len(names)-previewLimit)
}

// newMessageResultIsCurrent reports whether a NewMessage* message
// with requestID is the response to the current in-flight submit
// AND wasn't cancelled by an Esc. Late or cancelled results are
// dropped silently.
func newMessageResultIsCurrent(a *App, requestID uint64) bool {
	if requestID == 0 {
		return false
	}
	if requestID != a.newMessageInFlightID {
		return false
	}
	if a.newMessageCancelled {
		return false
	}
	return true
}
