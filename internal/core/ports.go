// Service ports the TUI calls. Implementations are wired by cmd/slk.
//
// Each port's adapter, constructor, and closure-bundle types live in
// adapters.go — this file holds only the interfaces themselves, so the
// package's public contract can be read without the wiring plumbing.
package core

import (
	"context"
	"image"
	"io/fs"
	"time"

	"github.com/gammons/slk/internal/core/blocks"
	"github.com/gammons/slk/internal/ids"
	imgpkg "github.com/gammons/slk/internal/image"
)

// ReactionService is the App's interface to the Slack reaction API
// and the user's recent-emoji-use history (frecency). Implementations
// are wired by cmd/slk/main.go.
//
// All methods are best-effort and nil-safe at the adapter level: an
// implementation built via NewReactionService with a nil component
// silently no-ops that operation.
type ReactionService interface {
	// Add adds emoji to messageTS in channelID. Returns an error if
	// the Slack API call fails; App turns that into a status-bar toast.
	Add(channelID ids.ChannelID, messageTS ids.MessageTS, emoji string) error

	// Remove removes the current user's emoji reaction from messageTS
	// in channelID.
	Remove(channelID ids.ChannelID, messageTS ids.MessageTS, emoji string) error

	// LoadFrecent returns up to limit emoji entries from the user's
	// recent-use history, ordered by frecency. May return nil; the
	// reaction picker handles an empty slice as "no recents yet".
	LoadFrecent(limit int) []EmojiEntry

	// RecordFrecent records emoji as recently used so future
	// LoadFrecent calls surface it. Called after every successful
	// reaction add.
	RecordFrecent(emoji string)
}

// InteractionService presses interactive message elements. Pressing is
// intent from the action dialog; on success Slack answers over the
// WebSocket (an ephemeral is deleted), so only the error comes back and App
// turns it into a toast. Blocking: callers run it from a tea.Cmd.
//
// Build one with NewInteractionService.
type InteractionService interface {
	// PressAttachmentAction presses a legacy attachment button, echoing
	// action back as received (chat.attachmentAction). serviceID is the
	// posting app's bot ID.
	PressAttachmentAction(channelID ids.ChannelID, messageTS ids.MessageTS,
		attachmentID int, callbackID, serviceID string, action blocks.LegacyAction, ephemeral bool) error

	// PressBlockAction presses a Block Kit button on a message
	// (blocks.actions) in workspace teamID. serviceID is the posting app's
	// bot ID. The app usually answers by editing the message.
	PressBlockAction(teamID string, channelID ids.ChannelID, messageTS ids.MessageTS, serviceID, blockID string, action blocks.ActionElement) error
}

// CommandService runs Slack slash commands and exposes the workspace's
// command list for completion. Run is blocking (callers run it from a
// tea.Cmd). What a command produces arrives over the WebSocket, so only
// the error comes back: *CommandError when Slack refuses the command,
// any other error for a transport failure. List does not block.
//
// Build one with NewCommandService.
type CommandService interface {
	// Run executes command ("/giphy", with its slash, lowercased) with
	// args in channelID of workspace teamID — the one the command was
	// typed in, which the user may have switched away from since — in
	// threadTS's thread when threadTS is set.
	// args is wire-form text (<@U…>, <#C…|name>); "" for none.
	Run(teamID string, channelID ids.ChannelID, threadTS ids.ThreadTS, command, args string) error

	// List returns the active workspace's slash commands, the slice
	// published at connect. It does not block and it does not copy:
	// callers must not mutate the result. Nil before the fetch lands
	// or when the fetch failed.
	List() []SlashCommand
}

// DraftService syncs composer drafts with Slack's own (drafts.*). Every
// method is blocking; callers run it from a tea.Cmd. teamID / key.TeamID
// names the workspace, which need not be the active one.
//
// Build one with NewDraftService.
type DraftService interface {
	// Load lists the workspace's active drafts.
	Load(teamID string) ([]Draft, error)
	// Save makes text (wire form) the conversation's draft. edited is
	// when the text was last changed. ErrDraftHandsOff when the
	// conversation's draft is one slk won't overwrite. current, checked
	// under the engine's per-conversation lock before any API call, is
	// an escape hatch for a save built before a send, delete or schedule
	// for the same conversation: when current reports false the call
	// makes no API call and answers ErrDraftStale. nil means always
	// current (the quit flush passes nil).
	Save(key DraftKey, text string, edited time.Time, current func() bool) (DraftSaveResult, error)
	// Discard deletes the conversation's draft, if slk knows of one.
	Discard(key DraftKey) error
	// Delete deletes one draft by id (the Drafts list).
	Delete(teamID, draftID string) error
	// Schedule queues text (wire form) separately from the attached draft.
	// It returns a confirmed schedule or an error; do not retry an uncertain outcome.
	Schedule(key DraftKey, text string, at time.Time, broadcast bool) (Draft, error)
	// CleanScheduledDraft rechecks the attached autosave before discarding it.
	// It returns any newer writable draft that was left untouched.
	CleanScheduledDraft(key DraftKey, cleanup DraftCleanup) (Draft, error)
}

// ThreadService is the App's interface to Slack's thread surfaces:
// fetching replies, marking threads read, posting replies, and loading
// the involved-threads list for the user's threads view. Includes
// ThreadLastRead because the thread panel needs the thread's own
// last-read cursor to render its unread boundary.
//
// Implementations are wired by cmd/slk/main.go. Build one via
// NewThreadService from a ThreadServiceFuncs struct so unused
// methods can be left nil without trailing positional nils.
type ThreadService interface {
	// Fetch retrieves replies for threadTS in channelID from Slack.
	// Returns a Msg (typically ThreadRepliesLoadedMsg).
	Fetch(channelID ids.ChannelID, threadTS ids.ThreadTS) Msg

	// CacheRead returns cached replies (or nil) so the thread panel
	// can populate without waiting for the network. A non-empty
	// return causes immediate render; the subsequent Fetch result
	// overwrites with authoritative data.
	CacheRead(channelID ids.ChannelID, threadTS ids.ThreadTS) []MessageItem

	// Mark marks the thread as read on Slack's servers
	// (subscriptions.thread.mark) and, on success, advances the local
	// thread_subscriptions cursor. channelID is the parent channel,
	// threadTS is the parent message ts, ts is the latest reply ts the
	// user has now seen. Returns a Cmd yielding ThreadMarkedLocalMsg.
	Mark(channelID ids.ChannelID, threadTS ids.ThreadTS, ts ids.MessageTS) Cmd

	// SetFollowed follows or unfollows a teamID thread on Slack's servers
	// (subscriptions.thread.add / .remove), which decides whether its
	// replies notify the user in any client. Returns a Cmd yielding
	// ThreadFollowSetMsg, or nil when the backend cannot do it.
	SetFollowed(teamID ids.TeamID, channelID ids.ChannelID, threadTS ids.ThreadTS, follow bool) Cmd

	// SendReply posts a reply to threadTS in channelID. When broadcast
	// is true the reply is also posted to the parent channel feed
	// (reply_broadcast=true). Returns a Msg (typically
	// ThreadReplySentMsg or ThreadReplySendFailedMsg).
	SendReply(channelID ids.ChannelID, threadTS ids.ThreadTS, text string, broadcast bool) Msg

	// ListFetch loads the involved-threads list for the workspace
	// (Slack subscriptions.list). Returns a Msg (typically
	// ThreadsListLoadedMsg).
	ListFetch(teamID ids.TeamID) Msg

	// EnsureSubscriptions kicks the workspace's throttled thread-
	// subscription sync (subscriptions.thread.getView) in the
	// background. Called on workspace-ready and on Threads-view
	// activation; the implementation collapses those to at most one
	// network sweep per throttle window, so callers fire
	// unconditionally.
	//
	// Separate from ListFetch because ListFetch is cache-only and runs
	// on workspace-ready (for the sidebar's Threads badge), whereas
	// this may issue subscriptions.thread.getView, which paginates to
	// a 1000-item hard cap — measured at ~62 requests per workspace.
	EnsureSubscriptions(teamID ids.TeamID)

	// ThreadLastRead returns the thread's own last-read cursor from
	// thread_subscriptions so the thread panel can render a "── new ──"
	// boundary. The parent channel's cursor is NOT a substitute: plain
	// thread replies never advance it, so it is systematically stale and
	// puts the divider too early. Optional; "" disables the boundary.
	ThreadLastRead(channelID ids.ChannelID, threadTS ids.ThreadTS) string
}

// ActivityService is the App's interface to Slack's Activity feed
// (activity.feed): the notified-items list surfaced by the Activity
// view — @mentions, thread replies, reactions to your messages, and
// DMs. Implementations are wired by cmd/slk/main.go.
//
// SetRead changes one item's read state in the feed itself; opening an
// item also marks its conversation read through the existing paths.
type ActivityService interface {
	// Fetch loads the first page of the Activity feed for teamID.
	// limit is the max items; unreadOnly requests the server-side
	// unread filter. Returns a Msg (typically ActivityListLoadedMsg).
	Fetch(teamID ids.TeamID, limit int, unreadOnly bool) Msg

	// Hydrate fetches message bodies for the Activity page's refs
	// (activity.feed returns refs only). refs maps channel ID to the
	// wanted message timestamps. Returns a Msg (typically
	// ActivityBodiesLoadedMsg), or nil when there's nothing to fetch.
	Hydrate(teamID ids.TeamID, refs map[string][]string) Msg

	// SetRead marks item read (read=true) or unread in teamID's
	// Activity feed. Returns a Msg (typically ActivityReadSetMsg,
	// carrying any error so the caller can undo an optimistic change).
	SetRead(teamID ids.TeamID, item ActivityItem, read bool) Msg

	// Clear takes item off teamID's Activity feed. Returns a Cmd
	// yielding ActivityClearedMsg, or nil when the backend cannot do it,
	// so the caller knows before it takes the item off the screen.
	Clear(teamID ids.TeamID, item ActivityItem) Cmd
}

// MessageService is the App's interface to Slack's per-message
// operations: send, forward, edit, delete, mark-unread, and permalink lookup.
// Implementations are wired by cmd/slk/main.go.
//
// Methods are nil-safe at the adapter level. A nil Forward component
// returns an unsupported error; other nil components silently no-op
// (returning nil Msg or ("", nil) for Permalink).
type MessageService interface {
	// Send dispatches chat.postMessage for channelID with text.
	// Returns a Msg (typically MessageSentMsg or
	// MessageSendFailedMsg).
	Send(channelID ids.ChannelID, text string) Msg

	// Forward posts the source message's permalink to destinationChannelID
	// with Slack's native preview. teamID is captured when forwarding begins,
	// not read from the active workspace when this synchronous call executes.
	// Callers run it off the Update loop; it does not produce send/compose events.
	// On success, returns the actual posted timestamp and permalink text.
	// threadTS is the source's thread when it is a reply (see Permalink).
	Forward(ctx context.Context, teamID string, sourceChannelID ids.ChannelID, ts ids.MessageTS, threadTS ids.ThreadTS, destinationChannelID ids.ChannelID) (ForwardResult, error)

	// Edit dispatches chat.update for the message identified by
	// (channelID, ts), replacing its text with newText.
	// Returns a Msg (typically MessageEditedMsg).
	Edit(channelID ids.ChannelID, ts ids.MessageTS, newText string) Msg

	// Delete dispatches chat.delete for the message identified by
	// (channelID, ts). Returns a Msg (typically MessageDeletedMsg).
	Delete(channelID ids.ChannelID, ts ids.MessageTS) Msg

	// RemoveAttachment dispatches chat.deleteAttachment: it removes the
	// legacy attachment (link preview) numbered attachmentID from the
	// message identified by (channelID, ts). teamID is the workspace the
	// key was pressed in, which the user may have switched away from
	// since; it, not the active workspace, names the client to use.
	// Returns a Msg (typically AttachmentRemovedMsg) whose error is
	// *AttachmentRefusedError when the preview was certainly not removed.
	// Never retried.
	RemoveAttachment(teamID string, channelID ids.ChannelID, ts ids.MessageTS, attachmentID int) Msg

	// MarkUnread dispatches conversations.mark (channel-level) or
	// subscriptions.thread.mark (when threadTS != "") with the
	// rolled-back boundaryTS. unreadCount is forwarded to the result
	// for the sidebar's badge update. Returns a Msg (typically
	// MessageMarkedUnreadMsg).
	MarkUnread(channelID ids.ChannelID, threadTS ids.ThreadTS, boundaryTS ids.MessageTS, unreadCount int) Msg

	// Permalink resolves the Slack permalink URL for the message
	// identified by (channelID, ts). Used by the copy-permalink
	// keybind. threadTS is the message's thread when it is a reply
	// (empty, or ts itself, for a channel message): where Slack refuses
	// the API call (Enterprise Grid) the link is built locally, and a
	// reply's link needs its thread. Synchronous (HTTP); callers wrap in a
	// goroutine to avoid blocking the Update loop.
	Permalink(ctx context.Context, channelID ids.ChannelID, ts ids.MessageTS, threadTS ids.ThreadTS) (string, error)
}

// ChannelService is the App's interface to the Slack channels API,
// the local SQLite channel cache, and per-channel session bookkeeping
// (visit timestamps, navigation-history lookups, membership fetches).
// Implementations are wired by cmd/slk/main.go.
//
// Largest service in the App. Mixes three concerns that happen to
// share the channel-as-domain-object boundary:
//   - Slack API: Fetch, FetchOlder, MarkRead, Join.
//   - Local cache: ReadCache, SyncedAt.
//   - Session bookkeeping: Lookup, RecordVisit, MembershipFetch.
//
// All methods are best-effort and nil-safe at the adapter level.
type ChannelService interface {
	// Fetch loads the most-recent messages for channelID from Slack.
	// channelName is for log context. Returns a Msg (typically
	// MessagesLoadedMsg).
	Fetch(channelID ids.ChannelID, channelName string) Msg

	// FetchOlder loads messages older than oldestTS for the
	// channel-history backfill triggered by scroll-past-top.
	// Returns a Msg (typically OlderMessagesLoadedMsg).
	FetchOlder(channelID ids.ChannelID, oldestTS ids.MessageTS) Msg

	// FetchAround loads a history window centered on ts for
	// jump-to-message navigation. Returns a Msg (typically
	// MessagesAroundLoadedMsg).
	FetchAround(channelID ids.ChannelID, ts ids.MessageTS) Msg

	// ReadCache returns the local-cache snapshot of channelID's
	// recent messages, or nil if no cache exists. Used by
	// ChannelSelectedMsg's tiered render policy.
	ReadCache(channelID ids.ChannelID) []MessageItem

	// ReadCacheRange returns the local-cache snapshot of channelID's
	// messages with oldestTS <= ts <= newestTS (an empty newestTS has
	// no upper bound), oldest first, or nil. Unlike ReadCache it is not
	// the most recent page, so a pane can be reloaded across exactly
	// the history it has loaded (used when a suppression rule is
	// removed). It enriches every row, so call it from a Cmd.
	ReadCacheRange(channelID ids.ChannelID, oldestTS, newestTS ids.MessageTS) []MessageItem

	// SyncedAt returns the unix-seconds timestamp of the channel's
	// last authoritative cache-from-network sync, or 0 if never
	// synced. Used by ChannelSelectedMsg's tiered render policy to
	// decide between cache-only, cache-and-verify, and spinner-only
	// render.
	SyncedAt(channelID ids.ChannelID) int64

	// MarkRead dispatches conversations.mark + UpdateChannelReadState
	// to bring the channel's last_read_ts up to ts. Used by Tier 1
	// of ChannelSelectedMsg when cache is provably fresh. Returns
	// a Msg (typically ChannelMarkedReadMsg).
	MarkRead(channelID ids.ChannelID, ts ids.MessageTS) Msg

	// Lookup returns metadata (name, channelType) for channelID, or
	// ok=false if the channel is no longer available in the active
	// workspace. Used by navHistoryStore.Walk to skip stale entries.
	Lookup(channelID ids.ChannelID) (name, channelType string, ok bool)

	// Join sends conversations.join for channelID in workspace teamID
	// (the workspace the user was looking at when the join was asked
	// for). channelName is for log context. Returns a Msg (typically
	// ChannelJoinedMsg or ChannelJoinFailedMsg).
	Join(teamID ids.TeamID, channelID ids.ChannelID, channelName string) Msg

	// RecordVisit persists a visit to channelID (SQLite write +
	// WorkspaceContext last-visited map update). Fired once per
	// ChannelSelectedMsg regardless of FromHistory.
	RecordVisit(channelID ids.ChannelID)

	// MembershipFetch asks membership.Manager to ensure-fresh the
	// member set for channelID. Fire-and-forget; results arrive
	// asynchronously via ChannelMembershipMsg.
	MembershipFetch(channelID ids.ChannelID)

	// OpenConversation dispatches conversations.open for userIDs (1
	// recipient = IM, 2-8 recipients = MPIM). Returns a Cmd whose
	// resolved Msg is NewMessageOpenedMsg on success or
	// NewMessageFailedMsg on error; both carry requestID so the
	// reducer can drop late results from cancelled submits.
	OpenConversation(userIDs []string, requestID uint64) Cmd

	// SearchRemote asks the server which channels match query,
	// including ones the user has not joined, and blocks until it
	// answers. Callers run it from a Cmd, debounced — see
	// App.scheduleChannelSearch.
	//
	// It replaced a background conversations.list walk that ran at
	// boot on every workspace, whether or not the finder was ever
	// opened. Returning nil (no client, or a failed request) leaves
	// the finder showing local matches only, which is what it showed
	// before this existed.
	SearchRemote(query string) []ChannelFinderItem

	// SearchUsers asks the server which people match query, including
	// ones this client has never resolved, and blocks until it answers.
	// currentChannel is the conversation on screen and topUsers the
	// people the user talks to, most recent first; both are ranking
	// hints and may be empty. Callers run it from a Cmd, debounced —
	// see App.scheduleUserSearch. Nil (no client, a failed request, an
	// engine with no such search) leaves the picker on its local list.
	SearchUsers(query, currentChannel string, topUsers []string) []UserMatch

	// MessagingCapability probes whether channelID can be sent a
	// message at all. Returns a Cmd whose resolved Msg is
	// ChannelMessagingCapabilityMsg. Costs a round trip, so only call
	// it for a channel already known to be an app/bot DM.
	MessagingCapability(channelID ids.ChannelID) Cmd

	// SetStarred stars or un-stars channelID's conversation in teamID's
	// workspace (stars.add / stars.remove). The team is the one the
	// user was LOOKING at when the request was made, not whichever the
	// backend holds active by the time the command runs. Returns a Cmd
	// whose resolved Msg is ChannelStarSetMsg; the requesting path
	// applies the sidebar move optimistically and reverts on the error.
	SetStarred(teamID ids.TeamID, channelID ids.ChannelID, starred bool) Cmd

	// Info fetches channelID's details in workspace teamID (the one the
	// user is looking at). Blocking; callers run it from a tea.Cmd with
	// a bounded context.
	Info(ctx context.Context, teamID ids.TeamID, channelID ids.ChannelID) (ChannelInfo, error)

	// Leave leaves channelID in workspace teamID (/leave). An empty
	// channelID leaves the workspace itself, where the engine has such
	// a thing to leave (a Matrix space). Blocking; call it from a
	// tea.Cmd. errors.ErrUnsupported when the engine cannot. The
	// engine's own events then update the sidebar and rail.
	Leave(teamID ids.TeamID, channelID ids.ChannelID) error
}

// SearchService runs message searches. SearchChannel queries the local
// FTS cache for one channel; SearchWorkspace queries Slack's
// search.messages for the active workspace.
type SearchService interface {
	// SearchChannel returns a ChannelSearchResultsMsg for query in
	// channelID's cached history.
	SearchChannel(channelID ids.ChannelID, query string) Msg
	// SearchWorkspace returns a WorkspaceSearchResultsMsg for query
	// across the active workspace (server-side).
	SearchWorkspace(query string) Msg
}

// FileService moves files between the user and Slack.
type FileService interface {
	// Upload sends attachments to channelID (threadTS for a thread
	// reply); caption goes on the last one. The returned Cmd yields
	// UploadResultMsg; progress arrives separately as UploadProgressMsg.
	Upload(channelID, threadTS, caption string, attachments []PendingAttachment) Cmd

	// Download saves the auth-gated file at url locally and returns its
	// path. name is the file's display name.
	Download(ctx context.Context, url, name string) (string, error)
}

// ClipboardFormat selects what DesktopService.ReadClipboard returns.
type ClipboardFormat int

const (
	ClipboardText ClipboardFormat = iota
	ClipboardImage
)

// DesktopService is the host OS: launching apps, the system clipboard,
// the filesystem, and the external status command.
type DesktopService interface {
	// Open hands target (a URL or file path) to the OS default handler.
	Open(target string) error

	// ReadClipboard returns the clipboard contents in format f, or nil.
	ReadClipboard(f ClipboardFormat) []byte

	// Stat describes the file at path.
	Stat(path string) (fs.FileInfo, error)

	// SaveThread writes the thread as Markdown to the export directory
	// and returns the file's path.
	SaveThread(parent MessageItem, replies []MessageItem, userNames, channelNames map[string]string, channelName string) (string, error)

	// ReportStatus mirrors the unread state onto the user's configured
	// status command, if any.
	ReportStatus(unread, otherUnread, mentions int, workspace, title string)
}

// EditorService runs the user's external editor over a compose draft,
// handed over in a temp file.
type EditorService interface {
	// WriteDraft saves text to a new temp file and returns its path.
	WriteDraft(text string) (path string, err error)

	// Edit returns a Cmd that suspends the TUI while argv edits path.
	// done builds the message delivered once the editor exits; its
	// error has an ExitCode method when the editor ran and exited
	// non-zero.
	Edit(argv []string, path string, done func(err error) Msg) Cmd

	// TakeDraft reads the edited draft back and removes the file, even
	// when the read fails.
	TakeDraft(path string) (string, error)
}

// PresenceService sets the user's own status and broadcasts typing.
type PresenceService interface {
	// SetStatus applies a presence-menu choice; snoozeMinutes is set
	// for PresenceSnooze.
	SetStatus(action PresenceAction, snoozeMinutes int)

	// SetCustomStatus sets the user's own status text and emoji on the
	// active workspace; expiration is Unix seconds, 0 for no expiry.
	SetCustomStatus(text, emoji string, expiration int64)

	// RecentStatuses fetches the user's recent statuses in workspace
	// teamID, newest first. Blocking; call it from a tea.Cmd.
	RecentStatuses(teamID string) ([]RecentStatus, error)

	// SendTyping broadcasts a typing indicator for channelID. Called off
	// the Update goroutine.
	SendTyping(channelID string)
}

// SettingsService persists the user's display preferences.
type SettingsService interface {
	// SaveTheme persists a theme choice. For ThemeScopeWorkspace, teamID
	// is the workspace the choice belongs to: the one the UI showed when
	// the user chose. It can differ from the active workspace, which
	// changes before the UI shows a switch. ThemeScopeGlobal ignores it.
	SaveTheme(teamID, name string, scope ThemeScope)
	// SaveSidebarWidth and SaveThreadWidth persist a pane width for
	// workspace teamID, chosen like SaveTheme's.
	SaveSidebarWidth(teamID string, width int)
	SaveThreadWidth(teamID string, width int)
}

// SuppressionService holds the rules that hide authors' messages
// (see SuppressRule), per workspace. Rules is a local read, called
// whenever a pane takes messages. Add and Remove persist the change
// (config.toml) and make it effective for notifications and unread
// marking; on error nothing changed.
type SuppressionService interface {
	Rules(teamID string) *Suppression
	Add(teamID string, rule SuppressRule) error
	Remove(teamID string, rule SuppressRule) error
}

// SpellService says which words the composer underlines. Misspelled is
// called while drawing, so it never blocks: a word not checked yet is
// reported false, and the TUI is told to draw again once it has been.
type SpellService interface {
	Misspelled(word string) bool
}

// UnreadService reads the unread state the sidebar and workspace rail
// render. Both methods are local reads, called at render time.
type UnreadService interface {
	// ChannelReadStates returns the active workspace's per-channel read
	// state, keyed by channel ID.
	ChannelReadStates() map[string]ReadState

	// UnreadWorkspaces returns the IDs of workspaces with at least one
	// channel their sidebar would show as unread.
	UnreadWorkspaces() []string
}

// ProfileService fetches other users' full profiles for the user
// profile dialog: the fields the App's own cached identity data (e.g.
// display names) doesn't carry — title, pronouns, timezone, email,
// phone. Implementations are wired by cmd/slk/main.go.
type ProfileService interface {
	// Profile fetches userID's profile in workspace teamID. Blocking;
	// callers run it from a tea.Cmd with a bounded context. Returns a
	// *RateLimitedError (wrapped) when Slack rate-limits the request.
	Profile(ctx context.Context, teamID, userID string) (UserProfile, error)
	// Cached returns userID's profile if a recent fetch is on hand, with
	// no network call. The dialog shows it at once and still runs
	// Profile as a refresh, because parts of a profile (the huddle a
	// person is in) change faster than the cache's lifetime.
	Cached(teamID, userID string) (UserProfile, bool)
}

// WorkspaceService switches the active workspace.
type WorkspaceService interface {
	// Switch makes teamID active and returns WorkspaceSwitchedMsg (or
	// nil if the workspace isn't connected).
	Switch(teamID string) Msg
}

// AvatarService renders user avatars for the message panes.
type AvatarService interface {
	// Avatar returns the rendered half-block avatar for userID, or ""
	// while it isn't available yet.
	Avatar(userID string) string
	// ReplyAvatar is the small avatar of a thread's reply row, or ""
	// while it isn't available (or the protocol can't draw one).
	ReplyAvatar(userID string) string
}

// SixelAvatarService is an AvatarService that can also hand out an
// avatar as a sixel image, on a terminal that draws sixel. Optional:
// the App checks for it, and without it avatars stay half-block there.
type SixelAvatarService interface {
	AvatarService
	// SixelAvatar returns userID's avatar as sixel bytes and the key
	// that identifies them to the painter, or ok false while it isn't
	// available. Avatar keeps returning the half-block form, which the
	// panes draw where the sixel image cannot be (a pane edge cuts it).
	SixelAvatar(userID string) (key string, bytes []byte, ok bool)
}

// ImageFetcher downloads and caches remote images for inline rendering
// and keeps pre-encoded renders of them. *image.Fetcher implements it.
//
// Deliberate exemption from the boundary internal/ui/boundary_test.go
// enforces elsewhere: this port's vocabulary
// (imgpkg.FetchRequest/FetchResult/Protocol/Render/KittyRenderer) is
// borrowed directly from internal/image rather than mirrored as core
// types, because internal/image's own protocol-negotiation surface
// (sixel/Kitty capability detection, incremental decode) would have to
// be duplicated in core to avoid it. Revisit if that cost stops being
// worth it — see TestCoreDoesNotImportTUIOrDirectIO.
type ImageFetcher interface {
	Fetch(ctx context.Context, req imgpkg.FetchRequest) (imgpkg.FetchResult, error)
	Cached(key string, target image.Point) (image.Image, bool)
	Prerendered(key string, cellTarget image.Point, proto imgpkg.Protocol) (imgpkg.Render, bool)
	ConfigurePrerender(proto imgpkg.Protocol)
	ConfigurePrerenderKitty(kr *imgpkg.KittyRenderer)
	// InvalidatePrerender drops the prerendered encoded-image cache.
	// The cache is keyed by (key, cellTarget, proto), so a cell-size
	// change in pixels leaves entries whose encoded bytes no longer
	// match their cell footprint; the host calls this when it
	// re-points the image encoders (CellMetricsChangedMsg's handler).
	InvalidatePrerender()
}
