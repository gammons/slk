// internal/ui/msgs.go
//
// Inter-component message types for the bubbletea Update loop.
//
// Phase 1 of the SOLID refactor of internal/ui/app.go: this file collects
// every *Msg type that previously lived in app.go alongside the App
// struct. Moving them out keeps app.go focused on the App lifecycle
// (Init/Update/View) instead of also being the catalog of every event
// the program emits.
//
// No semantic change in this commit: same package, same declarations,
// same field tags. Anything that imported these by name continues to
// compile unchanged.
package ui

import (
	"image"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/core"
	emojiutil "github.com/gammons/slk/internal/emoji"
	"github.com/gammons/slk/internal/ids"
	"github.com/gammons/slk/internal/ui/messages"
	"github.com/gammons/slk/internal/ui/peerstatus"
	"github.com/gammons/slk/internal/ui/searchresults"
	"github.com/gammons/slk/internal/ui/sidebar"
	"github.com/gammons/slk/internal/ui/styles"
	"github.com/gammons/slk/internal/ui/workspace"
)

// EmojiImageReadyMsg re-exports emoji.EmojiImageReadyMsg so reducers
// can refer to it without an extra import. Dispatched when a previously
// cold-cache emoji finishes fetching and is now warm-renderable across
// every UI surface that renders emoji.
type EmojiImageReadyMsg = emojiutil.EmojiImageReadyMsg

// emojiInvalidateMsg is dispatched by the debounce timer scheduled from
// the EmojiImageReadyMsg reducer arm. When it lands, the App performs a
// single wholesale cache invalidation across every emoji-rendering
// surface. All EmojiImageReadyMsg arrivals during the debounce window
// collapse to this one invalidation — without coalescing a busy channel
// with N cold-cache emoji would produce N full rebuilds (a few hundred
// RenderMessage calls each) on the UI thread in rapid succession,
// presenting as a multi-second freeze.
//
// Lowercase (unexported) because no other package dispatches this — it
// is purely an internal debounce signal.
type emojiInvalidateMsg struct{}

// Messages sent between components
type (
	ChannelSelectedMsg struct {
		ID   string
		Name string
		// Type is the channel type ("channel", "private", "dm",
		// "group_dm"); used to render a type-aware glyph in the
		// message-pane header and status bar. May be empty when
		// callers don't yet know the type — the UI then falls
		// back to a default `#` glyph.
		Type string
		// FromHistory marks navigations synthesized by Ctrl+H /
		// Ctrl+L. The case ChannelSelectedMsg handler suppresses
		// pushing onto navHistory when this is true so back/forward
		// walks don't grow the stack on every step. Visit recording
		// is unaffected — going back to a channel still updates its
		// last-visited timestamp.
		FromHistory bool
		// TeamID, when set, is the workspace the selection was made
		// in. applyLocation sets it because its command is queued: a
		// workspace switch reduced first would otherwise apply one
		// workspace's channel in another. Empty means "the active
		// workspace", which is what every other sender means.
		TeamID string
		// LinkSeq numbers the link jump that produced this selection.
		// Zero means the selection is not a link jump's delayed result
		// and is always applied; a non-zero stale number means a newer
		// jump replaced it, and the receiver drops it.
		LinkSeq uint64
		// KeepFocus leaves focus where it is instead of moving it to
		// the messages pane: Enter in the sidebar, and the channel
		// restore after Enter in the workspace rail
		// (WorkspaceSwitchedMsg.KeepFocus), set it under [sidebar]
		// enter_keeps_focus.
		KeepFocus bool
	}
	MessagesLoadedMsg struct {
		ChannelID  string
		Messages   []messages.MessageItem
		LastReadTS string
		// MarkedTS is the ts the fetcher already marked the channel
		// read at, or "" if it marked nothing. ChannelService.Fetch
		// marks on entry and sets this; the reconnect refresh
		// (rtmEventHandler.refreshChannel in cmd/slk/main.go) reuses
		// this message but deliberately does not mark, and leaves it
		// empty. The reducer records it
		// as a self-mark so the resulting channel_marked echo does not
		// drag the divider off LastReadTS. See selfMarkDedup.
		MarkedTS string
	}
	OlderMessagesLoadedMsg struct {
		ChannelID string
		// AnchorTS is the OldestTS the fetch was keyed to (the
		// buffer's oldest message at dispatch time). The reducer
		// drops the result if the buffer's oldest no longer matches
		// — that means the buffer was replaced mid-flight (e.g. by a
		// jump-to-message FetchAround) and prepending would splice an
		// unrelated older block onto the new window.
		AnchorTS string
		Messages []messages.MessageItem
	}
	// MessagesAroundLoadedMsg delivers a history window fetched around
	// TargetTS (jump-to-message navigation: search matches, search
	// results, permalinks whose target is outside the loaded buffer).
	// The reducer replaces the pane buffer and selects TargetTS.
	MessagesAroundLoadedMsg struct {
		ChannelID string
		TargetTS  string
		Messages  []messages.MessageItem // ascending by TS, like MessagesLoadedMsg
		// ThreadTS is the target's thread parent when the cache knows
		// the target is a reply. Channel history never contains a
		// reply, so a permalink that names one without ?thread_ts=
		// opens the thread instead of reporting the message missing.
		ThreadTS string
		// Seq numbers the jump that requested this around-fetch. Zero
		// means an untracked result (a test fixture or another caller)
		// and is always applied; a non-zero stale number means a newer
		// jump cancelled the fetch, and the result is dropped instead of
		// swapping the pane or opening the old thread.
		Seq uint64
		Err error
	}
	// ChannelSearchResultsMsg delivers in-channel FTS results for the `/`
	// search. TSes are match timestamps newest-first; Terms are the folded
	// query terms for highlighting. Empty TSes = no matches. Gen echoes
	// App.searchGen at dispatch time (stamped UI-side in mode_search.go);
	// the reducer drops results from a superseded generation.
	ChannelSearchResultsMsg struct {
		ChannelID string
		Query     string
		Terms     []string
		TSes      []string
		Gen       uint64
		Err       error
	}
	// WorkspaceSearchResultsMsg delivers server-side search.messages
	// results for the ctrl+f modal. Total is Slack's reported total match
	// count (may exceed len(Items); v1 fetches the first page only). When
	// Truncated is true, more results exist but the total is unknown.
	WorkspaceSearchResultsMsg struct {
		Query     string
		Items     []searchresults.Item
		Total     int
		Truncated bool
		Err       error
	}
	NewMessageMsg struct {
		ChannelID string
		Message   messages.MessageItem
		// Changed marks a message_changed echo of a message already
		// shown: the panes update it in place instead of appending. It
		// is not Message.IsEdited, which only says Slack stamped the
		// message "edited" (an unfurl is a change nobody edited).
		Changed bool
	}
	// MessageDeliveryMsg reports a new delivery status for one of the
	// user's own messages (see core.Delivery.Update).
	MessageDeliveryMsg struct {
		ChannelID string
		TS        string
		Delivery  core.Delivery
	}
	// MessagesReadMsg reports that a recipient has read the channel up
	// to and including the message ThroughTS: every own message at or
	// before it that was sent or delivered becomes read
	// (core.Delivery.Read).
	MessagesReadMsg struct {
		ChannelID string
		ThroughTS string
	}
	SendMessageMsg struct {
		ChannelID string
		Text      string
	}
	ThreadOpenedMsg struct {
		ChannelID string
		ThreadTS  string
		ParentMsg messages.MessageItem
	}
	ThreadRepliesLoadedMsg struct {
		ThreadTS string
		Replies  []messages.MessageItem
		// FromCache marks the instant render from SQLite that precedes
		// the network fetch. It only renders: the cache can lag Slack
		// (or hold rows Slack dropped), so marking the thread read from
		// it raced the fetched result's mark with a stale cursor. The
		// zero value is the fetched result, which alone marks.
		FromCache bool
	}
	SendThreadReplyMsg struct {
		ChannelID string
		ThreadTS  string
		Text      string
		// Broadcast is Slack's "Also send to #channel": the reply is
		// additionally posted to the parent channel feed
		// (reply_broadcast=true; Slack echoes it with the
		// thread_broadcast subtype).
		Broadcast bool
	}
	ThreadReplySentMsg struct {
		ChannelID string
		ThreadTS  string
		LocalTS   string // optimistic-placeholder id; see MessageSentMsg.LocalTS
		Message   messages.MessageItem
		// Broadcast mirrors SendThreadReplyMsg.Broadcast; when true the
		// reducer also lands the message in the channel pane as a
		// thread_broadcast row.
		Broadcast bool
	}
	// ThreadReplySendFailedMsg is returned when chat.postMessage for a
	// thread reply fails. Mirrors MessageSendFailedMsg.
	ThreadReplySendFailedMsg struct {
		ChannelID string
		ThreadTS  string
		LocalTS   string
		Reason    string
		// Broadcast mirrors SendThreadReplyMsg.Broadcast so the failure
		// handler can also roll back the optimistic thread_broadcast
		// row in the channel feed.
		Broadcast bool
	}
	// ThreadsViewActivatedMsg is dispatched when the user picks the
	// synthetic Threads sidebar row. The App switches the message pane to
	// the threads-list view and (re)fetches the involved-threads list.
	ThreadsViewActivatedMsg struct {
		KeepFocus bool // as on ChannelSelectedMsg
	}
	// ThreadsListLoadedMsg carries a freshly loaded list of involved-thread
	// summaries for the named workspace. The App ignores it if it doesn't
	// match the active team.
	ThreadsListLoadedMsg struct {
		TeamID    string
		Summaries []core.ThreadSummary
		// SubscriptionsAvailable reflects whether the most recent
		// subscription sync succeeded in fetching the authoritative
		// thread-subscription list. The threads view renders a banner
		// when false (Task 10 wires the renderer).
		SubscriptionsAvailable bool
	}
	// ThreadsListDirtyMsg is dispatched when something that could affect
	// the involved-threads list has changed (new message, mention, etc.)
	// and the list should be refetched. Ignored if not the active team.
	//
	// Senders need not deduplicate or debounce: reduceThreads coalesces
	// these on receipt, so several from several senders inside one
	// threadsDirtyDebounce window cost a single refetch.
	ThreadsListDirtyMsg struct {
		TeamID string
	}
	// DraftsViewActivatedMsg is dispatched when the user picks the
	// synthetic Drafts sidebar row. The App switches the message pane
	// to the drafts list. Mirrors ThreadsViewActivatedMsg.
	DraftsViewActivatedMsg struct {
		KeepFocus bool // as on ChannelSelectedMsg
	}
	// ActivityViewActivatedMsg is dispatched when the user picks the
	// synthetic Activity sidebar row (or runs :activity). The App
	// switches the message pane to the Activity view and fetches the
	// feed. Mirrors ThreadsViewActivatedMsg.
	ActivityViewActivatedMsg struct {
		KeepFocus bool // as on ChannelSelectedMsg
	}
	// ActivityListLoadedMsg carries a freshly loaded page of Activity
	// feed items for the named workspace. The App ignores it if it
	// doesn't match the active team. Mirrors ThreadsListLoadedMsg.
	ActivityListLoadedMsg struct {
		TeamID string
		Items  []core.ActivityItem
		// request numbers the list requests in the order they were made
		// (App.fetchActivity).
		request int
	}
	// ActivitySelectedMsg is dispatched when the user presses Enter on
	// (or clicks) an Activity row. The App opens the underlying thread
	// (ThreadTS set) or channel message (jumps to TS); an item with no
	// channel has nothing to open and is acknowledged instead. Ignored
	// if TeamID is not the active team.
	ActivitySelectedMsg struct {
		TeamID string
		Item   core.ActivityItem
	}
	// AppHomeLoadedMsg carries an app DM's Home tab, fetched when the
	// conversation was opened. Home is nil with Err nil when the
	// conversation has no Home tab (a plain bot DM, or a member
	// workspace Slack does not serve a home view for); the pane then
	// keeps showing messages. A non-nil Err means the fetch itself
	// failed: whether the tab exists is unknown, so the App keeps the
	// tab it already has. The App ignores a result for a channel or
	// workspace it has left.
	AppHomeLoadedMsg struct {
		TeamID    string
		ChannelID string
		Home      *core.AppHome
		Err       error
		// Seq is the press generation that asked for this fetch (0 for
		// the channel-open fetch), so a stale press's result cannot end
		// the current press's progress dots.
		Seq uint64
	}
	// AppViewOpenedMsg carries a modal an app opened for the user
	// (view_opened). The App shows it over everything else; a view for
	// a workspace no longer on screen is ignored.
	AppViewOpenedMsg struct {
		TeamID string
		View   *core.AppView
	}
	// AppViewUpdatedMsg replaces the content of a modal that is already
	// on screen (view_updated with an inline view). Unlike an open, it
	// never brings back a dialog the user has dismissed; a different
	// view ID is a pushed view and replaces the one shown.
	AppViewUpdatedMsg struct {
		TeamID string
		View   *core.AppView
	}
	// AppViewLoadedMsg carries a modal's fetched content, either
	// because Slack asked for a refresh (view_updated without an inline
	// view) or after a pressed button. View is nil with Err nil when
	// Slack no longer has the view: the App dismisses it. A non-nil Err
	// leaves what is on screen alone.
	AppViewLoadedMsg struct {
		TeamID string
		ViewID string
		View   *core.AppView
		Err    error
		// Gen is the inline-content generation the fetch started at; a
		// result from before a newer frame is dropped. Fetch orders the
		// fetches among themselves: a fetch started before one already
		// applied is dropped. Both are 0 for a message that did not
		// come from a fetch slk started.
		Gen   uint64
		Fetch uint64
	}
	// AppViewNeedsRefreshMsg asks the App to fetch a modal's content
	// after Slack signalled an update that carried no inline view.
	AppViewNeedsRefreshMsg struct {
		TeamID string
		ViewID string
	}
	// ActivityBodiesLoadedMsg carries hydrated message bodies for the
	// refs in a freshly loaded Activity page (fetched via messages.list
	// as a second step after activity.feed, which returns refs only).
	// Bodies are keyed by core.ActivityMsgKey(channelID, ts). Ignored
	// if it doesn't match the active team.
	ActivityBodiesLoadedMsg struct {
		TeamID string
		Bodies map[string]core.ActivityMessage
	}
	// ActivityToggleUnreadMsg flips the Activity view's unread-only
	// filter and re-fetches the feed with the new flag (the server does
	// the filtering). Dispatched by the unread-toggle key while the
	// Activity view is focused.
	ActivityToggleUnreadMsg struct{}
	// ActivityBadgeUpdatedMsg carries a workspace's total unread
	// activity - the number the sidebar's Activity badge shows. Sent
	// once per workspace at boot (from client.counts) and again
	// whenever the server pushes badge_counts_updated. The total is
	// absolute; the badge never derives itself from the loaded feed
	// page, whose unread count undercounts (the page holds only the
	// newest items) and moves when the unread filter re-fetches.
	ActivityBadgeUpdatedMsg struct {
		TeamID string
		Total  int
	}
	// ActivityClearedMsg reports the result of asking Slack to clear
	// Item, which the list has already dropped.
	ActivityClearedMsg struct {
		TeamID string
		Item   core.ActivityItem
		Err    error
	}

	// ActivityReadSetMsg reports the result of asking Slack to mark one
	// Activity item read (Read=true) or unread. The App changed the
	// item before asking; a non-nil Err makes it undo that change.
	// Ignored if TeamID is not the active team.
	ActivityReadSetMsg struct {
		TeamID string
		Key    string
		Read   bool
		Err    error
	}
	ConnectionStateMsg struct {
		State int // 0=connecting, 1=connected, 2=disconnected
	}
	ReactionAddedMsg struct {
		ChannelID string
		MessageTS string
		UserID    string
		Emoji     string
	}
	ReactionRemovedMsg struct {
		ChannelID string
		MessageTS string
		UserID    string
		Emoji     string
	}
	ReactionSentMsg struct {
		// Identifies the optimistic update to roll back if the API
		// call failed. Remove is the operation that was attempted, so
		// the rollback applies its inverse.
		ChannelID string
		MessageTS string
		Emoji     string
		UserID    string
		Remove    bool
		Err       error
	}
	ChannelMarkedReadMsg struct {
		ChannelID string
	}
	DMNameResolvedMsg struct {
		ChannelID   string
		DisplayName string
		// IsBot is true when the resolved peer is a Slack app or bot.
		// On first run (before the background users.list fetch has
		// landed), bot DMs are initially classified as Type="dm" and
		// the resolveUser path discovers the IsBot flag asynchronously
		// via users.info. The App handler flips Type to "app" when
		// this lands so the row hops into the Apps section live.
		IsBot bool
	}
	// UserResolvedMsg arrives asynchronously after main.go's per-workspace
	// userResolver completes a users.info round-trip for a previously-
	// unknown message author. The handler patches the in-memory display
	// name on the messagepane and threadPanel so rows authored by this
	// user re-render with the real name on the next View().
	UserResolvedMsg struct {
		TeamID      string
		UserID      string
		DisplayName string
		// Username is the Slack handle when the resolving call knew it
		// (a profile fetch does); empty when only a cached name was
		// learned, in which case the workspace's UserHandles map
		// already has it.
		Username string
		IsBot    bool
	}
	// ChannelResolvedMsg learns a mention name without joining the channel
	// or adding it to the sidebar and compose pickers.
	ChannelResolvedMsg struct {
		TeamID    string
		ChannelID string
		Name      string
	}
	// UserExternalMsg flags a single user as external (Slack Connect /
	// shared-channel guest). Emitted by the user-resolution path when a
	// users.info response shows team_id != workspace TeamID. The App
	// updates externalUsers and re-pushes user-list state to the pickers only
	// for TeamID's active workspace. External is relative to that workspace,
	// not an intrinsic property of a user shared across workspaces.
	UserExternalMsg struct {
		TeamID     string
		UserID     string
		IsExternal bool
	}
	// UserDeactivatedMsg reports that a user's deactivated state changed or
	// was freshly observed: true when Slack says the account is
	// deactivated, false when a profile shows it active again. Unlike
	// UserExternalMsg it carries no TeamID, because an account is
	// deactivated everywhere; the App updates its one global set and
	// refilters every surface.
	UserDeactivatedMsg struct {
		UserID      string
		Deactivated bool
		// Seq orders this update against workspace snapshots (their
		// DeactivatedSeq): a snapshot with a lower number was read
		// before this change and does not hide the user again.
		Seq uint64
	}
	WorkspaceSwitchedMsg struct {
		TeamID   string
		TeamName string
		// Domain is the workspace's slack.com subdomain (e.g.
		// "truelist-workspace"), from auth.test. Used to decide
		// whether an archive permalink belongs to this workspace.
		Domain           string
		PermalinkDomains []string // configured aliases for archive permalink routing
		// EnterpriseID is the Enterprise Grid the workspace belongs to
		// ("" off a grid); GridMember says whether it is a member
		// workspace rather than the org-level one. On a grid every
		// workspace's links carry the org's domain, so the domain alone
		// cannot say which workspace owns an archive channel.
		EnterpriseID string
		GridMember   bool
		// UserHandles maps user ID -> Slack handle for every cached
		// user, across workspaces: the @ picker matches handles as
		// well as display names, and a Grid user's row is stored
		// under the workspace that first cached it.
		UserHandles  map[string]string
		Theme        string // resolved theme name (per-workspace or global default)
		SidebarWidth int    // resolved sidebar width (per-workspace or global default)
		ThreadWidth  int    // the workspace's thread pane width, 0 for automatic
		Channels     []sidebar.ChannelItem
		// ChannelNames includes known non-member channels for mention rendering.
		ChannelNames map[string]string
		FinderItems  []core.ChannelFinderItem
		UserNames    map[string]string
		// UserStatuses is every cached user's custom status, for author
		// names and DM rows. DND is not cached; RefreshPeerDND fetches it
		// and delivers it as UserDNDChangeMsg.
		UserStatuses map[string]peerstatus.Status
		// ExternalUsers maps userID -> true for users this workspace
		// considers Slack Connect / shared-channel guests. Hydrated from
		// the target workspace's cache projection (DB.ExternalUsers), not
		// another workspace's stored flag, before new userResolver lookups
		// fire. Order matters: the App handler applies this BEFORE
		// SetUserNames so the picker rebuild sees the external flags.
		ExternalUsers map[string]bool
		// DeactivatedUsers is the global set of deactivated user IDs (the
		// cache's, plus this workspace's IM peers Slack flagged). Merged
		// into the App's set BEFORE SetChannels, the finder items and
		// SetUserNames, so those are filtered on first build.
		DeactivatedUsers map[string]bool
		// DeactivatedSeq is the UserDeactivatedMsg.Seq the engine had
		// reached when it read DeactivatedUsers. A user whose last live
		// update has a higher Seq is skipped: the snapshot predates it.
		DeactivatedSeq uint64
		UserID         string
		CustomEmoji    map[string]string
		UserGroups     map[string]string
		SelfUserGroups map[string]bool // usergroup IDs the user is in
		// SectionsProvider supplies Slack-native sidebar sections for this
		// workspace. Nil means "use config-glob behavior" (the App's
		// sidebar reverts to its existing name-keyed buckets).
		SectionsProvider sidebar.SectionsProvider
		// SectionDefaults are the workspace's [sections] ordering and
		// collapse defaults, read-only, for the sidebar's config mode.
		SectionDefaults map[string]sidebar.SectionDefault
		// ChannelSort and BoostUnreads are the workspace's Slack sidebar
		// sort prefs, which [sidebar] sort_channels = "auto" follows.
		ChannelSort  string
		BoostUnreads bool
		// DefaultChannel is the workspace's configured default_channel,
		// matched by matchChannelByName. It is opened on the first switch
		// to the workspace in a session, and when the channel last viewed
		// there is gone.
		DefaultChannel string
		// RefreshPeerDND, if set, is appended to reduceWorkspaceSwitched's
		// batch after the switch applies. It fetches DM peers' DND for
		// this workspace and delivers results as UserDNDChangeMsg.
		RefreshPeerDND tea.Cmd
		// AfterSwitch, if set, is appended to reduceWorkspaceSwitched's
		// batch after activeTeamID is updated, like RefreshPeerDND. cmd/slk
		// uses it to start reporting the workspace's newly learned user
		// names as UserResolvedMsg; any sent before the switch applied
		// would be dropped as belonging to an inactive workspace.
		AfterSwitch tea.Cmd
		// KeepFocus is set on the result of a switch made by Enter in
		// the workspace rail under [sidebar] enter_keeps_focus, so the
		// last-channel restore leaves focus in the rail.
		KeepFocus bool
		// FinderPermalinkSeq ties this switch to one pasted permalink.
		// Zero for every other switch. A newer paste bumps the App's
		// counter, so a switch that finishes late does not consume the
		// link that replaced it.
		FinderPermalinkSeq uint64
	}
	// ReadStateChangedMsg is sent whenever the persistent read state changes,
	// so panels that read from cache.GetWorkspaceReadState re-render.
	// ChannelID may be "" if the change is multi-channel (e.g., batch update
	// from reconnect catch-up).
	ReadStateChangedMsg struct {
		WorkspaceID string
		ChannelID   string
	}
	// ConversationOpenedMsg is sent when Slack delivers an mpim_open,
	// im_created, group_joined, or channel_joined event. The TeamID
	// disambiguates events for inactive workspaces; only events whose
	// TeamID matches the currently-active workspace mutate the live
	// sidebar and channel finder — others are persisted in the
	// workspace's WorkspaceContext for when the user switches in.
	ConversationOpenedMsg struct {
		TeamID     string
		Item       sidebar.ChannelItem
		FinderItem core.ChannelFinderItem
	}
	// ChannelFinderItemUpdatedMsg updates one channel-finder row without
	// touching the active sidebar. Matrix uses it for a room in another
	// space whose name or topic changed in a live sync; the App upserts
	// the row and refreshes any open header showing that room.
	ChannelFinderItemUpdatedMsg struct {
		Item core.ChannelFinderItem
	}
	// SectionsRefreshedMsg is sent when a workspace's Slack-native
	// section state has mutated (via channel_section_* WS events) and
	// the channel list needs to be re-bucketed in the sidebar. Channels
	// carries a fresh slice with updated Section fields. The App only
	// rebuckets if TeamID matches the active workspace; inactive
	// workspaces have already been mutated in-place in their
	// WorkspaceContext.
	SectionsRefreshedMsg struct {
		TeamID   string
		Channels []sidebar.ChannelItem
	}
	// ChannelMembershipMsg is published by membership.Manager when a
	// channel's member set has been loaded, updated by a delta event, or
	// refreshed after a TTL miss / reconnect. MemberIDs is the full member
	// list (not a delta). Snapshots from the active workspace are
	// shared by both compose pickers.
	ChannelMembershipMsg struct {
		TeamID    string
		ChannelID string
		MemberIDs []string
	}
	WorkspaceReadyMsg struct {
		TeamID   string
		TeamName string
		// Domain is the workspace's slack.com subdomain (e.g.
		// "truelist-workspace"), from auth.test. Used to decide
		// whether an archive permalink belongs to this workspace.
		Domain           string
		PermalinkDomains []string // configured aliases for archive permalink routing
		// EnterpriseID is the Enterprise Grid the workspace belongs to
		// ("" off a grid); GridMember says whether it is a member
		// workspace rather than the org-level one. On a grid every
		// workspace's links carry the org's domain, so the domain alone
		// cannot say which workspace owns an archive channel.
		EnterpriseID string
		GridMember   bool
		// UserHandles maps user ID -> Slack handle for every cached
		// user, across workspaces: the @ picker matches handles as
		// well as display names, and a Grid user's row is stored
		// under the workspace that first cached it.
		UserHandles  map[string]string
		Theme        string // resolved theme name (per-workspace or global default)
		SidebarWidth int    // resolved sidebar width (per-workspace or global default)
		ThreadWidth  int    // the workspace's thread pane width, 0 for automatic
		Channels     []sidebar.ChannelItem
		// ChannelNames includes known non-member channels for mention rendering.
		ChannelNames map[string]string
		FinderItems  []core.ChannelFinderItem
		UserNames    map[string]string
		// UserStatuses is every cached user's custom status, for author
		// names. DM peers' DND arrives separately after connect.
		UserStatuses map[string]peerstatus.Status
		// ExternalUsers maps userID -> true for users this workspace
		// considers Slack Connect / shared-channel guests. Hydrated from
		// the target workspace's cache projection (DB.ExternalUsers) so the
		// picker flags externals on startup before new lookups fire. Order
		// matters: the App handler applies this BEFORE SetUserNames so
		// the picker rebuild sees the external flags.
		ExternalUsers map[string]bool
		// DeactivatedUsers is the global set of deactivated user IDs (the
		// cache's, plus this workspace's IM peers Slack flagged). Merged
		// into the App's set BEFORE SetChannels, the finder items and
		// SetUserNames, so those are filtered on first build.
		DeactivatedUsers map[string]bool
		// DeactivatedSeq is the UserDeactivatedMsg.Seq the engine had
		// reached when it read DeactivatedUsers. A user whose last live
		// update has a higher Seq is skipped: the snapshot predates it.
		DeactivatedSeq uint64
		UserID         string
		CustomEmoji    map[string]string
		UserGroups     map[string]string
		SelfUserGroups map[string]bool // usergroup IDs the user is in
		// SectionsProvider supplies Slack-native sidebar sections for this
		// workspace. Nil means "use config-glob behavior" (the App's
		// sidebar reverts to its existing name-keyed buckets).
		SectionsProvider sidebar.SectionsProvider
		// SectionDefaults are the workspace's [sections] ordering and
		// collapse defaults, read-only, for the sidebar's config mode.
		SectionDefaults map[string]sidebar.SectionDefault
		// ChannelSort and BoostUnreads are the workspace's Slack sidebar
		// sort prefs, which [sidebar] sort_channels = "auto" follows.
		ChannelSort  string
		BoostUnreads bool
		// InitialActive is true for exactly one WorkspaceReadyMsg per
		// program run: the workspace whose team ID matches the configured
		// default_workspace, or — if no default is configured — the first
		// workspace to successfully connect. main.go enforces the uniqueness
		// via sync.Once + atomic router (Task 14). App's handler treats
		// InitialActive=false as "workspace is up; threads-list kick only".
		InitialActive bool
		// LastChannelID is the workspace's most-recently-visited channel
		// (from the persisted channel_visits table). On the InitialActive
		// workspace the App opens this channel on startup instead of the
		// sidebar's first entry, so a restart lands the user back where
		// they were, unless DefaultChannel names a sidebar channel. Empty
		// (e.g. first ever run) falls back to Channels[0].
		LastChannelID string
		// DefaultChannel is the workspace's configured default_channel,
		// matched by matchChannelByName. On the InitialActive workspace it
		// is opened in place of LastChannelID when it names a channel the
		// sidebar shows.
		DefaultChannel string
	}
	// CustomEmojisLoadedMsg is sent when a workspace's custom emoji list
	// finishes loading in the background, after WorkspaceReadyMsg has
	// already fired with whatever the goroutine had written so far. App
	// refreshes the active compose's emoji entry list if this matches the
	// active workspace.
	CustomEmojisLoadedMsg struct {
		TeamID      string
		CustomEmoji map[string]string
	}
	// UserGroupsLoadedMsg is sent when a workspace's usergroups.list
	// fetch finishes in the background. App refreshes render caches and
	// compose mention entries only when TeamID matches the active workspace.
	UserGroupsLoadedMsg struct {
		TeamID         string
		UserGroups     map[string]string
		SelfUserGroups map[string]bool
	}
	WorkspaceFailedMsg struct {
		TeamName string
	}
	// WorkspacesChangedMsg replaces the workspace rail's entries after
	// startup (slk: a space was joined, left or renamed). The active
	// workspace stays selected; switching away from one that vanished is
	// the sender's job.
	WorkspacesChangedMsg struct {
		Items []workspace.WorkspaceItem
	}
	// RemoteChannelsFoundMsg carries the answer to one debounced
	// channels/search request: the public channels matching Query,
	// including ones the user has not joined.
	//
	// It replaced a background walk of conversations.list at boot —
	// 4 requests at Limit: 1000 on a measured two-workspace start,
	// growing with the workspace and paid by every user whether or not
	// they ever opened the finder. Now nothing is fetched until
	// somebody types.
	//
	// Gen echoes the debounce generation so the reducer can drop a
	// slow answer to a query the user has already moved past; TeamID
	// does the same for a workspace switch mid-flight.
	RemoteChannelsFoundMsg struct {
		TeamID string
		Query  string
		Gen    uint64
		Items  []core.ChannelFinderItem
	}
	// RemoteUsersFoundMsg is RemoteChannelsFoundMsg for the
	// new-message picker's people search.
	RemoteUsersFoundMsg struct {
		TeamID string
		Query  string
		Gen    uint64
		Users  []core.UserMatch
	}
	SpinnerTickMsg    struct{}
	LoadingTimeoutMsg struct{}
	UserTypingMsg     struct {
		ChannelID   string
		UserID      string
		WorkspaceID string
		ThreadTS    string // Empty for channel-level typing.
	}
	// BotStatusMsg is an app's "working" indicator on a thread (Slack's
	// ai_assistant_status). An empty Status clears it.
	BotStatusMsg struct {
		WorkspaceID string
		ChannelID   string
		ThreadTS    string
		BotUserID   string
		Status      string
	}
	TypingExpiredMsg  struct{}
	PresenceChangeMsg struct {
		UserID   string
		Presence string
	}
	// UserStatusChangeMsg carries a user's custom status for one
	// workspace. Expires is the zero time for a status that never
	// expires; renderers hide a status whose Expires has passed.
	UserStatusChangeMsg struct {
		TeamID  string
		UserID  string
		Emoji   string
		Text    string
		Expires time.Time
		// Huddle is Slack's huddle_state; HuddleExpires its expiry, zero
		// when unset. See peerstatus.Status.InHuddle.
		Huddle        string
		HuddleExpires time.Time
	}
	// UserDNDChangeMsg carries another user's DND state for one
	// workspace. EndTS is the zero time when DND is off or its end is
	// unknown.
	UserDNDChangeMsg struct {
		TeamID  string
		UserID  string
		Enabled bool
		EndTS   time.Time
	}
	// StatusChangeMsg is sent when the authenticated user's own presence
	// or DND state changes for any workspace. The App routes it to the
	// status bar only when TeamID matches the active workspace; otherwise
	// it just updates the App's per-workspace status cache.
	StatusChangeMsg struct {
		TeamID     string
		Presence   string // "active" or "away"; "" means unknown/unchanged
		DNDEnabled bool
		DNDEndTS   time.Time
	}
	// ToastMsg sets a transient string in the status bar's toast slot. Used
	// for short error notices (e.g. failed status change). Auto-clears after
	// 3 seconds via a CopiedClearMsg tick scheduled by the App.
	ToastMsg struct{ Text string }

	// SpellReadyMsg turns on the composers' spellcheck. Plain asks for a
	// plain underline instead of a curly one.
	SpellReadyMsg struct {
		Service core.SpellService
		Plain   bool
	}
	// SpellCheckedMsg says the SpellService has new answers, so what is
	// on screen should be drawn again.
	SpellCheckedMsg struct{}
	// SpellProblemMsg tells the user why spellcheck is off or incomplete.
	SpellProblemMsg struct{ Text string }

	// downloadFileResultMsg carries a completed download from downloadFileCmd
	// to reduceFiles.
	downloadFileResultMsg struct {
		Name   string
		Text   string
		Failed bool
	}
	// downloadFailureClearMsg expires one queued failure toast without routing
	// download state through the generic toast-clear reducer.
	downloadFailureClearMsg struct{ Seq uint64 }
	// CustomThemesReloadedMsg carries the custom theme files read again
	// after something rewrote them (a palette generator signals slk).
	// The App registers them and reapplies the selected theme.
	CustomThemesReloadedMsg struct{ Themes []styles.CustomTheme }

	// CellMetricsChangedMsg tells the App the terminal's cell size in
	// pixels changed and cmd/slk already re-pointed the image-encoding
	// globals and the avatar cache. A terminal can report a transient
	// cell size while its fonts settle shortly after launch (foot on a
	// fractional-scaled output loads at the legacy scale first), and a
	// monitor move or font zoom changes it mid-session. Every render
	// cache that baked sixel pixels or image cell targets into its
	// rows must be rebuilt, and the sixel painter must erase what it
	// placed at the old size.
	CellMetricsChangedMsg struct{ CellW, CellH int }
)

// autoScrollTickMsg is dispatched by tea.Tick while a drag is held near
// the top or bottom edge of a pane. Each tick scrolls the pane one line
// in the indicated direction, extends the selection to the new lastY,
// and (if still at an edge) schedules the next tick. The loop self-
// terminates when the cursor leaves the edge or the drag ends.
type autoScrollTickMsg struct{}

// threadFetchDebounceMsg is delivered after the user's threadsview selection
// stops moving for openThreadDebounceDelay. Carries the (channelID, threadTS,
// generation) the user had selected at scheduling time; if the App's current
// pendingThreadFetchGen has advanced past `gen`, the message is dropped — a
// later j/k has scheduled a fresh fetch.
type threadFetchDebounceMsg struct {
	channelID string
	threadTS  string
	gen       uint64
}

// threadsListFetchMsg ends the coalescing window a ThreadsListDirtyMsg
// opened: it is delivered threadsDirtyDebounce after that message, and
// its arm is what dispatches the ThreadService.ListFetch the dirty
// message asked for. teamID is whichever team was active when the window
// opened, so a workspace switch during the window can be told apart
// from a refresh that is still wanted.
type threadsListFetchMsg struct {
	teamID string
}

// MessageSentMsg is returned after a message is successfully sent.
// LocalTS, if non-empty, identifies the optimistic placeholder added
// when the user pressed Enter. The handler uses it to swap the
// placeholder for the authoritative Message in place. LocalTS may be
// empty for legacy/test callers that fire this message without a
// preceding SendMessageMsg.
type MessageSentMsg struct {
	ChannelID string
	LocalTS   string
	Message   messages.MessageItem
}

// MessageSendFailedMsg is returned when chat.postMessage fails. The
// App's handler removes the optimistic placeholder identified by
// LocalTS (if any) and shows a toast.
type MessageSendFailedMsg struct {
	ChannelID string
	LocalTS   string
	Reason    string
}

// EditMessageMsg is emitted when the user submits an edit. App.Update
// invokes the configured messageEditor and converts the result to
// MessageEditedMsg.
type EditMessageMsg struct {
	ChannelID string
	TS        string
	NewText   string
}

// DeleteMessageMsg is emitted when the user confirms a delete.
type DeleteMessageMsg struct {
	ChannelID string
	TS        string
}

// MessageEditedMsg carries the result of the chat.update API call.
type MessageEditedMsg struct {
	ChannelID string
	TS        string
	Err       error
}

// MessageDeletedMsg carries the result of the chat.delete API call.
type MessageDeletedMsg struct {
	ChannelID string
	TS        string
	Err       error
}

// AttachmentRemovedMsg carries the result of the chat.deleteAttachment
// API call (removing a link preview). On success nothing is done with it:
// the message_changed echo updates the message. TS is the message's.
// Seq names the removal it answers; the UI sets it (adapters leave it 0).
// Err is *core.AttachmentRefusedError when the preview was certainly not
// removed; any other Err leaves it unknown whether Slack acted.
type AttachmentRemovedMsg struct {
	ChannelID string
	TS        string
	Seq       uint64
	Err       error
}

// OpenLinkMsg requests that a URL be opened. This is the single
// routing point for all link opens (issue #62): the reduceLinks
// reducer either navigates in-app (Slack archive permalinks for the
// active workspace) or launches the OS browser. Dispatched by the
// `o` keybinding (directly for single-link messages) and by the link
// picker modal. A link whose scheme is not http(s), mailto or tel is
// confirmed first; Confirmed marks the message the prompt sends back.
type OpenLinkMsg struct {
	URL       string
	Confirmed bool
}

// OpenSlackLinkMsg opens a Slack archive permalink sent from outside the
// TUI (`slk --open`). It takes the Open Slack link dialog's path: in-app
// navigation, a switch to the workspace the link belongs to, or the
// browser for anything slk cannot resolve.
type OpenSlackLinkMsg struct {
	URL string
}

// DownloadFileMsg requests download + OS-open of a file attachment.
// Dispatched by the `d` keybinding (directly for single-file messages)
// and by the picker modal for multi-file messages. Handled by
// reduceFiles.
type DownloadFileMsg struct{ Attachment messages.Attachment }

// MarkUnreadMsg requests the App to mark the given message as unread.
// ThreadTS is "" for channel-level mark-unread; non-empty for thread-level
// (in which case ChannelID is the parent channel and BoundaryTS is the
// boundary within the thread). BoundaryTS is the ts that should become
// the new last_read watermark — i.e., the ts of the message immediately
// before the user's selection. UnreadCount is computed by the dispatcher
// from the loaded buffer at press time and is forwarded to the sidebar
// for an exact badge value (0 for thread-level, since the sidebar only
// tracks channel-level unreads).
type MarkUnreadMsg struct {
	ChannelID   string
	ThreadTS    string
	BoundaryTS  string
	UnreadCount int
}

// MessageMarkedUnreadMsg carries the result of a MarkUnreadFunc call.
// On success Err is nil and the App's Update arm applies the local
// state changes (move the unread boundary, update the sidebar badge,
// flip the threads-view row, emit a toast). On error Err is populated
// and the toast goes to the failure path; no local state mutates.
type MessageMarkedUnreadMsg struct {
	ChannelID   string
	ThreadTS    string
	BoundaryTS  string
	UnreadCount int
	Err         error
}

// ChannelMarkedRemoteMsg is dispatched by the WS event handler when
// Slack pushes a channel_marked / im_marked / group_marked / mpim_marked
// event (read state changed in another client, or via this client's own
// mark echoing back). The handler has already persisted the new
// last_read_ts to SQLite via cache.UpdateChannelReadState; the App's
// Update arm only updates the UI. No toast.
type ChannelMarkedRemoteMsg struct {
	ChannelID   string
	TS          string
	UnreadCount int
}

// ThreadMarkedRemoteMsg is dispatched by the WS event handler when
// Slack pushes a thread_marked event (a thread's read cursor moved in
// another client, or via slk's own subscriptions.thread.mark echoing
// back — the arm routes through applyThreadMarkEcho, which tells the
// two apart). LastRead is the thread's new read cursor; whether that
// means read or unread is decided by comparing it against the thread's
// newest known reply.
type ThreadMarkedRemoteMsg struct {
	ChannelID string
	ThreadTS  string
	LastRead  string
}

// ThreadMarkedLocalMsg reports the outcome of an slk-initiated
// subscriptions.thread.mark. Err is nil on success, in which case
// thread_subscriptions.last_read has already been advanced to TS.
type ThreadMarkedLocalMsg struct {
	ChannelID string
	ThreadTS  string
	TS        string
	Err       error
}

// ThreadFollowSetMsg reports the outcome of following (Follow) or
// unfollowing a thread. Err is nil when Slack accepted it, in which case
// thread_subscriptions already agrees.
type ThreadFollowSetMsg struct {
	TeamID    string
	ChannelID ids.ChannelID
	ThreadTS  ids.ThreadTS
	Follow    bool
	Err       error
}

// WSMessageDeletedMsg is dispatched by the RTM event handler when a
// message_deleted event arrives. App.Update handles it by removing the
// message from both panes and the cache.
type WSMessageDeletedMsg struct {
	ChannelID string
	TS        string
}

// UploadProgressMsg is dispatched out-of-band by the uploader as
// each file completes. App updates the status-bar toast.
type UploadProgressMsg struct {
	Done  int
	Total int
}

// UserProfileLoadedMsg carries the result of the K-opened user-profile
// dialog's fetch (core.ProfileService.Profile), successful or not.
// reduceUserProfile applies it only when the dialog is still visible
// and still targeting TeamID/UserID; otherwise it is dropped as stale.
type UserProfileLoadedMsg struct {
	TeamID, UserID string
	Profile        core.UserProfile
	Err            error
}

// ChannelInfoLoadedMsg carries the result of the K-opened channel info
// prompt's fetch (core.ChannelService.Info). Seq is the prompt it was
// fetched for; a result for any other prompt is dropped.
type ChannelInfoLoadedMsg struct {
	Seq  uint64
	Item sidebar.ChannelItem
	Info core.ChannelInfo
	Err  error
}

// UploadResultMsg carries the final result of an upload batch.
type UploadResultMsg struct {
	Err error
}

// ChannelJoinedMsg is sent after the user successfully joins a channel from
// the channel finder. The App responds by adding the channel to the sidebar
// (so it appears in the user's regular channel list), marking it as joined in
// the finder, and switching to it.
type ChannelJoinedMsg struct {
	ID   string
	Name string
	// TeamID is the workspace the join was started in. A result for a
	// workspace the user has since left is dropped, so it cannot add a
	// row to another workspace's sidebar or open its channel there.
	TeamID string
	// LinkSeq numbers the link jump that started the join. A superseded
	// join still folds its channel into the sidebar, but must not open
	// it over the newer destination.
	LinkSeq uint64
}

// ChannelJoinFailedMsg is sent when the join API call fails.
type ChannelJoinFailedMsg struct {
	ID      string
	Name    string
	TeamID  string
	LinkSeq uint64
	Err     error
}

// ChannelStarSetMsg is the answer to a /star or /unstar (the
// ChannelService.SetStarred command). Starred is the state Slack now
// holds; Err set means Slack refused and the optimistic sidebar move
// the requesting path already made must be reverted. TeamID is the
// workspace the request ran in: a reply for a workspace the user has
// since switched away from settles its bookkeeping without touching
// the sidebar now on screen. Seq is the requesting path's per-channel
// request number within that workspace; a reply that does not match
// the channel's latest was superseded by a newer request and is
// ignored (0 means the reply carries no number and always applies).
type ChannelStarSetMsg struct {
	TeamID    string
	ChannelID string
	Starred   bool
	Seq       int
	Err       error
}

// previewLoadedMsg is dispatched after a preview thumb has been fetched.
// The receiver constructs (or, when isCycle is set, swaps the image of)
// an imgpkg.Preview and stores it on the App.
type previewLoadedMsg struct {
	Name         string
	FileID       string
	Img          image.Image
	Path         string
	SiblingCount int
	SiblingIndex int
	// isCycle distinguishes a cycle (h/l/arrow) from a fresh open. On
	// cycle we mutate the existing overlay rather than constructing a
	// new one so transient state (e.g. position within wrap-around)
	// stays coherent.
	isCycle bool
}

// previewErrorMsg is dispatched if the preview fetch fails. The error
// is logged; the overlay is not opened.
type previewErrorMsg struct {
	Err error
}

// previewSpinnerTickMsg drives the loading-state spinner animation.
// While the preview overlay is open and in its loading state, the
// Update arm advances the spinner frame and re-schedules another tick;
// when the image lands (or the overlay closes), the chain stops.
type previewSpinnerTickMsg struct{}

// editEmptyToastMsg is delivered when the user tries to submit an
// edit with empty text.
type editEmptyToastMsg struct{}

// EnterNewMessageMsg is dispatched when the user presses Ctrl+N in
// ModeNormal. The reducer (reduceNewMessagePicker) handles it by snapshotting
// the workspace user list, opening the newmessagepicker, and switching
// to ModeNewMessage.
type EnterNewMessageMsg struct{}

// NewMessageOpenedMsg carries the result of a successful
// ChannelService.OpenConversation call. RequestID identifies which
// submit this is the response to so the reducer can drop late
// arrivals from cancelled submits. AlreadyOpen=true means Slack
// returned an existing DM/MPIM; the reducer skips the
// minimal-channel-record insert in that case (Task 12).
//
// Distinct from the existing ConversationOpenedMsg in this file,
// which is dispatched by the WS event handler for Slack's
// mpim_open / im_created events (channel side-effect of someone
// being added to a conversation). The new-message flow has its own
// type because it carries the in-flight RequestID and we need
// per-message routing in reduceNewMessagePicker.
type NewMessageOpenedMsg struct {
	ChannelID   string
	AlreadyOpen bool
	UserIDs     []string // copied through so the reducer can hydrate the cache record
	RequestID   uint64
}

// NewMessageFailedMsg carries an error from a failed
// ChannelService.OpenConversation call. The reducer surfaces Err in
// the modal's footer banner; the modal stays open with the user's
// selection intact so they can retry.
type NewMessageFailedMsg struct {
	RequestID uint64
	Err       error
}

// ChannelMessagingCapabilityMsg carries the result of a
// ChannelService.MessagingCapability probe. CanSend defaults true on
// a failed probe, so a network failure never hides compose for a
// channel that can actually be messaged. Applied only when ChannelID
// still matches the active channel.
type ChannelMessagingCapabilityMsg struct {
	ChannelID string
	CanSend   bool
}

// channelSearchDebounceMsg is delivered after the channel finder's
// query stops changing for channelSearchDebounceDelay. Carries the
// query and the generation at scheduling time; if the App's
// pendingChannelSearchGen has moved on, the message is dropped, which
// is what collapses a typing burst into one request.
//
// The debounce is a contract with edge.ChannelsSearch, not a nicety:
// the captured client issues two channels/search requests for a
// four-second typing session, and a per-keystroke finder would emit a
// request pattern no human hand produces.
type channelSearchDebounceMsg struct {
	query string
	gen   uint64
}

// userSearchDebounceMsg is channelSearchDebounceMsg for the
// new-message picker (App.scheduleUserSearch).
type userSearchDebounceMsg struct {
	query string
	gen   uint64
}
