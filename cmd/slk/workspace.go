package main

import (
	"sync"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/service"
	slackclient "github.com/gammons/slk/internal/slack"
	"github.com/gammons/slk/internal/slack/edge"
	"github.com/gammons/slk/internal/slack/membership"
	"github.com/gammons/slk/internal/ui"
	"github.com/gammons/slk/internal/ui/sidebar"
)

// UnresolvedDM tracks a DM channel whose user name wasn't in the initial user list.
type UnresolvedDM struct {
	ChannelID string
	UserID    string
}

// WorkspaceContext holds all state for a single connected workspace.
type WorkspaceContext struct {
	Client *slackclient.Client
	// Edge is the edgeapi client for this workspace: the
	// conditional-revalidation and server-side-search endpoints. Nil
	// only if construction failed, and every caller nil-checks.
	Edge *edge.Client
	// EdgeHealth records whether edge resolution is working for this
	// workspace this session. bootstrap marks it degraded on a
	// wholesale failure; the user resolver reads it to skip batch
	// attempts that would resolve nothing.
	EdgeHealth *edge.Health
	ConnMgr    *slackclient.ConnectionManager
	RTMHandler *rtmEventHandler
	// UserNames is the engine-side user ID -> display name cache, safe
	// from any goroutine. The UI never holds it: it gets a Snapshot.
	// See userNameStore for why, and for the UserResolvedMsg rule.
	UserNames *userNameStore
	// AvatarURLs maps userID -> avatar image URL. Populated from the
	// local users cache at connect time (synchronous, before any
	// goroutines spin up), from conversations.view's users array via
	// applyBootUsers, and from on-demand resolveUser calls. Read by
	// the AvatarFunc closure on the UI goroutine to trigger a lazy
	// avatar Preload when an avatar slot first renders empty.
	//
	// sync.Map (not a plain map) because writes happen from background
	// goroutines (resolveUser, the unresolved-DM sweep) while reads happen on
	// the bubbletea Update goroutine. The lookup-or-trigger pattern
	// (LoadOrStore-style) doesn't apply here — we only call Load — but
	// we still need a concurrent map to avoid Go's "concurrent map
	// writes" detector. Stored values are string (avatar URL).
	AvatarURLs *sync.Map
	// UserNamesByHandle maps a user's handle (the Slack `name` field
	// without an `@`) to a display name. Used to resolve participant
	// handles in mpdm channel names like `mpdm-grant--myles--ray-1`.
	UserNamesByHandle map[string]string
	// botUserIDs holds known app/bot peers. The DM sweep writes concurrently
	// with WS hydration and item construction, so this must not be a plain
	// map. Use MarkBotUser/IsBotUser; sync.Map's zero value is ready for use.
	botUserIDs sync.Map // user ID -> struct{}; positive classifications only
	// conversationIDs holds this workspace's known conversation IDs -
	// every entry of Channels, published at each write. Channels itself
	// is a plain slice written on the connect goroutine and the
	// WebSocket event owner, so readers off those goroutines (the
	// Activity fetch's org-wide feed filter) must not touch it; this
	// set is the race-safe projection. The set's lifetime mirrors the
	// rows': both are grow-only during a session (a conversation the
	// user leaves keeps its row until the next connect rebuilds the
	// list, so it also keeps passing the filter - the filter and the
	// sidebar agree). Use MarkConversation / HasConversation;
	// sync.Map's zero value is ready for use, and empty means "still
	// booting", which callers treat as no-filter-yet rather than
	// no-conversations.
	conversationIDs sync.Map // channel ID -> struct{}
	// SectionStore holds the user's Slack-native sidebar sections for
	// this workspace. Nil when use_slack_sections is disabled, the
	// REST bootstrap failed, or this workspace hasn't connected yet.
	// channelitem.go's resolver and the sectionsProviderAdapter both
	// nil-check it before use.
	SectionStore *service.SectionStore
	// SectionDefaults is what the config's [sections] entries say about
	// ordering and collapse, for the sidebar's config mode. Built once at
	// connect and never written afterwards, so the UI may share it.
	SectionDefaults map[string]sidebar.SectionDefault
	// MuteStore tracks which channels the user has muted (Slack stores
	// this in the user prefs blob, not on the channel objects). The
	// sidebar uses it to suppress unread dots and apply a dimmer
	// foreground for muted channels. Nil when the bootstrap fetch
	// failed or hasn't run yet — callers must nil-check before use.
	MuteStore *service.MuteStore
	// ChannelSort and BoostUnreads are the user's sidebar sort prefs
	// from client.userBoot, set once at connect.
	ChannelSort  string
	BoostUnreads bool
	// ThreadsHasUnreads is the workspace-wide threads-have-any-unread
	// signal returned by client.counts on startup. The local SQLite
	// heuristic for per-thread unread state can produce false positives
	// (the parent channel's last_read_ts is older than a thread reply
	// the user already read in another Slack client). When Slack tells
	// us the workspace has zero unread threads, we trust that and
	// suppress the heuristic-derived flags entirely.
	ThreadsHasUnreads bool
	// BadgeEvents stamps the arrival time of the workspace's last
	// badge_counts_updated, so the reconnect catch-up can drop a
	// client.counts snapshot that an event superseded mid-request. See
	// badgeEventClock.
	BadgeEvents *badgeEventClock
	// ThreadSubsGate throttles the workspace's
	// subscriptions.thread.getView fetches to one per
	// threadSubsSyncInterval. Fired on workspace-ready, on Threads
	// view activation, and by the reconnect/wake catch-up. See
	// ensureThreadSubscriptions.
	ThreadSubsGate threadSubsGate
	// SubscriptionsAvailable indicates whether the most recent
	// threadSubscriptionSync attempt succeeded in fetching Slack's
	// authoritative thread-subscription list. true on bootstrap
	// (optimistic — no banner before the first Threads-view open, by
	// which point nothing has been attempted) and after every
	// successful sync; false after a failed one. The UI uses it to
	// decide whether to draw the "Threads list unavailable" banner.
	SubscriptionsAvailable bool
	Channels               []sidebar.ChannelItem
	// FinderItems is the list shown in the Ctrl+P finder: the channels
	// the user has joined. Channels they have not joined are not held
	// here at all — they arrive per query from the finder's debounced
	// channels/search and live only in the finder component.
	FinderItems []core.ChannelFinderItem
	TeamID      string
	TeamName    string
	UserID      string
	// UserHandle is the current user's handle (auth.test's `user`),
	// which group DM names leave out of their participant list.
	UserHandle    string
	UnresolvedDMs []UnresolvedDM
	// customEmoji holds this workspace's emoji name -> URL (or
	// "alias:target") map. Access it via CustomEmoji/SetCustomEmoji,
	// never directly.
	//
	// atomic.Pointer for the same reason as userGroups below: the
	// background emoji.list fetch writes it while the workspace-switch
	// cmd goroutine reads it. It used to be a plain map, exempted on
	// the grounds that its single background write only happened on the
	// rare conversations.history fallback; that stopped being true once
	// emoji.list was restored to the normal path.
	customEmoji atomic.Pointer[map[string]string]
	// customEmojiFreshFor is how long emoji.list can wait after connect,
	// from bootCustomEmoji. Read once, on the goroutine that called
	// connectWorkspace.
	customEmojiFreshFor time.Duration
	// emojiMu serializes publishing customEmoji between emoji.list
	// fetches and emoji_changed deltas; emojiSeq counts the deltas so a
	// fetch can tell its list may predate one. Readers need neither.
	emojiMu  sync.Mutex
	emojiSeq uint64
	// emojiRefetching and emojiRefetchPending, under emojiMu, coalesce
	// emoji_changed refetches: one goroutine runs, and events landing
	// meanwhile make it fetch once more instead of starting their own.
	emojiRefetching     bool
	emojiRefetchPending bool
	// appCommands is this workspace's slash commands from
	// client.appCommands. Access it via AppCommands/SetAppCommands.
	// The slice is published whole and never mutated. Nil until the
	// fetch lands; a failed fetch leaves it nil, so chat.command omits
	// team_id and the slash picker stays closed.
	appCommands atomic.Pointer[[]core.SlashCommand]
	// userGroups holds this workspace's usergroup ID -> handle map.
	// Access it via UserGroups/SetUserGroups, never directly.
	//
	// atomic.Pointer (not a plain map) because the write happens on the
	// background usergroups.list fetch goroutine while reads happen on
	// the bubbletea Update/cmd goroutines (workspace switch, search) and
	// on the RTM event loop (notification body stripping).
	//
	// The stored map is published once and never mutated afterwards, so
	// readers need no further synchronization.
	userGroups atomic.Pointer[map[string]string]
	// userGroupsMu serializes MergeUserGroups so the usergroups.list
	// fetch and the subteams.info resolver can't drop each other's
	// entries. Readers don't take it.
	userGroupsMu sync.Mutex
	// userGroupsPubMu serializes PublishUserGroups, so the last
	// UserGroupsLoadedMsg sent always carries the newest map.
	userGroupsPubMu sync.Mutex
	// Subteams resolves usergroups mentioned in messages that
	// usergroups.list did not return. Nil in tests; its methods are
	// nil-safe.
	Subteams *subteamResolver
	// selfUserGroups is the IDs of the usergroups the user is in,
	// published alongside userGroups and read the same way.
	selfUserGroups atomic.Pointer[map[string]bool]
	// Self presence and DND state for this workspace. Populated on connect
	// and updated by manual_presence_change / dnd_updated WS events plus
	// optimistic writes from the presence menu.
	Presence   string    // "active" or "away"; "" until first fetch
	DNDEnabled bool      // true if either snooze or admin-DND is active
	DNDEndTS   time.Time // unified end timestamp; zero if not in DND
	// LastVisitedByChannel maps channelID -> unix-second timestamp of
	// the user's most recent visit to that channel in this workspace.
	// Populated once at connect from cache.GetChannelVisits and
	// updated on every ChannelSelectedMsg via the visit recorder.
	// Used to populate core.ChannelFinderItem.LastVisited for sort.
	LastVisitedByChannel map[string]int64
	// UserResolver dispatches background users.info lookups for unknown
	// message authors and mentioned users. Set in connectWorkspace once the
	// in-memory UserNames store and the *tea.Program are both available.
	// Hot-path message processors call resolveUserCached first and
	// fall back to UserResolver.Request(userID) to enqueue an async
	// fetch; the goroutine emits ui.UserResolvedMsg back into the
	// program, which patches in-history rows live.
	UserResolver *userResolver
	// ChannelResolver hydrates bare channel mentions without joining or
	// inserting conversations. Its channel-ID names store is synchronized;
	// the UI receives only its own versioned snapshot and name notices.
	// Nil disables optional channel resolution; use nameStore() for store access.
	ChannelResolver *channelResolver
	// PeerStatus refetches other users' custom status and DND when the
	// socket invalidates them. Nil-safe: a nil refresher drops
	// invalidations.
	PeerStatus *peerStatusRefresher
	// Membership owns per-channel member sets for this workspace:
	// SQLite-backed cache + eager fetch on channel switch + live
	// member_joined/left WS deltas + external-user resolution. Set
	// in connectWorkspace alongside UserResolver (it depends on the
	// resolver to trigger external-user lookups for newly-seen IDs).
	Membership *membership.Manager
	// Drafts syncs this workspace's composer drafts with Slack. Nil when
	// [compose] sync_drafts is off.
	Drafts *draftEngine
}

// IsBotUser reports whether userID has been classified as an app or bot.
// Safe from any goroutine; a nil workspace or unknown peer returns false.
func (w *WorkspaceContext) IsBotUser(userID string) bool {
	if w == nil {
		return false
	}
	_, ok := w.botUserIDs.Load(userID)
	return ok
}

// MarkBotUser records a positive app/bot classification from Slack or cache.
// Safe from any goroutine. Unknown/failed lookups must not erase a previously
// confirmed classification; empty IDs and nil workspaces are ignored.
func (w *WorkspaceContext) MarkBotUser(userID string) {
	if w != nil && userID != "" {
		w.botUserIDs.Store(userID, struct{}{})
	}
}

// HasConversation reports whether channelID is one of this workspace's
// known conversations. Safe from any goroutine; a nil workspace or a
// channel not (yet) known returns false.
func (w *WorkspaceContext) HasConversation(channelID string) bool {
	if w == nil {
		return false
	}
	_, ok := w.conversationIDs.Load(channelID)
	return ok
}

// HasAnyConversation reports whether this workspace knows any
// conversation yet. Safe from any goroutine; false means the
// conversation set is still empty (typically still booting), which
// callers treat as not-enough-information rather than as an answer.
func (w *WorkspaceContext) HasAnyConversation() bool {
	if w == nil {
		return false
	}
	found := false
	w.conversationIDs.Range(func(_, _ any) bool {
		found = true
		return false
	})
	return found
}

// MarkConversation records a conversation as belonging to this
// workspace, alongside every write to the Channels slice. Safe from any
// goroutine; nil workspaces and empty IDs are ignored.
func (w *WorkspaceContext) MarkConversation(channelID string) {
	if w != nil && channelID != "" {
		w.conversationIDs.Store(channelID, struct{}{})
	}
}

// UserGroups returns this workspace's usergroup ID -> handle map, or an
// empty map before usergroups.list has returned. Safe to call from any
// goroutine; the result must be treated as read-only.
func (w *WorkspaceContext) UserGroups() map[string]string {
	if m := w.userGroups.Load(); m != nil {
		return *m
	}
	return map[string]string{}
}

// SetUserGroups publishes a usergroup ID -> handle map for this
// workspace. The caller must not mutate the map afterwards.
func (w *WorkspaceContext) SetUserGroups(groups map[string]string) {
	w.userGroupsMu.Lock()
	defer w.userGroupsMu.Unlock()
	w.userGroups.Store(&groups)
}

// PublishUserGroups sends the current usergroup maps to the UI. Each
// send reads the maps under the same lock, so two writers can't leave
// the UI on the older of their snapshots.
func (w *WorkspaceContext) PublishUserGroups(send func(tea.Msg)) {
	if send == nil {
		return
	}
	w.userGroupsPubMu.Lock()
	defer w.userGroupsPubMu.Unlock()
	send(ui.UserGroupsLoadedMsg{
		TeamID:         w.TeamID,
		UserGroups:     w.UserGroups(),
		SelfUserGroups: w.SelfUserGroups(),
	})
}

// MergeUserGroups publishes the current map with add's entries on top
// and returns the result, which the caller must treat as read-only.
func (w *WorkspaceContext) MergeUserGroups(add map[string]string) map[string]string {
	w.userGroupsMu.Lock()
	defer w.userGroupsMu.Unlock()
	cur := w.UserGroups()
	merged := make(map[string]string, len(cur)+len(add))
	for id, h := range cur {
		merged[id] = h
	}
	for id, h := range add {
		merged[id] = h
	}
	w.userGroups.Store(&merged)
	return merged
}

// SelfUserGroups returns the IDs of the usergroups the user is in, or
// nil before usergroups.list has returned. Read-only, like UserGroups.
func (w *WorkspaceContext) SelfUserGroups() map[string]bool {
	if m := w.selfUserGroups.Load(); m != nil {
		return *m
	}
	return nil
}

// SetSelfUserGroups publishes the user's usergroup IDs. The caller must
// not mutate the map afterwards.
func (w *WorkspaceContext) SetSelfUserGroups(groups map[string]bool) {
	w.selfUserGroups.Store(&groups)
}

// CustomEmoji returns this workspace's emoji name -> URL map, or an
// empty map before the first publish.
func (w *WorkspaceContext) CustomEmoji() map[string]string {
	if m := w.customEmoji.Load(); m != nil {
		return *m
	}
	return map[string]string{}
}

// SetCustomEmoji publishes an emoji name -> URL (or "alias:target")
// map for this workspace. The caller must not mutate the map
// afterwards.
func (w *WorkspaceContext) SetCustomEmoji(emojis map[string]string) {
	w.customEmoji.Store(&emojis)
}

// AppCommands returns this workspace's slash commands, or nil before
// client.appCommands has landed. The result must be treated as read-only.
func (w *WorkspaceContext) AppCommands() []core.SlashCommand {
	if w == nil {
		return nil
	}
	if p := w.appCommands.Load(); p != nil {
		return *p
	}
	return nil
}

// SetAppCommands publishes the workspace's slash commands. The stored
// slice is a copy, so the caller may reuse cmds.
func (w *WorkspaceContext) SetAppCommands(cmds []core.SlashCommand) {
	if w == nil {
		return
	}
	var stored []core.SlashCommand
	if cmds != nil {
		stored = make([]core.SlashCommand, len(cmds))
		copy(stored, cmds)
	}
	w.appCommands.Store(&stored)
}

// workspaceRouter is the program-wide registry of connected
// workspaces. active is the one the user is looking at:
// wireCallbacks(router) is invoked ONCE at startup, and every
// workspace-scoped callback reads router.Active() at invocation time
// so the effective workspace tracks the user's current Ctrl-N
// selection without any closure rebinding. all is every workspace
// that has connected this session, keyed by team ID.
//
// all is guarded by mu because its writers and readers are on
// different goroutines. An earlier version of this comment said the
// map "is populated only during the connect-workspaces phase (before
// p.Run)" and so needed no mutex; that was wrong. run launches one
// connect goroutine per workspace and then calls p.Run immediately,
// so each goroutine's Add lands while the program is already handling
// messages -- including the WorkspaceReadyMsg of whichever workspace
// finished first, whose callbacks (EnsureSubscriptions, the rail's
// unread reader on every read-state event, later the workspace
// switcher) call ByID, and the wake watcher's All. Two workspaces
// finishing together, or one finishing while another's ready message
// is being handled, is a concurrent map write or read/write -- a
// runtime fatal, not a data race the detector merely reports -- and
// the window is exactly the boot phase, when every one of those
// callbacks fires.
type workspaceRouter struct {
	active atomic.Pointer[WorkspaceContext]
	mu     sync.RWMutex
	all    map[string]*WorkspaceContext
}

func newWorkspaceRouter() *workspaceRouter {
	return &workspaceRouter{all: map[string]*WorkspaceContext{}}
}

func (r *workspaceRouter) Active() *WorkspaceContext  { return r.active.Load() }
func (r *workspaceRouter) Set(wctx *WorkspaceContext) { r.active.Store(wctx) }
func (r *workspaceRouter) ByID(teamID string) *WorkspaceContext {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.all[teamID]
}

// Add registers a connected workspace. Called from its connect
// goroutine; this is the write side of mu.
func (r *workspaceRouter) Add(wctx *WorkspaceContext) {
	r.mu.Lock()
	r.all[wctx.TeamID] = wctx
	r.mu.Unlock()
}

// All returns a snapshot of every connected workspace, as a slice
// rather than the map so callers can iterate without holding mu
// across whatever they do per workspace.
func (r *workspaceRouter) All() []*WorkspaceContext {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*WorkspaceContext, 0, len(r.all))
	for _, wctx := range r.all {
		out = append(out, wctx)
	}
	return out
}

// mostRecentlyVisitedChannel returns the channel ID with the latest
// last-visited timestamp, or "" when there are no recorded visits (e.g.
// the first run). Drives last-channel restoration on startup.
func mostRecentlyVisitedChannel(visits map[string]int64) string {
	return mostRecentlyVisitedChannelAmong(visits, nil)
}

// channelIDSet is the set of conversation IDs a workspace can show.
func channelIDSet(channels []sidebar.ChannelItem) map[string]bool {
	out := make(map[string]bool, len(channels))
	for _, ch := range channels {
		out[ch.ID] = true
	}
	return out
}

// mostRecentlyVisitedChannelAmong is mostRecentlyVisitedChannel
// restricted to conversations the caller can show. A Grid shared DM's
// visit is global, but a workspace that does not list the DM must not
// pick it over its own last channel.
func mostRecentlyVisitedChannelAmong(visits map[string]int64, known map[string]bool) string {
	var bestID string
	var bestTS int64
	for id, ts := range visits {
		if known != nil && !known[id] {
			continue
		}
		if ts > bestTS {
			bestTS = ts
			bestID = id
		}
	}
	return bestID
}
