package thread

import (
	"bytes"
	"fmt"
	"io"
	"maps"
	"math"
	"reflect"
	"slices"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/gammons/slk/internal/debuglog"

	"github.com/gammons/slk/internal/bubbles/entrylist"
	emojiutil "github.com/gammons/slk/internal/emoji"
	imgpkg "github.com/gammons/slk/internal/image"
	"github.com/gammons/slk/internal/ui/imgrender"
	"github.com/gammons/slk/internal/ui/messages"
	"github.com/gammons/slk/internal/ui/peerstatus"
	"github.com/gammons/slk/internal/ui/styles"
	"github.com/gammons/slk/internal/usergroups"
)

var thickLeftBorder = lipgloss.Border{Left: "▌"}

// Model represents the thread panel UI component.
// It displays a parent message and its replies with cursor navigation.
// parentSelected is the sentinel value of Model.selected meaning the
// cursor sits on the parent message (the row above reply index 0).
const parentSelected = -1

type Model struct {
	// hide drops a suppressed author's replies as they arrive
	// (SetHide). The parent is never hidden: the user opened it.
	hide             func(messages.MessageItem) bool
	parent           messages.MessageItem
	replies          []messages.MessageItem
	channelID        string
	threadTS         string
	selected         int
	focused          bool
	hideCursor       bool // selected-row tint and bar hidden; the cursor index stays
	lastYOffset      int  // scroll detection for sixel repaint
	scrollDirty      bool
	coloredUsernames bool
	compact          bool
	showAvatars      bool
	avatarFn         messages.AvatarFunc
	sixelAvatarFn    messages.SixelAvatarFunc
	userNames        map[string]string
	userStatuses     map[string]peerstatus.Status
	channelNames     map[string]string
	nav              messages.ReactionNav
	// currentUserID is the authenticated user; UpdateReaction uses it to
	// set HasReacted only for the current user's own reactions.
	currentUserID string
	// selfGroups are the usergroup IDs the current user belongs to; a
	// mention of one highlights the message like a direct mention.
	selfGroups map[string]bool

	// Reply cache: the payload and the list entry of every reply,
	// index-aligned with m.replies, rebuilt when the replies or the width
	// change. nil means the cache was discarded and the next View
	// rebuilds it. Each payload carries its reply's sixel images, which
	// View places with messages.PlaceSixel as the channel pane does.
	cache         []messages.EntryPayload
	replyEntries  []entrylist.Entry
	cacheWidth    int
	cacheReplyLen int

	// list is the shared substrate: entries (the parent, the replies and
	// the decoration rows between them), scroll, the visible window, text
	// selection, hit translation and the scrollbar. Configured for the
	// thread pane's behaviour in New.
	list *entrylist.Model

	// layoutValid says the previous frame's layout still describes the
	// screen: a width change then keeps the scroll position (U5). Cleared
	// by every invalidation, by SetFocused, SetLastReadTS and ClickAt
	// (the events that cleared the old view cache).
	layoutValid bool

	// flushKey is the layout the reply flushes were last written for;
	// kitty uploads are re-emitted only when it changes, as when the old
	// view cache was rebuilt.
	flushKey struct {
		selected, width, height int
		hasSelection            bool
	}

	// chromeCache holds the rendered "header + separator" prefix that
	// View() prepends to the reply area. Rebuilt only when its inputs
	// (width, replyCount, userNames, channelNames, breadcrumb) change.
	chromeCache         string
	chromeCacheValid    bool
	chromeWidth         int
	chromeReplyCount    int
	chromeUserNamesV    uint64 // version of the userNames map at build time
	chromeChannelNamesV uint64 // version of the channelNames map at build time

	// Breadcrumb inputs (SetBreadcrumb), and the values the chrome
	// cache was last built from.
	crumbChannel       string
	crumbType          string
	chromeCrumbChannel string
	chromeCrumbType    string
	chromeAuthor       string
	crumbChannelCols   int

	// userNamesV / channelNamesV are bumped every time SetUserNames /
	// SetChannelNames replaces the map. Used by chromeCache (and any other
	// cache that depends on these maps) to detect changes without hashing.
	userNamesV    uint64
	channelNamesV uint64
	userGroups    map[string]string

	// replyIDToIdx maps reply TS -> reply index; rebuilt with the reply
	// cache. HasReply reads it.
	replyIDToIdx map[string]int
	// chromeHeight is the number of rows the thread's chrome (header +
	// separator) occupies at the top of View()'s output. Click and drag
	// handlers subtract it from pane-local rows.
	chromeHeight int

	// unreadBoundaryTS is the Slack timestamp the user has already read up
	// to in this thread. Replies whose TS > unreadBoundaryTS are considered
	// new; a "── new ──" landmark is inserted between the last read reply
	// and the first new one. Empty string disables the landmark. Set via
	// SetLastReadTS, typically with the parent channel's last_read_ts
	// at the moment the thread is opened.
	unreadBoundaryTS string

	// version increments on every state change that could alter View() output.
	version int64

	// imgRenderer is the inline-image rendering pipeline. Configured at
	// startup via Model.SetImageContext (mirrors messages.Model). Images
	// render inline under every protocol; sixel images are painted
	// out-of-band from the placements View records (SixelPlacements).
	imgRenderer *imgrender.Renderer

	// sixelPaints is the placement set produced by the last View, in
	// pane-local coordinates; see SixelPlacements.
	sixelPaints []imgpkg.SixelPaint

	// emojiCtx bundles the emoji-image rendering dependencies. Threaded
	// through RenderSlackMarkdownWith for reply body text and consulted
	// directly when building reply reaction pills. Configured at startup
	// via Model.SetEmojiContext (mirrors messages.Model).
	emojiCtx messages.EmojiContext
}

// New creates an empty thread panel.
func New() *Model {
	return &Model{
		imgRenderer: imgrender.NewRenderer(),
		list:        newThreadList(),
	}
}

// newThreadList configures the substrate for the thread pane (spec §5):
// the offset clamps eagerly, as bubbles/viewport did (U6); every drag
// step bumps Version (U4); a width change anchors on the entry under the
// first visible line, the parent included (#254), and "at the bottom" is
// measured with the previous frame's height (U5). The
// cursor does not follow the scroll (U1), a shrinking pane is not pinned
// (U2) and a press on a separator anchors nothing (8c): the defaults.
func newThreadList() *entrylist.Model {
	return entrylist.New(
		entrylist.WithStyles(messages.ThemeListStyles()),
		entrylist.WithEagerClamp(),
		entrylist.WithDirtyOnDrag(),
	)
}

// dropCache discards the reply cache. Until the next View, lookups see
// only the parent, whose entry stays current.
func (m *Model) dropCache() {
	m.cache = nil
	m.replyEntries = nil
	m.list.KeepLookups(1)
}

// SetImageContext configures the inline-image rendering pipeline for
// the thread panel. Triggers a cache rebuild so existing replies
// re-render with the new context. Mirrors messages.Model.SetImageContext.
func (m *Model) SetImageContext(ctx imgrender.ImageContext) {
	if m.imgRenderer == nil {
		m.imgRenderer = imgrender.NewRenderer()
	}
	m.imgRenderer.SetContext(ctx)
	m.InvalidateCache()
}

// SetEmojiContext configures emoji-image rendering for the parent and replies.
// Should be called once at startup (cmd/slk/main.go) and again after
// CustomEmojisLoadedMsg arrives (via SetEmojiCustoms). Mirrors
// messages.Model.SetEmojiContext.
func (m *Model) SetEmojiContext(ctx messages.EmojiContext) {
	if ctx.Cells != 1 && ctx.Cells != 2 {
		ctx.Cells = 2
	}
	m.emojiCtx = ctx
	m.InvalidateCache()
}

// SetEmojiCustoms updates only the customs map on the active emoji
// context, leaving PlaceCtx and Cells untouched. Invalidates the cache
// so the new map is consulted on the next View(). Mirrors
// messages.Model.SetEmojiCustoms.
func (m *Model) SetEmojiCustoms(customs map[string]string) {
	m.emojiCtx.Customs = customs
	m.InvalidateCache()
}

// HandleEmojiImageReady is invoked by the host (App.Update) when an
// emoji.EmojiImageReadyMsg lands. The same emoji can appear anywhere
// in the open thread (body text or reaction pills), so v1 performs a
// wholesale render-cache invalidation; the next View() rebuilds with
// the now-warm emoji placement. Mirrors messages.Model.HandleEmojiImageReady.
func (m *Model) HandleEmojiImageReady(url string) {
	debuglog.ImgFetch("thread.HandleEmojiImageReady: url=%s wholesale_invalidate", url)
	m.InvalidateCache()
}

// Version returns a counter that increments any time the View() output could
// change. Used by App's panel-output cache.
func (m *Model) Version() int64 { return m.version + m.list.Version() }

// ChromeHeight returns the number of rows the breadcrumb chrome occupies
// at the top of the pane, as of the last View. The app-level mouse
// handler subtracts it from a pane-local row before HitTestReaction.
func (m *Model) ChromeHeight() int { return m.chromeHeight }

func (m *Model) dirty() { m.version++ }

// InvalidateCache forces the render cache to be rebuilt on next View().
// Call this after theme changes or style updates.
func (m *Model) InvalidateCache() {
	m.dropCache()
	m.layoutValid = false
	m.chromeCacheValid = false
	m.dirty()
}

// HandleAvatarReady invalidates the thread render cache so the next
// View() picks up the now-rendered avatar for userID. Mirrors
// messages.Model.HandleAvatarReady. Empty UserID is a no-op.
//
// Workspace-coarse: we don't try to scope by channel/thread identity
// because (a) avatar arrivals are rare and (b) the thread panel only
// renders if it's visible, so an invalidation while hidden is a noop
// at next View() time anyway.
func (m *Model) HandleAvatarReady(userID string) {
	if userID == "" {
		return
	}
	m.InvalidateCache()
}

// SetThread populates the thread panel with a parent message and replies.
// The cursor starts at the bottom (newest reply). When the channel/thread
// identity changes (i.e. the user is opening a different thread, not just
// receiving a refresh of the current one), the unread boundary is cleared
// so a fresh boundary can be set by the caller via SetLastReadTS.
func (m *Model) SetThread(parent messages.MessageItem, replies []messages.MessageItem, channelID, threadTS string) {
	sameThread := channelID == m.channelID && threadTS == m.threadTS
	if !sameThread {
		m.unreadBoundaryTS = ""
	}
	m.ClearSelection()
	m.parent = parent
	// channelID first: the App's hide predicate reads the pane's channel.
	m.channelID = channelID
	m.threadTS = threadTS
	replies, _, _ = messages.Visible(m.hide, replies)
	// The fetch that follows a cached open often returns the replies
	// already on screen. Their rendered cache is kept then, since a
	// rebuild of a long thread blocks the UI for hundreds of ms. The
	// parent is drawn every frame, so only the replies are compared. Any
	// difference rebuilds everything, as before. So does active reaction
	// navigation, whose highlight is in the cached rows of the reply that
	// was selected, while the selection moves to the newest reply below.
	keepCache := sameThread && !m.nav.Active && reflect.DeepEqual(replies, m.replies)
	m.replies = replies
	// Per the doc comment, the cursor starts at the bottom (newest reply)
	// so a long thread opens scrolled to the latest activity rather than
	// jammed up at the parent message. A reply-less thread selects the
	// parent (parentSelected) so message ops still have a target.
	if len(replies) > 0 {
		m.selected = len(replies) - 1
	} else {
		m.selected = parentSelected
	}
	// Force the next View() to re-snap the viewport to the new selection.
	// Without this, opening a thread whose newest-reply index matches the
	// previously-viewed thread's snapped selection skips the snap and leaves
	// the viewport scrolled to the top. Mirrors messages.Model.SetMessages.
	m.list.ResetSnap()
	if keepCache {
		m.layoutValid = false
		m.chromeCacheValid = false
		m.dirty()
		return
	}
	m.InvalidateCache()
}

// SetHide sets the predicate for replies the pane must not show (a
// suppressed author's). It applies to replies given from now on.
func (m *Model) SetHide(hide func(messages.MessageItem) bool) {
	m.hide = hide
}

// SetLastReadTS sets the timestamp the user has already read up to in
// this thread. A "── new ──" landmark is rendered between the last reply
// with TS <= boundary and the first reply with TS > boundary. Pass "" to
// clear the boundary. Typically called by the App right after SetThread,
// using the thread's own last-read cursor from thread_subscriptions.
func (m *Model) SetLastReadTS(ts string) {
	if m.unreadBoundaryTS == ts {
		return
	}
	m.unreadBoundaryTS = ts
	m.layoutValid = false
	m.dirty()
}

// SetBreadcrumb sets the channel the header breadcrumb names.
// channelType picks the glyph (see messages.ChannelGlyph); an empty
// channelName omits the channel segment.
func (m *Model) SetBreadcrumb(channelName, channelType string) {
	if m.crumbChannel == channelName && m.crumbType == channelType {
		return
	}
	m.crumbChannel, m.crumbType = channelName, channelType
	m.dirty()
}

// Breadcrumb returns the conversation name and type shown in the header.
func (m *Model) Breadcrumb() (name, kind string) {
	return m.crumbChannel, m.crumbType
}

// breadcrumbAuthor is the parent's display name: the parent's own
// UserName, else the userNames entry for its UserID.
func (m *Model) breadcrumbAuthor() string {
	// A huddle with replies is its starter's message (messages.HuddleView).
	if p := m.huddleView(m.parent); p.UserName != "" {
		return p.UserName
	}
	return m.userNames[m.parent.UserID]
}

// LastReadTS returns the current unread-boundary ts. Only tests call it
// today; production code reads the field via the SetLastReadTS-driven
// render.
func (m *Model) LastReadTS() string {
	return m.unreadBoundaryTS
}

// AddReply appends a reply to the thread and scrolls to the bottom.
// We always advance `selected` to the new last index so the incoming
// reply is visible regardless of where the user had scrolled.
func (m *Model) AddReply(msg messages.MessageItem) {
	if m.hide != nil && m.hide(msg) {
		return
	}
	// Idempotent on TS -- same race-defense rationale as
	// messages.Model.AppendMessage: optimistic add (HTTP response) and
	// WS echo can arrive in either order, and a caller-side dedup map
	// can lose the race if the echo lands first.
	if msg.TS != "" {
		for i := len(m.replies) - 1; i >= 0; i-- {
			if m.replies[i].TS == msg.TS {
				return
			}
		}
	}
	m.replies = append(m.replies, msg)
	m.InvalidateCache()
	m.selected = len(m.replies) - 1
}

// SwapLocalSentReply replaces an optimistic placeholder identified
// by localTS (an internal "local:..." id assigned when the user
// pressed Enter on a thread reply, before chat.postMessage returned
// the real Slack TS) with the authoritative msg. Returns true if a
// row matching localTS was found and swapped, false otherwise.
// Mirrors messages.Model.SwapLocalSent, except that a pane at the bottom
// stays there (HoldBottom) instead of re-snapping to the reply: the
// authoritative copy may be taller (an unfurl), and a re-snap shows the
// top of a reply taller than the pane.
func (m *Model) SwapLocalSentReply(localTS string, msg messages.MessageItem) bool {
	if localTS == "" {
		return false
	}
	for i := len(m.replies) - 1; i >= 0; i-- {
		if m.replies[i].TS == localTS {
			m.list.HoldBottom()
			m.replies[i] = msg
			m.InvalidateCache()
			return true
		}
	}
	return false
}

// RemoveLocalSentReply removes an optimistic placeholder reply
// identified by localTS. Used when the chat.postMessage HTTP call
// fails and we want to roll back the instant-display add. Returns
// true if a row was removed.
func (m *Model) RemoveLocalSentReply(localTS string) bool {
	if localTS == "" {
		return false
	}
	for i := len(m.replies) - 1; i >= 0; i-- {
		if m.replies[i].TS == localTS {
			m.replies = append(m.replies[:i], m.replies[i+1:]...)
			m.InvalidateCache()
			if m.selected >= len(m.replies) && len(m.replies) > 0 {
				m.selected = len(m.replies) - 1
			}
			return true
		}
	}
	return false
}

// UpsertSelfSentReply is the optimistic-add variant of AddReply for
// thread replies the user just sent themselves. If a reply with the
// same TS already exists (e.g. a WS echo arrived faster than the
// HTTP response and AddReply stored its version first), this method
// REPLACES that entry's contents with msg. Otherwise it appends.
//
// Mirrors messages.Model.UpsertSelfSent — see that method for the
// motivating bug (Slack's WS-echo Text may flatten paragraph breaks
// for rich_text_block messages). A replacement keeps a pane at the
// bottom there, as SwapLocalSentReply does.
func (m *Model) UpsertSelfSentReply(msg messages.MessageItem) {
	if msg.TS != "" {
		for i := len(m.replies) - 1; i >= 0; i-- {
			if m.replies[i].TS == msg.TS {
				m.list.HoldBottom()
				m.replies[i] = msg
				m.InvalidateCache()
				return
			}
		}
	}
	m.replies = append(m.replies, msg)
	m.InvalidateCache()
	m.selected = len(m.replies) - 1
}

// Clear resets all thread state.
func (m *Model) Clear() {
	m.ClearSelection()
	m.parent = messages.MessageItem{}
	m.replies = nil
	m.channelID = ""
	m.threadTS = ""
	m.selected = parentSelected
	m.InvalidateCache()
}

// ThreadTS returns the thread timestamp.
func (m *Model) ThreadTS() string {
	return m.threadTS
}

// ChannelID returns the channel ID this thread belongs to.
func (m *Model) ChannelID() string {
	return m.channelID
}

// IsEmpty returns true if no thread is loaded.
func (m *Model) IsEmpty() bool {
	return m.threadTS == ""
}

// HasReply returns true when the open thread contains a reply with the
// given TS. App.Update uses this to decide whether to invalidate the
// thread cache on ImageReadyMsg.
//
// Note: replyIDToIdx is built lazily during View() (see the cache-build
// path), so HasReply may return false for replies whose cache hasn't
// been built yet. That's acceptable for v1 — when the user opens a
// thread, View() runs at least once before any image bytes arrive.
// Returning false when the index is nil is the safe default; the cache
// is rebuilt on the next frame anyway.
func (m *Model) HasReply(ts string) bool {
	if m.replyIDToIdx == nil {
		return false
	}
	_, ok := m.replyIDToIdx[ts]
	return ok
}

// HandleImageFailed clears the in-flight bit for key on the thread's
// renderer and marks it as permanently failed for this session.
// App.Update calls this when an ImageFailedMsg lands so the thread's
// renderer state stays in sync with the messages-pane renderer's.
func (m *Model) HandleImageFailed(key string) {
	if m.imgRenderer == nil {
		debuglog.ImgFetch("thread.HandleImageFailed: thread_ts=%q key=%s SKIP (no renderer)",
			m.threadTS, key)
		return
	}
	tracked := m.imgRenderer.MarkFailed(key)
	debuglog.ImgFetch("thread.HandleImageFailed: thread_ts=%q key=%s was_in_flight=%v",
		m.threadTS, key, tracked)
}

// ReplyCount returns the number of replies.
func (m *Model) ReplyCount() int {
	return len(m.replies)
}

// ParentMsg returns the parent message.
func (m *Model) ParentMsg() messages.MessageItem {
	return m.parent
}

// Replies returns the slice of currently-loaded thread replies. Used by
// the App for cross-pane lookups (e.g. resolving an attachment for the
// preview overlay when the click landed inside the thread panel).
func (m *Model) Replies() []messages.MessageItem {
	return m.replies
}

// UserNames returns the user-ID-to-display-name map used for rendering mentions.
func (m *Model) UserNames() map[string]string { return m.userNames }

// ChannelNames returns the channel-ID-to-name map used for rendering channel mentions.
func (m *Model) ChannelNames() map[string]string { return m.channelNames }

// UpdateMessageInPlace finds the reply with item's TS and applies a
// message_changed echo to it (MessageItem.ApplyChange: text, edited
// mark, blocks, attachments; reactions and the rest are kept). Returns
// true if found. A pane at the bottom stays there (HoldBottom), so an
// unfurl or an edit does not push the reply's new rows under the fold.
func (m *Model) UpdateMessageInPlace(item messages.MessageItem) bool {
	for i, r := range m.replies {
		if r.TS == item.TS {
			m.list.HoldBottom()
			m.replies[i].ApplyChange(item)
			m.InvalidateCache()
			return true
		}
	}
	return false
}

// SetHuddleRoom replaces the huddle room of the reply or parent with the
// given TS. The room is treated as immutable. Returns true if found.
func (m *Model) SetHuddleRoom(ts string, room *messages.HuddleRoom) bool {
	found := false
	for i := range m.replies {
		if m.replies[i].TS == ts {
			m.replies[i].HuddleRoom = room
			found = true
		}
	}
	if m.parent.TS == ts {
		m.parent.HuddleRoom = room
		found = true
	}
	if found {
		m.InvalidateCache()
	}
	return found
}

// RemoveMessageByTS removes a reply by TS, adjusting the selected
// index so it remains valid. Returns true if found.
func (m *Model) RemoveMessageByTS(ts string) bool {
	for i, r := range m.replies {
		if r.TS == ts {
			m.replies = append(m.replies[:i], m.replies[i+1:]...)
			if i <= m.selected && m.selected > 0 {
				m.selected--
			}
			if m.selected >= len(m.replies) {
				if len(m.replies) == 0 {
					m.selected = parentSelected
				} else {
					m.selected = len(m.replies) - 1
				}
			}
			m.InvalidateCache()
			return true
		}
	}
	return false
}

// UpdateParentInPlace applies a message_changed echo to the thread
// parent if its TS matches item's (see UpdateMessageInPlace). Returns
// true if updated. The parent is the list's first entry, so its growth
// pushes every reply down; a pane at the bottom stays there.
func (m *Model) UpdateParentInPlace(item messages.MessageItem) bool {
	if m.parent.TS != item.TS {
		return false
	}
	m.list.HoldBottom()
	m.parent.ApplyChange(item)
	m.InvalidateCache()
	return true
}

// SetFocused sets whether the thread panel has focus. The selected
// reply's bar is baked into the reply cache, so a flip drops that cache.
// Otherwise an unfocused thread keeps the color from when it last had
// focus, and never shows the shadow the channel pane shows.
func (m *Model) SetFocused(focused bool) {
	if m.focused == focused {
		return
	}
	m.focused = focused
	m.InvalidateCache()
	debuglog.Perf("thread.SetFocused flip focused=%v replies=%d cache=dropped",
		focused, len(m.replies))
}

// SetCursorHighlight shows or hides the selected-row tint and bar.
// Hiding does not move the cursor. A change bumps Version so the
// App's pane cache does not keep the previous frame.
func (m *Model) SetCursorHighlight(on bool) {
	hide := !on
	if m.hideCursor == hide {
		return
	}
	m.hideCursor = hide
	m.dirty()
}

// TakeScrollDirty reports whether the pane scrolled since the last call
// and clears the flag. The App uses it to force one sixel repaint.
func (m *Model) TakeScrollDirty() bool {
	d := m.scrollDirty
	m.scrollDirty = false
	return d
}

// Focused returns whether the thread panel has focus.
func (m *Model) Focused() bool {
	return m.focused
}

// SetAvatarFunc sets the avatar rendering function.
func (m *Model) SetAvatarFunc(fn messages.AvatarFunc) {
	m.avatarFn = fn
}

// SetSixelAvatarFunc draws avatars as sixel images where fn has one;
// nil keeps them half-block. See messages.(*Model).SetSixelAvatarFunc.
func (m *Model) SetSixelAvatarFunc(fn messages.SixelAvatarFunc) {
	m.sixelAvatarFn = fn
	m.InvalidateCache()
}

// SetUserNames sets the user ID -> display name map for mention resolution.
// Bumps userNamesV unconditionally so chromeCache (and any other cache
// keyed by this version counter) sees the change via a simple `!=` check.
func (m *Model) SetUserNames(names map[string]string) {
	m.userNames = names
	m.userNamesV++
	m.InvalidateCache()
}

// SetColoredUsernames enables or disables deterministic per-user coloring
// of usernames. Invalidates the render cache so existing rows re-render
// with the new coloring.
func (m *Model) SetColoredUsernames(enabled bool) {
	m.coloredUsernames = enabled
	m.InvalidateCache()
}

// SetCompact enables or disables the compact message view.
func (m *Model) SetCompact(enabled bool) {
	m.compact = enabled
	m.InvalidateCache()
}

// SetShowAvatars draws the avatar from SetAvatarFunc beside each message
// ([appearance] thread_avatars). Invalidates the render cache.
func (m *Model) SetShowAvatars(enabled bool) {
	m.showAvatars = enabled
	m.InvalidateCache()
}

// SetUserGroups sets the workspace-scoped usergroup ID -> handle map used
// to resolve bare <!subteam^SID> mentions in the parent and replies.
// No-op when the new map matches the current one -- App.SetUserGroups
// fires on every workspace switch, and busting the render cache for an
// identical set is pure waste.
func (m *Model) SetUserGroups(groups map[string]string) {
	if usergroups.Equal(m.userGroups, groups) {
		return
	}
	m.userGroups = usergroups.Copy(groups)
	m.InvalidateCache()
}

// SetCurrentUser records the authenticated user ID so UpdateReaction can
// flag the current user's own reactions (HasReacted) correctly.
func (m *Model) SetCurrentUser(userID string) {
	if m.currentUserID == userID {
		return
	}
	m.currentUserID = userID
	// Rendering reads it too: mentions of the user are highlighted.
	m.InvalidateCache()
}

// SetSelfUserGroups sets the usergroups the current user belongs to.
func (m *Model) SetSelfUserGroups(groups map[string]bool) {
	if maps.Equal(m.selfGroups, groups) {
		return
	}
	m.selfGroups = maps.Clone(groups)
	m.InvalidateCache()
}

// SetUserStatuses replaces the user ID -> custom status map; see
// messages.Model.SetUserStatuses.
func (m *Model) SetUserStatuses(statuses map[string]peerstatus.Status) {
	m.userStatuses = make(map[string]peerstatus.Status, len(statuses))
	for id, st := range statuses {
		m.userStatuses[id] = st
	}
	m.invalidateAuthors()
}

// PatchUserStatus records one user's status; see
// messages.Model.PatchUserStatus.
func (m *Model) PatchUserStatus(userID string, st peerstatus.Status) {
	if userID == "" || m.userStatuses[userID] == st {
		return
	}
	if m.userStatuses == nil {
		m.userStatuses = map[string]peerstatus.Status{}
	}
	m.userStatuses[userID] = st
	if m.hasAuthor(userID) {
		m.invalidateAuthors()
	}
}

// ExpireStatuses drops statuses whose deadline has passed and reports
// whether an author name rendered in this pane changed.
func (m *Model) ExpireStatuses(now time.Time) bool {
	changed := false
	for uid, st := range m.userStatuses {
		if st.Expired(now) {
			m.userStatuses[uid] = st.Clear(now)
			if m.hasAuthor(uid) {
				changed = true
			}
		}
	}
	if changed {
		m.invalidateAuthors()
	}
	return changed
}

func (m *Model) hasAuthor(userID string) bool {
	if m.parent.UserID == userID {
		return true
	}
	for i := range m.replies {
		if m.replies[i].UserID == userID {
			return true
		}
	}
	return false
}

// invalidateAuthors forces every cached message header to re-render.
// userNamesV is bumped because the chrome cache renders the parent
// message's header too.
func (m *Model) invalidateAuthors() {
	m.userNamesV++
	m.dropCache()
	m.layoutValid = false
}

// PatchUserName updates the in-memory userNames map (used for @mention
// rendering) and overwrites the UserName field on the parent message
// and every cached reply authored by userID. Always invalidates the
// render cache so mentions of <@userID> in other authors' text
// re-resolve.
//
// Mirrors messages.Model.PatchUserName, including why it always
// applies: the map is normally the App's, shared by every pane and
// already holding the name by the time this pane is patched. Used by
// the async user-resolution path: history fetchers stash
// MessageItem.UserName = m.UserID for unknown authors. When the
// resolution returns asynchronously, the App calls PatchUserName to
// replace the placeholders live without re-fetching the thread.
func (m *Model) PatchUserName(userID, displayName string) {
	if userID == "" {
		return
	}
	if m.userNames == nil {
		m.userNames = map[string]string{}
	}
	m.userNames[userID] = displayName
	// The render cache stores rows with their mentions already resolved
	// (RenderSlackMarkdown consults userNames at render time), so any
	// cached row that mentioned <@userID> is now stale. Mirror
	// SetUserNames's behavior: invalidate unconditionally on map change.
	// Bump userNamesV so chromeCache (which renders the parent message
	// and consults userNames for its mentions) also rebuilds.
	m.userNamesV++
	m.dropCache()
	m.layoutValid = false
	if m.parent.UserID == userID && m.parent.UserName != displayName {
		m.parent.UserName = displayName
	}
	for i := range m.replies {
		if m.replies[i].UserID == userID && m.replies[i].UserName != displayName {
			m.replies[i].UserName = displayName
		}
	}
	m.dirty()
}

// SetChannelNames sets the channel ID -> name map used to resolve bare
// <#CHANNELID> mentions in thread replies. Bumps channelNamesV
// unconditionally; see SetUserNames for the rationale.
func (m *Model) SetChannelNames(names map[string]string) {
	m.channelNames = names
	m.channelNamesV++
	m.InvalidateCache()
}

// SelectedReply returns the currently selected reply, or nil if none.
func (m *Model) SelectedReply() *messages.MessageItem {
	// The parent is a selectable row like any reply — returning it here
	// makes every SelectedReply-driven message op (react, permalink,
	// yank, open links) work on the thread's first message too.
	if m.selected == parentSelected && m.parent.TS != "" {
		return &m.parent
	}
	if m.selected < 0 || m.selected >= len(m.replies) {
		return nil
	}
	return &m.replies[m.selected]
}

// SelectedMessage returns the message under the cursor (the parent when
// it is selected), the channel pane's accessor.
func (m *Model) SelectedMessage() (messages.MessageItem, bool) {
	if r := m.SelectedReply(); r != nil {
		return *r, true
	}
	return messages.MessageItem{}, false
}

// SelectByIndex moves the selection cursor to i (an index into Replies()).
// No-op if i is out of range. Used by tests that need a deterministic
// selection state.
func (m *Model) SelectByIndex(i int) {
	if i < 0 || i >= len(m.replies) {
		return
	}
	if m.selected != i {
		m.selected = i
		m.InvalidateCache()
	}
}

// MoveUp moves the selection cursor up one reply.
// ScrollUp scrolls the thread viewport up by n lines without changing the
// selected reply. Marks the current selection as already-snapped so View()
// won't pull the viewport back to keep selection visible on the next render.
func (m *Model) ScrollUp(n int) {
	m.list.ScrollUp(n, m.selected)
}

// ScrollDown scrolls the thread viewport down by n lines without changing the
// selected reply. Marks the current selection as already-snapped so View()
// won't pull the viewport back on the next render.
func (m *Model) ScrollDown(n int) {
	m.list.ScrollDown(n, m.selected)
}

// ViewportAtTop reports whether the thread viewport is scrolled to the top.
// Used by the app layer to detect a wheel-up / PageUp that hit the top of the
// reply stream (cosmetic only -- no thread backfill exists today).
func (m *Model) ViewportAtTop() bool {
	return m.list.YOffset() == 0
}

func (m *Model) MoveUp() {
	if m.nav.Active {
		m.ExitReactionNav()
	}
	// The parent row (parentSelected, index -1) sits above the first
	// reply, so the cursor can move one step past index 0.
	if m.selected > parentSelected {
		m.selected--
		m.dirty()
	}
}

// MoveDown moves the selection cursor down one reply.
func (m *Model) MoveDown() {
	if m.nav.Active {
		m.ExitReactionNav()
	}
	if m.selected < len(m.replies)-1 {
		m.selected++
		m.dirty()
	}
}

func (m *Model) IsAtBottom() bool {
	return m.selected >= len(m.replies)-1
}

// SelectParent moves the selection to the thread's parent message.
func (m *Model) SelectParent() {
	if m.selected != parentSelected {
		m.selected = parentSelected
		m.InvalidateCache()
	}
}

// GoToTop moves the selection to the first reply.
func (m *Model) GoToTop() {
	if m.selected != 0 {
		m.selected = 0
		m.dirty()
	}
}

// GoToBottom moves the selection to the last reply.
func (m *Model) GoToBottom() {
	if len(m.replies) > 0 && m.selected != len(m.replies)-1 {
		m.selected = len(m.replies) - 1
		m.dirty()
	}
}

// EnterReactionNav activates reaction navigation on the selected reply.
func (m *Model) EnterReactionNav() {
	if reply := m.SelectedReply(); reply != nil && len(reply.Reactions) > 0 {
		m.nav.Active = true
		m.nav.Index = 0
		m.InvalidateCache()
	}
}

// ExitReactionNav deactivates reaction navigation.
func (m *Model) ExitReactionNav() {
	m.nav.Active = false
	m.nav.Index = 0
	m.InvalidateCache()
}

// ReactionNavActive returns whether reaction navigation is active.
func (m *Model) ReactionNavActive() bool {
	return m.nav.Active
}

// ReactionNavLeft moves the reaction cursor left with wrapping.
func (m *Model) ReactionNavLeft() {
	reply := m.SelectedReply()
	if reply == nil {
		return
	}
	m.nav.Left(len(reply.Reactions))
	m.InvalidateCache()
}

// ReactionNavRight moves the reaction cursor right with wrapping.
func (m *Model) ReactionNavRight() {
	reply := m.SelectedReply()
	if reply == nil {
		return
	}
	m.nav.Right(len(reply.Reactions))
	m.InvalidateCache()
}

// SelectedReaction returns the currently highlighted reaction emoji name,
// or isPlus=true if the "+" button is highlighted.
func (m *Model) SelectedReaction() (emojiName string, isPlus bool) {
	reply := m.SelectedReply()
	if reply == nil {
		return "", false
	}
	return m.nav.Selected(reply.Reactions)
}

// ClampReactionNav ensures the reaction nav index is within bounds.
func (m *Model) ClampReactionNav() {
	reply := m.SelectedReply()
	if reply == nil || len(reply.Reactions) == 0 {
		m.ExitReactionNav()
		return
	}
	m.nav.Clamp(len(reply.Reactions))
	m.InvalidateCache()
}

// UpdateReaction updates the reaction state for a specific message in the thread.
func (m *Model) UpdateReaction(messageTS, emojiName, userID string, remove bool) {
	var msg *messages.MessageItem
	if m.parent.TS == messageTS {
		msg = &m.parent
	} else {
		for i := range m.replies {
			if m.replies[i].TS == messageTS {
				msg = &m.replies[i]
				break
			}
		}
	}
	if msg == nil {
		return
	}

	// A first pill row must not push the bottom of the pane under the
	// fold (as in messages.Model.UpdateReaction).
	m.list.HoldBottom()
	messages.ApplyReaction(msg, emojiName, userID, m.currentUserID, remove)
	m.InvalidateCache()
	if m.nav.Active {
		m.ClampReactionNav()
	}
}

// ClickAt handles a mouse click at the given y-coordinate (the pane-local
// y returned by App.panelAt — measured from the panel's top border, so
// y=0..chromeHeight-1 sits inside the chrome (header + separator) and
// y=chromeHeight onward is the scrolling parent+replies content). Clicks
// in the chrome are ignored. A click below the content lands on the last
// line (the row is clamped), so it selects the last reply; a click on a
// separator, a divider or the rule under the parent selects nothing.
// It reports whether the click landed on a selectable row (the selection
// was updated or already there).
func (m *Model) ClickAt(y int) bool {
	if y < m.chromeHeight {
		return false
	}
	i, within, ok := m.list.EntryAt(m.list.AbsLine(y - m.chromeHeight))
	if !ok {
		return false
	}
	e := m.list.Entries()[i]
	if !e.Selectable || within >= len(e.Plain) {
		return false
	}
	if m.selected != e.Ref {
		m.selected = e.Ref
		m.layoutValid = false
		m.dirty()
	}
	return true
}

// BeginSelectionAt anchors a new selection at the given pane-local
// coordinates (App.panelAt's coordinate system). Chrome rows are ignored;
// a press on a separator or divider anchors nothing (thread does not snap
// to the nearest message).
func (m *Model) BeginSelectionAt(viewportY, x int) {
	if viewportY < m.chromeHeight {
		return
	}
	m.list.BeginSelection(m.list.AbsLine(viewportY-m.chromeHeight), x)
}

// ExtendSelectionAt updates the End anchor of the active selection.
// No-op if BeginSelectionAt was never called or the coordinates fall
// on a non-entry row (inter-reply separator).
func (m *Model) ExtendSelectionAt(viewportY, x int) {
	m.list.ExtendSelection(m.list.AbsLine(viewportY-m.chromeHeight), x)
}

// EndSelection finalizes the drag, returning the plain-text contents
// of the selection. Returns ok=false when the selection is empty
// (a click without drag).
func (m *Model) EndSelection() (string, bool) { return m.list.EndSelection() }

// ClearSelection removes the current selection, if any.
func (m *Model) ClearSelection() { m.list.ClearSelection() }

// HasSelection reports whether a selection is currently active or
// pinned-on-screen post-drag.
func (m *Model) HasSelection() bool { return m.list.HasSelection() }

// SelectionText extracts the plain-text contents of the current
// selection.
func (m *Model) SelectionText() string { return m.list.SelectionText() }

// selectedLines returns the rows to draw for the cursor's entry i. For a
// reply: the long-timestamp variant, or the short one while a text
// selection exists (the drag overlay splices the short-form plain text
// into the row by column). The parent's rows are re-rendered every frame
// for its current state, so they are drawn as they are.
//
// The short variant is memoised in m.cache.
func (m *Model) selectedLines(i int) []string {
	e := &m.list.Entries()[i]
	if e.Ref < 0 || e.Ref >= len(m.cache) {
		return e.Lines
	}
	rows := m.cache[e.Ref].SelectedLines(e, m.list.HasSelection(), m.focused, func(src string) []string {
		return messages.NewWrapStyles(m.focused, m.compact).SelectedVariant(src, m.cacheWidth)
	})
	e.Selected = rows
	return rows
}

// cursorLines is what Layout draws for the cursor entry: the selected
// variant, or the plain row while the highlight is hidden. The parent
// row is already rendered for the current flag, so its Lines are used
// either way (see selectedLines).
func (m *Model) cursorLines(i int) []string {
	if m.hideCursor {
		return m.list.Entries()[i].Lines
	}
	return m.selectedLines(i)
}

// ScrollHintForDrag returns -1 if the cursor is within 1 row of the top
// edge of the scrolling content, +1 if within 1 row of the bottom, else 0.
// The incoming viewportY is pane-local; a cursor on the chrome counts as
// the top content row, so an upward drag keeps auto-scrolling.
func (m *Model) ScrollHintForDrag(viewportY int) int {
	return m.list.ScrollHint(viewportY - m.chromeHeight)
}

// View renders the thread panel content without a border.
// The parent App is responsible for adding the border.
func (m *Model) View(height, width int) string { return m.viewInternal(height, width, true) }

// ViewBare renders the thread panel WITHOUT the selection-highlight
// overlay; see messages.Model.ViewBare.
func (m *Model) ViewBare(height, width int) string { return m.viewInternal(height, width, false) }

// ApplySelectionToBordered paints the selection onto a cached bordered
// render; see messages.Model.ApplySelectionToBordered.
func (m *Model) ApplySelectionToBordered(bordered string, topBorderRows, leftBorderCols int) string {
	m.list.SetStyles(messages.ThemeListStyles())
	return m.list.ApplySelectionToBordered(bordered, topBorderRows+m.chromeHeight, leftBorderCols)
}

func (m *Model) viewInternal(height, width int, applySelection bool) string {
	// Placements are this frame's alone; every path below either sets
	// them or leaves none, so a vanished image is never kept alive.
	m.sixelPaints = nil
	if m.IsEmpty() {
		return lipgloss.NewStyle().
			Width(width).
			Height(height).
			Background(styles.Background).
			Foreground(styles.TextMuted).
			Render("No thread selected")
	}

	// Chrome: header + separator + parent message + separator. Cached
	// because the parent's full markdown pipeline (RenderSlackMarkdown +
	// WordWrap + reactions + attachments) is expensive and identical
	// frame-to-frame on a plain j/k. Mirrors internal/ui/messages's
	// chromeCache.
	//
	// Invariant: any mutation of m.parent.TS, m.parent.Text, m.userNames
	// (which bumps userNamesV), m.channelNames (which bumps channelNamesV),
	// or len(m.replies) MUST be paired with InvalidateCache() or a bump of
	// the relevant version counter — otherwise the chrome will go stale.
	// Today SetThread, AddReply, UpdateMessageInPlace, UpdateParentInPlace,
	// SetUserNames, and SetChannelNames all honor this. If you add a new
	// visual element to the chrome (e.g. parent reactions, parent edited
	// marker, attachments rendered above the separator), either add its
	// state to the predicate below or invalidate on its mutation path.
	// Adding to the predicate is preferred when the state changes
	// infrequently — chrome is rebuilt rarely, so the comparison cost is
	// negligible and invalidation discipline is easier to get wrong.
	// An ephemeral reply is not a reply: the header counts the rest.
	chromeReplyCount := 0
	for _, r := range m.replies {
		if !r.Ephemeral {
			chromeReplyCount++
		}
	}
	// Chrome no longer contains the parent message -- the parent is the
	// first entry of the list so it scrolls with the replies (a long
	// parent must not pin and block the reply area). Chrome is only the
	// header line + a single border separator; everything else lives in
	// the list, so parent identity no longer participates in the
	// chrome cache key.
	author := m.breadcrumbAuthor()
	if !m.chromeCacheValid ||
		m.chromeWidth != width ||
		m.chromeReplyCount != chromeReplyCount ||
		m.chromeUserNamesV != m.userNamesV ||
		m.chromeChannelNamesV != m.channelNamesV ||
		m.chromeCrumbChannel != m.crumbChannel ||
		m.chromeCrumbType != m.crumbType ||
		m.chromeAuthor != author {
		header, channelCols := renderBreadcrumb(width, m.crumbChannel, m.crumbType, author, chromeReplyCount)
		separator := lipgloss.NewStyle().
			Width(width).
			Background(styles.Background).
			Foreground(styles.Border).
			Render(strings.Repeat("─", width))
		m.chromeCache = header + "\n" + separator
		m.chromeHeight = lipgloss.Height(m.chromeCache)
		m.chromeCacheValid = true
		m.chromeWidth = width
		m.chromeReplyCount = chromeReplyCount
		m.chromeUserNamesV = m.userNamesV
		m.chromeChannelNamesV = m.channelNamesV
		m.chromeCrumbChannel = m.crumbChannel
		m.chromeCrumbType = m.crumbType
		m.chromeAuthor = author
		m.crumbChannelCols = channelCols
	}
	chrome := m.chromeCache
	chromeHeight := m.chromeHeight

	// The reply area is everything under the chrome.
	replyAreaHeight := max(height-chromeHeight, 1)
	m.list.SetStyles(messages.ThemeListStyles())
	m.list.SetHeight(replyAreaHeight, m.selected)

	// The parent is rendered every frame for its current state (selected
	// or not, focused or not) and is entry 0 of the list: its rows, then
	// the rule under it. The rule is not selectable text (Plain stops
	// before it). Its image hits are kept for previews; reaction hits
	// remain omitted.
	parentIsSelected := !m.hideCursor && m.selected == parentSelected
	parentRendered := m.renderMessage(m.parent, width, parentIsSelected)
	// The parent bypasses the reply cache and its upload loop. Flush its
	// groups in draw order even when the thread has no replies. Kitty
	// callbacks guard retransmission and emit each transfer atomically.
	for _, flushes := range [4][]func(io.Writer) error{
		parentRendered.BodyFlushes, parentRendered.BlockFlushes,
		parentRendered.ReactionFlushes, parentRendered.AttachmentFlushes,
	} {
		for _, flush := range flushes {
			if flush != nil {
				_ = flush(imgpkg.KittyOutput)
			}
		}
	}
	parentContent, parentHeader, parentHeaderBudget := parentRendered.Content, parentRendered.Header, parentRendered.HeaderBudget
	// Replies only get a day divider when their day differs from the
	// parent's, so the parent header carries its own date; otherwise a
	// thread whose first replies share the parent's day shows no date.
	// Before the plain mirror, so copy and drag highlight match what is
	// drawn. Skipped when the header would not fit, and for a
	// summary-built parent that has no time yet.
	if !parentIsSelected && m.parent.Timestamp != "" {
		if date := messages.DateFromTS(m.parent.TS); date != "" {
			dated := messages.FormatShortDate(date) + ", " + m.parent.Timestamp
			parentContent = messages.ReplaceHeaderTimestamp(parentContent, parentHeader, m.parent.Timestamp, dated, parentHeaderBudget)
		}
	}
	parentPlain := messages.PlainLines(parentContent)
	parentImageText := messages.ImageTextSpans(parentContent, width, len(parentPlain),
		parentRendered.ContentCol, parentRendered.EmojiImages > 0, parentRendered.SixelRows)
	// Selection border for the parent row mirrors the per-reply
	// cache-build treatment (borderSelect / borderInvis below): thick
	// left border + tint when the cursor sits on the parent, invisible
	// border otherwise so the parent's width matches the reply rows.
	pad := styles.Background
	if parentIsSelected {
		// After the plain mirror, so it keeps the short form. Skipped
		// while a text selection exists; see selectedLines.
		if !m.list.HasSelection() {
			parentContent = messages.SelectedHeader(parentContent, parentHeader, m.parent.TS, m.parent.Timestamp, parentHeaderBudget)
		}
		// The header and body paint the theme background themselves.
		// Swap it for the selection tint, the way a reply's selected
		// row does, or only the shortfall after a short line is tinted
		// and the rest of the message stays plain.
		parentContent = messages.RepaintBgToSelectionTint(parentContent, m.focused)
		parentContent = lipgloss.NewStyle().BorderStyle(thickLeftBorder).BorderLeft(true).
			BorderForeground(styles.SelectionBorderColor(m.focused)).
			BorderBackground(styles.SelectionTintColor(m.focused)).
			Background(styles.SelectionTintColor(m.focused)).
			Render(parentContent)
		pad = styles.SelectionTintColor(m.focused)
	} else if parentRendered.MentionsSelf {
		// The mention highlight a reply's unselected row gets (WrapRows).
		parentContent = lipgloss.NewStyle().BorderStyle(thickLeftBorder).BorderLeft(true).
			BorderForeground(styles.MentionHighlightBar()).
			BorderBackground(styles.MentionHighlightBg()).
			Background(styles.MentionHighlightBg()).
			Render(messages.RepaintBgToMentionTint(parentContent))
		pad = styles.MentionHighlightBg()
	} else {
		parentContent = lipgloss.NewStyle().BorderStyle(styles.InvisibleLeftBorder()).BorderLeft(true).
			BorderForeground(styles.Background).BorderBackground(styles.Background).
			Render(parentContent)
	}
	// Pad every parent row to the pane width. The parent, unlike a
	// reply, is not width-filled when rendered. A selected parent pads
	// with the tint so the highlight reaches the right edge.
	parentContent = lipgloss.NewStyle().Width(width).Background(pad).Render(parentContent)
	parentSeparator := lipgloss.NewStyle().
		Width(width).
		Background(styles.Background).
		Foreground(styles.Border).
		Render(strings.Repeat("─", width))
	parent := entrylist.Entry{
		ID:         m.parent.TS,
		Ref:        parentSelected,
		Selectable: true,
		Lines:      append(strings.Split(parentContent, "\n"), parentSeparator),
		ColOffset:  1,
		ContentCol: parentRendered.ContentCol,
	}
	if m.parent.TS != "" {
		// A parent without a ts cannot be clicked or text-selected.
		parent.Plain = parentPlain
		parent.ImageText = parentImageText
		for _, h := range parentRendered.Hits {
			if h.Kind == entrylist.HitImage || h.Kind == entrylist.HitFile || h.Kind == entrylist.HitButton {
				parent.Hits = append(parent.Hits, h)
			}
		}
		// The parent's lines are assembled here rather than through
		// WrapRows, so its clickable spans are scanned from the final
		// rendered rows directly; HitsFromSpans classifies its own
		// file attachments against their URLs, as WrapRows does.
		parent.Hits = append(parent.Hits,
			messages.HitsFromSpans(messages.ScanOsc8Spans(parent.Lines), m.parent)...)
	}

	if len(m.replies) == 0 {
		// "No replies yet" under the parent. It goes through the list so
		// a parent taller than the pane still scrolls; the scrollbar
		// reflects the parent's own height. No snap; the selection
		// overlay follows applySelection like every other path, so a
		// drag over the parent highlights while the mouse is held. The
		// parent's image hits are translated so its image is clickable.
		emptyHeight := max(replyAreaHeight-len(parent.Lines), 1)
		empty := lipgloss.NewStyle().
			Width(width).
			Height(emptyHeight).
			Background(styles.Background).
			Foreground(styles.TextMuted).
			Render("No replies yet")
		m.list.SetEntries([]entrylist.Entry{parent, {Ref: -1, Lines: strings.Split(empty, "\n")}}, width, false)
		frame := m.list.Static()
		m.sixelPaints = messages.PlaceSixel(frame, m.list.Offsets(), m.list.YOffset(), replyAreaHeight,
			func(i int) []messages.SixelImage {
				if i == 0 {
					return parentRendered.SixelRows
				}
				return nil
			}, nil,
			func(i int) string {
				return messages.MarginBgANSI(m.selected == parentSelected && !m.hideCursor, m.focused, parentRendered.MentionsSelf)
			})
		rows := m.list.Compose(frame, "", "", applySelection)
		return fitHeight(chrome+"\n"+strings.Join(rows, "\n"), height)
	}

	// A width change with the previous layout intact keeps the scroll
	// position (SetEntries, per the reanchor policy). Captured before the
	// reply-cache rebuild.
	keepPosition := m.layoutValid

	// Rebuild the reply cache if the replies or the width changed.
	//
	// The predicate intentionally excludes m.selected, m.focused,
	// m.nav.Active/Index and the theme version. The cache holds
	// renderMessage output, which depends on those fields, so any
	// state that can change rendered output for a given (reply, width)
	// MUST call InvalidateCache() on its mutation path. EnterReactionNav /
	// ExitReactionNav / ReactionNavLeft / ReactionNavRight all do;
	// MoveUp/MoveDown call ExitReactionNav before mutating selected.
	// SetFocused does too, so an unfocused thread picks up the shadow.
	if m.cache == nil || m.cacheWidth != width || m.cacheReplyLen != len(m.replies) {
		var perfReason string
		var perfStart time.Time
		if debuglog.Enabled() {
			switch {
			case m.cache == nil:
				perfReason = "cache-nil"
			case m.cacheWidth != width:
				perfReason = fmt.Sprintf("width-changed %d->%d", m.cacheWidth, width)
			default:
				perfReason = fmt.Sprintf("len-changed %d->%d", m.cacheReplyLen, len(m.replies))
			}
			perfStart = time.Now()
		}
		m.cache = m.cache[:0]
		m.replyEntries = m.replyEntries[:0]
		if m.replyIDToIdx == nil {
			m.replyIDToIdx = make(map[string]int, len(m.replies))
		} else {
			clear(m.replyIDToIdx)
		}
		// Pre-build the wrap styles ONCE (don't allocate per reply): the
		// thick left border ▌ is applied at cache-build time so View()
		// picks a slice (normal vs selected) instead of running lipgloss
		// for every visible reply on every j/k.
		wrap := messages.NewWrapStyles(m.focused, m.compact)
		for i, reply := range m.replies {
			// renderMessage's last arg ("isSelected") drives reaction-
			// nav pill highlighting, so it MUST be i == m.selected.
			r := m.renderMessage(reply, width, i == m.selected)
			// The thread pane's kitty upload order: body, blocks,
			// reactions, then attachments.
			flushes := slices.Concat(r.BodyFlushes, r.BlockFlushes, r.ReactionFlushes, r.AttachmentFlushes)
			w := messages.WrapRows(reply, r, width, wrap)
			m.replyEntries = append(m.replyEntries, entrylist.Entry{
				ID:         reply.TS,
				Ref:        i,
				Selectable: true,
				Lines:      w.Lines,
				Plain:      w.Plain,
				ContentCol: w.ContentCol,
				ImageText:  w.ImageText,
				ColOffset:  1,
				Hits:       append(r.Hits, w.LinkHits...),
			})
			m.cache = append(m.cache, messages.EntryPayload{SelSrc: w.SelSrc, ShortSrc: w.ShortSrc, Flushes: flushes, SixelRows: r.SixelRows, MentionsSelf: r.MentionsSelf})
			m.replyIDToIdx[reply.TS] = i
		}
		m.cacheWidth = width
		m.cacheReplyLen = len(m.replies)
		m.flushKey.selected = math.MinInt // re-emit the kitty uploads
		if debuglog.Enabled() {
			debuglog.Perf("thread.buildCache N=%d width=%d took=%s reason=%s",
				len(m.replies), width, time.Since(perfStart), perfReason)
		}
	}

	// The list: the parent, then for each reply its day divider (when
	// its local day differs from the previous one, seeded with the
	// parent's), the "── new ──" landmark before the first reply past
	// the unread boundary, the reply, and a blank row between replies
	// (the channel pane's spacing). Dividers, landmark and spacers are
	// decorations: not selectable, not text-selectable.
	replySeparator := lipgloss.NewStyle().
		Width(width).
		Background(styles.Background).
		Render("")
	var newLandmark string
	if m.unreadBoundaryTS != "" {
		newLandmark = lipgloss.NewStyle().
			Width(width).
			Background(styles.Background).
			Foreground(styles.Error).
			Bold(true).
			Align(lipgloss.Center).
			Render("── new ──")
	}
	dateSeparatorStyle := messages.DividerStyle(width)
	decoration := func(row string) entrylist.Entry { return entrylist.Entry{Ref: -1, Lines: []string{row}} }
	entries := make([]entrylist.Entry, 0, 2*len(m.replyEntries)+2)
	entries = append(entries, parent)
	// sixel is index-aligned with entries: the images of the parent and
	// of each reply, nil for the decorations between them. margins is
	// aligned the same way: the background an avatar's sixel margin is
	// repainted with, "" for entries with no avatar gutter.
	sixel := make([][]messages.SixelImage, 0, cap(entries))
	margins := make([]string, 0, cap(entries))
	sixel = append(sixel, parentRendered.SixelRows)
	margins = append(margins, messages.MarginBgANSI(m.selected == parentSelected && !m.hideCursor, m.focused, parentRendered.MentionsSelf))
	lastDate := messages.DateFromTS(m.parent.TS)
	landmarkInserted := false
	for i, e := range m.replyEntries {
		if replyDate := messages.DateFromTS(m.replies[i].TS); replyDate != "" && replyDate != lastDate {
			entries = append(entries, decoration(dateSeparatorStyle.Render("── "+messages.FormatDateSeparator(replyDate)+" ──")))
			sixel = append(sixel, nil)
			margins = append(margins, "")
			lastDate = replyDate
		}
		if !landmarkInserted && newLandmark != "" && m.replies[i].TS > m.unreadBoundaryTS {
			entries = append(entries, decoration(newLandmark))
			sixel = append(sixel, nil)
			margins = append(margins, "")
			landmarkInserted = true
		}
		entries = append(entries, e)
		sixel = append(sixel, m.cache[i].SixelRows)
		margins = append(margins, messages.MarginBgANSI(m.selected == i && !m.hideCursor, m.focused, m.cache[i].MentionsSelf))
		if i < len(m.replyEntries)-1 {
			entries = append(entries, decoration(replySeparator))
			sixel = append(sixel, nil)
			margins = append(margins, "")
		}
	}
	m.list.SetEntries(entries, width, keepPosition)

	// Kitty uploads for every reply (the thread cache is small, so no
	// visibility scoping), written straight to the terminal output: APC
	// sequences embedded in line content get mangled by the renderer.
	// Re-emitted only when the layout changes, as before.
	key := m.flushKey
	key.selected, key.width, key.height, key.hasSelection = m.selected, width, replyAreaHeight, m.list.HasSelection()
	if key != m.flushKey || !m.layoutValid {
		var kittyFlushBuf bytes.Buffer
		for _, p := range m.cache {
			for _, fl := range p.Flushes {
				if fl != nil {
					_ = fl(&kittyFlushBuf)
				}
			}
		}
		if kittyFlushBuf.Len() > 0 {
			_, _ = imgpkg.KittyOutput.Write(kittyFlushBuf.Bytes())
		}
		m.flushKey = key
	}

	// Snap to the cursor if it moved, slice the window, translate the
	// reply hits (content-relative), overlay the selection, draw the
	// scrollbar.
	frame := m.list.Layout(m.selected, m.cursorLines)
	if off := m.list.YOffset(); off != m.lastYOffset {
		m.lastYOffset = off
		m.scrollDirty = true
	}
	m.sixelPaints = messages.PlaceSixel(frame, m.list.Offsets(), m.list.YOffset(), replyAreaHeight,
		func(i int) []messages.SixelImage { return sixel[i] }, nil,
		func(i int) string { return margins[i] })
	rows := m.list.Compose(frame, "", "", applySelection)
	m.layoutValid = true
	return fitHeight(chrome+"\n"+strings.Join(rows, "\n"), height)
}

// HitTestBreadcrumbChannel reports whether pane-local (row, col) lands on
// the breadcrumb's channel label - the span the click router turns into
// closing the thread and returning to the channel, the mouse equivalent
// of the hint's esc. Row 0 is the breadcrumb row, the first row under the
// pane's top border; the span covers the label only, not the separator.
func (m *Model) HitTestBreadcrumbChannel(row, col int) bool {
	return row == 0 && col >= 0 && m.crumbChannelCols > 0 && col < m.crumbChannelCols
}

// HitTestReaction returns the (reply index, reaction emoji name) at
// (row, col) within the thread's content area, or ok=false when no
// reaction pill covers that cell. Coordinate frame: row 0 is the first
// row under the chrome, as for messages.Model.HitTestReaction (the
// app-level mouse handler subtracts ChromeHeight). Hits come from the
// most recent View().
func (m *Model) HitTestReaction(row, col int) (replyIdx int, emoji string, ok bool) {
	h, ok := m.list.HitTest(entrylist.HitReaction, row, col)
	if !ok {
		return 0, "", false
	}
	return h.Ref, h.Key, true
}

// HitTestLink returns the URL of the hyperlink at (row, col) within
// the thread's content area, or ok=false when no link span covers that
// cell. Coordinate frame mirrors HitTestReaction.
func (m *Model) HitTestLink(row, col int) (url string, ok bool) {
	h, ok := m.list.HitTest(entrylist.HitLink, row, col)
	if !ok || h.Key == "" {
		return "", false
	}
	return h.Key, true
}

// HitTestImage returns the ts of the message (the parent or a reply)
// and the attachment index of the inline image at (row, col) within the
// thread's content area, or ok=false when no image footprint covers
// that cell. Coordinate frame mirrors HitTestReaction.
func (m *Model) HitTestImage(row, col int) (ts string, attIdx int, ok bool) {
	h, ok := m.list.HitTest(entrylist.HitImage, row, col)
	if !ok || h.Key == "" {
		return "", 0, false
	}
	switch {
	case h.Ref == parentSelected:
		return m.parent.TS, h.Aux, m.parent.TS != ""
	case h.Ref >= 0 && h.Ref < len(m.replies):
		return m.replies[h.Ref].TS, h.Aux, true
	}
	return "", 0, false
}

// HitTestFile returns the ts of the message (the parent or a reply)
// and the attachment index of the "[File]" line at (row, col), or
// ok=false. Coordinate frame mirrors HitTestReaction.
func (m *Model) HitTestFile(row, col int) (ts string, attIdx int, ok bool) {
	h, ok := m.list.HitTest(entrylist.HitFile, row, col)
	if !ok {
		return "", 0, false
	}
	switch {
	case h.Ref == parentSelected:
		return m.parent.TS, h.Aux, m.parent.TS != ""
	case h.Ref >= 0 && h.Ref < len(m.replies):
		return m.replies[h.Ref].TS, h.Aux, true
	}
	return "", 0, false
}

// HitTestButton returns the message (the parent or a reply) and the
// index in its ButtonActions of the Block Kit button at (row, col), or
// ok=false. Coordinate frame mirrors HitTestReaction.
func (m *Model) HitTestButton(row, col int) (msg messages.MessageItem, idx int, ok bool) {
	h, ok := m.list.HitTest(entrylist.HitButton, row, col)
	if !ok {
		return messages.MessageItem{}, 0, false
	}
	switch {
	case h.Ref == parentSelected && m.parent.TS != "":
		return m.parent, h.Aux, true
	case h.Ref >= 0 && h.Ref < len(m.replies):
		return m.replies[h.Ref], h.Aux, true
	}
	return messages.MessageItem{}, 0, false
}

// fitHeight keeps the first height rows of s, as the old outer
// MaxHeight(height) did when a floored reply area (height < chrome + 1)
// made the pane one row too tall.
func fitHeight(s string, height int) string {
	if height <= 0 {
		return s
	}
	if rows := strings.Split(s, "\n"); len(rows) > height {
		return strings.Join(rows[:height], "\n")
	}
	return s
}

// renderContext is what messages.RenderMessage reads from the thread
// pane. ImageChannel is the channel ID, where the channel pane uses the
// channel name (plan decision P3).
func (m *Model) renderContext() *messages.RenderContext {
	if m.imgRenderer == nil {
		m.imgRenderer = imgrender.NewRenderer()
	}
	return &messages.RenderContext{
		ColoredUsernames: m.coloredUsernames,
		Compact:          m.compact,
		UserStatuses:     m.userStatuses,
		UserNames:        m.userNames,
		ChannelNames:     m.channelNames,
		UserGroups:       m.userGroups,
		Self:             messages.SelfMentions{UserID: m.currentUserID, Groups: m.selfGroups},
		Emoji:            m.emojiCtx,
		Images:           m.imgRenderer,
		ImageChannel:     m.channelID,
		Nav:              m.nav,
	}
}

// DraftRenderContext is the render context for the draft preview; see
// messages.(*Model).DraftRenderContext.
func (m *Model) DraftRenderContext() *messages.RenderContext {
	rc := m.renderContext()
	rc.Emoji.PlaceCtx = emojiutil.PlaceContext{}
	rc.SearchTerms = nil
	rc.Nav = messages.ReactionNav{}
	rc.ReplyAvatar = nil
	return rc
}

// DraftRenderOptions are the draft preview's render options; see
// messages.(*Model).DraftRenderOptions.
func (m *Model) DraftRenderOptions(userID string) messages.RenderOptions {
	opt := messages.RenderOptions{BodyOnly: true}
	if !m.compact && m.showAvatars && m.avatarFn != nil {
		opt.Avatar = m.avatarFn(userID)
	}
	return opt
}

// renderMessage renders msg with the thread pane's options: an avatar
// only with SetShowAvatars, no "(edited)", no broadcast label and no
// reply affordance. Image hits are recorded so a click opens the
// preview, and sixel rows so View can paint sixel images, as in the
// channel pane.
func (m *Model) renderMessage(msg messages.MessageItem, width int, isSelected bool) messages.RenderedMessage {
	msg = m.huddleView(msg)
	opt := messages.RenderOptions{IsSelected: isSelected, ImageHits: true, SixelRows: true}
	if !m.compact && m.showAvatars && m.avatarFn != nil {
		opt.Avatar = m.avatarFn(msg.UserID)
		opt.AvatarSixelKey, opt.AvatarSixel = messages.SixelAvatar(m.sixelAvatarFn, msg.UserID)
	}
	return messages.RenderMessage(msg, width, m.renderContext(), opt)
}

// huddleView is the render copy of a huddle announcement: a message by
// its starter when the thread has replies (the parent's own ReplyCount may
// lag behind the loaded replies), else unchanged. See messages.HuddleView.
func (m *Model) huddleView(msg messages.MessageItem) messages.MessageItem {
	if msg.TS == m.parent.TS && len(m.replies) > msg.ReplyCount {
		msg.ReplyCount = len(m.replies)
	}
	return messages.HuddleView(msg, m.userNames)
}

// SixelPlacements returns the placements the most recent View wants
// painted, in the pane's local frame (row 0 is the first row under the
// chrome; see imgpkg.SixelPaint), as messages.(*Model).SixelPlacements
// does for the channel pane. Valid until the next View call.
func (m *Model) SixelPlacements() []imgpkg.SixelPaint { return m.sixelPaints }
