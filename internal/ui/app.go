// internal/ui/app.go
package ui

import (
	"context"
	"fmt"
	"image"
	"log"
	"maps"
	"mime"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	bubblesansi "github.com/gammons/slk/internal/bubbles/ansi"
	"github.com/gammons/slk/internal/bubbles/channelpicker"
	"github.com/gammons/slk/internal/bubbles/confirmprompt"
	"github.com/gammons/slk/internal/bubbles/linkpicker"
	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/debuglog"
	"github.com/gammons/slk/internal/emoji"
	"github.com/gammons/slk/internal/ids"
	imgpkg "github.com/gammons/slk/internal/image"
	"github.com/gammons/slk/internal/slackurl"
	"github.com/gammons/slk/internal/ui/activityview"
	"github.com/gammons/slk/internal/ui/apphome"
	"github.com/gammons/slk/internal/ui/appview"
	"github.com/gammons/slk/internal/ui/channelfinder"
	"github.com/gammons/slk/internal/ui/compose"
	"github.com/gammons/slk/internal/ui/draftsview"
	"github.com/gammons/slk/internal/ui/emojipicker"
	"github.com/gammons/slk/internal/ui/help"
	"github.com/gammons/slk/internal/ui/imgrender"
	"github.com/gammons/slk/internal/ui/itemlist"
	"github.com/gammons/slk/internal/ui/marks"
	"github.com/gammons/slk/internal/ui/mentionpicker"
	"github.com/gammons/slk/internal/ui/messages"
	"github.com/gammons/slk/internal/ui/newmessagepicker"
	"github.com/gammons/slk/internal/ui/presencemenu"
	"github.com/gammons/slk/internal/ui/reactionpicker"
	"github.com/gammons/slk/internal/ui/reactionsview"
	"github.com/gammons/slk/internal/ui/searchresults"
	"github.com/gammons/slk/internal/ui/sidebar"
	"github.com/gammons/slk/internal/ui/statusbar"
	"github.com/gammons/slk/internal/ui/styles"
	"github.com/gammons/slk/internal/ui/suppresslist"
	"github.com/gammons/slk/internal/ui/themeswitcher"
	"github.com/gammons/slk/internal/ui/thread"
	"github.com/gammons/slk/internal/ui/threadsview"
	"github.com/gammons/slk/internal/ui/userprofile"
	"github.com/gammons/slk/internal/ui/wintree"
	"github.com/gammons/slk/internal/ui/workspace"
	"github.com/gammons/slk/internal/ui/workspacefinder"
	"github.com/gammons/slk/internal/usergroups"
)

type Panel int

const (
	PanelWorkspace Panel = iota
	PanelSidebar
	PanelMessages
	PanelThread
)

// View identifies which "page" the message pane is displaying. The default
// is ViewChannels (a channel's message history); ViewThreads swaps the
// pane's contents for the involved-threads list.
type View int

const (
	ViewChannels View = iota
	ViewThreads
	// ViewDrafts swaps the pane's contents for the workspace's drafts.
	ViewDrafts
	// ViewActivity swaps the pane's contents for the Activity feed
	// (mentions, thread replies, reactions to your messages, DMs).
	ViewActivity
	// ViewAppHome swaps the pane's contents for an app DM's Home tab.
	// It is per conversation: picking another channel returns to
	// ViewChannels.
	ViewAppHome
)

const (
	// cacheFreshThreshold: cache rendered as-is, no network fetch, no
	// syncing indicator. Channel was visited or WS-updated within this
	// window so the SQLite snapshot is provably recent.
	cacheFreshThreshold = 30 * time.Second
)

// openThreadDebounceDelay is how long openSelectedThreadCmd waits after a
// j/k key event before firing the conversations.replies HTTP call. Held-key
// bursts coalesce into a single fetch against whichever row the cursor
// finally lands on.
const openThreadDebounceDelay = 200 * time.Millisecond

// channelSearchDebounceDelay is how long the channel finder waits for
// typing to stop before asking the server. ~300 ms is the figure the
// Phase 2b design fixed on from the captures, where a four-second
// typing session produced two channels/search requests — about one per
// pause, never one per keystroke.
const channelSearchDebounceDelay = 300 * time.Millisecond

// defaultMarkFlushDebounce is the App.markFlushDebounce NewApp starts
// with, and the fallback scheduleMarkFlush uses for a zero field.
//
// conversations.mark is a Tier 3 method — Slack budgets those at
// roughly 50 requests a minute. This interval is the ceiling on how
// often the flush spends one: 60/5 = 12 a minute, with room left for
// the entry marks and mark-unread presses that call it on other paths. One second, the value this started at, put a
// channel receiving about a message a second at ~60 a minute — over
// the tier, and an over-tier mark is dropped rather than retried (see
// flushPendingMarks), which is the cross-client divergence the
// auto-marking exists to prevent.
//
// Five seconds is not felt by the user: nothing on screen changes when
// the flush fires. It moves Slack's server-side cursor, and the local
// divider deliberately stays put (again, see flushPendingMarks).
const defaultMarkFlushDebounce = 5 * time.Second

// defaultThreadsDirtyDebounce is the App.threadsDirtyDebounce NewApp
// starts with, and the fallback for a zero field in scheduleThreadsDirty
// and in reduceThreads' ThreadsListDirtyMsg arm. It only delays a query
// against local SQLite, so it is two orders of magnitude below the mark
// flush above.
const defaultThreadsDirtyDebounce = 150 * time.Millisecond

type App struct {
	// Sub-models
	workspaceRail    workspace.Model
	sidebar          sidebar.Model
	messagepane      *messages.Model
	compose          compose.Model
	memberships      *compose.MembershipStore
	statusbar        statusbar.Model
	channelFinder    channelfinder.Model
	pendingForward   *forwardSource
	forwardStandIns  []string // TSes of forward stand-ins awaiting their real echo; capped
	searchResults    searchresults.Model
	newMessagePicker newmessagepicker.Model
	workspaceFinder  workspacefinder.Model
	themeSwitcher    themeswitcher.Model
	presenceMenu     presencemenu.Model
	help             help.Model
	threadPanel      *thread.Model
	threadCompose    compose.Model
	threadsView      threadsview.Model
	draftsView       draftsview.Model
	activityView     activityview.Model
	// appHome is the Home tab of the app DM on screen, shown in place of
	// the messages pane while view is ViewAppHome. appHomeChannelID is
	// the conversation it was fetched for, so a result for a channel the
	// user has left is dropped.
	appHome          apphome.Model
	appHomeChannelID string
	// appHomeAutoShow asks AppHomeLoadedMsg to switch to the Home tab
	// when it arrives. Set by the fetch a channel switch starts, so a
	// refetch after a button press never pulls the user back from the
	// Messages tab they chose.
	appHomeAutoShow bool
	// appHomeBusy is the status-bar progress dots for a pressed Home
	// button, the feedback the web client gets from the app's own
	// spinner view.
	appHomeBusy appHomeBusyState

	// State
	mode           Mode
	focusedPanel   Panel
	sidebarVisible bool
	threadVisible  bool
	// railHidden hides the workspace rail even with several workspaces
	// (appearance.show_workspace_rail, ToggleWorkspaceRail); the status
	// bar then names the active workspace (#89).
	railHidden bool
	// threadCloseAfterUpload records a close that CloseThread refused
	// while an upload was in flight (the open thread's parent was
	// deleted). The UploadResultMsg arm runs it once the upload ends.
	threadCloseAfterUpload bool
	// pendingDownloads tracks download names on the Update goroutine so one
	// completion cannot clear another download's progress.
	pendingDownloads []string
	// pendingDownloadFailures holds failures until no downloads or uploads are
	// active and the toast slot is available, then drains them as transient toasts.
	pendingDownloadFailures []string
	// stackFront is the content pane (PanelMessages or PanelThread)
	// that last had focus. Recorded by Update, read by threadInFront.
	stackFront Panel
	// fullscreen draws one pane alone across the whole terminal (the
	// `f` key); fullscreenPanel picks which, following focus.
	fullscreen bool
	view       View
	width      int
	height     int
	keys       KeyMap

	// cmdline accumulates the text typed at the vi-style ':' prompt
	// while in ModeCommand. Owned by mode_command.go; always "" in
	// every other mode.
	cmdline string

	// cmdComplete is the Tab-completion cycle in progress at that same
	// prompt. Owned by mode_command.go; zero outside a Tab cycle — every
	// plain edit to cmdline and every path that clears it resets this,
	// so it can never outlive the command line it was built from.
	cmdComplete cmdCompletion

	// wins is the vim-style window tree subdividing the messages
	// region; focusedWin is the active window within it. Phase 2:
	// the focused window renders the single live messages model,
	// unfocused windows render placeholders.
	wins       *wintree.Tree
	focusedWin wintree.LeafID

	// winModels holds one live messages.Model per window (Phase 3).
	// INVARIANT: messagepane == winModels[focusedWin] always; keys
	// exactly match wins.Leaves(). Maintained by newWindowModel /
	// focusWindow / closeWindow / onlyWindow / resetWindowTree.
	winModels map[wintree.LeafID]*messages.Model

	// pendingWinCmd is true between a ctrl+w press and its chord key
	// (vim window-command prefix). Esc or an unmapped key cancels;
	// any mode change disarms (see SetMode).
	pendingWinCmd bool

	// pendingTop is true between the first and second `g` of the vim
	// `gg` chord (jump to top). Any other key cancels; any mode change
	// disarms (see SetMode).
	pendingTop bool

	// pendingMark is true between an m press and its mark letter; the
	// next key names the mark to set (handleMarkChord, set_mark.go).
	// Mirrors pendingWinCmd: any non-letter — Esc included — cancels
	// silently, matching vim.
	pendingMark bool

	// pendingJumpMark is true between a ' (or `) press and its mark
	// letter; the next key names the mark to jump to (handleJumpChord,
	// jump_mark.go). Mirrors pendingMark, including the SetMode disarm.
	pendingJumpMark bool

	// backJump is the vim-style '' back-jump slot: the single most
	// recently departed location, written immediately before a mark
	// jump navigates (and before the back-jump itself, so repeating it
	// toggles between two locations). nil = nothing recorded yet. NOT
	// per-workspace — cleared on workspace switch, because it only
	// ever holds the latest departure.
	backJump *Location

	// layout owns the per-frame layout geometry (horizontal bands for
	// mouse hit-testing + per-pane content heights for pageSize). See
	// internal/ui/panellayout.go.
	layout *panelLayout

	// renderCache aggregates the six per-panel render caches. See
	// internal/ui/panelcache.go.
	renderCache *panelRenderCache

	// Current context
	activeChannelID string
	activeTeamID    string // workspace whose data is currently loaded into the side panels

	// composeDisabled is true while the active channel cannot be sent
	// to: a MessagingCapability probe said so, or a send there was
	// refused as read-only. Recomputed on every channel switch.
	composeDisabled bool

	// readOnlyChannels holds channels a send was refused in with
	// restricted_action_read_only*. Session-lifetime, touched only on
	// the Update goroutine (never captured by a tea.Cmd).
	readOnlyChannels map[string]bool

	// unsendableChannels holds the latest MessagingCapability probe
	// verdict per channel (true = the app DM cannot be messaged), so a
	// thread reply is refused there too. Touched only on the Update
	// goroutine.
	unsendableChannels map[string]bool

	// windowTitle is the cached terminal-window-title string, recomputed
	// by notifyReadStateChanged on every read-state mutation and read by
	// View() into tea.View.WindowTitle. Bubbletea's renderer emits OSC 2
	// only when the value changes between renders -- no per-frame work.
	// See docs/superpowers/specs/2026-05-21-tab-title-unread-indicator-design.md.
	windowTitle  string
	dynamicTitle bool
	// Shared with the window title's active-workspace count.
	unreadChannelIDs map[string]bool
	// Indices into threadsView.Summaries; the read flags can change in place.
	threadSummaryIndex map[threadChatKey]int
	// Callbacks
	// channels is the App's ChannelService collaborator (Slack
	// channels API + local cache + session bookkeeping). See
	// internal/ui/services.go. Defaulted to a no-op adapter in
	// NewApp so call sites can dispatch without nil-checks.
	channels core.ChannelService
	// messages is the App's MessageService collaborator (send / edit /
	// delete / mark-unread / permalink). See internal/ui/services.go.
	// Defaulted to a no-op adapter in NewApp so call sites can dispatch
	// without nil-checks.
	messageSvc core.MessageService

	// files uploads and downloads attachments. Nil until wired; both
	// paths toast when it is unset.
	files core.FileService

	// clipboardAvailable is set from the native clipboard reader's startup
	// result. It gates Ctrl+V smart-paste only; OSC 52 writes do not depend on
	// native clipboard initialization.
	clipboardAvailable bool

	// composeEditor is Ctrl+E's editor argv, resolved once at startup
	// by ui.ResolveEditor (editor.go). Nil means unconfigured.
	composeEditor []string

	// composeVim gives the composers a vi normal mode
	// (ModeComposeNormal); see mode_compose_normal.go.
	composeVim bool

	// editor hands Ctrl+E's draft to composeEditor and back. A no-op
	// until wired.
	editor core.EditorService

	// desktop is the host OS: opening links and files, clipboard reads,
	// paste-a-path stats, thread export and the status command. A no-op
	// until wired.
	desktop core.DesktopService

	// clipboardWrite creates copy commands for message, permalink and drag-copy
	// actions. cmd/slk wires the host backend; tests inject fakes.
	clipboardWrite clipboardWriter

	// threads is the App's ThreadService collaborator (fetch / mark /
	// reply / list-fetch + parent-channel last-read lookup for the
	// unread boundary). See internal/ui/services.go. Defaulted to a
	// no-op adapter in NewApp so call sites can dispatch without
	// nil-checks.
	threads core.ThreadService

	// activity is the App's ActivityService collaborator: fetches the
	// Slack Activity feed (mentions, thread replies, reactions, DMs)
	// for the Activity view. Defaulted to a no-op adapter in NewApp so
	// call sites can dispatch without nil-checks.
	activity core.ActivityService

	// threadFollows holds what the user last chose for each thread with a
	// follow or unfollow request under way. The second choice waits for
	// the first answer: Slack could take two requests in either order.
	threadFollows map[threadKey]bool

	// activityReads holds the Activity items with a read-state request
	// to Slack under way, keyed by activityReadKey. Update goroutine
	// only.
	activityReads map[string]*activityRead

	// activityCleared holds the Activity items the user cleared, keyed by
	// activityReadKey, while a list Slack answered before the clear can
	// still arrive. See dropClearedActivity.
	activityCleared map[string]clearedActivity

	// activityRequests counts the Activity list requests made, and
	// activityShown is the number of the one on screen.
	activityRequests, activityShown int

	// starSnapshots holds the sidebar row state (starred flag and
	// section) from BEFORE a star request's optimistic move, keyed by
	// channel; starSeqs is the per-channel request number the reply
	// must match to still apply (a stale reply was superseded by a
	// newer request). Update goroutine only.
	starSnapshots map[string]starSnapshot
	starSeqs      map[string]int

	// activityBadgeTotals holds each workspace's total unread activity
	// (from client.counts at boot and badge_counts_updated events
	// after), keyed by team id. The sidebar's Activity badge shows the
	// active workspace's value; it is never derived from the loaded
	// feed page, whose unread count undercounts and moves when the
	// unread filter re-fetches. A workspace with no entry (a
	// grid-restricted member, whose counts call fails) shows zero.
	activityBadgeTotals map[string]int

	threadsDirtyDebounce time.Duration

	// threadsListFetchScheduled is set while a threads-list refresh is
	// waiting out threadsDirtyDebounce, and cleared when the
	// threadsListFetchMsg that ends the wait arrives. Further
	// ThreadsListDirtyMsg deliveries are dropped while it is set: the
	// refresh they would ask for is already scheduled, and it reads
	// the cache when it runs rather than when it was scheduled.
	//
	// That holds except across a workspace switch, where a dirty for
	// the newly-active team can be dropped into a window opened for
	// the old one, whose fetch is then discarded by the team check in
	// the threadsListFetchMsg arm — so neither refreshes. Benign:
	// reduceWorkspaceSwitched dispatches its own ListFetch for the new
	// team, and the window reopens for the next dirty either way.
	//
	// The coalescing lives here, on the receiving side, because the
	// message's senders — the thread_marked and
	// thread_subscription_changed WS handlers, the subscription
	// sync's completion callback, and scheduleThreadsDirty's two
	// callers — do not coordinate.
	threadsListFetchScheduled bool

	// terminalFocused tracks whether the terminal running slk currently
	// has focus. Maintained by reduceFocus from tea.FocusMsg /
	// tea.BlurMsg, which the terminal only emits once View sets
	// ReportFocus.
	//
	// Terminals report focus *transitions* only — enabling focus
	// reporting elicits no current-state report — so NewApp starts this
	// true. A terminal with no focus-event support sends nothing at
	// all, and there the flag simply stays true for the whole session.
	// tmux forwards focus events only when `set -g focus-events on`, so
	// tmux users without that setting are in the same position; inside
	// tmux, autoMarkArmed is what keeps that from silently advancing
	// the read cursor. See wiki/Terminal-Compatibility.md, "Focus
	// reporting and read state".
	terminalFocused bool

	// inTmux records whether slk is running inside tmux, captured once
	// in NewApp from $TMUX. It exists because tmux swallows focus
	// events unless `set -g focus-events on`, which defaults off — so
	// inside tmux the assume-focused default is not safe on its own.
	// See autoMarkArmed.
	inTmux bool

	// focusEverReported goes true on the first focus event of any kind.
	// A blur is as much proof that reporting works as a focus is.
	focusEverReported bool

	// pendingChannelMark / pendingThreadMark stage a read-cursor
	// advance for a message that arrived in what is currently on
	// screen — the selected channel, or the open thread panel —
	// whether or not the user is looking at it. Staging is not
	// focus-gated; only the flush is, so a slot staged while blurred
	// waits for the next FocusMsg. A slot staged while FOCUSED waits
	// too if auto-marking is not armed — inside a tmux session that
	// has never reported a focus event that is the whole session, and
	// the slot is only ever issued if one arrives. See autoMarkArmed.
	//
	// Single-slot and newest-wins: a burst coalesces into one request,
	// and a slot can never issue a ts older than one it already holds
	// FOR THE SAME TARGET. Switching target (another channel, another
	// thread) replaces the slot outright, so a staged advance the
	// flush has not yet issued is dropped. Accepted: that advance is
	// reconciled by the target's next entry mark or by reconnect sync.
	pendingChannelMark pendingChannelMarkState
	pendingThreadMark  pendingThreadMarkState

	// selfMarks and selfThreadMarks record the channel and thread marks
	// slk issued itself so their Slack-broadcast echoes can be told
	// apart from a mark made in another client. Two sets rather than
	// one so a burst on either side cannot evict the other's records.
	// See selfMarkDedup.
	selfMarks       selfMarkDedup
	selfThreadMarks selfMarkDedup

	// markFlushScheduled caps the conversations.mark RATE at one per
	// markFlushDebounce per target, not merely the number of live
	// timers: without it a stream arriving faster than the debounce
	// would interleave ticks with arrivals, and each tick would find
	// the slot already refilled and issue a request. See
	// scheduleMarkFlush.
	markFlushScheduled bool

	// markFlushDebounce is that interval. What sets its size is
	// conversations.mark's rate tier, not merely that it is a network
	// write; see defaultMarkFlushDebounce before changing it. Tests
	// shorten it.
	markFlushDebounce time.Duration

	// fetchingOlder tracks in-flight older-history backfills per
	// channel ID (Phase 3: a global bool would let one window's
	// backfill block another channel's, and a fetch completing for
	// a no-longer-viewed channel must still clear its own flag).
	fetchingOlder map[string]bool

	// channelFetchInFlight names the channel whose MessagesLoadedMsg
	// is still expected after a channel switch fired a fetch (cache
	// tiers 2 and 3). An in-place jump into that channel must not
	// complete authoritatively against the cached buffer: the load
	// replaces it and would reset the selection to the newest message.
	channelFetchInFlight string

	// Cached user-id -> display-name map (mirror of what SetUserNames
	// last received). Used by openSelectedThreadCmd to populate the
	// thread panel parent's UserName without round-tripping through any
	// sub-component's API.
	userNames map[string]string
	// userHandles is the user-id -> Slack handle map from the active
	// workspace, used by the @ picker's username matching.
	userHandles map[string]string

	// Per-window model config retention (Phase 3): the most recent
	// values pushed through the App-level Set* forwarders, kept so
	// newWindowModel can configure late-created window models
	// identically to the root model. See internal/ui/winmodels.go.
	avatarFn      messages.AvatarFunc
	sixelAvatarFn messages.SixelAvatarFunc // nil unless the service draws sixel avatars
	replyAvatarFn messages.AvatarFunc
	replyAvatars  bool
	imageCtx      imgrender.ImageContext
	emojiCtx      messages.EmojiContext
	emojiCustoms  map[string]string
	channelNames  map[string]string // UI-owned mention names, independent of sidebar membership
	userGroups    map[string]string
	selfGroups    map[string]bool // usergroups the current user is in

	// buildInfo is the build identity :version shows: version and short
	// commit (version.Short). Set once at startup by main.
	buildInfo string

	// externalUsers tracks which user IDs are Slack Connect / shared-channel
	// guests. Populated by main.go via SetExternalUsers as users are
	// resolved. Read by SetUserNames when building the mention-picker User
	// slice so IsExternal is set on each entry.
	externalUsers map[string]bool
	// deactivatedUsers is the one global set of deactivated user IDs, not
	// one per workspace: an account is deactivated everywhere. It is
	// replaced whole on every change and never written, so the sidebar and
	// finder may keep the map they are handed (see deactivated.go).
	deactivatedUsers map[string]bool
	// deactivatedSeq is, per user, the Seq of the last UserDeactivatedMsg
	// applied, so an older workspace snapshot cannot undo it. Only the App
	// reads or writes it.
	deactivatedSeq map[string]uint64
	// hideDeactivatedUsers is general.hide_deactivated_users. With it off
	// the set is kept but no surface is filtered by it.
	hideDeactivatedUsers bool
	// channelPickItems is the last channel list SetChannels saw, so the
	// "#" autocomplete can be rebuilt when the deactivated set changes.
	channelPickItems []sidebar.ChannelItem
	// Last (channelID, threadTS) auto-opened from the threads view.
	// openSelectedThreadCmd compares against these to dedup repeat calls
	// (j/k keystrokes and ThreadsListLoadedMsg refreshes both fire
	// openSelectedThreadCmd; without dedup we'd hammer the Slack API and
	// clobber the right thread panel mid-read). Cleared whenever the
	// user leaves the threads view (ChannelSelectedMsg, CloseThread,
	// workspace switch).
	lastOpenedChannelID string
	lastOpenedThreadTS  string

	// pendingThreadFetchGen is bumped by every debounced openSelectedThreadCmd
	// call (j/k path). The threadFetchDebounceMsg handler only runs the network
	// fetch when its `gen` matches; older ticks are dropped so a held j produces
	// exactly one fetch (for the row the user finally lands on). Non-debounced
	// callers (activation, list reload, G jump) do NOT bump this — bumping there
	// would needlessly invalidate any in-flight debounced fetch about to land.
	pendingThreadFetchGen uint64

	// pendingChannelSearchGen is bumped by every channel-finder
	// keystroke that changes the query, including the one that empties
	// it. channelSearchDebounceMsg runs the search only when its gen
	// still matches, so a burst of keystrokes issues one request for
	// the query the user stopped on — and deleting back to empty
	// cancels the request that was about to go out.
	pendingChannelSearchGen uint64

	// pendingUserSearchGen does for the new-message picker's people
	// search what pendingChannelSearchGen does for the finder. Both
	// share channelSearchDebounce.
	pendingUserSearchGen uint64

	// channelSearchDebounce is the finder's debounce window. A field
	// rather than the constant so tests can collapse it.
	channelSearchDebounce time.Duration

	// emojiInvalidatePending guards against scheduling multiple tick
	// callbacks when many EmojiImageReadyMsg arrive in rapid succession
	// (e.g., a fresh channel with 50+ cold-cache emoji whose fetches all
	// complete in a burst). Coalesces every arrival within the debounce
	// window into a single cache invalidation when the emojiInvalidateMsg
	// tick fires. emojiInvalidateURLs is the set of URLs in that window;
	// the message panes rebuild only the rows that draw one of them.
	// See reducer_io.go's EmojiImageReadyMsg arm.
	emojiInvalidatePending bool
	emojiInvalidateURLs    map[string]struct{}

	// linkPicker is the open-link choice modal (issue #62).
	linkPicker *linkpicker.Model

	// pickerKind records what the linkpicker modal is choosing:
	// "links" (Enter dispatches OpenLinkMsg) or "files" (Enter
	// dispatches DownloadFileMsg from pickerFiles).
	pickerKind  string
	pickerFiles []messages.Attachment

	// Reaction picker
	reactionPicker *reactionpicker.Model
	reactionsView  *reactionsview.Model
	confirmPrompt  confirmprompt.Model
	// confirmPromptSeq numbers each opening of confirmPrompt, so a late
	// ChannelInfoLoadedMsg cannot overwrite a different prompt.
	confirmPromptSeq uint64
	// channelInfoSeq is the confirmPromptSeq the channel info prompt was
	// opened at, so a workspace switch can tell it is the prompt showing.
	channelInfoSeq uint64
	// shownPrompt is the ephemeral message whose buttons the confirm
	// prompt is showing; nil when it shows anything else, or nothing.
	shownPrompt *actionPromptRef
	// shownPromptInsert records that shownPrompt opened over insert mode
	// (shownPromptThread: over the thread composer), so closing it puts
	// the user back to typing.
	shownPromptInsert, shownPromptThread bool
	// appViewBehind records that a chooser is open over the app dialog:
	// the dialog is drawn behind it, and returns when the chooser
	// closes. keepAppView lets that mode change skip closeModal's
	// clearing of the dialog.
	appViewBehind bool
	keepAppView   bool
	// appView is the modal an app opened for the user (see
	// internal/ui/appview); appViewSvc refreshes it and presses its
	// buttons. appViewGen numbers the inline content installed, so a
	// fetch started before a newer frame is discarded; the fetch fields
	// order fetches among themselves.
	appView          appview.Model
	appViewSvc       core.AppViewService
	appViewGen       uint64
	appViewFetchSeq  uint64
	appViewFetchDone uint64
	// actionQueue holds ephemerals with buttons waiting for the action
	// dialog, oldest first; promptToasted records which have shown the
	// "press b" toast, so it appears once per message.
	actionQueue   []actionPromptRef
	promptToasted map[string]bool
	// previewRemovals holds the link-preview removals in flight, by
	// channel and ts (see remove_preview.go). Written on the Update
	// goroutine only. Each removal's seq comes from previewRemovalSeq,
	// which never resets.
	previewRemovals   map[string]previewRemoval
	previewRemovalSeq uint64
	// userProfile is the K-opened read-only "who is this person?"
	// modal (see internal/ui/userprofile). profileSvc fetches the
	// full profile; defaulted to noopProfileService in NewApp so the
	// cmd built by openUserProfile never calls a nil interface.
	userProfile *userprofile.Model
	profileSvc  core.ProfileService
	// now is the clock read by the user-profile dialog (its "local
	// time" and status-expiry math) and by the link-preview removal
	// timeout (remove_preview.go). Defaults to time.Now; goldens pin it
	// to goldenClock so the rendered frame is deterministic, and tests
	// move it to cross the removal timeout. Other App code still calls
	// time.Now directly.
	now func() time.Time
	// reactions is the App's ReactionService collaborator (add/remove
	// reactions on Slack + load/record frecent emoji history). See
	// internal/ui/services.go. Defaulted to a no-op adapter in NewApp
	// so call sites can dispatch without nil-checks.
	reactions    core.ReactionService
	interactions core.InteractionService
	commandSvc   core.CommandService
	appHomeSvc   core.AppHomeService
	// draftSvc is the App's DraftService collaborator (drafts.go). nil
	// when draft sync is off: no draft calls are made, drafts stay in
	// memory only, and :drafts refuses.
	draftSvc      core.DraftService
	drafts        *draftSync
	todoSvc       core.TodoService
	currentUserID string

	// editing tracks in-progress message edit state. See
	// internal/ui/edit.go.
	editing *editController

	// newMessageInFlightID is the ID of the in-flight OpenConversation
	// request (new-message picker or /msg); 0 means none. The reducer
	// drops late results whose RequestID doesn't match. IDs come from
	// newMessageSeq, which never resets, so a late result of an old
	// request can never match a newer one.
	newMessageInFlightID uint64
	newMessageSeq        uint64
	// newMessageCancelled is set to true when the user Escs the
	// modal while a submit is in flight. A subsequent
	// NewMessageOpenedMsg with the matching RequestID is dropped
	// rather than switching channels behind the user's back.
	newMessageCancelled bool
	// newMessagePrefill is what /msg asked of the in-flight open: the
	// text to offer as the opened conversation's draft and where /msg
	// was typed; zero for the new-message picker. Consumed by
	// NewMessageOpenedMsg, given back and cleared by NewMessageFailedMsg.
	newMessagePrefill msgPrefill

	// Workspace switching
	workspaceSvc core.WorkspaceService
	// workspaceActivated runs when a workspace comes on screen; see
	// SetWorkspaceActivated.
	workspaceActivated func(teamID string)
	workspaceItems     []workspace.WorkspaceItem // cached for lookup
	// lastChannelByTeam remembers the active channel ID per workspace so
	// that switching back to a workspace returns to the same channel the
	// user was last viewing there. Saved at the start of every workspace
	// switch (the workspace being left), consulted when applying the
	// switch (the workspace being entered). Falls back to the
	// workspace's default_channel, then to the first channel in the
	// sidebar, when there is no saved entry or the saved channel is no
	// longer in the list.
	lastChannelByTeam map[string]string

	// workspaceDomains maps teamID -> auth.test's slack.com subdomain.
	// permalinkDomains adds configured aliases for Enterprise Grid archive
	// links. Both are recorded from WorkspaceReadyMsg / WorkspaceSwitchedMsg
	// and read only on the Update goroutine.
	workspaceDomains map[string]string
	permalinkDomains map[string][]string

	// workspaceEnterprise maps teamID -> Enterprise Grid ID ("" off a
	// grid) and workspaceGridMember marks member workspaces (false for
	// the org-level one), both from WorkspaceReadyMsg /
	// WorkspaceSwitchedMsg. They let an archive link carrying the grid
	// org's domain open in the member workspace the user is reading,
	// where the channel actually lives.
	workspaceEnterprise map[string]string
	workspaceGridMember map[string]bool

	// pendingLinkNav tracks an in-flight permalink navigation: the
	// channel was (or is being) opened and the message-select /
	// thread-open completes when that channel's messages land. See
	// reducer_links.go. Every in-app jump (permalinks, marks, history
	// walks) records its target here via applyLocation.
	pendingLinkNav *pendingLinkNav

	// linkSeq numbers in-app link jumps. A jump's delayed result (a
	// join, a server lookup) carries the number it was started with; a
	// result whose number is no longer current belongs to a jump the
	// user has since replaced, so it may still update the sidebar but
	// is dropped instead of overriding the newer destination.
	linkSeq uint64

	// joiningChannel is the channel an archive-link join is bringing in.
	// Until that join answers, a load for another channel must not cancel
	// the pending navigation that selects the linked message once the
	// joined channel arrives. Empty when no link join is in flight.
	joiningChannel string

	// permalinkAroundChannel and permalinkAroundTS identify the
	// FetchAround one jump started. If that fetch finds no target, the
	// cached row may name a thread parent, and the jump opens that
	// thread instead of reporting the message missing. The target ts is
	// part of the key so a late result for a jump a newer one replaced
	// is dropped instead of opening the older target's thread.
	permalinkAroundChannel string
	permalinkAroundTS      string

	// aroundSeq numbers around-fetches the UI started. A result carries
	// the number its fetch was dispatched with; a newer jump bumps this,
	// so a result from a cancelled jump is dropped even after the
	// marker above was cleared.
	aroundSeq uint64

	// pendingFinderPermalink is an archive link chosen in the channel
	// finder whose workspace is not the one on screen. Nil when
	// nothing is waiting. takeFinderPermalink navigates once that
	// workspace is active, and only when FinderPermalinkSeq on the
	// switch matches the request's seq. A newer paste replaces the
	// pointer. finderPermalinkSeq is the counter and outlives a
	// cleared request; zero is never a live seq.
	pendingFinderPermalink *pendingFinderPermalink
	finderPermalinkSeq     uint64

	// slackLinkInput is the Open Slack link dialog's single line.
	// slackLinkError is the inline validation message; empty hides it.
	slackLinkInput string
	slackLinkError string

	// statusDialog is the Ctrl+S "Set a status..." dialog.
	// statusEmojiPick is set while the reaction picker is open on its
	// behalf, so the pick goes back to the dialog instead of a message.
	statusDialog    presencemenu.StatusDialog
	statusEmojiPick bool
	// recentStatuses is the last good recent-status list per team ID,
	// shown at once when Ctrl+S opens while a fresh fetch runs.
	recentStatuses map[string][]core.RecentStatus
	// recentStatusSeq numbers recent-status fetches; replies to all
	// but the latest are dropped.
	recentStatusSeq int

	// marks owns the vim-style mark storage: an in-memory per-workspace
	// tier for lowercase marks plus the SQLite `marks` table, merged
	// behind one set of accessors (see internal/ui/marks.go).
	marks *marksStore

	// marksOverlay is the marks list widget (internal/ui/marks/): one
	// row per mark, rendered from the stored preview snapshot, opened
	// by the ' chord and the :marks command.
	marksOverlay marks.Model

	// draftList is the :drafts dialog. draftListItems holds the drafts
	// in display order, so keys act on the highlighted draft.
	draftList      itemlist.Model
	draftListItems []core.Draft
	schedulePicker schedulePicker
	todos          todoDialog

	// showJumpOverlay is the [marks] show_jump_overlay option: whether
	// beginning a jump (' ) shows the marks list. Defaults to on; the
	// option does not affect the :marks command, which always shows it.
	showJumpOverlay bool

	// stayInInsertAfterSend is the [compose] stay_in_insert_after_send
	// option: whether Enter leaves the composer focused in insert mode
	// after a send. Set by main.go from config; off by default.
	stayInInsertAfterSend bool
	// enterKeepsFocus is the [sidebar] enter_keeps_focus option; see
	// SetEnterKeepsFocus.
	enterKeepsFocus bool
	// clickOpensThread is the [appearance] click_opens_thread option;
	// see SetClickOpensThread. On by default.
	clickOpensThread bool

	// search is the active in-channel search (nil = none).
	// searchInput is the prompt buffer while in ModeSearch.
	// searchGen is a monotonic generation counter: bumped on every
	// dispatch and clear, echoed through ChannelSearchResultsMsg.Gen
	// so stale in-flight results are dropped (see reducer_search.go).
	search      *activeSearch
	searchInput string
	searchGen   uint64
	searchSvc   core.SearchService

	// browserOpener launches a URL in the OS browser. Defaults to
	// openURLCmd; tests inject fakes.
	browserOpener func(url string) tea.Cmd

	// navHistory owns the per-workspace ctrl+h / ctrl+l browser-style
	// jump list. See internal/ui/navhistory.go. Lazy-initialized on
	// first push for each team. Cleared only when slk exits — the
	// stacks are session-only by design.
	navHistory *navHistoryStore

	// threadWidth is the active workspace's chosen thread pane width in
	// columns, 0 for the automatic width (panelLayout.Compute).
	threadWidth int
	// mouseResize enables dragging pane borders; resize is the drag in
	// progress (pane_resize.go).
	mouseResize bool
	resize      paneResize
	// sortChannels is [sidebar] sort_channels, and slackChannelSort and
	// slackBoostUnreads the active workspace's Slack prefs it follows
	// when "auto" (see applyChannelSort).
	sortChannels      string
	slackChannelSort  string
	slackBoostUnreads bool

	// saveFoldedSection persists a sidebar section's folding. Nil: not kept.
	saveFoldedSection func(section string, folded bool)

	// settings persists the theme choice and sidebar width. Nil until wired.
	settings core.SettingsService
	// suppression holds the rules hiding authors' messages (suppress.go).
	suppression core.SuppressionService
	// suppressReloadSeq names the latest cache reload after a rule was
	// removed (reloadAfterRuleRemoval); older results are dropped.
	suppressReloadSeq uint64
	// suppressList is the :suppressed dialog.
	suppressList   suppresslist.Model
	themeOverrides core.Theme
	// themeName is the name last passed to applyTheme, which may differ
	// from styles.CurrentTheme: a custom theme whose file is missing
	// resolves to Dark. A reload of the custom themes reapplies it.
	themeName string
	// pendingTheme is the theme a cycle (alt+y / alt+shift+y) applied
	// but has not saved yet, with its workspace. themeSaveGen counts
	// cycle presses, so a save tick from an earlier press can tell that
	// it is stale. themeToastSeq is the status-bar ToastSeq of the last
	// "Theme: …" toast, so applyTheme can tell whether it still shows.
	// See theme.go.
	pendingTheme  pendingThemeSave
	themeSaveGen  int
	themeToastSeq uint64

	// presence owns per-workspace presence/DND cache, the DND-tick
	// guard, and the custom-snooze numeric input buffer. See
	// internal/ui/presence.go.
	presence *presenceController
	// presenceSvc sets the user's status on Slack and sends typing
	// events. Nil until wired.
	presenceSvc core.PresenceService

	// typing owns both inbound typing-indicator state (other users
	// typing in channels) and outbound typing-send throttle. See
	// internal/ui/typing.go.
	typing    *typingTracker
	typingOut *typingBroadcaster

	// mouseWheelLines is the number of lines the viewport scrolls per
	// mouse-wheel notch. Plumbed from [appearance].mouse_wheel_lines.
	// Falls back to 3 when unset (matches the pre-config behavior).
	mouseWheelLines int

	// selfSend tracks slk-originated message sends so WS echoes can
	// be suppressed (preventing the visible flicker between Slack's
	// normalised echo text and the optimistic instant-display text).
	// See internal/ui/selfsend.go. Used for both channel-level
	// in-flight suppression (before chat.postMessage's response
	// returns) and TS-level exact-match suppression (after).
	selfSend *selfSendDedup

	// nowTimestampFormatter renders "now" using the same format used
	// for message timestamps elsewhere (configured via
	// cfg.Appearance.TimestampFormat in main.go). Used by the optimistic
	// instant-display path to populate the Timestamp field of a
	// placeholder MessageItem so it renders identically to messages
	// that arrived via the normal HTTP-response / WS-echo paths.
	// Falls back to time.Now().Format("3:04 PM") when unset.
	nowTimestampFormatter func() string

	// bootstrap owns the multi-workspace startup overlay (loading flag,
	// per-workspace status entries, initial-active claim guard, and the
	// overlay's render). See internal/ui/bootstrap.go.
	bootstrap *workspaceBootstrap

	// spinnerFrame is the global tick counter for the loading spinner
	// glyph. Shared by the bootstrap overlay and the messages pane's
	// in-channel load spinner; advanced by SpinnerTickMsg.
	spinnerFrame int

	// drag owns the mouse-drag selection FSM (set by MouseClickMsg,
	// advanced by MouseMotionMsg, drained by MouseReleaseMsg). See
	// internal/ui/drag.go.
	drag *dragState

	// imageFetcher is the inline-image fetcher shared with the messages
	// pane; the App uses it to load the larger thumb when the user
	// opens the full-screen preview overlay. Wired via SetImageFetcher
	// from main.go, after Detect / cache construction.
	imageFetcher core.ImageFetcher

	// imgProtocol is the active terminal image protocol detected at
	// startup. Used to render the full-screen preview overlay.
	imgProtocol imgpkg.Protocol

	// preview owns the full-screen image preview overlay state
	// (overlay + the channel/ts/attIdx triple that lets h/l/arrow
	// cycling locate sibling attachments). See internal/ui/imagepreview.go.
	preview *imagePreviewController

	// sixelFrames is the shared frame store correlating every sixel
	// App.View with the Bubble Tea frame that actually flushes. The App
	// publishes immutable placement snapshots here; FrameOutput (wired
	// in main) takes the exact flushed frame and paints it after the
	// text diff. nil until SetSixelFrameStore runs.
	sixelFrames *imgpkg.SixelFrameStore

	// forceSixelRepaint marks the next published frame for a full
	// erase/repaint. Set on a real terminal resize (width or height
	// actually changed), consumed by finalizeSixelView after the next
	// publication.
	forceSixelRepaint bool

	// sixelInitialClearScheduled is set when the first active channel
	// load schedules one delayed full redraw. The first layout can move
	// avatars under already painted sixel pixels, leaving black blocks
	// until something forces a repaint.
	sixelInitialClearScheduled bool

	// kittyFrame memoizes the last frame resolved for kitty emulated
	// placement (kitty_emulated.go).
	kittyFrame kittyFrameMemo

	// graphemeWidth records that the terminal reported unicode core
	// mode (2027), so bubbletea lays frames out with grapheme widths.
	// Set by reduceTerminalModes; read when resolving kitty frames.
	graphemeWidth bool

	// Compositor memo (Stage A perf). bubbletea v2 calls View() after
	// EVERY message -- every keystroke, key-repeat, mouse-motion, and
	// tick -- synchronously in the event loop (tea.go render-on-update).
	// The 60fps cap only throttles the terminal flush, not View(). So
	// the final JoinHorizontal/JoinVertical compositing (~3.6ms on a
	// large screen) otherwise re-runs even when every cached panel is
	// byte-identical to the previous frame (the dominant cost during a
	// >100Hz mouse-motion drag-select, where selection extension is
	// already coalesced to 60Hz but View() still fires per raw event).
	//
	// When no overlay/preview is active and the panel strings + status
	// row match the last frame, View() reuses lastScreen and skips the
	// re-join entirely. lastPanels holds references to the (immutable,
	// mostly cache-shared) per-panel strings from the previous frame;
	// equality against the freshly-rendered panels is O(1) per panel on
	// a cache hit because the strings share a backing array.
	lastScreen      string
	lastPanels      []string
	lastStatus      string
	lastScreenW     int
	lastScreenH     int
	lastScreenValid bool

	// Held-key scroll coalescing (Stage C perf). bubbletea v2 runs
	// View() after every message, and each j/k selection move bumps the
	// messages/thread pane Version -> the Stage A compositor memo misses
	// -> a full (~17-40ms at ultrawide sizes) render. A fast key-repeat
	// then queues keypresses faster than they render, so a held key
	// builds a backlog that keeps scrolling after release.
	//
	// Coalescing applies the FIRST move in a burst immediately (instant
	// single-tap feedback) and accumulates subsequent moves into
	// scrollPending without bumping any Version -- so those frames are
	// cheap Stage A memo hits and the input queue drains. A single
	// scrollFlushMsg tick applies the accumulated batch. scrollPanel
	// records which pane the pending moves target (focus cannot change
	// mid-burst without a non-Up/Down key, which force-flushes first).
	scrollPending        int
	scrollPanel          Panel
	scrollFlushScheduled bool

	// Whether the app layout should be compact
	compact bool
}

// pendingChannelMarkState is App.pendingChannelMark's slot: the newest
// channel read-cursor advance staged but not yet issued. A zero ts
// means "nothing staged".
type pendingChannelMarkState struct {
	channelID string
	ts        string
}

// pendingThreadMarkState is App.pendingThreadMark's slot: the newest
// thread read-cursor advance staged but not yet issued. A zero ts
// means "nothing staged".
type pendingThreadMarkState struct {
	channelID string
	threadTS  string
	ts        string
	// Latest unseen reply while blurred, separate from the cursor a mark
	// will advance (which can also include focused arrivals or own sends).
	unreadTS string
}

// selfMarkLimit caps the number of DISTINCT keys ONE selfMarkDedup
// holds (App keeps two: one for channel marks, one for thread marks).
// slk issues at most one mark per channel or thread entry and one per
// markFlushDebounce, and each echo consumes its entry within a round
// trip, so a live set is normally one or two. The cap only exists so a
// session whose echoes never arrive — a WebSocket that dropped and
// reconnected past them, say — cannot grow a set for the life of the
// process. Oldest entries are evicted first.
const selfMarkLimit = 64

// selfMarkKey identifies one read mark slk issued. threadTS is empty
// for a channel mark (conversations.mark) and set for a thread mark
// (subscriptions.thread.mark); ts is the cursor the mark carried, which
// is what the matching echo reports back.
type selfMarkKey struct {
	channelID string
	threadTS  string
	ts        string
}

// selfMarkDedup records the read marks slk issued itself so the echo
// helpers can tell slk's own channel_marked / thread_marked echo from
// one raised by another Slack client.
//
// Slack broadcasts both events to every connected client including the
// issuer, so each mark slk sends comes back a round trip later as a
// ChannelMarkedRemoteMsg or ThreadMarkedRemoteMsg carrying the ts slk
// just set. Applying that echo would drag the on-screen "── new ──"
// divider to the newest message — deleting the user's place moments
// after they looked at it. A mark from another client carries no such
// record and still moves the divider, which is correct: it means the
// user really did read the channel or thread elsewhere.
//
// Entries are counted, not merely present, and one echo consumes one
// count: N issued marks at the same key suppress N echoes, and the next
// one is treated as foreign.
//
// Recording races the echo in one direction only: an echo that arrives
// BEFORE its record is applied, not suppressed. Four of the five
// recording sites record before the mark is issued and so cannot lose
// that race: reduceChannelSelected's tier-1 entry mark, both legs of
// flushPendingMarks, and reduceThreads' ThreadRepliesLoadedMsg
// mark-on-open. What makes them safe is that each writes its record
// before the tea.Cmd carrying the mark is handed to Bubble Tea — not a
// shared service shape, because the two families differ. The thread
// sites call ThreadService.Mark, which only BUILDS a tea.Cmd. The
// channel sites call ChannelService.MarkRead, which returns a tea.Msg
// and issues the mark itself; they wrap that call in a closure, and
// the closure has not run yet. Either way nothing has reached Slack
// when the record lands.
//
// The one exposed site is MessagesLoadedMsg.MarkedTS: ChannelService's
// fetcher issues that mark itself on a cmd goroutine and reports the ts
// back afterwards, so its record cannot be written until the HTTP
// response has already returned — and the WebSocket broadcast of the
// same mark is independent of that response. Losing the race there
// costs a divider move, not the correctness of the read state.
//
// No site records after a mark COMPLETES. Recording on completion (the
// ThreadMarkedLocalMsg arm, say) would expose every thread mark to the
// race, including the mark-on-open whose echo is exactly what this
// dedup exists to suppress. The cost of recording early instead is that
// a mark Slack rejects leaves a record with no echo to consume it — as
// does a mark issued in one workspace whose echo arrives after a switch
// to another, since OnChannelMarked returns before dispatching
// ChannelMarkedRemoteMsg when its workspace is not active. Both leak
// the same way and cost the same: the record is evicted by
// selfMarkLimit, and until then it can hold a landmark still, never
// move one wrongly.
//
// Not goroutine-safe. Every caller runs on the Bubble Tea Update
// goroutine.
type selfMarkDedup struct {
	// counts holds the number of issued-but-unechoed marks per key.
	// A key is deleted once its count reaches zero.
	counts map[selfMarkKey]int
	// order lists the distinct keys in counts by first-record time,
	// oldest first. It is the eviction queue for selfMarkLimit.
	order []selfMarkKey
}

// record notes that slk has issued the mark k. A key missing the
// channel or the cursor identifies nothing and is dropped: callers
// record unconditionally from paths that may not have issued a mark at
// all (see MessagesLoadedMsg.MarkedTS).
func (d *selfMarkDedup) record(k selfMarkKey) {
	if k.channelID == "" || k.ts == "" {
		return
	}
	if d.counts == nil {
		d.counts = make(map[selfMarkKey]int)
	}
	if _, known := d.counts[k]; !known {
		d.order = append(d.order, k)
	}
	d.counts[k]++
	for len(d.order) > selfMarkLimit {
		delete(d.counts, d.order[0])
		d.order = d.order[1:]
	}
}

// consume reports whether k matches a mark slk issued and has not yet
// seen echoed, decrementing that mark's count if so.
func (d *selfMarkDedup) consume(k selfMarkKey) bool {
	n, ok := d.counts[k]
	if !ok {
		return false
	}
	if n > 1 {
		d.counts[k] = n - 1
		return true
	}
	delete(d.counts, k)
	for i, e := range d.order {
		if e == k {
			d.order = append(d.order[:i], d.order[i+1:]...)
			break
		}
	}
	return true
}

// len returns the number of distinct keys held; used to pin the bound.
func (d *selfMarkDedup) len() int { return len(d.counts) }

func NewApp() *App {
	// The window tree starts as a single window with no channel; the
	// first ChannelSelectedMsg apply records the channel on it.
	wins, rootWin := wintree.New(wintree.Channel{})
	memberships := &compose.MembershipStore{}
	app := &App{
		workspaceRail:         workspace.New(nil, 0),
		sidebar:               sidebar.New(nil),
		compose:               compose.NewWithMembership("", memberships),
		memberships:           memberships,
		statusbar:             statusbar.New(),
		channelFinder:         channelfinder.New(),
		searchResults:         searchresults.New(),
		newMessagePicker:      newmessagepicker.New(),
		workspaceFinder:       workspacefinder.New(),
		themeSwitcher:         themeswitcher.New(),
		presenceMenu:          presencemenu.New(),
		help:                  help.New(),
		threadPanel:           thread.New(),
		threadCompose:         compose.NewWithMembership("thread", memberships),
		threadsView:           threadsview.New(nil, ""),
		draftsView:            draftsview.New(),
		activityView:          activityview.New(nil, ""),
		appHome:               apphome.New(),
		appView:               appview.New(),
		linkPicker:            linkpicker.New(),
		reactionPicker:        reactionpicker.New(),
		reactionsView:         reactionsview.New(),
		confirmPrompt:         confirmprompt.New(),
		mode:                  ModeNormal,
		focusedPanel:          PanelSidebar,
		wins:                  wins,
		focusedWin:            rootWin,
		sidebarVisible:        true,
		view:                  ViewChannels,
		keys:                  DefaultKeyMap(),
		selfSend:              newSelfSendDedup(),
		bootstrap:             newWorkspaceBootstrap(),
		windowTitle:           "slk",
		threadsDirtyDebounce:  defaultThreadsDirtyDebounce,
		terminalFocused:       true,
		inTmux:                os.Getenv("TMUX") != "",
		markFlushDebounce:     defaultMarkFlushDebounce,
		channelSearchDebounce: channelSearchDebounceDelay,
		fetchingOlder:         map[string]bool{},
		mouseWheelLines:       3,
		clickOpensThread:      true,
		hideDeactivatedUsers:  true, // config.Default()'s value
		userNames:             map[string]string{},
		externalUsers:         map[string]bool{},
		presence:              newPresenceController(),
		renderCache:           newPanelRenderCache(),
		drag:                  newDragState(),
		preview:               newImagePreviewController(),
		layout:                newPanelLayout(),
		reactions:             noopReactionService,
		interactions:          noopInteractionService,
		commandSvc:            noopCommandService,
		appHomeSvc:            noopAppHomeService,
		appViewSvc:            noopAppViewService,
		threads:               noopThreadService,
		activity:              noopActivityService,
		messageSvc:            noopMessageService,
		channels:              noopChannelService,
		searchSvc:             noopSearchService,
		lastChannelByTeam:     map[string]string{},
		workspaceDomains:      map[string]string{},
		permalinkDomains:      map[string][]string{},
		workspaceEnterprise:   map[string]string{},
		workspaceGridMember:   map[string]bool{},
		desktop:               noopDesktopService,
		editor:                noopEditorService,
		navHistory:            newNavHistoryStore(),
		marks:                 newMarksStore(),
		marksOverlay:          marks.New(),
		draftList:             itemlist.New("Drafts", "No drafts", ""),
		todos:                 newTodoDialog(),
		drafts:                newDraftSync(),
		suppression:           noopSuppressionService,
		suppressList:          suppresslist.New(),
		showJumpOverlay:       true,
		clipboardWrite:        defaultClipboardWriter,
		userProfile:           userprofile.New(),
		profileSvc:            noopProfileService,
		now:                   time.Now,
	}
	// Root model deliberately bypasses newWindowModel: the config
	// retention fields (avatarFn, userNames, emojiCtx, ...) are still
	// empty at construction — main.go's Set* forwarders run later and
	// reach the root model through the messagepane pointer directly.
	rootModel := messages.New(nil, "")
	app.winModels = map[wintree.LeafID]*messages.Model{rootWin: rootModel}
	app.messagepane = app.winModels[rootWin]
	app.installChannelHide(rootModel)
	app.installThreadHide()
	app.editing = newEditController()
	// typing tracker is referenced by typingOut so it must exist first;
	// construct outside the literal because struct literals can't
	// reference sibling fields.
	app.typing = newTypingTracker()
	app.typingOut = newTypingBroadcaster(app.typing)
	app.browserOpener = app.openURLCmd
	// Seed the picker with built-in emojis so the autocomplete works even
	// before the first workspace finishes loading customs.
	app.compose.SetEmojiEntries(emoji.BuildEntries(nil))
	app.threadCompose.SetEmojiEntries(emoji.BuildEntries(nil))
	app.wireSlashCompletion()
	// Seed the channel finder with the Threads and Drafts view shortcuts
	// so users can jump to either from the same overlay they use to
	// switch channels (ctrl+t / ctrl+p). Order matches the sidebar.
	// Selecting a row dispatches its view message in handleChannelFinderMode.
	app.channelFinder.SetSyntheticItems([]core.ChannelFinderItem{
		{
			ID:     channelfinder.ThreadsViewID,
			Name:   "Threads",
			Type:   "threads",
			Joined: true,
		},
		{
			ID:     channelfinder.DraftsViewID,
			Name:   "Drafts",
			Type:   "drafts",
			Joined: true,
		},
	})
	// Seed the statusbar hint with the configured help key label so it
	// stays accurate if the binding is ever changed.
	app.statusbar.SetHelpHint(app.defaultHelpHint())
	return app
}

// defaultHelpHint is the resting statusbar hint ("? for keybindings").
// Seeded at construction and restored when a transient hint (e.g. the
// ctrl+w chord prefix) ends — clearing to "" would erase it for good.
func (a *App) defaultHelpHint() string {
	if helpKey := a.keys.Help.Help().Key; helpKey != "" {
		return helpKey + " for keybindings"
	}
	return ""
}

// declareGraphemeWidths asks bubbletea's renderer to measure cells with
// grapheme widths.
//
// Every frame slk draws is composed with lipgloss v2, which measures and
// pads with grapheme widths (ansi.GraphemeWidth). The renderer starts on
// wcwidth and switches only when the terminal answers the DECRPM 2027
// query; on a terminal that does not answer, a character whose two
// widths differ (the status emoji U+1F5D3 U+FE0F is 1 by wcwidth and 2
// by grapheme width) leaves the renderer's cell model one column
// narrower than the row it is diffing. A partial row update then starts
// a column early, which is visible as the right-hand pane overlapping
// the border on exactly the rows holding that emoji. The mode report is
// the renderer's own switch: sending it is the way to declare the width
// method the frames were actually built with.
func declareGraphemeWidths() tea.Msg {
	return tea.ModeReportMsg{Mode: ansi.ModeUnicodeCore, Value: ansi.ModeSet}
}

func (a *App) Init() tea.Cmd {
	cmds := []tea.Cmd{declareGraphemeWidths}
	if a.bootstrap.IsLoading() {
		cmds = append(cmds,
			tea.Tick(100*time.Millisecond, func(time.Time) tea.Msg {
				return SpinnerTickMsg{}
			}),
			tea.Tick(15*time.Second, func(time.Time) tea.Msg {
				return LoadingTimeoutMsg{}
			}),
		)
	}
	return tea.Batch(cmds...)
}

// Update is the bubbletea entry point: the reducer chain in update,
// then one piece of bookkeeping that must see the result of every
// message — which content pane last had focus (see threadInFront).
// Recorded here once rather than at the ~30 sites that set
// focusedPanel.
func (a *App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	m, cmd := a.update(msg)
	if a.focusedPanel == PanelMessages || a.focusedPanel == PanelThread {
		a.stackFront = a.focusedPanel
	}
	return m, cmd
}

// threadInFront reports whether the thread is the pane drawn when the
// layout is too narrow for both (panelLayout.Compute). Focus decides;
// with focus elsewhere (the sidebar), the content pane that last had
// focus stays in front.
func (a *App) threadInFront() bool {
	if !a.threadVisible {
		return false
	}
	switch a.focusedPanel {
	case PanelThread:
		return true
	case PanelMessages:
		return false
	}
	return a.stackFront == PanelThread
}

// threadDrawnAlone reports whether the thread is the only content pane
// on screen this frame: threadVisible and the layout has stacked with
// the thread in front, leaving the messages pane undrawn (MsgWidth ==
// 0). Uses a scratch panelLayout (see windowBounds) so the query
// doesn't disturb a.layout's stored hit-test bands. Handlers that must
// route a keypress to whichever content pane the user can actually see
// — even while focus is elsewhere, such as the sidebar — consult this
// instead of threadVisible alone.
func (a *App) threadDrawnAlone() bool {
	if !a.threadVisible {
		return false
	}
	var scratch panelLayout
	frame := scratch.Compute(a.width, a.height, a.railWidth(), a.sidebar.Width(), a.threadWidth,
		a.sidebarVisible, a.threadVisible, a.threadInFront(), a.compact)
	return frame.MsgWidth == 0
}

// threadBesideMessages reports whether an open thread is drawn next to
// the messages pane, so focus can stay on the list and the thread still
// shows: not full screen, and wide enough not to stack.
func (a *App) threadBesideMessages() bool {
	if a.fullscreen {
		return false
	}
	var scratch panelLayout
	frame := scratch.Compute(a.width, a.height, a.railWidth(), a.sidebar.Width(), a.threadWidth,
		a.sidebarVisible, true, false, a.compact)
	return frame.MsgWidth > 0 && frame.ThreadWidth > 0
}

// fullscreenPanel is the pane drawn while a.fullscreen is set: the
// focused one. With focus on neither content pane, the one that would
// be in front when stacked (threadInFront).
func (a *App) fullscreenPanel() Panel {
	switch {
	case a.focusedPanel == PanelSidebar && a.sidebarVisible:
		return PanelSidebar
	case a.threadInFront():
		return PanelThread
	}
	return PanelMessages
}

// railWidth is the workspace rail's width for layout: zero when exactly
// one workspace is configured, since a single tile conveys nothing and
// only costs columns (#216), or when the user hid it (#89). Before
// SetWorkspaces runs (no items yet) the rail keeps its width, so
// multi-workspace setups don't see it pop in once their workspaces load.
func (a *App) railWidth() int {
	if a.railHidden || len(a.workspaceItems) == 1 {
		return 0
	}
	return a.workspaceRail.Width()
}

// computeFrame resolves this frame's layout from the App's state and
// stores the hit-test bands. The one place View's layout inputs are
// assembled; tests call it instead of repeating Compute's arguments.
func (a *App) computeFrame() panelLayoutFrame {
	return a.frameInto(a.layout)
}

// frameInto resolves this frame's layout into l: a.layout for View, a
// scratch layout for queries that must not disturb the stored bands.
func (a *App) frameInto(l *panelLayout) panelLayoutFrame {
	if a.fullscreen {
		return l.ComputeFullscreen(a.width, a.height, a.fullscreenPanel(), a.compact)
	}
	return l.Compute(a.width, a.height, a.railWidth(), a.sidebar.Width(), a.threadWidth,
		a.sidebarVisible, a.threadVisible, a.threadInFront(), a.compact)
}

// contentPanesDrawn reports whether this frame draws the channel pane
// and the open thread. Full screen and the stacked layout can leave
// either one open but off screen; a message arriving there is unseen,
// so it must not be marked read (reduceNewMessage).
func (a *App) contentPanesDrawn() (channel, thread bool) {
	var scratch panelLayout
	f := a.frameInto(&scratch)
	// An app's Home tab fills the messages region: messages arriving in
	// the conversation behind it are not on screen, so they must stay
	// unread exactly as if the pane were hidden by a stacked layout.
	channelDrawn := f.MsgWidth > 0 && a.view != ViewAppHome
	return channelDrawn, a.threadVisible && f.ThreadWidth > 0
}

func (a *App) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd

	// Phase 4 reducer chain (extension point — see internal/ui/reducers.go).
	// Each reducer owns a cohesive family of message types and either
	// claims the message (returning its cmd, true) or passes (nil,
	// false). The first claimant short-circuits the rest of Update;
	// unclaimed messages fall through to the residual switch below.
	// Reducers are added to this chain one family at a time as the
	// switch shrinks. Order doesn't matter semantically — message
	// types are disjoint across reducers — but stable order keeps
	// the trace predictable.
	if cmd, handled := dispatchReducers(a, msg,
		a.presence,
		a.preview,
		reducePaneResize,
		a.drag,
		a.typing,
		a.bootstrap,
		reduceReactions,
		reduceDelivery,
		reduceThreads,
		reduceActivity,
		reduceRecentStatuses,
		reduceAppHome,
		reduceAppView,
		reduceFocus,
		reduceSend,
		reduceRemovePreview,
		reduceOpenInBrowser,
		reduceLoadImages,
		reduceSuppress,
		reduceActionPrompt,
		reduceSlashCommand,
		reduceDrafts,
		reduceTodos,
		reduceChannels,
		reduceLinks,
		reduceFiles,
		reduceSearch,
		reduceWorkspace,
		reduceTheme,
		reduceSpell,
		reduceNewMessagePicker,
		reduceUserProfile,
		reduceChannelInfo,
		reduceIO,
		reduceMouse,
		reduceTerminalModes,
	); handled {
		if cmd != nil {
			cmds = append(cmds, cmd)
		}
		return a, tea.Batch(cmds...)
	}

	// While the full-screen image preview overlay is open, route close
	// and cycle keys directly:
	//   - Esc/q: dismiss
	//   - Enter: dismiss + launch OS image viewer
	//   - h or left arrow: previous sibling image (wraps)
	//   - l or right arrow: next sibling image (wraps)
	// All other keys are swallowed so navigation in the messages pane
	// doesn't leak through. Resize / mouse / async messages still flow
	// normally so the rest of the UI keeps ticking — including the
	// previewLoadedMsg arm that swaps the cycled image into place.
	if a.preview.Active() {
		if km, ok := msg.(tea.KeyMsg); ok {
			switch km.String() {
			case "esc", "q":
				a.preview.Close()
				return a, nil
			case "enter":
				path := a.preview.Overlay().Path()
				a.preview.Close()
				return a, a.openInSystemViewerCmd(path)
			case "h", "left":
				if a.preview.Overlay().SiblingCount() > 1 {
					return a, a.cycleImagePreviewCmd(a.preview.Channel(), a.preview.TS(), a.preview.AttIdx(), -1)
				}
				return a, nil
			case "l", "right":
				if a.preview.Overlay().SiblingCount() > 1 {
					return a, a.cycleImagePreviewCmd(a.preview.Channel(), a.preview.TS(), a.preview.AttIdx(), +1)
				}
				return a, nil
			}
			return a, nil
		}
	}

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		// Only a real size change forces a sixel repaint; a duplicate
		// size message (same dimensions) must not erase and repaint
		// every image pointlessly.
		changed := a.width != msg.Width || a.height != msg.Height
		a.width = msg.Width
		a.height = msg.Height
		if changed {
			a.forceSixelRepaint = true
		}
		a.confirmPrompt.SetWidth(msg.Width)
		a.confirmPrompt.SetHeight(msg.Height)
		return a, nil

	case scrollFlushMsg:
		if cmd := a.applyScrollFlush(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		return a, tea.Batch(cmds...)

	case tea.KeyMsg:
		cmd := a.handleKey(msg)
		if cmd != nil {
			cmds = append(cmds, cmd)
		}

		// All non-WindowSize, non-Key message types are owned by Phase 4
		// reducers; see the dispatch chain at the top of Update and the
		// per-family reducer_*.go files / controller Handle methods.
	}

	return a, tea.Batch(cmds...)
}

func (a *App) handleKey(msg tea.KeyMsg) tea.Cmd {
	// Ctrl+C is intercepted globally and routed through the same
	// confirm prompt as lowercase `q`, so an accidental Ctrl+C while
	// reading doesn't yank the whole app out from under the user.
	// Insert mode owns Ctrl+C instead: it clears the active composer
	// like Ctrl+U rather than opening the quit prompt. `Q` (capital)
	// remains the no-prompt force-quit, and an already-open quit prompt
	// isn't reopened (Enter confirms, Esc cancels via the existing
	// confirm-mode handler).
	if key.Matches(msg, a.keys.Quit) && a.mode != ModeInsert {
		if a.mode != ModeConfirm {
			a.openQuitConfirm()
		}
		return nil
	}

	if a.bootstrap.IsLoading() {
		return nil
	}

	// Held-key scroll coalescing guard: any key other than j/k (Up/Down)
	// must act on the up-to-date selection, so drain accumulated scroll
	// moves before dispatching it. Up/Down themselves feed the coalescer
	// (see coalesceContentScroll) and must not flush.
	var pre tea.Cmd
	if a.scrollPending != 0 && !key.Matches(msg, a.keys.Down) && !key.Matches(msg, a.keys.Up) {
		pre = a.flushScrollCoalesce()
	}

	// Mode-specific handling. Dispatch table lives in
	// mode_handlers.go; unmapped modes fall back to Normal
	// (mirrors the pre-Phase-5 `default:` arm).
	cmd := dispatchModeKey(a, msg)
	if pre != nil {
		return tea.Batch(pre, cmd)
	}
	return cmd
}

// navigateBack walks the per-workspace history stack one step
// backward, skipping any channel IDs that no longer resolve via
// channelLookup (and dropping them from the stack). Returns a tea.Cmd
// that synthesizes a ChannelSelectedMsg{FromHistory: true} for the
// new target, or nil if there's no valid earlier entry.
func (a *App) navigateBack() tea.Cmd {
	return a.walkNavCmd(-1)
}

// navigateForward is the symmetric opposite of navigateBack.
func (a *App) navigateForward() tea.Cmd {
	return a.walkNavCmd(+1)
}

// walkNavCmd is the shared wrapper for a history walk. A walk is also
// a departure, so the position being left is folded into the current
// entry first (UpdateCurrent) — this cannot wait for the
// ChannelSelectedMsg arm, because Walk moves the cursor to the
// destination before the message is reduced, and UpdateCurrent's
// channel guard would then no-op against the destination entry. The
// walked Location then goes through the shared applyLocation applier
// with FromHistory: true, so the walk does not grow the stack. step
// must be -1 or +1.
func (a *App) walkNavCmd(step int) tea.Cmd {
	if a.compose.Uploading() || a.threadCompose.Uploading() {
		// Refused before Walk moves the cursor, so a refused walk
		// does not skip an entry.
		return toastWithClear(a, "Upload in progress", 2*time.Second)
	}
	a.navHistory.UpdateCurrent(a.activeTeamID, a.currentPosition())

	loc, ok := a.navHistory.Walk(a.activeTeamID, step, a.channels.Lookup)
	if !ok {
		return nil
	}
	cmd, ok := a.applyLocation(loc, true)
	if !ok {
		// The channel resolved during Walk but no longer does here (a
		// workspace refresh raced the walk): nothing further to do;
		// Walk already removed the entry.
		return nil
	}
	return cmd
}

// handleNormalMode moved to mode_normal.go (Phase 5k).

// handleInsertMode moved to mode_insert.go (Phase 5l).

// handleCommandMode moved to mode_command.go (Phase 5b).

// handleChannelFinderMode moved to mode_channel_finder.go (Phase 5h).

// handleWorkspaceFinderMode moved to mode_workspace_finder.go (Phase 5e).

// handleThemeSwitcherMode moved to mode_theme_switcher.go (Phase 5g).

// handleHelpMode moved to mode_help.go (Phase 5c).

// handlePresenceMenuMode moved to mode_presence_menu.go (Phase 5f).

// handlePresenceCustomSnoozeMode moved to mode_presence_snooze.go (Phase 5d).

// handleReactionPickerMode moved to mode_reaction_picker.go (Phase 5i).

// handleConfirmMode moved to mode_confirm.go (Phase 5j).

func (a *App) updateReactionOnMessage(channelID, messageTS, emojiName, userID string, remove bool) {
	// Pane writes fan out to every window viewing the channel
	// (per-window models deep-copy Reactions at clone/load time, so
	// per-model in-place updates can't cross-leak). The thread panel
	// is a singleton following the focused window; its write is
	// unconditional as before — UpdateReaction no-ops on a missing TS.
	for _, mm := range a.modelsForChannel(channelID) {
		mm.UpdateReaction(messageTS, emojiName, userID, remove)
	}
	a.threadPanel.UpdateReaction(messageTS, emojiName, userID, remove)
}

// handleReactionNav routes a key while reaction navigation is active on
// pane, whose messages belong to channelID.
func (a *App) handleReactionNav(p contentPane, channelID string, msg tea.KeyMsg) tea.Cmd {
	switch {
	case key.Matches(msg, a.keys.Left):
		p.ReactionNavLeft()
	case key.Matches(msg, a.keys.Right):
		p.ReactionNavRight()
	case key.Matches(msg, a.keys.Enter):
		emojiName, isPlus := p.SelectedReaction()
		if isPlus {
			return a.openReactionPicker(p, channelID)
		}
		return a.toggleReactionOnSelected(p, channelID, emojiName)
	case key.Matches(msg, a.keys.Reaction):
		return a.openReactionPicker(p, channelID)
	case key.Matches(msg, a.keys.Escape):
		p.ExitReactionNav()
	}
	return nil
}

// openReactionPicker opens the emoji picker for pane's selected message.
func (a *App) openReactionPicker(p contentPane, channelID string) tea.Cmd {
	msg, ok := p.SelectedMessage()
	if !ok {
		return nil
	}
	var existing []string
	for _, r := range msg.Reactions {
		if r.HasReacted {
			existing = append(existing, r.Emoji)
		}
	}
	p.ExitReactionNav()
	a.refreshEmojiFrecency()
	a.reactionPicker.Open(channelID, msg.TS, existing)
	a.SetMode(ModeReactionPicker)
	return nil
}

// openReactionsView opens the read-only reactions list for the selected
// message (main pane) or selected reply (thread pane). It is a no-op when
// nothing is selected or the target has no reactions.
func (a *App) openReactionsView() tea.Cmd {
	p, _, ok := a.focusedContentPane()
	if !ok {
		return nil
	}
	msg, ok := p.SelectedMessage()
	if !ok {
		return nil
	}
	reactions := msg.Reactions
	p.ExitReactionNav()
	if len(reactions) == 0 {
		return nil
	}
	a.reactionsView.Open(a.buildReactionGroups(reactions))
	a.SetMode(ModeReactionsView)
	return nil
}

// noProfileToast is the toast openUserProfile shows when it opens
// nothing.
const noProfileToast = "No profile for this message"

// noProfileLinkToast refuses a slack://user link that names no person.
const noProfileLinkToast = "This link names no person"

// openUserProfile shows the sidebar's selected row when the sidebar has
// focus (openSidebarInfo). Otherwise it opens the read-only "who is this
// person?" modal for the selected message's author (main pane) or
// selected reply's author (thread pane), like openReactionsView. It
// rejects no selection, an empty UserID, and a UserID starting with "B"
// (cmd/slk/history.go's bot-ID substitute for a message with no human
// author): it opens nothing, shows noProfileToast, and returns that
// toast's clear tick.
// On success it seeds the modal from the App's own cached identity,
// switches to ModeUserProfile, and returns a tea.Cmd that fetches the
// full profile under a 10s timeout.
func (a *App) openUserProfile() tea.Cmd {
	if a.focusedPanel == PanelSidebar {
		return a.openSidebarInfo()
	}
	_, _, _, userID, _, ok := a.selectedMessageContext()
	if ok {
		// A huddle announcement is stored under Slackbot; the person to
		// show is whoever started the huddle.
		if p, _, focused := a.focusedContentPane(); focused {
			if msg, sel := p.SelectedMessage(); sel {
				if starter := messages.HuddleStarter(msg); starter != "" && msg.Subtype == core.SubtypeHuddleThread {
					userID = starter
				}
			}
		}
	}
	if !ok {
		return toastWithClear(a, noProfileToast, 2*time.Second)
	}
	return a.openUserProfileFor(userID, noProfileToast)
}

// hasProfile reports whether userID names a person the profile dialog
// can show: not empty, and not a bot ID ("B…", cmd/slk/history.go's
// stand-in for a message with no human author).
func hasProfile(userID string) bool {
	return userID != "" && !strings.HasPrefix(userID, "B")
}

// openUserProfileFor opens the profile dialog for userID in the active
// workspace: the body of openUserProfile once it has a person, shared
// with a slack://user link. An empty id or a bot ID ("B…") opens
// nothing and toasts refusal.
func (a *App) openUserProfileFor(userID, refusal string) tea.Cmd {
	if !hasProfile(userID) {
		return toastWithClear(a, refusal, 2*time.Second)
	}
	teamID := a.activeTeamID
	a.userProfile.Open(userprofile.Seed{
		TeamID:      teamID,
		UserID:      userID,
		DisplayName: a.userNames[userID],
		IsExternal:  a.externalUsers[userID],
	})
	a.SetMode(ModeUserProfile)

	svc := a.profileSvc
	// Show the last fetch at once, then refresh behind it: a cached
	// profile can be minutes old, and the huddle a person is in is
	// worth more fresh than the dialog is worth skipping one request.
	if cached, ok := svc.Cached(teamID, userID); ok {
		a.userProfile.SetProfile(teamID, userID, cached)
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		profile, err := svc.Profile(ctx, teamID, userID)
		return UserProfileLoadedMsg{TeamID: teamID, UserID: userID, Profile: profile, Err: err}
	}
}

// buildReactionGroups resolves each reaction's user IDs to display names,
// marking the current user with a "(you)" suffix.
func (a *App) buildReactionGroups(reactions []messages.ReactionItem) []reactionsview.ReactionGroup {
	groups := make([]reactionsview.ReactionGroup, 0, len(reactions))
	for _, r := range reactions {
		users := make([]string, 0, len(r.UserIDs))
		for _, uid := range r.UserIDs {
			name := a.userNameFor(uid)
			if uid == a.currentUserID {
				name += " (you)"
			}
			users = append(users, name)
		}
		groups = append(groups, reactionsview.ReactionGroup{Emoji: r.Emoji, Users: users, Count: r.Count})
	}
	return groups
}

// toggleReactionOnSelected toggles the current user's emojiName reaction
// on pane's selected message.
func (a *App) toggleReactionOnSelected(p contentPane, channelID, emojiName string) tea.Cmd {
	msg, ok := p.SelectedMessage()
	if !ok {
		return nil
	}
	return a.toggleReactionOnMessageItem(channelID, msg, emojiName)
}

// toggleReactionOnMessageItem toggles the current user's reaction on
// an arbitrary message (not necessarily the selected one). Used by the
// click-on-pill path, which identifies the target message by its
// rendered hit rect rather than by selection, and by
// toggleReactionOnSelected: optimistic in-memory update + an async
// tea.Cmd that issues the Slack add/remove call.
func (a *App) toggleReactionOnMessageItem(channelIDStr string, msg messages.MessageItem, emojiName string) tea.Cmd {
	remove := false
	for _, r := range msg.Reactions {
		if r.Emoji == emojiName && r.HasReacted {
			remove = true
			break
		}
	}
	if !remove {
		a.recordEmojiUse(emojiName)
	}
	a.updateReactionOnMessage(channelIDStr, msg.TS, emojiName, a.currentUserID, remove)
	channelID := ids.ChannelID(channelIDStr)
	ts := ids.MessageTS(msg.TS)
	sent := ReactionSentMsg{ChannelID: channelIDStr, MessageTS: msg.TS, Emoji: emojiName, UserID: a.currentUserID, Remove: remove}
	reactions := a.reactions
	if remove {
		return func() tea.Msg {
			sent.Err = reactions.Remove(channelID, ts, emojiName)
			return sent
		}
	}
	return func() tea.Msg {
		sent.Err = reactions.Add(channelID, ts, emojiName)
		return sent
	}
}

// copyMessageOfSelected copies the text of the currently-selected message or
// thread reply to the system clipboard and emits a status-bar toast.
func (a *App) copyMessageOfSelected() tea.Cmd {
	if a.view == ViewActivity && a.focusedPanel == PanelMessages {
		if body, ok := a.activityView.SelectedBody(); ok {
			return a.copyMessageText(messages.MessageCopyText(messages.MessageItem{
				Text: body.Text, UserID: body.UserID,
			}))
		}
		return a.activityBodyNotLoadedCmd()
	}
	p, _, ok := a.focusedContentPane()
	if !ok {
		return nil
	}
	msg, ok := p.SelectedMessage()
	if !ok {
		return nil
	}
	return a.copyMessageText(messages.MessageCopyText(msg))
}

// activityBodyNotLoadedCmd answers y/o on an Activity card whose body has
// not been fetched yet. The card is selected but there is nothing to copy
// or open, so say so rather than doing nothing.
func (a *App) activityBodyNotLoadedCmd() tea.Cmd {
	if _, ok := a.activityView.SelectedItem(); ok {
		return func() tea.Msg { return ToastMsg{Text: "Message not loaded yet"} }
	}
	return nil
}

// copyMessageText writes text to the clipboard and reports the count;
// empty text is refused with a toast. Shared by the selected pane
// message and the selected Activity card.
func (a *App) copyMessageText(text string) tea.Cmd {
	if text == "" {
		return func() tea.Msg { return ToastMsg{Text: "Message has no text"} }
	}
	n := len([]rune(text))
	return tea.Batch(
		a.clipboardWrite(text),
		func() tea.Msg { return statusbar.CopiedMsg{N: n} },
	)
}

// copyPermalinkOfSelected resolves the currently-selected message or thread
// reply, calls the permalink fetcher, and returns a tea.Cmd that writes the
// URL to the clipboard and emits a status-bar toast.
func (a *App) copyPermalinkOfSelected() tea.Cmd {
	permalink, ok := a.selectedPermalink()
	if !ok {
		return nil
	}
	return func() tea.Msg {
		url, err := permalink()
		if err != nil {
			log.Printf("copy permalink: %v", err)
			return statusbar.PermalinkCopyFailedMsg{}
		}
		if url == "" {
			// No permalink wired (noop service) or Slack returned an
			// empty URL. Silent no-op rather than copying "" with a
			// false success toast.
			return nil
		}
		return tea.Batch(
			a.clipboardWrite(url),
			func() tea.Msg { return statusbar.PermalinkCopiedMsg{} },
		)()
	}
}

// selectedPermalink returns a function that fetches the permalink of the
// selected message or thread reply in the focused pane, for Y (copy) and
// B (open in the browser). It captures the selection now, so the result
// is the message the key was pressed on; the returned function blocks on
// the MessageService (5s timeout) and must run inside a tea.Cmd. ok is
// false when no pane is focused or nothing is selected.
func (a *App) selectedPermalink() (func() (string, error), bool) {
	p, channelID, ok := a.focusedContentPane()
	if !ok {
		return nil, false
	}
	msg, ok := p.SelectedMessage()
	if !ok {
		return nil, false
	}
	if channelID == "" || msg.TS == "" {
		return nil, false
	}
	messageSvc := a.messageSvc
	cID := ids.ChannelID(channelID)
	mTS := ids.MessageTS(msg.TS)
	tTS := a.selectedThreadTS()
	return func() (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return messageSvc.Permalink(ctx, cID, mTS, tTS)
	}, true
}

// openLinksOfSelected implements the `o` keybinding: collect the
// links in the selected message (messages pane or thread panel).
// 0 links -> toast; 1 link -> dispatch OpenLinkMsg directly; 2+ ->
// open the link picker modal. All opens converge on OpenLinkMsg,
// the single routing point in reducer_links.go.
func (a *App) openLinksOfSelected() tea.Cmd {
	if a.view == ViewActivity && a.focusedPanel == PanelMessages {
		if body, ok := a.activityView.SelectedBody(); ok {
			return a.openLinkList(messages.ExtractLinks(body.Text))
		}
		return a.activityBodyNotLoadedCmd()
	}
	p, _, ok := a.focusedContentPane()
	if !ok {
		return nil
	}
	msg, ok := p.SelectedMessage()
	if !ok {
		return nil
	}
	return a.openLinkList(messages.MessageLinks(msg))
}

// openLinkList shows the picked links: 0 -> toast, 1 -> open directly,
// 2+ -> the link picker. All opens converge on OpenLinkMsg.
func (a *App) openLinkList(links []messages.Link) tea.Cmd {
	switch len(links) {
	case 0:
		return func() tea.Msg { return ToastMsg{Text: "No links in message"} }
	case 1:
		url := links[0].URL
		return func() tea.Msg { return OpenLinkMsg{URL: url} }
	default:
		items := make([]linkpicker.Item, len(links))
		for i, l := range links {
			items[i] = linkpicker.Item{URL: l.URL, Label: a.internalLinkLabel(l.URL, l.Label), InApp: a.linkOpensInApp(l.URL)}
		}
		a.pickerKind = "links"
		a.openLinkPicker("Open link", items)
		a.SetMode(ModeLinkPicker)
		return nil
	}
}

// downloadFilesOfSelected implements the `d` keybinding: collect the
// downloadable (non-image) file attachments of the selected message
// (messages pane or thread panel). 0 files -> toast; 1 file ->
// dispatch DownloadFileMsg directly; 2+ -> open the picker modal in
// "files" mode. Mirrors openLinksOfSelected. Images are excluded: they
// already have the preview flow (O/v).
func (a *App) downloadFilesOfSelected() tea.Cmd {
	p, _, ok := a.focusedContentPane()
	if !ok {
		return nil
	}
	msg, ok := p.SelectedMessage()
	if !ok {
		return nil
	}
	atts := msg.Attachments
	files := make([]messages.Attachment, 0, len(atts))
	for _, att := range atts {
		if att.Kind == "file" && att.DownloadURL != "" {
			files = append(files, att)
		}
	}
	switch len(files) {
	case 0:
		return func() tea.Msg { return ToastMsg{Text: "No files in message"} }
	case 1:
		att := files[0]
		return func() tea.Msg { return DownloadFileMsg{Attachment: att} }
	default:
		items := make([]linkpicker.Item, len(files))
		for i, f := range files {
			var detail string
			if f.Size > 0 {
				detail = humanSize(f.Size)
			}
			items[i] = linkpicker.Item{Label: f.Name, Detail: detail}
		}
		a.pickerKind = "files"
		a.pickerFiles = files
		a.openLinkPicker("Download file", items)
		a.SetMode(ModeLinkPicker)
		return nil
	}
}

// linkOpensInApp reports whether routeLink would navigate this URL
// inside slk (used for the picker's "[slk]" badge). Mirrors the
// guards at the top of routeLink.
func (a *App) linkOpensInApp(rawURL string) bool {
	// slk's own slack:// links are handled in-app (or refused with a
	// toast); the picker must not label them as external. Recognize the
	// scheme by prefix, like openInternalLink: a malformed slack: string
	// must not be badged as an external link either.
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(rawURL)), "slack:") {
		return true
	}
	pl, ok := slackurl.Parse(rawURL)
	if !ok || !a.permalinkBelongsToActiveWorkspace(pl) {
		return false
	}
	if _, _, found := a.channels.Lookup(pl.ChannelID); found {
		return true
	}
	// routeLink joins an unknown public channel the link names, so the
	// picker must badge it in-app too. An unknown DM is not this path's
	// business; it opens in the browser.
	id := string(pl.ChannelID)
	return id != "" && id[0] == 'C'
}

func (a *App) saveThreadToFile() tea.Cmd {
	if a.focusedPanel != PanelThread {
		return func() tea.Msg { return ToastMsg{Text: "Open a thread first"} }
	}
	if a.threadPanel.IsEmpty() {
		return nil
	}
	parent := a.threadPanel.ParentMsg()
	replies := a.threadPanel.Replies()
	// Cloned: the export runs in the Cmd goroutine below, and the
	// thread panel's userNames is written on the UI goroutine by
	// PatchUserName. Handing the live map across is the
	// concurrent-map race the 2026-10-02 crash fix removed from
	// cmd/slk; channelNames is cloned for the same reason.
	userNames := maps.Clone(a.threadPanel.UserNames())
	channelNames := maps.Clone(a.threadPanel.ChannelNames())

	channelName := "thread"
	if channelNames != nil {
		if name, ok := channelNames[a.threadPanel.ChannelID()]; ok {
			channelName = name
		}
	}

	desktop := a.desktop
	return func() tea.Msg {
		path, err := desktop.SaveThread(parent, replies, userNames, channelNames, channelName)
		if err != nil {
			return statusbar.ThreadSaveFailedMsg{Reason: err.Error()}
		}
		return statusbar.ThreadSavedMsg{Path: path}
	}
}

// scrollFlushInterval is the coalescing window for held j/k selection
// moves. 16ms (~60Hz) is short enough that batched moves still feel
// continuous, long enough to collapse a fast key-repeat burst into one
// render per tick. See the scrollPending field doc on App.
const scrollFlushInterval = 16 * time.Millisecond

// scrollFlushMsg drains accumulated held-key scroll moves. Scheduled by
// coalesceContentScroll (at most one in flight via scrollFlushScheduled).
type scrollFlushMsg struct{}

func scrollFlushTickCmd() tea.Cmd {
	return tea.Tick(scrollFlushInterval, func(time.Time) tea.Msg {
		return scrollFlushMsg{}
	})
}

func (a *App) handleDown() tea.Cmd {
	switch a.focusedPanel {
	case PanelWorkspace:
		a.workspaceRail.MoveCursor(+1)
	case PanelSidebar:
		a.sidebar.MoveDown()
	case PanelMessages:
		if a.view == ViewThreads {
			a.threadsView.MoveDown()
			// j: held-key burst — debounce the network fetch so we
			// don't fire one conversations.replies call per row.
			return a.openSelectedThreadCmd(true)
		}
		if a.view == ViewDrafts {
			a.draftsView.MoveDown()
			return nil
		}
		if a.view == ViewActivity {
			a.activityView.MoveDown()
			return nil
		}
		if a.view == ViewAppHome {
			a.appHome.ScrollDown(1)
			return nil
		}
		return a.coalesceContentScroll(+1)
	case PanelThread:
		return a.coalesceContentScroll(+1)
	}
	return nil
}

func (a *App) handleUp() tea.Cmd {
	switch a.focusedPanel {
	case PanelWorkspace:
		a.workspaceRail.MoveCursor(-1)
	case PanelSidebar:
		a.sidebar.MoveUp()
	case PanelMessages:
		if a.view == ViewThreads {
			a.threadsView.MoveUp()
			// k: same debounce as j — see handleDown.
			return a.openSelectedThreadCmd(true)
		}
		if a.view == ViewDrafts {
			a.draftsView.MoveUp()
			return nil
		}
		if a.view == ViewActivity {
			a.activityView.MoveUp()
			return nil
		}
		if a.view == ViewAppHome {
			a.appHome.ScrollUp(1)
			return nil
		}
		return a.coalesceContentScroll(-1)
	case PanelThread:
		return a.coalesceContentScroll(-1)
	}
	return nil
}

// coalesceContentScroll batches a j/k selection move (delta +1 = down,
// -1 = up) on a tall content pane (channel messages or thread). The
// first move in a burst applies immediately for instant feedback and
// arms the flush tick; subsequent moves within the window only
// accumulate scrollPending (no Version bump -> Stage A memo hit), so a
// held key cannot outpace rendering. See the scrollPending field doc.
func (a *App) coalesceContentScroll(delta int) tea.Cmd {
	if !a.scrollFlushScheduled {
		a.scrollFlushScheduled = true
		a.scrollPanel = a.focusedPanel
		cmd := a.applyScrollMove(a.focusedPanel, delta)
		return tea.Batch(cmd, scrollFlushTickCmd())
	}
	// Focus cannot change mid-burst without a non-Up/Down key, which
	// force-flushes pending first (see handleKey); so scrollPanel stays
	// valid. Guard defensively anyway: a focus mismatch flushes and
	// restarts on the current pane.
	if a.focusedPanel != a.scrollPanel {
		flush := a.flushScrollCoalesce()
		a.scrollPanel = a.focusedPanel
		return tea.Batch(flush, a.applyScrollMove(a.focusedPanel, delta))
	}
	a.scrollPending += delta
	return nil
}

// applyScrollMove applies |delta| MoveUp/MoveDown steps to the given
// content pane and returns any follow-up cmd (older-history backfill
// when an up-scroll lands the channel pane at the top). delta>0 = down.
func (a *App) applyScrollMove(panel Panel, delta int) tea.Cmd {
	if delta == 0 {
		return nil
	}
	switch panel {
	case PanelMessages:
		if delta > 0 {
			for i := 0; i < delta; i++ {
				a.messagepane.MoveDown()
			}
			return a.maybeMarkActiveChannelRead()
		}
		for i := 0; i < -delta; i++ {
			a.messagepane.MoveUp()
		}
		// Selection reached the top: backfill older history (same UX
		// as the pre-coalescing path and the wheel/PageUp route).
		return a.maybeFetchOlderHistory(a.messagepane.AtTop())
	case PanelThread:
		if delta > 0 {
			for i := 0; i < delta; i++ {
				a.threadPanel.MoveDown()
			}
		} else {
			for i := 0; i < -delta; i++ {
				a.threadPanel.MoveUp()
			}
		}
	}
	return nil
}

// applyScrollFlush drains the accumulated held-key scroll batch. Invoked
// from the scrollFlushMsg tick. While moves keep arriving it applies the
// batch and RESCHEDULES itself (keeping scrollFlushScheduled true) so the
// expensive render stays paced at the flush cadence rather than firing
// once per keypress. When a tick finds nothing pending, the held
// sequence has ended: clear the scheduled flag so the next fresh tap is
// applied immediately again.
func (a *App) applyScrollFlush() tea.Cmd {
	n := a.scrollPending
	a.scrollPending = 0
	if n == 0 {
		a.scrollFlushScheduled = false
		return nil
	}
	cmd := a.applyScrollMove(a.scrollPanel, n)
	return tea.Batch(cmd, scrollFlushTickCmd())
}

// flushScrollCoalesce applies any pending (not-yet-rendered) scroll moves
// immediately so that a subsequent selection-reading action (Enter,
// reaction, click, etc.) sees the correct selected message. Does not
// touch scrollFlushScheduled: a tick already in flight harmlessly
// no-ops when it finds scrollPending == 0.
func (a *App) flushScrollCoalesce() tea.Cmd {
	if a.scrollPending == 0 {
		return nil
	}
	n := a.scrollPending
	a.scrollPending = 0
	return a.applyScrollMove(a.scrollPanel, n)
}

// handleGoToTop is the `gg` counterpart of handleGoToBottom: it jumps
// the focused panel's selection to its first item. In the messages
// pane that is the oldest *loaded* message, so like every other path
// that lands the selection at the top (k, PgUp, ctrl+u, wheel) it also
// kicks the older-history backfill: repeated `gg` pages back through
// the channel one fetch at a time.
func (a *App) handleGoToTop() tea.Cmd {
	switch a.focusedPanel {
	case PanelWorkspace:
		a.workspaceRail.SetCursor(0)
	case PanelSidebar:
		a.sidebar.GoToTop()
	case PanelMessages:
		if a.view == ViewThreads {
			a.threadsView.GoToTop()
			// gg is a one-shot jump — fire the fetch immediately.
			return a.openSelectedThreadCmd(false)
		}
		if a.view == ViewDrafts {
			a.draftsView.GoToTop()
			return nil
		}
		if a.view == ViewActivity {
			a.activityView.GoToTop()
			return nil
		}
		if a.view == ViewAppHome {
			a.appHome.GoToTop()
			return nil
		}
		a.messagepane.GoToTop()
		return a.maybeFetchOlderHistory(a.messagepane.AtTop())
	case PanelThread:
		a.threadPanel.GoToTop()
	}
	return nil
}

func (a *App) handleGoToBottom() tea.Cmd {
	switch a.focusedPanel {
	case PanelWorkspace:
		a.workspaceRail.SetCursor(len(a.workspaceItems) - 1)
	case PanelSidebar:
		a.sidebar.GoToBottom()
	case PanelMessages:
		if a.view == ViewThreads {
			a.threadsView.GoToBottom()
			// G is a one-shot jump — fire the fetch immediately.
			return a.openSelectedThreadCmd(false)
		}
		if a.view == ViewDrafts {
			a.draftsView.GoToBottom()
			return nil
		}
		if a.view == ViewActivity {
			a.activityView.GoToBottom()
			return nil
		}
		if a.view == ViewAppHome {
			a.appHome.GoToBottom()
			return nil
		}
		a.messagepane.GoToBottom()
		return a.maybeMarkActiveChannelRead()
	case PanelThread:
		a.threadPanel.GoToBottom()
	}
	return nil
}

// pageSize returns the number of lines to scroll for a full-page jump in the
// currently-focused panel. Falls back to a sensible default if the layout
// hasn't been measured yet (i.e. before the first render).
func (a *App) pageSize() int {
	h := a.layout.PageHeight(a.focusedPanel)
	if h < 4 {
		h = 4
	}
	// Leave one line of context across the page boundary (vim-style).
	return h - 1
}

// halfPageSize returns the half-page scroll distance for ctrl+u / ctrl+d.
func (a *App) halfPageSize() int {
	n := a.pageSize() / 2
	if n < 1 {
		n = 1
	}
	return n
}

// panelAt is a thin wrapper around panelLayout.PanelAt that forwards
// the App's current height + visibility flags.
func (a *App) panelAt(x, y int) (panel Panel, paneX, paneY int, ok bool) {
	return a.layout.PanelAt(x, y, a.height, a.sidebarVisible, a.threadVisible)
}

// scrollFocusedPanel scrolls the focused panel by delta lines (negative = up).
// This is the keyboard equivalent of the mouse wheel:
// PageUp/PageDown/Ctrl+U/Ctrl+D move the viewport. In the messages pane the
// selected-message cursor follows the scroll, clamping to the nearest visible
// message so it never scrolls off-screen (see viewInternal's cursor-clamp
// step). The sidebar/threads panels keep their own scroll/selection coupling.
//
// On a scroll-up that lands the messages-pane viewport at the very top, this
// also triggers a fetch of older channel history -- the same UX the
// selection-based AtTop path provides via handleUp.
func (a *App) scrollFocusedPanel(delta int) tea.Cmd {
	if delta == 0 {
		return nil
	}
	n := delta
	if n < 0 {
		n = -n
	}
	switch a.focusedPanel {
	case PanelSidebar:
		// Keyboard paging in the channel list has vim semantics: the
		// cursor moves with the viewport (see sidebar.PageDown). The
		// mouse wheel goes through sidebar.ScrollUp/Down instead.
		if delta < 0 {
			a.sidebar.PageUp(n)
		} else {
			a.sidebar.PageDown(n)
		}
	case PanelMessages:
		if a.view == ViewThreads {
			if delta < 0 {
				a.threadsView.ScrollUp(n)
			} else {
				a.threadsView.ScrollDown(n)
			}
		} else if a.view == ViewDrafts {
			if delta < 0 {
				a.draftsView.ScrollUp(n)
			} else {
				a.draftsView.ScrollDown(n)
			}
		} else if a.view == ViewActivity {
			if delta < 0 {
				a.activityView.ScrollUp(n)
			} else {
				a.activityView.ScrollDown(n)
			}
		} else if a.view == ViewAppHome {
			if delta < 0 {
				a.appHome.ScrollUp(n)
			} else {
				a.appHome.ScrollDown(n)
			}
		} else {
			if delta < 0 {
				a.messagepane.ScrollUp(n)
				return a.maybeFetchOlderHistory(a.messagepane.ViewportAtTop())
			}
			a.messagepane.ScrollDown(n)
			return a.maybeMarkActiveChannelRead()
		}
	case PanelThread:
		if delta < 0 {
			a.threadPanel.ScrollUp(n)
		} else {
			a.threadPanel.ScrollDown(n)
		}
	}
	return nil
}

// maybeFetchOlderHistory kicks off a backfill of older channel history when
// `atTop` is true, no fetch is already in flight, and a fetcher is wired up.
// Returns nil otherwise. Centralizes the spinner-tick + fetch-cmd batching
// previously duplicated across handleUp / the mouse-wheel handler / page-up.
func (a *App) maybeFetchOlderHistory(atTop bool) tea.Cmd {
	// Backfill is triggered by focused-window scrolling, so the
	// gate/set are keyed by the focused channel.
	if !atTop || a.fetchingOlder[a.activeChannelID] {
		return nil
	}
	a.fetchingOlder[a.activeChannelID] = true
	a.messagepane.SetLoading(true)
	chID := ids.ChannelID(a.activeChannelID)
	oldestTS := ids.MessageTS(a.messagepane.OldestTS())
	channels := a.channels
	// Kick the spinner tick: if a.loading is already false (workspace
	// fully loaded), no tick is alive and the glyph would freeze on its
	// last frame.
	return tea.Batch(
		tea.Tick(100*time.Millisecond, func(time.Time) tea.Msg {
			return SpinnerTickMsg{}
		}),
		func() tea.Msg {
			return channels.FetchOlder(chID, oldestTS)
		},
	)
}

// openQuitConfirm raises the centered "Quit slk?" overlay. Called from
// both lowercase `q` and Ctrl+C (the latter intercepted globally so an
// accidental Ctrl+C in any mode never silently kills the app).
func (a *App) openQuitConfirm() {
	a.openConfirmPrompt(
		"Quit slk?",
		"All workspace connections will close.",
		func() tea.Msg { return tea.Quit() },
	)
}

func (a *App) handleEnter() tea.Cmd {
	if a.focusedPanel == PanelWorkspace {
		// Switch to the workspace under the rail cursor. Focus goes to
		// the messages pane, where every switch (1-9, :ws, a click)
		// leaves it once the workspace's last channel opens, unless
		// [sidebar] enter_keeps_focus keeps it in the rail. A refused
		// switch (upload in progress) leaves focus in the rail.
		if a.compose.Uploading() || a.threadCompose.Uploading() {
			return toastWithClear(a, "Upload in progress", 2*time.Second)
		}
		if !a.enterKeepsFocus {
			a.focusedPanel = PanelMessages
		}
		if id := a.workspaceRail.CursorID(); id != "" && a.workspaceSvc != nil && id != a.workspaceRail.SelectedID() {
			cmd := a.switchWorkspace(id)
			if !a.enterKeepsFocus {
				return cmd
			}
			// Mark this switch's own result, so its last-channel restore
			// (and no other switch's) keeps focus in the rail, however
			// many switches are in flight.
			return func() tea.Msg {
				msg := cmd()
				if sw, ok := msg.(WorkspaceSwitchedMsg); ok {
					sw.KeepFocus = true
					return sw
				}
				return msg
			}
		}
		return nil
	}
	if a.focusedPanel == PanelSidebar {
		keep := a.enterKeepsFocus
		if a.sidebar.IsThreadsSelected() {
			return func() tea.Msg { return ThreadsViewActivatedMsg{KeepFocus: keep} }
		}
		if a.sidebar.IsDraftsSelected() {
			return func() tea.Msg { return DraftsViewActivatedMsg{KeepFocus: keep} }
		}
		if a.sidebar.IsActivitySelected() {
			return func() tea.Msg { return ActivityViewActivatedMsg{KeepFocus: keep} }
		}
		if a.sidebar.IsFindDMSelected() {
			a.openDMFinder()
			return nil
		}
		if a.sidebar.IsCatchUpSelected() {
			return a.jumpToUnread(1, keep)
		}
		// A section header? Toggle its collapse state and stay in
		// place. Section headers are also navigable via j/k so the
		// user can expand/collapse the firehose Channels section
		// (collapsed by default) without leaving the keyboard.
		if a.toggleSelectedSection() {
			return nil
		}
		item, ok := a.sidebar.SelectedItem()
		if ok {
			return func() tea.Msg {
				return ChannelSelectedMsg{ID: item.ID, Name: item.Name, Type: item.Type, KeepFocus: keep}
			}
		}
	}

	// In the threads-list view, the messages-pane region renders the
	// threadsView model instead of the channel's message history.
	// focusedPanel stays at PanelMessages (we re-use that panel slot),
	// so handleEnter must explicitly route to the highlighted thread
	// here — otherwise the PanelMessages block below falls through to
	// messagepane.SelectedMessage() and opens whatever was highlighted
	// in the underlying channel. Enter also shifts keyboard focus to
	// the thread pane (mirroring the channel-pane Enter semantics:
	// "enter this thread to interact with it"), distinguishing it
	// from the j/k navigation which preserves PanelMessages focus so
	// the user can keep walking the list.
	// In the Activity view, Enter on the highlighted row opens its
	// underlying message or thread. Mirrors the ViewThreads branch: the
	// messages-pane slot renders the activityView model, so route the
	// selection explicitly rather than falling through to the channel
	// message pane below.
	if a.focusedPanel == PanelMessages && a.view == ViewDrafts {
		return a.openSelectedDraft()
	}

	if a.focusedPanel == PanelMessages && a.view == ViewActivity {
		it, ok := a.activityView.SelectedItem()
		if !ok {
			return nil
		}
		team := a.activeTeamID
		return func() tea.Msg { return ActivitySelectedMsg{TeamID: team, Item: it} }
	}

	if a.focusedPanel == PanelMessages && a.view == ViewAppHome {
		// The pane shows the Home tab, not a message: there is nothing
		// to open. b presses its buttons.
		return nil
	}

	if a.focusedPanel == PanelMessages && a.view == ViewThreads {
		if _, ok := a.threadsView.SelectedSummary(); !ok {
			return nil
		}
		// Force the open even when openSelectedThreadCmd would
		// otherwise dedup (because j/k or activation already loaded
		// this thread): the user explicitly asked to enter it. We
		// reset the dedup keys so the helper runs its full open
		// path, then re-set focus to the thread pane.
		a.lastOpenedChannelID = ""
		a.lastOpenedThreadTS = ""
		cmd := a.openSelectedThreadCmd(false)
		a.focusedPanel = PanelThread
		return cmd
	}

	if a.focusedPanel == PanelMessages {
		cmd := a.openThreadForSelectedMessage()
		// [sidebar] enter_keeps_focus: stay on the list to skim threads
		// with j/k + Enter, unless the thread would then be hidden.
		if a.enterKeepsFocus && a.focusedPanel == PanelThread && a.threadBesideMessages() {
			a.focusedPanel = PanelMessages
		}
		return cmd
	}

	return nil
}

// openThreadForSelectedMessage opens the thread panel for the message
// currently selected in the channel messages pane. Mirrors the Enter
// keypress on PanelMessages; called from both handleEnter and from the
// click-to-open-thread path so the two entry points stay in lockstep.
// Returns nil when there is no selected message or no threadFetcher.
func (a *App) openThreadForSelectedMessage() tea.Cmd {
	msg, ok := a.messagepane.SelectedMessage()
	if !ok {
		return nil
	}
	if cmd, blocked := ephemeralGuard(msg); blocked {
		return cmd
	}
	if !messages.CanOpenThread(msg) {
		return a.cantReplyToNotice()
	}
	// Use the message's own TS as the thread parent. If it's a thread
	// reply (a thread_broadcast row in the channel feed), the selected
	// row is NOT the parent: resolve the real parent from the pane
	// buffer / thread cache via the permalink path, else the reply
	// would render twice — once as the "parent" and once as a reply.
	if msg.ThreadTS != "" && msg.ThreadTS != msg.TS {
		return a.openThreadForPermalink(a.activeChannelID, msg.ThreadTS, true)
	}
	return a.openThreadPanel(msg, a.activeChannelID, msg.TS)
}

// cantReplyToNotice is the toast for a refused thread-open on a
// reply-less system notice.
func (a *App) cantReplyToNotice() tea.Cmd {
	return toastWithClear(a, "Can't reply to a system message", 2*time.Second)
}

// threadComposeChannelName resolves the display name for the thread's
// parent channel so the thread compose's placeholder and the
// "also send to #channel" broadcast hint show the real channel.
// Falls back to the generic "channel" when the ID isn't in the
// mention-resolution map (e.g. DM/MPIM edge cases).
func (a *App) threadComposeChannelName(channelID string) string {
	if name, ok := a.channelNames[channelID]; ok && name != "" {
		return name
	}
	return "channel"
}

// applyThreadBreadcrumb names the open thread's channel in the thread
// header. The name is the one the thread compose placeholder shows.
// channelType may be "" when the caller has none, in which case the
// sidebar's entry for channelID supplies it; an unknown channel falls
// back to the default "#" glyph.
func (a *App) applyThreadBreadcrumb(channelID, channelType string) {
	if channelType == "" {
		for _, it := range a.sidebar.Items() {
			if it.ID == channelID {
				channelType = it.Type
				break
			}
		}
	}
	a.threadPanel.SetBreadcrumb(a.threadComposeChannelName(channelID), channelType)
}

// openThreadPanel makes the thread panel visible for (channelID,
// threadTS) with the given parent row, primes replies from the thread
// cache, and returns a cmd that fetches authoritative replies. Shared
// by openThreadForSelectedMessage (parent taken from the pane buffer)
// and openThreadForPermalink (parent reconstructed from cache/stub).
func (a *App) openThreadPanel(parent messages.MessageItem, channelID, threadTS string) tea.Cmd {
	// The one sink every opener (Enter, click, permalink, history, jump,
	// search, notification) reaches: a reply-less system notice never
	// gets a panel, and an open panel is left on its own thread.
	if !messages.CanOpenThread(parent) {
		return a.cantReplyToNotice()
	}
	if a.compose.Uploading() || a.threadCompose.Uploading() {
		return toastWithClear(a, "Upload in progress", 2*time.Second)
	}
	// A user-requested thread open supersedes an around-fetch still in
	// flight: its late result must not reopen the old thread over this
	// one and take focus away. It also supersedes an archive-link join
	// still bringing in a channel, whose result must not replace this
	// thread once it lands.
	a.cancelAroundFetch()
	a.linkSeq++
	a.joiningChannel = ""
	a.cancelEdit()
	a.threadVisible = true
	a.statusbar.SetInThread(true)
	a.focusedPanel = PanelThread
	a.threadPanel.SetThread(parent, nil, channelID, threadTS)
	a.threadCompose.SetChannel(a.threadComposeChannelName(channelID))
	a.threadCompose.SetActiveChannel(channelID)
	a.threadCompose.SetDraftContext(a.activeTeamID, channelID, threadTS)
	a.applyThreadBreadcrumb(channelID, "")
	// A fresh thread must not inherit the previous thread's
	// "also send to channel" toggle.
	a.threadCompose.SetBroadcast(false)
	a.applyThreadUnreadBoundary(channelID, threadTS)

	threads := a.threads
	chID := ids.ChannelID(channelID)
	tTS := ids.ThreadTS(threadTS)
	var batch []tea.Cmd
	if cmd := cachedThreadRepliesCmd(threads, chID, tTS); cmd != nil {
		batch = append(batch, cmd)
	}
	batch = append(batch, func() tea.Msg { return threads.Fetch(chID, tTS) })
	return tea.Batch(batch...)
}

// cachedThreadRepliesCmd reads the thread from cache now and returns a
// cmd delivering its replies as a FromCache ThreadRepliesLoadedMsg, or
// nil when the cache holds no replies. Every thread open pairs it with
// the network fetch, which alone marks the thread read.
func cachedThreadRepliesCmd(threads core.ThreadService, chID ids.ChannelID, threadTS ids.ThreadTS) tea.Cmd {
	cached := threads.CacheRead(chID, threadTS)
	if len(cached) <= 1 {
		return nil
	}
	replies := cached[1:] // strip parent; reducer expects replies-only
	return func() tea.Msg {
		return ThreadRepliesLoadedMsg{ThreadTS: string(threadTS), Replies: replies, FromCache: true}
	}
}

func (a *App) SetMode(mode Mode) {
	// Global interrupts and workspace switches must abandon an unsubmitted
	// forward, just like Esc, rather than leave a stale source armed.
	if mode != ModeChannelFinder && a.pendingForward != nil {
		a.pendingForward = nil
		a.channelFinder.Close()
	}
	// A mode change always disarms a pending ctrl+w chord — a global
	// intercept (e.g. ctrl+c quit-confirm) must not strand it armed.
	// The `if` guard scopes the hint restore to chord disarms only, so
	// other helpHint states aren't clobbered by unrelated mode changes.
	if a.pendingWinCmd || a.pendingTop {
		a.pendingWinCmd = false
		a.pendingTop = false
		a.statusbar.SetHelpHint(a.defaultHelpHint())
	}
	// Same for a pending `m` chord, and for the same reason: ctrl+c is
	// intercepted in handleKey before mode dispatch, so it never reaches
	// handleMarkChord to be cancelled there. Left armed, the next letter
	// key in normal mode would be swallowed as a mark name instead of
	// doing its own job.
	if a.pendingMark {
		a.pendingMark = false
		a.statusbar.SetHelpHint(a.defaultHelpHint())
	}
	// Same for a pending `'` chord (handleJumpChord).
	if a.pendingJumpMark {
		a.pendingJumpMark = false
		a.statusbar.SetHelpHint(a.defaultHelpHint())
	}
	if mode.composing() {
		a.clearSelections()
	}
	a.compose.SetVimNormal(mode == ModeComposeNormal)
	a.threadCompose.SetVimNormal(mode == ModeComposeNormal)
	// Leaving command mode by ANY path — including global intercepts
	// (ctrl+c quit-confirm) and async reducers that force a mode —
	// must drop the ':' prompt, or the statusbar keeps rendering a
	// stale command line forever. Keeps the cmdline field's "always
	// empty outside ModeCommand" invariant true; idempotent with
	// exitCommandMode, which clears before calling here.
	if a.mode == ModeCommand && mode != ModeCommand {
		a.clearCmdline()
	}
	// Same for the sidebar filter: leaving its mode by any path restores
	// the full channel list.
	if a.mode == ModeSidebarFilter && mode != ModeSidebarFilter {
		a.endSidebarFilter()
	}
	// Same for a modal: a global intercept (ctrl+c) leaves its mode
	// without going through its key handler, and it would stay drawn
	// over the screen, and over the quit prompt.
	if a.mode != mode {
		a.closeModal(a.mode)
	}
	if mode != ModeConfirm {
		// Any mode but the confirm prompt ends a chooser that was
		// open over the app dialog; afterConfirmPrompt is the one path
		// that returns to the dialog and clears this itself.
		a.appViewBehind = false
	}
	a.mode = mode
	a.statusbar.SetMode(mode)
}

// closeModal closes the modal that mode owns, the way Esc does. A key handler
// that needs a modal's state after leaving its mode reads it before SetMode.
// TestQuitPromptClosesEveryModal fails on a modal mode missing here.
func (a *App) closeModal(mode Mode) {
	switch mode {
	case ModeChannelFinder:
		a.channelFinder.Close()
	case ModeReactionPicker:
		a.reactionPicker.Close()
		// Still set means the picker is closing some other way than
		// back into the status dialog (e.g. ctrl+c), so the dialog goes too.
		if a.statusEmojiPick {
			a.closeStatusDialog()
		}
	case ModeWorkspaceFinder:
		a.workspaceFinder.Close()
	case ModeThemeSwitcher:
		a.themeSwitcher.Close()
	case ModePresenceMenu:
		a.presenceMenu.Close()
	case ModeHelp:
		a.help.Close()
	case ModeNewMessage:
		a.newMessagePicker.Close()
		// Mark any in-flight submit as cancelled so its eventual
		// result is dropped.
		if a.newMessageInFlightID != 0 {
			a.newMessageCancelled = true
			a.abandonMsgPrefill()
		}
	case ModeReactionsView:
		a.reactionsView.Close()
	case ModeLinkPicker:
		a.linkPicker.Close()
		a.pickerKind, a.pickerFiles = "", nil
	case ModeWorkspaceSearch:
		a.searchResults.Close()
	case ModeUserProfile:
		a.userProfile.Close()
	case ModeMarks:
		a.marksOverlay.Close()
	case ModeDrafts:
		a.draftList.Close()
	case ModeSchedule:
		a.schedulePicker = schedulePicker{}
	case ModeTodos:
		a.todos.close()
	case ModeConfirm:
		if a.ownsTodoRemovePrompt() {
			a.confirmPrompt.Close()
		}
		a.todos.removePromptSeq = 0
	case ModeSuppressed:
		a.suppressList.Close()
	case ModeOpenSlackLink:
		a.slackLinkInput = ""
		a.slackLinkError = ""
	case ModeStatusDialog:
		// Tab hands over to the emoji picker; the dialog waits behind it.
		if !a.statusEmojiPick {
			a.closeStatusDialog()
		}
	case ModeAppView:
		// A button chooser changes mode while staying over the dialog;
		// it asks for the content to be kept. Every other exit drops
		// the dialog (a stale fetch is ignored once it is gone).
		if a.keepAppView {
			a.keepAppView = false
		} else {
			a.appView.Clear()
		}
	}
}

// exitInsertAfterSend drops the user back to ModeNormal after a send,
// unless the [compose] stay_in_insert_after_send option is on, in which
// case it does nothing: the composer keeps focus (the send path already
// reset its text) so several messages can be typed in a row. Used by
// the plain-text send branches of handleInsertMode (channel and thread)
// and by trySlashCommand; the two upload branches call exitInsert
// directly instead, since an in-flight upload always leaves insert mode.
// Edits intentionally bypass this and instead exit
// insert mode via cancelEdit on MessageEditedMsg, so a transient edit
// failure doesn't strand the user one keystroke away from resuming.
func (a *App) exitInsertAfterSend() {
	if a.stayInInsertAfterSend {
		return
	}
	a.exitInsert()
}

// exitInsert is the Esc-from-insert exit: ModeNormal, both composers
// blurred, and their draft previews closed, since leaving the box puts
// the preview away (SLK-908). This is the unconditioned exit that
// exitInsertAfterSend applies when the option is off, and that the
// upload branches of handleInsertMode apply whatever the option says,
// since the composer is busy for the duration of an upload and must not
// keep taking keystrokes as if it were still accepting text.
func (a *App) exitInsert() {
	a.SetMode(ModeNormal)
	a.compose.Blur()
	a.threadCompose.Blur()
	a.compose.SetPreview(false)
	a.threadCompose.SetPreview(false)
}

// clearSelections drops any active mouse selection from every
// window's message pane and from the thread pane (an unfocused
// window can hold a selection pinned from when it was focused).
// Called from any handler that changes focus, mode,
// or visible content in a way that makes the existing selection
// nonsensical (workspace switch, mode change, focus cycle, etc.).
func (a *App) clearSelections() {
	for _, m := range a.allWinModels() {
		m.ClearSelection()
	}
	a.threadPanel.ClearSelection()
}

// FocusNext moves focus right (l/right). At the right edge it stops
// instead of wrapping back to the sidebar.
func (a *App) FocusNext() { a.focusNext(false) }

// FocusNextWrap moves focus right and wraps from the right edge back to
// the sidebar (Tab).
func (a *App) FocusNextWrap() { a.focusNext(true) }

func (a *App) focusNext(wrap bool) {
	a.cancelEdit()
	a.clearSelections()
	if a.focusedPanel == PanelWorkspace {
		// Out of the rail: into the sidebar, or the messages pane when
		// the sidebar was hidden while the rail had focus.
		a.focusedPanel = PanelMessages
		if a.sidebarVisible {
			a.focusedPanel = PanelSidebar
		}
		return
	}
	if !a.sidebarVisible {
		if a.threadVisible {
			if a.focusedPanel == PanelMessages {
				a.focusedPanel = PanelThread
			} else if wrap {
				a.focusedPanel = PanelMessages
			}
		}
		return
	}
	switch a.focusedPanel {
	case PanelSidebar:
		a.focusedPanel = PanelMessages
	case PanelMessages:
		if a.threadVisible {
			a.focusedPanel = PanelThread
		} else if wrap {
			a.focusedPanel = PanelSidebar
		}
	case PanelThread:
		if wrap {
			a.focusedPanel = PanelSidebar
		}
	}
}

func (a *App) FocusPrev() {
	a.cancelEdit()
	a.clearSelections()
	if a.focusedPanel == PanelWorkspace {
		// Back from the rail wraps to the right-most pane, as it does
		// from the sidebar.
		a.focusedPanel = PanelMessages
		if a.threadVisible {
			a.focusedPanel = PanelThread
		}
		return
	}
	if !a.sidebarVisible {
		if a.threadVisible {
			if a.focusedPanel == PanelThread {
				a.focusedPanel = PanelMessages
			} else {
				a.focusedPanel = PanelThread
			}
		}
		return
	}
	switch a.focusedPanel {
	case PanelSidebar:
		if a.threadVisible {
			a.focusedPanel = PanelThread
		} else {
			a.focusedPanel = PanelMessages
		}
	case PanelMessages:
		a.focusedPanel = PanelSidebar
	case PanelThread:
		a.focusedPanel = PanelMessages
	}
}

// FocusLeft is h: FocusPrev, except that the workspace rail is the left
// edge. From the sidebar h moves into the rail (its cursor on the active
// workspace) and stops there; l or Tab leaves it. Tab/shift+tab keep
// cycling the panes without the rail.
func (a *App) FocusLeft() {
	switch {
	case a.focusedPanel == PanelWorkspace:
	case a.focusedPanel == PanelSidebar && a.sidebarVisible && !a.fullscreen && len(a.workspaceItems) > 0:
		if a.railWidth() == 0 {
			return // no rail drawn (hidden, or one workspace): the sidebar is the left edge
		}
		a.cancelEdit()
		a.clearSelections()
		a.workspaceRail.ResetCursor()
		a.focusedPanel = PanelWorkspace
	default:
		a.FocusPrev()
	}
}

func (a *App) ToggleSidebar() {
	a.clearSelections()
	// Must be read before the flip: threadDrawnAlone consults
	// a.sidebarVisible, and the question is whether the thread was
	// alone in front WITH the sidebar still shown.
	wasThreadAlone := a.threadDrawnAlone()
	a.sidebarVisible = !a.sidebarVisible
	if !a.sidebarVisible && a.focusedPanel == PanelSidebar {
		if wasThreadAlone {
			a.focusedPanel = PanelThread
		} else {
			a.focusedPanel = PanelMessages
		}
	}
}

// SetShowWorkspaceRail applies appearance.show_workspace_rail.
func (a *App) SetShowWorkspaceRail(show bool) {
	a.railHidden = !show
	a.syncStatusWorkspace()
}

// ToggleWorkspaceRail shows or hides the workspace rail. Hiding it
// while it has focus moves focus to the sidebar, or to the messages
// pane when the sidebar is hidden too.
func (a *App) ToggleWorkspaceRail() {
	a.clearSelections()
	a.railHidden = !a.railHidden
	if a.railHidden && a.focusedPanel == PanelWorkspace {
		a.focusedPanel = PanelMessages
		if a.sidebarVisible {
			a.focusedPanel = PanelSidebar
		}
	}
	a.syncStatusWorkspace()
}

// syncStatusWorkspace puts statusWorkspaceLabel in the status bar. Called
// wherever its inputs change (rail shown/hidden, workspaces set, active
// workspace changed) so View stays free of setters.
func (a *App) syncStatusWorkspace() { a.statusbar.SetWorkspace(a.statusWorkspaceLabel()) }

// statusWorkspaceLabel is what the status bar shows for the workspace:
// the active workspace's initials while the user has hidden the rail
// with several workspaces configured, so the bar says where they are;
// otherwise nothing, since the rail already shows it.
func (a *App) statusWorkspaceLabel() string {
	if !a.railHidden || len(a.workspaceItems) < 2 {
		return ""
	}
	active := a.workspaceRail.SelectedID()
	for _, ws := range a.workspaceItems {
		if ws.ID == active {
			return ws.Initials
		}
	}
	return ""
}

func (a *App) ToggleThread() {
	a.clearSelections()
	if a.threadVisible {
		a.closeThreadByUser()
	}
	// Don't open on toggle if no thread is loaded -- use Enter for that
}

// closeThreadByUser is CloseThread for the ways the user closes the
// thread on purpose: Esc, q, ctrl+] and a click on the breadcrumb's
// channel. Closed that way, a full-screen thread goes back to the
// panes. Any other close (channel switch, jump, workspace switch,
// deleted parent) keeps full screen, which follows focus to the
// channel, as it does from a full-screen channel.
func (a *App) closeThreadByUser() {
	wasFullscreenThread := a.fullscreen && a.fullscreenPanel() == PanelThread
	a.CloseThread()
	// CloseThread refuses during an upload; then the thread stays, and
	// so does full screen.
	if wasFullscreenThread && !a.threadVisible {
		a.fullscreen = false
	}
}

func (a *App) CloseThread() {
	if a.compose.Uploading() || a.threadCompose.Uploading() {
		return
	}
	a.threadCloseAfterUpload = false
	a.cancelEdit()
	a.threadCompose.SetDraftContext("", "", "")
	a.threadCompose.SetActiveChannel("")
	a.clearSelections()
	a.threadVisible = false
	a.statusbar.SetInThread(false)
	a.threadPanel.Clear()
	a.renderCache.thread = panelCache{}
	a.threadCompose.Blur()
	// Drop dedup state so a future activation re-opens this thread.
	a.lastOpenedChannelID = ""
	a.lastOpenedThreadTS = ""
	if a.focusedPanel == PanelThread {
		a.focusedPanel = PanelMessages
	}
	// Reset which content pane was "in front" so a later reopen that
	// doesn't itself move focus (e.g. a WS-driven reactivation) can't
	// come up in front from stale state left by this closed thread.
	a.stackFront = PanelMessages
}

// openSelectedThreadCmd updates UI state for whichever row the threadsview
// has highlighted (so the right thread panel shows the parent immediately),
// then schedules the network fetch.
//
// When debounce is true (j/k key handlers), the panel also shows the
// cached replies immediately, and the fetch is delayed by
// openThreadDebounceDelay and coalesced via pendingThreadFetchGen so a
// held-j burst produces exactly one HTTP call. When debounce is false
// (activation, list reload, G jump), the fetch fires immediately so
// thread content lands without artificial latency.
//
// No-op if the list is empty, no thread fetcher is wired, OR the selected
// thread is already the one open in the right panel (dedup: avoids
// hammering the Slack API and clobbering an in-progress read on every j/k
// press or list reload).
func (a *App) openSelectedThreadCmd(debounce bool) tea.Cmd {
	if a.compose.Uploading() || a.threadCompose.Uploading() {
		return toastWithClear(a, "Upload in progress", 2*time.Second)
	}
	sum, ok := a.threadsView.SelectedSummary()
	if !ok {
		return nil
	}
	if sum.ChannelID == a.lastOpenedChannelID && sum.ThreadTS == a.lastOpenedThreadTS {
		return nil
	}
	a.cancelEdit()
	a.lastOpenedChannelID = sum.ChannelID
	a.lastOpenedThreadTS = sum.ThreadTS
	a.threadVisible = true
	a.statusbar.SetInThread(true)
	parent := messages.MessageItem{
		TS:       sum.ParentTS,
		UserID:   sum.ParentUserID,
		UserName: a.userNameFor(sum.ParentUserID),
		Text:     sum.ParentText,
		ThreadTS: sum.ThreadTS,
	}
	// j/k: show the cached replies with the parent now. Only the fetch,
	// and the mark-read its result triggers, wait for the debounce, so
	// held keys still mark nothing read on the way past.
	var cachedReplies []messages.MessageItem
	if debounce {
		if cached := a.threads.CacheRead(ids.ChannelID(sum.ChannelID), ids.ThreadTS(sum.ThreadTS)); len(cached) > 1 {
			cachedReplies = cached[1:] // strip parent
		}
	}
	a.threadPanel.SetThread(parent, cachedReplies, sum.ChannelID, sum.ThreadTS)
	a.threadCompose.SetChannel(a.threadComposeChannelName(sum.ChannelID))
	a.threadCompose.SetActiveChannel(sum.ChannelID)
	a.threadCompose.SetDraftContext(a.activeTeamID, sum.ChannelID, sum.ThreadTS)
	a.applyThreadBreadcrumb(sum.ChannelID, sum.ChannelType)
	// A fresh thread must not inherit the previous thread's
	// "also send to channel" toggle.
	a.threadCompose.SetBroadcast(false)
	// Snapshot the thread's own last-read cursor BEFORE the local mark-
	// read flips below, so the "── new ──" landmark in the thread panel
	// reflects what the user had actually seen prior to opening this
	// thread.
	a.applyThreadUnreadBoundary(sum.ChannelID, sum.ThreadTS)
	// Local mark-as-read for the threads list: opening a thread should
	// clear its unread flag in the threads-view list and the sidebar
	// badge. This is presentation-only — it does not call Slack's
	// conversations.mark or advance the parent channel's last_read_ts.
	if a.threadsView.MarkSelectedRead() {
		a.sidebar.SetThreadsUnreadCount(a.threadsView.UnreadCount())
	}
	threads := a.threads
	chID, threadTS := sum.ChannelID, sum.ThreadTS
	tChID := ids.ChannelID(chID)
	tThreadTS := ids.ThreadTS(threadTS)
	if !debounce {
		var batch []tea.Cmd
		if cmd := cachedThreadRepliesCmd(threads, tChID, tThreadTS); cmd != nil {
			batch = append(batch, cmd)
		}
		batch = append(batch, func() tea.Msg { return threads.Fetch(tChID, tThreadTS) })
		return tea.Batch(batch...)
	}
	a.pendingThreadFetchGen++
	gen := a.pendingThreadFetchGen
	return tea.Tick(openThreadDebounceDelay, func(time.Time) tea.Msg {
		return threadFetchDebounceMsg{channelID: chID, threadTS: threadTS, gen: gen}
	})
}

// applyThreadUnreadBoundary tells the thread panel where the unread
// boundary is for (channelID, threadTS) so it can render a "── new ──"
// landmark before the first reply the user hasn't seen. Sourced from
// the thread's own cursor in thread_subscriptions — the parent
// channel's cursor is stale for threads, since plain replies never
// advance it. No-op when no last-read fetcher is wired (e.g. in tests).
func (a *App) applyThreadUnreadBoundary(channelID, threadTS string) {
	if channelID == "" || threadTS == "" {
		return
	}
	a.threadPanel.SetLastReadTS(a.threads.ThreadLastRead(
		ids.ChannelID(channelID), ids.ThreadTS(threadTS)))
}

// scheduleThreadsDirty returns a tea.Cmd that fires a ThreadsListDirtyMsg
// for the active workspace after the configured debounce interval. Returns
// nil when no workspace is active — without an activeTeamID the dirty
// handler would just drop the message anyway.
//
// The tick does not itself coalesce anything: tea.Tick arms a one-shot
// timer per call, so a burst of thread replies arms a timer each and
// sends a dirty message each. Collapsing those into a single
// ListSubscribedThreads query is the receiving arm's job in
// reduceThreads, where the dirty messages the WS handlers send are
// collapsed with them.
//
// Which leaves this tick redundant, and additive with the one the
// receiving arm arms: a reply's list re-query now lands roughly two
// debounce intervals after the reply. Deliberately left in place when
// the receive-side window was added — it predates that window and has
// two callers, so removing it is a separate change. Doing so would
// also improve coalescing slightly, by letting a reply's dirty join a
// window already open instead of arriving after it closed.
func (a *App) scheduleThreadsDirty() tea.Cmd {
	if a.activeTeamID == "" {
		return nil
	}
	team := a.activeTeamID
	d := a.threadsDirtyDebounce
	if d == 0 {
		d = defaultThreadsDirtyDebounce
	}
	return tea.Tick(d, func(time.Time) tea.Msg {
		return ThreadsListDirtyMsg{TeamID: team}
	})
}

// maybeMarkActiveChannelRead stages a read mark when the active channel
// is on screen at the bottom and the terminal is focused. Used when the
// user scrolls back down to messages that arrived while reading history.
func (a *App) maybeMarkActiveChannelRead() tea.Cmd {
	if a.view != ViewChannels || !a.terminalFocused || a.activeChannelID == "" {
		return nil
	}
	if !a.messagepane.IsAtBottom() {
		return nil
	}
	channelDrawn, _ := a.contentPanesDrawn()
	if !channelDrawn {
		return nil
	}
	ts := a.messagepane.NewestRealMessageTS()
	if ts == "" {
		return nil
	}
	a.recordChannelMark(a.activeChannelID, ts)
	return a.scheduleMarkFlush()
}

// recordChannelMark stages a channel read-cursor advance. Newest-wins:
// an older ts for the same channel is ignored, so out-of-order arrivals
// can never roll the cursor backward. Slack timestamps are decimal
// strings of equal shape, so the string comparison orders them
// correctly without parsing.
func (a *App) recordChannelMark(channelID, ts string) {
	if channelID == "" || ts == "" {
		return
	}
	if a.pendingChannelMark.channelID == channelID && a.pendingChannelMark.ts >= ts {
		return
	}
	a.pendingChannelMark = pendingChannelMarkState{channelID: channelID, ts: ts}
}

// recordThreadMark stages a thread read-cursor advance. Newest-wins for
// the same (channel, thread); a different thread replaces the slot.
func (a *App) recordThreadMark(channelID string, msg messages.MessageItem) {
	threadTS, ts := msg.ThreadTS, msg.TS
	if channelID == "" || threadTS == "" || ts == "" {
		return
	}
	pending := &a.pendingThreadMark
	if pending.channelID != channelID || pending.threadTS != threadTS {
		*pending = pendingThreadMarkState{channelID: channelID, threadTS: threadTS}
	}
	if ts <= pending.ts {
		return
	}
	pending.ts = ts
	if !a.terminalFocused && !a.isOwnMessage(msg) {
		pending.unreadTS = ts
	}
}

// autoMarkArmed reports whether arrival-driven read-marking may fire.
// It gates scheduleMarkFlush only: arrivals still stage their slots,
// and reduceFocus's tea.FocusMsg catch-up still flushes them, because
// reaching that arm is itself proof that focus reporting works.
//
// Outside tmux the assume-focused default of terminalFocused stands. A
// terminal that never reports focus is indistinguishable there from one
// that never loses it, and that risk is accepted for the common case.
//
// Inside tmux that default is not safe on its own: tmux forwards focus
// events only when `set -g focus-events on`, which defaults off, so
// such a user never produces a BlurMsg, terminalFocused stays true for
// the whole session, and slk would advance Slack's read cursor while
// the pane sat in the background. Requiring one observed focus event
// proves reporting is wired up. With the setting on, the first focus
// change arms this; without it slk never auto-marks and keeps its
// pre-branch behavior of marking read on channel entry only.
func (a *App) autoMarkArmed() bool {
	return !a.inTmux || a.focusEverReported
}

// scheduleMarkFlush returns a tick that flushes the pending marks after
// the debounce interval, or nil when nothing is staged, a tick is
// already in flight, the terminal is blurred, or auto-marking is not
// yet armed (see autoMarkArmed).
//
// The markFlushScheduled arm is what caps the mark rate: while a tick
// is in flight, further arrivals only update the slots. Drop it and a
// stream arriving faster than the debounce issues one
// conversations.mark per message.
//
// Blurred slots stay staged and flush on the next FocusMsg instead, so
// no timer is armed while the user is away.
func (a *App) scheduleMarkFlush() tea.Cmd {
	if a.markFlushScheduled || !a.terminalFocused || !a.autoMarkArmed() {
		return nil
	}
	if a.pendingChannelMark.ts == "" && a.pendingThreadMark.ts == "" {
		return nil
	}
	a.markFlushScheduled = true
	d := a.markFlushDebounce
	if d == 0 {
		d = defaultMarkFlushDebounce
	}
	return tea.Tick(d, func(time.Time) tea.Msg { return markFlushMsg{} })
}

// flushPendingMarks clears both slots and returns the commands that
// issue their marks. Clearing before issuing is deliberate: a mark
// Slack rejects is not retried here, it is reconciled by the next
// arrival, the next channel entry, or reconnect sync. Retrying a
// rejected mark risks hammering a rate-limited endpoint.
//
// Neither leg of this moves an on-screen "── new ──" divider.
// ChannelService.MarkRead yields ChannelMarkedReadMsg, whose reducer
// arm only calls notifyReadStateChanged and never touches
// SetLastReadTS. Slack then broadcasts the channel mark back as a
// channel_marked event, which DOES reach SetLastReadTS via
// applyChannelMark — hence the selfMarks.record below, which is what
// makes applyChannelMarkEcho recognise and skip its own echo. The
// thread leg is symmetric on both counts: threads.Mark's
// ThreadMarkedLocalMsg arm applies list state only, and the leg records
// into selfThreadMarks so applyThreadMarkEcho skips the thread_marked
// broadcast of the same mark. The divider recomputes on the next
// channel entry.
func (a *App) flushPendingMarks() tea.Cmd {
	var cmds []tea.Cmd
	if pc := a.pendingChannelMark; pc.ts != "" {
		a.pendingChannelMark = pendingChannelMarkState{}
		channels := a.channels
		chID := ids.ChannelID(pc.channelID)
		ts := ids.MessageTS(pc.ts)
		a.selfMarks.record(selfMarkKey{channelID: pc.channelID, ts: pc.ts})
		cmds = append(cmds, func() tea.Msg { return channels.MarkRead(chID, ts) })
	}
	if pt := a.pendingThreadMark; pt.ts != "" {
		a.pendingThreadMark = pendingThreadMarkState{}
		if c := teaCmd(a.threads.Mark(
			ids.ChannelID(pt.channelID),
			ids.ThreadTS(pt.threadTS),
			ids.MessageTS(pt.ts),
		)); c != nil {
			// Recorded before the cmd runs, symmetrically with the
			// channel leg above: Mark only builds the cmd, so the mark
			// has not been issued yet and this record cannot lose the
			// race against Slack's thread_marked broadcast. A nil cmd
			// means no mark, hence no echo to suppress.
			a.selfThreadMarks.record(selfMarkKey{
				channelID: pt.channelID, threadTS: pt.threadTS, ts: pt.ts,
			})
			cmds = append(cmds, c)
		}
	}
	if len(cmds) == 0 {
		return nil
	}
	return tea.Batch(cmds...)
}

// userNameFor returns the display name for a Slack user ID, falling back
// to the raw ID when the names map has no entry. Returns empty string for
// an empty userID.
func (a *App) userNameFor(userID string) string {
	if userID == "" {
		return ""
	}
	if n, ok := a.userNames[userID]; ok && n != "" {
		return n
	}
	return userID
}

// SetLoadingWorkspaces seeds the startup overlay. Called from
// cmd/slk/main.go at program start. Delegates to workspaceBootstrap;
// kept as an App method for backwards-compatible wiring.
func (a *App) SetLoadingWorkspaces(names []string) {
	a.bootstrap.SetWorkspaces(names)
}

// spinnerGlyph returns the current spinner character for both the
// bootstrap overlay and the messages-pane in-channel spinner. Sourced
// from styles.SpinnerChars indexed by the shared spinnerFrame counter.
func (a *App) spinnerGlyph() string {
	return string(styles.SpinnerChars[a.spinnerFrame])
}

// SetInitialLastReadTS sets the last read timestamp for the initial channel load.
func (a *App) SetInitialLastReadTS(ts string) {
	a.messagepane.SetLastReadTS(ts)
}

// Setters for external use (wiring services)
func (a *App) SetWorkspaces(items []workspace.WorkspaceItem) {
	a.workspaceRail.SetItems(items)
	a.workspaceRail.RefreshUnreads()
	a.workspaceItems = items
	a.syncWorkspaceFinder()
	a.syncStatusWorkspace()
}

// syncWorkspaceFinder rebuilds the workspace finder's items from the
// rail, carrying its unread flags. Like the rail, the active workspace
// never shows a dot: its unreads are already in the sidebar.
func (a *App) syncWorkspaceFinder() {
	active := a.workspaceRail.SelectedID()
	var finderItems []workspacefinder.Item
	for _, ws := range a.workspaceRail.Items() {
		finderItems = append(finderItems, workspacefinder.Item{
			ID:        ws.ID,
			Name:      ws.Name,
			Initials:  ws.Initials,
			HasUnread: ws.HasUnread && ws.ID != active,
		})
	}
	a.workspaceFinder.SetItems(finderItems)
}

// SetChannels updates sidebar membership and #-channel autocomplete.
// Mention names also include learned non-member channels, which survive
// membership refreshes; known sidebar names take precedence over them.
func (a *App) SetChannels(items []sidebar.ChannelItem) {
	a.setChannels(items, a.channelNames)
}

// setChannels merges membership into a copied mention snapshot. Workspace
// activation supplies only the incoming snapshot, discarding outgoing names.
func (a *App) setChannels(items []sidebar.ChannelItem, knownNames map[string]string) {
	a.sidebar.SetItems(items)
	// Item swaps carry star state (a star echo's section refresh, a
	// mute refresh); the header glyph follows the active channel.
	a.syncHeaderStar()
	// Room topics and renames also arrive through item swaps (live
	// sync); keep every open window's header in step.
	a.presence.syncChannelHeaders(a)
	a.channelPickItems = items
	names := maps.Clone(knownNames)
	if names == nil {
		names = make(map[string]string, len(items))
	}
	types := make(map[string]string, len(items))
	for _, ch := range items {
		// Skip entries with empty names (defensive -- they'd never
		// match a typed query and would clutter the empty-query view).
		if ch.Name == "" {
			continue
		}
		names[ch.ID] = ch.Name
		types[ch.ID] = ch.Type
	}
	a.pushChannelPicks()
	a.setChannelNames(names)
	a.activityView.SetChannelTypes(types)
}

// setChannelNames fans out a UI-owned snapshot. Callers must not mutate a
// previously published map: list setters compare contents to invalidate caches.
func (a *App) setChannelNames(names map[string]string) {
	a.channelNames = names
	for _, m := range a.allWinModels() {
		m.SetChannelNames(names)
	}
	a.threadPanel.SetChannelNames(names)
	a.threadsView.SetChannelNames(names)
	a.activityView.SetChannelNames(names)
	// The Home tab renders channel and user mentions through the same
	// names; its cached frame must not outlive them.
	a.appHome.Invalidate()
}

// pushChannelPicks gives both composers the "#" autocomplete list built
// from channelPickItems. Only the suggestions are filtered: the name map
// the panes render with keeps every conversation.
func (a *App) pushChannelPicks() {
	hidden := a.hiddenUsers()
	picks := make([]channelpicker.Channel, 0, len(a.channelPickItems))
	for _, ch := range a.channelPickItems {
		if ch.Name == "" || core.IsHiddenPeerConversation(ch.Type, ch.DMUserID, hidden) {
			continue
		}
		picks = append(picks, channelpicker.Channel{
			ID:   ch.ID,
			Name: ch.Name,
			Type: ch.Type,
		})
	}
	a.compose.SetChannels(picks)
	a.threadCompose.SetChannels(picks)
}

// SetChannelService wires the App's ChannelService collaborator
// (Slack channels API + local cache + session bookkeeping). Build
// one via NewChannelService from a ChannelServiceFuncs bundle.
func (a *App) SetChannelService(s core.ChannelService) {
	if s == nil {
		s = noopChannelService
	}
	a.channels = s
}

// SetSearchService injects the search backend (wired by cmd/slk).
// Build one via NewSearchService from a SearchServiceFuncs bundle.
func (a *App) SetSearchService(s core.SearchService) {
	if s == nil {
		s = noopSearchService
	}
	a.searchSvc = s
}

// clearActiveSearch removes in-channel search state: highlights,
// status segment, prompt buffer. It also invalidates any in-flight
// query by bumping the generation counter. Always runs unguarded:
// the status segment can be set without active state (e.g. the
// "no matches" text), and the Set* calls below are no-ops when
// already clear.
func (a *App) clearActiveSearch() {
	a.search = nil
	a.searchInput = ""
	a.searchGen++
	a.messagepane.SetSearchTerms(nil)
	a.statusbar.SetSearch("")
}

// SetMessageService wires the App's MessageService collaborator
// (send / forward / edit / delete / mark-unread / permalink). Build one via
// NewMessageService from a MessageServiceFuncs bundle.
func (a *App) SetMessageService(s core.MessageService) {
	if s == nil {
		s = noopMessageService
	}
	a.messageSvc = s
}

// SetFileService wires attachment uploads (submitting with Ctrl+V
// attachments) and downloads (the `d` keybinding).
func (a *App) SetFileService(s core.FileService) {
	a.files = s
}

// SetClipboardAvailable reports whether native clipboard reads initialized
// successfully. It controls Ctrl+V smart-paste only; OSC 52 writes remain
// available in headless and CGO-free environments.
func (a *App) SetClipboardAvailable(ok bool) {
	a.clipboardAvailable = ok
}

// SetComposeVimMode turns on the composers' vi normal mode
// (compose.vim_mode).
func (a *App) SetComposeVimMode(on bool) {
	a.composeVim = on
}

// SetComposeEditor sets Ctrl+E's resolved editor argv (see editor.go).
func (a *App) SetComposeEditor(editor []string) {
	a.composeEditor = editor
}

// SetTypedUserIDs lets the new-message picker (Ctrl+N) start a DM
// with a complete user ID typed into it, for engines whose users can
// be messaged without being known first (Matrix).
func (a *App) SetTypedUserIDs(on bool) {
	a.newMessagePicker.SetTypedUserIDs(on)
}

// SetStayInInsertAfterSend sets the [compose] stay_in_insert_after_send
// option: whether Enter leaves the composer focused in insert mode
// after a send. Off by default.
func (a *App) SetStayInInsertAfterSend(b bool) {
	a.stayInInsertAfterSend = b
}

// SetEnterKeepsFocus sets the [sidebar] enter_keeps_focus option: Enter
// in the sidebar or the workspace rail opens the row but leaves focus
// there, instead of moving it to the messages pane, and Enter on a
// message opens its thread with focus left on the messages.
func (a *App) SetEnterKeepsFocus(b bool) {
	a.enterKeepsFocus = b
}

// SetClickOpensThread sets the [appearance] click_opens_thread option:
// when off, a plain click on a message selects it without opening its
// thread.
func (a *App) SetClickOpensThread(b bool) {
	a.clickOpensThread = b
}

// SetWorkspacePickerVimKeys sets the [general] workspace_picker_vim_keys
// option: the :ws picker opens navigating with j/k, and / filters.
func (a *App) SetWorkspacePickerVimKeys(b bool) {
	a.workspaceFinder.SetVimKeys(b)
}

// SetEditorService wires Ctrl+E's temp file and editor process. nil
// restores the no-op.
func (a *App) SetEditorService(s core.EditorService) {
	if s == nil {
		s = noopEditorService
	}
	a.editor = s
}

// SetDesktopService wires the host OS integration. nil restores the no-op.
func (a *App) SetDesktopService(s core.DesktopService) {
	if s == nil {
		s = noopDesktopService
	}
	a.desktop = s
}

// SetClipboardWriter supplies the host's copy command factory. Tests can also
// use it to capture copied text. Pass nil to restore tea.SetClipboard.
func (a *App) SetClipboardWriter(fn clipboardWriter) {
	if fn == nil {
		a.clipboardWrite = defaultClipboardWriter
		return
	}
	a.clipboardWrite = fn
}

// SetThreadService wires the App's ThreadService collaborator
// (fetch / mark / reply / list-fetch + parent-channel last-read).
// Build one via NewThreadService from a ThreadServiceFuncs bundle.
func (a *App) SetThreadService(s core.ThreadService) {
	if s == nil {
		s = noopThreadService
	}
	a.threads = s
}

// SetActivityService wires the App's ActivityService collaborator
// (Slack Activity-feed fetch). Build one via core.NewActivityService.
func (a *App) SetActivityService(s core.ActivityService) {
	if s == nil {
		s = noopActivityService
	}
	a.activity = s
}

// SetUnreadService wires the read state the sidebar and workspace rail
// render. Must be set before the first render for unread dots to appear.
func (a *App) SetUnreadService(s core.UnreadService) {
	a.unreadChannelIDs = nil
	if s == nil {
		a.sidebar.SetReadStateReader(nil)
		a.workspaceRail.SetUnreadReader(nil)
		return
	}
	a.sidebar.SetReadStateReader(s.ChannelReadStates)
	a.workspaceRail.SetUnreadReader(s.UnreadWorkspaces)
}

func (a *App) SetChannelFinderItems(items []core.ChannelFinderItem) {
	a.channelFinder.SetItems(items)
}

// SetAvatarService wires the rendered avatars shown beside messages.
// A core.SixelAvatarService also draws them as sixel images.
func (a *App) SetAvatarService(s core.AvatarService) {
	var fn, replyFn messages.AvatarFunc
	var sixelFn messages.SixelAvatarFunc
	if s != nil {
		fn, replyFn = s.Avatar, s.ReplyAvatar
		if sx, ok := s.(core.SixelAvatarService); ok {
			sixelFn = sx.SixelAvatar
		}
	}
	a.avatarFn, a.replyAvatarFn, a.sixelAvatarFn = fn, replyFn, sixelFn
	for _, m := range a.allWinModels() {
		m.SetAvatarFunc(fn)
		m.SetSixelAvatarFunc(sixelFn)
		m.SetReplyAvatarFunc(a.replyAvatarFunc())
	}
	a.threadPanel.SetAvatarFunc(fn)
	a.threadPanel.SetSixelAvatarFunc(sixelFn)
}

// SetReplyAvatars switches the reply row under thread parents to Slack's
// look: the repliers' avatars, then "N replies" ([appearance]
// reply_avatars). Needs the avatar service.
func (a *App) SetReplyAvatars(enabled bool) {
	a.replyAvatars = enabled
	for _, m := range a.allWinModels() {
		m.SetReplyAvatarFunc(a.replyAvatarFunc())
	}
}

// replyAvatarFunc is the reply-row avatar source, nil when reply_avatars
// is off or there is no avatar service.
func (a *App) replyAvatarFunc() messages.AvatarFunc {
	if !a.replyAvatars {
		return nil
	}
	return a.replyAvatarFn
}

// SetColoredUsernames enables or disables deterministic per-user coloring
// of usernames across all message panes and the thread panel.
func (a *App) SetColoredUsernames(enabled bool) {
	for _, m := range a.allWinModels() {
		m.SetColoredUsernames(enabled)
	}
	a.threadPanel.SetColoredUsernames(enabled)
}

// SetCompact enables or disables the compact view
func (a *App) SetCompact(enabled bool) {
	a.compact = enabled
	styles.ApplyCompact(enabled)
	for _, m := range a.allWinModels() {
		m.SetCompact(enabled)
	}
	a.threadPanel.SetCompact(enabled)
	a.invalidateAllWinModelCaches()
	a.threadPanel.InvalidateCache()
	a.sidebar.InvalidateCache()
	a.compose.RefreshStyles()
	a.threadCompose.RefreshStyles()
}

// SetThreadAvatars draws avatars in the thread panel too, when the avatar
// service is set ([appearance] thread_avatars).
func (a *App) SetThreadAvatars(enabled bool) {
	a.threadPanel.SetShowAvatars(enabled)
}

// SetImageContext configures the inline-image rendering pipeline on the
// messages pane. Should be called once at startup, before the first
// View(). Pass a zero-valued ImageContext to disable inline rendering.
func (a *App) SetImageContext(ctx imgrender.ImageContext) {
	a.imageCtx = ctx
	for _, m := range a.allWinModels() {
		m.SetImageContext(ctx)
	}
	a.threadPanel.SetImageContext(ctx)
}

// SetSixelFrameStore wires the shared frame store used to correlate
// every published sixel frame with the Bubble Tea frame that flushes.
// The store is created in main and shared with FrameOutput; without it
// the App still renders but publishes nothing.
func (a *App) SetSixelFrameStore(frames *imgpkg.SixelFrameStore) {
	a.sixelFrames = frames
}

// SetEmojiContext forwards the emoji rendering context to both the
// messages pane and the thread pane. They each hold their own copy
// because they have independent render caches and call paths.
// Subsequent CustomEmojisLoadedMsg dispatches update the customs map
// via App.SetCustomEmoji which calls back into both panes' emojiCtx.
//
// Phase 8 extends this to the picker; Phase 9 to autocomplete. The
// sidebar takes it for section header and DM status emoji, the channel
// finder for DM status emoji.
func (a *App) SetEmojiContext(ctx messages.EmojiContext) {
	a.emojiCtx = ctx
	for _, m := range a.allWinModels() {
		m.SetEmojiContext(ctx)
	}
	a.threadPanel.SetEmojiContext(ctx)
	a.sidebar.SetEmojiContext(ctx)
	a.channelFinder.SetEmojiContext(ctx)
	a.activityView.SetEmojiContext(ctx)
	a.presenceMenu.SetEmojiContext(ctx)
	a.reactionPicker.SetEmojiContext(reactionpicker.EmojiContext{
		PlaceCtx: ctx.PlaceCtx,
		Cells:    ctx.Cells,
		Customs:  ctx.Customs,
	})
	a.compose.SetEmojiContext(emojipicker.EmojiContext{
		PlaceCtx: ctx.PlaceCtx,
		Cells:    ctx.Cells,
		Customs:  ctx.Customs,
	})
	a.threadCompose.SetEmojiContext(emojipicker.EmojiContext{
		PlaceCtx: ctx.PlaceCtx,
		Cells:    ctx.Cells,
		Customs:  ctx.Customs,
	})
}

// SetImageFetcher records the image fetcher so the preview overlay can
// fetch large thumbs on demand. Called once at startup from main.go.
func (a *App) SetImageFetcher(f core.ImageFetcher) {
	a.imageFetcher = f
}

// SetImageProtocol records the active terminal image protocol detected
// at startup so the preview overlay can render itself with the right
// renderer (kitty / sixel / halfblock / off).
func (a *App) SetImageProtocol(p imgpkg.Protocol) {
	a.imgProtocol = p
}

// openImagePreviewCmd looks up the (channel, ts, attIdx) attachment in
// the active messages pane, picks the largest available thumb, and
// returns a tea.Cmd that asynchronously fetches it; on completion the
// cmd dispatches a previewLoadedMsg (or previewErrorMsg) which Update
// turns into an open Preview overlay. Returns nil for any condition
// that makes the open a no-op (no fetcher, attachment missing, no
// thumbs, mismatched channel, etc.).
func (a *App) openImagePreviewCmd(channel, ts string, attIdx int) tea.Cmd {
	return a.previewFetchCmd(channel, ts, attIdx, false)
}

// cycleImagePreviewCmd loads a sibling image (delta = -1 for prev,
// +1 for next; wraps around) into the existing preview overlay. The
// resulting previewLoadedMsg has isCycle = true so the Update arm
// swaps the image rather than constructing a new overlay. No-op when
// the active preview has only one sibling.
func (a *App) cycleImagePreviewCmd(channel, ts string, currentIdx, delta int) tea.Cmd {
	if a.imageFetcher == nil {
		return nil
	}
	msgItem, ok := a.findMessageInActiveChannel(channel, ts)
	if !ok {
		return nil
	}
	imageIdxs := imageAttachmentIndices(msgItem.Attachments)
	if len(imageIdxs) <= 1 {
		return nil
	}
	// Find currentIdx's position within the image-only list and step.
	pos := -1
	for i, idx := range imageIdxs {
		if idx == currentIdx {
			pos = i
			break
		}
	}
	if pos < 0 {
		// currentIdx isn't an image attachment? Treat as start.
		pos = 0
	}
	pos = (pos + delta + len(imageIdxs)) % len(imageIdxs)
	nextAttIdx := imageIdxs[pos]
	// A sibling the load policy holds back is not fetched silently. The
	// gated fetch would be refused, and previewErrorMsg only dismisses a
	// *loading* overlay, so the image already on screen would stay up
	// with no explanation. Ask instead, as the first open does
	// (imagepreview.go), closing the preview first so the prompt is not
	// drawn underneath it. Approving reopens it on this sibling, so the
	// closing is invisible to a user who says yes.
	if previewHeld(a.imageCtx.Policy, msgItem, nextAttIdx) {
		a.preview.Close()
		return a.promptLoadImagesForPreview(msgItem, messages.OpenImagePreviewMsg{
			Channel: channel, TS: ts, AttIdx: nextAttIdx,
		})
	}
	return a.previewFetchCmd(channel, ts, nextAttIdx, true)
}

// previewFetchCmd is the shared helper for opening / cycling. cycle
// determines whether the resulting previewLoadedMsg is treated as a
// fresh open or an in-place image swap.
func (a *App) previewFetchCmd(channel, ts string, attIdx int, cycle bool) tea.Cmd {
	if a.imageFetcher == nil {
		return nil
	}
	msgItem, ok := a.findMessageInActiveChannel(channel, ts)
	if !ok {
		return nil
	}
	if attIdx < 0 || attIdx >= len(msgItem.Attachments) {
		return nil
	}
	att := msgItem.Attachments[attIdx]
	if att.FileID == "" || len(att.Thumbs) == 0 {
		return nil
	}

	// Pick the largest available thumb for preview quality.
	var largest messages.ThumbSpec
	for _, t := range att.Thumbs {
		if max(t.W, t.H) > max(largest.W, largest.H) {
			largest = t
		}
	}
	if largest.URL == "" {
		return nil
	}

	// Compute sibling-count / sibling-index over IMAGE attachments only,
	// so the (i/N) caption ignores non-image siblings (e.g. PDFs).
	imageIdxs := imageAttachmentIndices(msgItem.Attachments)
	sibCount := len(imageIdxs)
	sibIndex := 0
	for i, idx := range imageIdxs {
		if idx == attIdx {
			sibIndex = i
			break
		}
	}

	fetcher := a.imageFetcher
	name := att.Name
	fileID := att.FileID
	url := largest.URL
	target := image.Pt(largest.W, largest.H)
	return func() tea.Msg {
		res, err := fetcher.Fetch(context.Background(), imgpkg.FetchRequest{
			Key:    fileID + "-preview",
			URL:    url,
			Target: target,
			Gated:  true,
		})
		if err != nil {
			return previewErrorMsg{Err: err}
		}
		return previewLoadedMsg{
			Name:         name,
			FileID:       fileID,
			Img:          res.Img,
			Path:         res.Source,
			SiblingCount: sibCount,
			SiblingIndex: sibIndex,
			isCycle:      cycle,
		}
	}
}

// previewMetaForOpen returns the (name, sibCount, sibIndex) needed to
// construct a loading-state Preview for the given (channel, ts, attIdx).
// Used to open the overlay synchronously, before the fetch completes,
// so the user sees immediate feedback.
//
// Returns ("", 1, 0) defaults for any miss; callers won't display the
// loading overlay in that case anyway because openImagePreviewCmd
// returns nil.
func (a *App) previewMetaForOpen(channel, ts string, attIdx int) (name string, sibCount, sibIndex int) {
	msgItem, ok := a.findMessageInActiveChannel(channel, ts)
	if !ok {
		return "", 1, 0
	}
	if attIdx < 0 || attIdx >= len(msgItem.Attachments) {
		return "", 1, 0
	}
	imageIdxs := imageAttachmentIndices(msgItem.Attachments)
	sibCount = len(imageIdxs)
	if sibCount == 0 {
		sibCount = 1
	}
	for i, idx := range imageIdxs {
		if idx == attIdx {
			sibIndex = i
			break
		}
	}
	return msgItem.Attachments[attIdx].Name, sibCount, sibIndex
}

// imageAttachmentIndices returns the indices into atts of attachments
// with Kind == "image" and a non-empty FileID. Order preserved.
func imageAttachmentIndices(atts []messages.Attachment) []int {
	out := make([]int, 0, len(atts))
	for i, a := range atts {
		if a.Kind == "image" && a.FileID != "" {
			out = append(out, i)
		}
	}
	return out
}

// findMessageInActiveChannel returns the MessageItem with the matching TS
// in the messages pane (channel) or thread panel, gated on the supplied
// channel ID matching either pane's active channel. Returns ok=false if
// nothing matches. Used by the preview-open path to resolve the
// attachment metadata for a click / `O` keystroke.
func (a *App) findMessageInActiveChannel(channel, ts string) (messages.MessageItem, bool) {
	if channel == a.activeChannelID {
		for _, m := range a.messagepane.Messages() {
			if m.TS == ts {
				return m, true
			}
		}
	}
	if a.threadVisible && channel == a.threadPanel.ChannelID() {
		if parent := a.threadPanel.ParentMsg(); parent.TS == ts {
			return parent, true
		}
		for _, r := range a.threadPanel.Replies() {
			if r.TS == ts {
				return r, true
			}
		}
	}
	return messages.MessageItem{}, false
}

// openInSystemViewerCmd asynchronously launches the OS-native image
// viewer for path. Uses xdg-open on Linux, open on macOS, and
// rundll32 on Windows. Errors are logged and otherwise silent — the
// overlay is already closed by the time this runs.
func (a *App) openInSystemViewerCmd(path string) tea.Cmd {
	desktop := a.desktop
	return func() tea.Msg {
		if path == "" {
			return nil
		}
		if err := desktop.Open(path); err != nil {
			log.Printf("system viewer launch failed: %v", err)
		}
		return nil
	}
}

// openURLCmd asynchronously launches the OS default browser for url.
// Same launcher matrix as openInSystemViewerCmd (xdg-open / open /
// rundll32). A failed launch surfaces a toast — unlike the image
// viewer, the user otherwise gets no feedback at all.
func (a *App) openURLCmd(url string) tea.Cmd {
	desktop := a.desktop
	return func() tea.Msg {
		if url == "" {
			return nil
		}
		if err := desktop.Open(url); err != nil {
			log.Printf("browser launch failed: %v", err)
			return ToastMsg{Text: "Failed to open link"}
		}
		return nil
	}
}

// downloadFileCmd downloads att to the temp download dir and opens it
// in the OS default app. Runs async; the user gets a toast either way.
func (a *App) downloadFileCmd(att messages.Attachment) tea.Cmd {
	files := a.files
	return func() tea.Msg {
		if files == nil {
			return downloadFileResultMsg{Name: att.Name, Text: "File downloads unavailable", Failed: true}
		}
		path, err := files.Download(context.Background(), att.DownloadURL, att.Name)
		if err != nil {
			log.Printf("file download failed: %v", err)
			return downloadFileResultMsg{Name: att.Name, Text: "Download failed: " + att.Name, Failed: true}
		}
		if err := a.desktop.Open(path); err != nil {
			log.Printf("file open failed: %v", err)
			return downloadFileResultMsg{Name: att.Name, Text: "Failed to open " + att.Name, Failed: true}
		}
		return downloadFileResultMsg{Name: att.Name, Text: "Downloaded " + att.Name}
	}
}

// SetUserNames passes the user ID -> display name map to the message pane for mention resolution.
func (a *App) SetUserNames(names map[string]string) {
	a.userNames = names
	a.threadsView.SetUserNames(names)
	a.activityView.SetUserNames(names)
	a.appHome.Invalidate()
	for _, m := range a.allWinModels() {
		m.SetUserNames(names)
	}
	a.threadPanel.SetUserNames(names)

	a.publishMentionUsers()
}

// publishMentionUsers rebuilds the mention picker's candidate list from
// the current name map and hands it to both composers.
//
// A name can be resolved after the workspace snapshot (a message author
// the engine met later); the panes patch that name in place, but the
// picker held a frozen copy until the next workspace switch, so typing
// the name found nobody. Every path that changes the map must publish
// again.
//
// Deactivated users are marked, not dropped: compose leaves them out of
// the suggestions but still translates a hand-typed "@Name", and names
// keeps them so old messages still render their authors.
func (a *App) publishMentionUsers() {
	hidden := a.hiddenUsers()
	users := make([]mentionpicker.User, 0, len(a.userNames))
	for id, displayName := range a.userNames {
		users = append(users, mentionpicker.User{
			ID:          id,
			DisplayName: displayName,
			Username:    a.userHandles[id],
			IsExternal:  a.externalUsers[id],
			Deactivated: hidden[id],
		})
	}
	a.compose.SetUsers(users)
	a.threadCompose.SetUsers(users)
}

// SetUserGroups passes the active workspace's usergroup map to every
// surface that renders, previews, or composes usergroup mentions.
func (a *App) SetUserGroups(groups map[string]string) {
	a.userGroups = usergroups.Copy(groups)
	a.threadsView.SetUserGroups(a.userGroups)
	for _, m := range a.allWinModels() {
		m.SetUserGroups(a.userGroups)
	}
	a.threadPanel.SetUserGroups(a.userGroups)
	a.compose.SetUserGroups(a.userGroups)
	a.threadCompose.SetUserGroups(a.userGroups)
}

// seedNewMessagePicker snapshots the current workspace's user list
// into the new-message picker and configures the self-exclusion.
// Called when ModeNewMessage is entered so the modal always sees a
// fresh view of the workspace.
//
// User-list shape:
//   - DisplayName from a.userNames (the workspace display name map).
//   - Username falls back to DisplayName — there is no separate
//     userID->handle map on App today. The picker uses Username
//     only for filter matching, so this fallback degrades
//     gracefully: queries against the display name still hit.
//   - IsExternal from a.externalUsers.
//   - Recency is left at 0 (alphabetical order; recency wiring is a
//     follow-up that needs WorkspaceContext.LastVisitedByChannel
//     plumbed in).
//   - Deactivated users are excluded while the option is on. The picker
//     is seeded on open, so it needs no live refilter.
//   - Self (a.currentUserID) is excluded both at slice-build time
//     and via SetCurrentUserID (belt-and-suspenders).
func (a *App) seedNewMessagePicker() {
	a.newMessagePicker.SetCurrentUserID(a.currentUserID)
	a.newMessagePicker.SetUsers(a.newMessagePickerUsers())
}

// newMessagePickerUsers builds the picker's rows with each person's
// current presence. The sidebar answers all of them in one pass, so a
// large workspace does not rescan its conversation list per person.
func (a *App) newMessagePickerUsers() []newmessagepicker.User {
	users := make([]newmessagepicker.User, 0, len(a.userNames))
	hidden := a.hiddenUsers()
	ids := make([]string, 0, len(a.userNames))
	for id := range a.userNames {
		if id == a.currentUserID || hidden[id] {
			continue
		}
		ids = append(ids, id)
	}
	presence := a.sidebar.DisplayPresenceFor(ids, time.Now())
	for _, id := range ids {
		users = append(users, newmessagepicker.User{
			ID:          id,
			DisplayName: a.userNames[id],
			Username:    a.userNames[id], // see scoping note; replaceable when a handle map lands
			IsExternal:  a.externalUsers[id],
			Presence:    presence[id],
		})
	}
	return users
}

// refreshNewMessagePickerPresence re-seeds an open new-message picker
// when presence, DND or a custom status changes, so its rows do not
// freeze at the values captured when it opened.
func (a *App) refreshNewMessagePickerPresence() {
	if !a.newMessagePicker.IsVisible() {
		return
	}
	a.newMessagePicker.RefreshUsers(a.newMessagePickerUsers())
}

// openDMFinder opens the new-message picker in its Find a DM variant.
// The sidebar's search row calls it; Ctrl+N keeps the normal variant.
func (a *App) openDMFinder() {
	// A conversation open still in flight (a /msg's, a link's) would
	// close the finder when its reply lands. Cancel it first, as Enter
	// on the normal picker does.
	if a.openingConversation() {
		a.newMessageCancelled = true
		a.abandonMsgPrefill()
	}
	// The preview swallows the picker's search keys and h/l, so close it
	// before the finder takes over the screen.
	if a.preview.Active() {
		a.preview.Close()
	}
	a.seedNewMessagePicker()
	a.newMessagePicker.SetFinder(true)
	a.newMessagePicker.Open()
	a.SetMode(ModeNewMessage)
}

// SetExternalUsers replaces the set of user IDs known to be Slack
// Connect / shared-channel guests. Sticky: subsequent SetUserNames
// calls consult this map when building mention-picker entries.
// Pass an empty map (or nil) to clear.
func (a *App) SetExternalUsers(externalIDs map[string]bool) {
	if externalIDs == nil {
		externalIDs = map[string]bool{}
	}
	a.externalUsers = externalIDs
	if len(a.userNames) > 0 {
		a.SetUserNames(a.userNames)
	}
}

// SetChannelMembership publishes one snapshot shared by both compose pickers.
func (a *App) SetChannelMembership(channelID string, memberIDs []string) {
	a.memberships.Set(channelID, memberIDs)
	a.compose.RefreshChannelMembership(channelID)
	a.threadCompose.RefreshChannelMembership(channelID)
}

// SetCustomEmoji rebuilds the emoji entry list (built-ins + the active
// workspace's customs) and pushes it into both compose boxes. Also
// updates the messages pane's emoji-image context so newly-known
// custom emoji URLs become resolvable on the next render.
func (a *App) SetCustomEmoji(customs map[string]string) {
	entries := emoji.BuildEntries(customs)
	a.compose.SetEmojiEntries(entries)
	a.threadCompose.SetEmojiEntries(entries)
	if a.reactionPicker != nil {
		a.reactionPicker.SetCustomEmoji(customs)
	}
	// Update all panes' emoji-image context so newly-known custom
	// emoji URLs become resolvable on the next render.
	a.emojiCustoms = customs
	for _, m := range a.allWinModels() {
		m.SetEmojiCustoms(customs)
	}
	a.threadPanel.SetEmojiCustoms(customs)
	a.sidebar.SetEmojiCustoms(customs)
	a.channelFinder.SetEmojiCustoms(customs)
	a.activityView.SetEmojiCustoms(customs)
	a.presenceMenu.SetEmojiCustoms(customs)
	a.reactionPicker.SetEmojiCustoms(customs)
	// Compose autocomplete dropdowns (main + thread) also need the
	// customs map for View()-time URL resolution; without this, custom
	// emoji rows fall back to the placeholder glyph. See
	// emojipicker.Model.SetEmojiCustoms for context.
	a.compose.SetEmojiCustoms(customs)
	a.threadCompose.SetEmojiCustoms(customs)
}

// SetInitialChannel sets the active channel and its messages before the TUI starts.
func (a *App) SetInitialChannel(channelID, channelName string, msgs []messages.MessageItem) {
	a.activeChannelID = channelID
	a.messagepane.SetChannelID(channelID)
	a.messagepane.SetChannel(channelName, "")
	a.syncHeaderStar()
	a.messagepane.SetMessages(msgs)
	a.compose.SetChannel(channelName)
	a.compose.SetActiveChannel(channelID)
	a.compose.SetDraftContext(a.activeTeamID, channelID, "")
	a.statusbar.SetChannel(channelName)
}

// SetReactionService wires the App's ReactionService collaborator.
// The supplied service handles both reaction add/remove and frecent
// emoji bookkeeping; build one via NewReactionService from
// internal/ui/services.go.
func (a *App) SetReactionService(r core.ReactionService) {
	if r == nil {
		r = noopReactionService
	}
	a.reactions = r
	a.refreshEmojiFrecency()
}

// SetInteractionService wires the service the action dialog presses
// buttons through. A nil s restores the no-op, whose presses fail with
// errors.ErrUnsupported and so surface as a toast.
func (a *App) SetInteractionService(s core.InteractionService) {
	if s == nil {
		s = noopInteractionService
	}
	a.interactions = s
}

// SetCommandService wires the service slash commands run through. A nil s
// restores the no-op, whose runs fail with errors.ErrUnsupported and so
// surface as a toast.
func (a *App) SetCommandService(s core.CommandService) {
	if s == nil {
		s = noopCommandService
	}
	a.commandSvc = s
}

// SetAppHomeService wires the service that fetches an app DM's Home tab
// and presses its buttons. A nil s restores the no-op, which reports no
// Home tab and refuses presses.
func (a *App) SetAppHomeService(s core.AppHomeService) {
	if s == nil {
		s = noopAppHomeService
	}
	a.appHomeSvc = s
}

// SetAppViewService wires the service that refreshes an app modal and
// presses its buttons. A nil s restores the no-op, which refuses both.
func (a *App) SetAppViewService(s core.AppViewService) {
	if s == nil {
		s = noopAppViewService
	}
	a.appViewSvc = s
}

// SetProfileService wires the App's ProfileService collaborator, used
// by the K-opened user-profile dialog. A nil s restores the no-op
// default, so a caller can pass through cmd/slk's wiring unconditionally.
func (a *App) SetProfileService(s core.ProfileService) {
	if s == nil {
		s = noopProfileService
	}
	a.profileSvc = s
}

func (a *App) SetCurrentUserID(userID string) {
	a.currentUserID = userID
	a.threadsView.SetSelfUserID(userID)
	a.activityView.SetSelfUserID(userID)
	for _, m := range a.allWinModels() {
		m.SetCurrentUser(userID)
	}
	a.threadPanel.SetCurrentUser(userID)
}

// SetSelfUserGroups passes the usergroups the current user belongs to
// to the panes that highlight messages mentioning the user.
func (a *App) SetSelfUserGroups(groups map[string]bool) {
	a.selfGroups = maps.Clone(groups)
	for _, m := range a.allWinModels() {
		m.SetSelfUserGroups(a.selfGroups)
	}
	a.threadPanel.SetSelfUserGroups(a.selfGroups)
}

// SetNowTimestampFormatter wires the formatter used to render the
// Timestamp field of an optimistic instant-display message. main.go
// passes a closure that uses cfg.Appearance.TimestampFormat so the
// placeholder's time renders identically to the surrounding messages.
func (a *App) SetNowTimestampFormatter(fn func() string) {
	a.nowTimestampFormatter = fn
}

// nowFormatted returns the current time rendered via the configured
// formatter, falling back to a sensible default when none is wired
// (e.g. in tests).
func (a *App) nowFormatted() string {
	if a.nowTimestampFormatter != nil {
		return a.nowTimestampFormatter()
	}
	return time.Now().Format("3:04 PM")
}

// ActiveChannelID returns the ID of the currently viewed channel.
func (a *App) ActiveChannelID() string {
	return a.activeChannelID
}

// SetWorkspaceService wires workspace switching.
func (a *App) SetWorkspaceService(s core.WorkspaceService) {
	a.workspaceSvc = s
}

// SetWorkspaceActivated sets a function to call on the Update goroutine
// whenever a workspace comes on screen, before anything is fetched for
// it. cmd/slk uses it to install the services of the account owning the
// workspace.
//
// Services can therefore change between two Updates: a tea.Cmd must use
// the service its reducer read, not read the App's field when it runs.
// TestDeferredWorkCapturesItsServices checks that.
func (a *App) SetWorkspaceActivated(fn func(teamID string)) { a.workspaceActivated = fn }

// setActiveTeam records the workspace on screen.
func (a *App) setActiveTeam(teamID string) {
	a.activeTeamID = teamID
	if a.workspaceActivated != nil {
		a.workspaceActivated(teamID)
	}
}

// switchWorkspace returns the command that switches to teamID. Every
// switch goes through here, because it first saves a theme a cycle
// left pending. The command reads the target workspace's theme, and
// the target can be the workspace that pending theme belongs to.
func (a *App) switchWorkspace(teamID string) tea.Cmd {
	a.SavePendingTheme()
	switcher := a.workspaceSvc
	return func() tea.Msg {
		return switcher.Switch(teamID)
	}
}

// SetThemeName records the theme startup applied with styles.Apply, so a
// reload of the custom themes before any workspace is ready reapplies it.
// It does not apply the theme.
func (a *App) SetThemeName(name string) {
	a.themeName = name
}

// SetThemeItems sets the available themes for the switcher.
func (a *App) SetThemeItems(names []string) {
	a.themeSwitcher.SetItems(names)
}

// activeTeamName returns the human-readable name of the active workspace,
// falling back to the team ID if no name is known. Used as a label in the
// theme picker header.
func (a *App) activeTeamName() string {
	for _, w := range a.workspaceItems {
		if w.ID == a.activeTeamID {
			if w.Name != "" {
				return w.Name
			}
			return w.ID
		}
	}
	if a.activeTeamID != "" {
		return a.activeTeamID
	}
	return "this workspace"
}

// permalinkBelongsToActiveWorkspace reports whether a parsed archive link
// uses either the active workspace's auth.test domain or a configured alias.
func (a *App) permalinkBelongsToActiveWorkspace(pl slackurl.Permalink) bool {
	if a.permalinkBelongsToTeam(a.activeTeamID, pl) {
		return true
	}
	return a.gridOrgDomainForActive(pl.Subdomain)
}

// gridOrgDomainForActive reports whether subdomain is the domain of the
// Enterprise Grid org workspace the active workspace belongs to. An org
// token's auth.test URL is the domain every workspace on the grid writes
// into its links, so on a member workspace the domain cannot
// distinguish the org's channels from the member's own.
func (a *App) gridOrgDomainForActive(subdomain string) bool {
	if subdomain == "" {
		return false
	}
	enterprise := a.workspaceEnterprise[a.activeTeamID]
	if enterprise == "" || !a.workspaceGridMember[a.activeTeamID] {
		return false
	}
	for teamID, domain := range a.workspaceDomains {
		if domain == subdomain && a.workspaceEnterprise[teamID] == enterprise && !a.workspaceGridMember[teamID] {
			return true
		}
	}
	return false
}

// permalinkBelongsToTeam reports whether pl's subdomain is teamID's
// auth.test domain or one of its configured aliases.
func (a *App) permalinkBelongsToTeam(teamID string, pl slackurl.Permalink) bool {
	if pl.Subdomain == "" || teamID == "" {
		return false
	}
	if domain := a.workspaceDomains[teamID]; domain != "" && pl.Subdomain == domain {
		return true
	}
	for _, domain := range a.permalinkDomains[teamID] {
		if pl.Subdomain == domain {
			return true
		}
	}
	return false
}

// workspaceNameForActive returns the display name of the active workspace
// (empty string if none). Used as the presence menu header.
func (a *App) workspaceNameForActive() string {
	for _, ws := range a.workspaceItems {
		if ws.ID == a.activeTeamID {
			return ws.Name
		}
	}
	return ""
}

// SetSettingsService wires persistence of the theme choice and sidebar width.
func (a *App) SetSettingsService(s core.SettingsService) {
	a.settings = s
}

// SetPresenceService wires setting the user's own status from the presence
// menu and broadcasting typing indicators.
func (a *App) SetPresenceService(s core.PresenceService) {
	a.presenceSvc = s
	if s == nil {
		a.typingOut.SetSender(nil)
		return
	}
	a.typingOut.SetSender(s.SendTyping)
}

// SetThemeOverrides stores the config theme overrides for applying on switch.
func (a *App) SetThemeOverrides(overrides core.Theme) {
	a.themeOverrides = overrides
}

// SetTypingEnabled controls whether typing indicators are shown and sent.
func (a *App) SetTypingEnabled(enabled bool) {
	a.typing.SetEnabled(enabled)
}

// SetHelpFooter sets the attribution line shown at the bottom of the
// help modal (e.g. the version + author credit). Pass "" to clear it.
func (a *App) SetHelpFooter(s string) {
	a.help.SetFooter(s)
}

// SetBuildInfo sets the build identity :version shows.
func (a *App) SetBuildInfo(s string) {
	a.buildInfo = s
}

// SetMouseWheelLines configures the number of lines the viewport scrolls per
// mouse-wheel notch. Values < 1 are coerced to 1 to guarantee scroll progress.
func (a *App) SetMouseWheelLines(n int) {
	if n < 1 {
		n = 1
	}
	a.mouseWheelLines = n
}

// SetMentionPills shows Slack's "Unread mentions" pills on the sidebar
// edges ([sidebar] mention_pills).
func (a *App) SetMentionPills(enabled bool) {
	a.sidebar.SetMentionPills(enabled)
}

// SetSidebarStaleThreshold configures auto-hiding of inactive
// channels in the sidebar. d is the maximum age (since LastReadTS)
// before a channel is hidden; pass 0 to disable.
func (a *App) SetSidebarStaleThreshold(d time.Duration) {
	a.sidebar.SetStaleThreshold(d)
}

// SetRightAlignBadges puts the sidebar's mention badges at the right end
// of their rows ([sidebar] right_align_badges).
func (a *App) SetRightAlignBadges(enabled bool) {
	a.sidebar.SetRightAlignBadges(enabled)
}

// SetChannelIndent indents the sidebar rows under each section header
// ([sidebar] channel_indent).
func (a *App) SetChannelIndent(n int) {
	a.sidebar.SetChannelIndent(n)
}

// SidebarStyle is the [sidebar] look and behaviour switches.
type SidebarStyle struct {
	Slack            bool   // slack_style
	PrivateGlyph     string // private_glyph
	ActiveOnly       bool   // active_only
	MouseResize      bool   // mouse_resize
	SortDMsByRecency bool   // sort_dms_by_recency
	SortChannels     string // sort_channels: auto, recent or alphabetical
}

// SetSidebarStyle applies the [sidebar] switches.
func (a *App) SetSidebarStyle(s SidebarStyle) {
	a.sidebar.SetSlackStyle(s.Slack)
	a.sidebar.SetPrivateGlyph(s.PrivateGlyph)
	a.sidebar.SetActiveOnly(s.ActiveOnly)
	a.sidebar.SetSortDMsByRecency(s.SortDMsByRecency)
	a.sortChannels = s.SortChannels
	a.applyChannelSort()
	a.mouseResize = s.MouseResize
}

// setSlackChannelSort records the active workspace's Slack sidebar sort
// prefs and applies them.
func (a *App) setSlackChannelSort(channelSort string, boostUnreads bool) {
	a.slackChannelSort = channelSort
	a.slackBoostUnreads = boostUnreads
	a.applyChannelSort()
}

// applyChannelSort orders channels by recent activity when [sidebar]
// sort_channels is "recent", or when it is "auto" and the workspace's
// Slack channel_sort pref is "recent". Unread channels go first when
// Slack's boost_unreads pref is on.
func (a *App) applyChannelSort() {
	recent := a.sortChannels == "recent" ||
		(a.sortChannels != "alphabetical" && a.slackChannelSort == "recent")
	a.sidebar.SetChannelSort(recent, a.slackBoostUnreads)
}

// SetFoldedSections restores the sidebar sections folded or unfolded in an
// earlier session and installs save, which is called for each one the user
// toggles from now on.
func (a *App) SetFoldedSections(folded map[string]bool, save func(section string, folded bool)) {
	a.sidebar.SetCollapsedSections(folded)
	a.saveFoldedSection = save
}

// toggleSelectedSection folds or unfolds the section whose header is
// selected in the sidebar, and saves that. False when no header is.
func (a *App) toggleSelectedSection() bool {
	section, _ := a.sidebar.IsSectionHeaderSelected()
	if !a.sidebar.ToggleCollapseSelected() {
		return false
	}
	if a.saveFoldedSection != nil {
		a.saveFoldedSection(section, a.sidebar.IsCollapsed(section))
	}
	return true
}

// SetSidebarStartCollapsed starts every sidebar section collapsed.
func (a *App) SetSidebarStartCollapsed(on bool) {
	a.sidebar.SetStartCollapsed(on)
}

// SetSidebarCatchUp shows a "Catch up" row in the sidebar while other
// conversations are unread.
func (a *App) SetSidebarCatchUp(on bool) {
	a.sidebar.SetCatchUp(on)
}

// SetSidebarShowUnreadInCollapsed keeps unread channels of collapsed
// sidebar sections visible.
func (a *App) SetSidebarShowUnreadInCollapsed(on bool) {
	a.sidebar.SetShowUnreadInCollapsed(on)
}

// renderTypingLine returns the styled typing indicator for the current
// channel (people typing, apps working), or an empty string if there is
// neither. Stays on App because it pulls in messagepane name resolution
// and styles. State and formatting live in internal/ui/typing.go.
func (a *App) renderTypingLine() string {
	if !a.typing.Enabled() {
		return ""
	}
	userIDs := a.typing.UsersExcluding(a.activeChannelID, a.currentUserID)
	botIDs := a.typing.WorkingBots(a.activeChannelID)
	if len(userIDs) == 0 && len(botIDs) == 0 {
		return ""
	}
	// Resolve user IDs to display names
	names := make([]string, 0, len(userIDs))
	for _, uid := range userIDs {
		name := a.messagepane.ResolveUserName(uid)
		if name == "" {
			name = uid
		}
		names = append(names, name)
	}
	botNames := make([]string, 0, len(botIDs))
	for _, id := range botIDs {
		botNames = append(botNames, a.userNameFor(id))
	}
	return styles.TypingIndicator.Render(typingRowText(names, botNames))
}

func (a *App) View() tea.View {
	// Compose regions are recorded per frame by the pane renderers;
	// clear last frame's before any pane decides not to draw one (the
	// threads view replaces the channel pane's compose). First
	// statement so the early-fallback path cannot leave a stale
	// region behind either.
	a.layout.ResetComposeRegions()

	if v, handled := a.renderEarlyFallback(); handled {
		return a.finalizeSixelView(v, nil)
	}

	// Perf instrumentation: wall-clock the main View() path so we can
	// correlate user-visible latency (i / arrow keys / thread open-close)
	// with the cache rebuilds logged from messages.Model.View and
	// thread.Model.View. SLK_DEBUG=1 only; zero cost otherwise.
	var viewPerfStart time.Time
	if debuglog.Enabled() {
		viewPerfStart = time.Now()
	}

	// Resolve per-pane widths/borders. Compute stores horizontal bands
	// for subsequent mouse hit-testing (panelAt). When the thread and
	// channel stack, the pane behind has zero width and is not drawn.
	// View reads App state here; it never writes it.
	frame := a.computeFrame()
	themeVer := styles.Version()

	// If the full-screen image preview is open, the messages and
	// thread regions are skipped (renderMessagesRegion returns ""
	// and the thread-region gate below short-circuits); the
	// preview panel takes their place as a single overlay
	// spanning the combined width. Rail, sidebar, and status row
	// still render normally so the user can see context.
	previewActive := a.preview.Active()

	// A full-screen frame (ComputeFullscreen) gives the rail and the
	// sidebar zero width when they are not the pane shown. Gate on
	// width, not border: compact panes have a zero border.
	var panels []string
	if frame.RailWidth > 0 {
		panels = append(panels, a.renderRail(frame.RailWidth, frame.ContentHeight, themeVer))
	}
	if frame.SidebarWidth > 0 {
		panels = append(panels, a.renderSidebar(frame.SidebarWidth, frame.SidebarBorder, frame.ContentHeight, themeVer))
	}
	if frame.MsgWidth > 0 {
		if s := a.renderWindowsRegion(frame, themeVer, previewActive); s != "" {
			panels = append(panels, s)
		}
	}
	if a.threadVisible && frame.ThreadWidth > 0 && !previewActive {
		panels = append(panels, a.renderThreadRegion(frame, themeVer))
	}
	if previewActive {
		panels = append(panels, a.renderPreviewPanel(frame))
	}

	status := a.renderStatusRow(frame.RailWidth, a.width-frame.RailWidth, themeVer)

	// Compositor memo (Stage A). Skip the JoinHorizontal/JoinVertical
	// re-composite when no overlay/preview is active and the panel
	// inputs are unchanged from the last frame. See the lastScreen
	// field doc on App for why this matters (View() runs per message).
	// Overlay/preview frames are never memoized: overlay content can
	// change without bumping any base-panel version, and the preview
	// panel is rendered fresh (uncached) each frame.
	canMemo := !previewActive && !a.overlayActive()
	var screen string
	memoHit := false
	if canMemo && a.screenMemoMatches(panels, status, a.width, a.height) {
		screen = a.lastScreen
		memoHit = true
	} else {
		// Composite the side-by-side panels. The panels are uniform-width
		// and all exactly frame.ContentHeight rows, so a row-wise concat
		// is byte-identical to lipgloss's JoinHorizontal but skips its
		// per-line grapheme width measurement (a large share of the
		// remaining scroll-frame cost at wide sizes). Fall back to lipgloss
		// if the fast path declines (e.g. a height-clamped pane).
		content, ok := joinPanelsHorizontal(panels, frame.ContentHeight)
		if !ok {
			content = lipgloss.JoinHorizontal(lipgloss.Top, panels...)
		}
		// Stack content over status without re-measuring every content
		// line (lipgloss.JoinVertical's getLines was the other large share
		// of the composite cost). stackContentStatus reproduces lipgloss's
		// left-align padding byte-for-byte; see its doc.
		screen = stackContentStatus(content, status)
		screen = a.applyOverlays(screen)
		screen = a.maybeWrapFinalScreen(screen)
		if canMemo {
			a.storeScreenMemo(panels, status, a.width, a.height, screen)
		} else {
			// Overlay/preview output is not memoizable; force the next
			// memoizable frame to recompute.
			a.lastScreenValid = false
		}
	}

	v := tea.NewView(screen)
	v.WindowTitle = a.conversationWindowTitle(frame)
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	// Ask the terminal to report focus gain/loss so reduceFocus can keep
	// a.terminalFocused current. Bubble Tea diffs this against the
	// previous frame and only emits the enable sequence on change.
	v.ReportFocus = true
	if debuglog.Enabled() {
		// panel: 0=workspace 1=sidebar 2=messages 3=thread
		// view:  0=channels 1=threads
		debuglog.Perf("App.View total=%s memo=%v w=%d h=%d panel=%d view=%d mode=%s thread=%v sidebar=%v preview=%v",
			time.Since(viewPerfStart), memoHit, a.width, a.height,
			int(a.focusedPanel), int(a.view), a.mode.String(),
			a.threadVisible, a.sidebarVisible, previewActive)
	}
	for _, mp := range a.winModels {
		if mp.TakeScrollDirty() {
			a.forceSixelRepaint = true
		}
	}
	if a.threadPanel.TakeScrollDirty() {
		a.forceSixelRepaint = true
	}
	return a.finalizeSixelView(v, a.collectSixelPlacements(frame))
}

// collectSixelPlacements gathers the desired sixel placements for the
// current screen. The preview overlay replaces the messages/thread
// regions entirely when active, so it takes priority; otherwise every
// visible window leaf contributes its own placements, mapped through
// its own rectangle (split windows sit at their own origins, not the
// unsplit messages-pane origin), and so does the thread pane wherever
// it is drawn (threadSixelRect).
func (a *App) collectSixelPlacements(frame panelLayoutFrame) []imgpkg.SixelPlacement {
	if a.preview.Active() {
		want := make([]imgpkg.SixelPlacement, 0, 1)
		if ov := a.preview.Overlay(); ov != nil {
			if sp := ov.SixelPaint(); sp != nil {
				if pl, ok := a.absolutePreviewSixelPlacement(*sp); ok {
					want = append(want, pl)
				}
			}
		}
		return want
	}
	// A modal is composited into the frame's text, but sixel is painted
	// after the text, so a placement published for the base screen would
	// land on top of the modal. Withhold those: the painter erases the
	// images, and repaints them once the modal closes and the text
	// beneath changes back. Kitty images get the same treatment in
	// overlay.DimmedOverlay, which blanks their placeholder cells
	// (issue #18).
	//
	// The profile dialog is the exception: it owns its avatar's slot.
	// Its text blanks the avatar cells (SixelPaint), the modal is the
	// topmost thing composited there, and the image landing after the
	// text is exactly right for it. It is read-only with no stacking
	// modals (e/c copy and toast), so nothing can sit over the slot.
	if a.overlayActive() {
		if a.userProfile.IsVisible() {
			if p := a.userProfile.SixelPaint(); p != nil {
				return []imgpkg.SixelPlacement{{
					Key:   p.Key,
					Row:   p.Row + 1, // CUP is 1-based
					Col:   p.Col + 1,
					Rows:  p.Rows,
					Cols:  p.Cols,
					Bytes: p.Bytes,
				}}
			}
		}
		return nil
	}
	var out []imgpkg.SixelPlacement
	// The channel windows draw messages only in the channels view; the
	// Threads, Drafts and Activity views put their lists there instead. The
	// thread pane is drawn the same in every view, so it is not gated.
	if a.view == ViewChannels && frame.MsgWidth > 0 {
		// The same bounds renderWindowsRegion uses, so leaf rectangles
		// match the panes actually drawn.
		bounds := wintree.Rect{
			X: 0,
			Y: 0,
			W: frame.MsgWidth + frame.MsgBorder,
			H: frame.ContentHeight,
		}
		rects := a.wins.ComputeRects(bounds)
		for _, id := range a.wins.Leaves() {
			rect, ok := rects[id]
			model := a.winModels[id]
			if !ok || model == nil || rect.W < 1 || rect.H < 1 {
				continue
			}
			out = append(out, absoluteWindowSixelPlacements(
				model.SixelPlacements(), model.ChromeHeight(), rect, a.layout.SidebarEnd(),
			)...)
		}
	}
	// The thread pane, under the condition View draws it on: beside the
	// messages pane, in front of it when the panes stack, or full screen.
	if a.threadVisible && frame.ThreadWidth > 0 {
		out = append(out, absoluteWindowSixelPlacements(
			a.threadPanel.SixelPlacements(), a.threadPanel.ChromeHeight(),
			a.threadSixelRect(frame), a.layout.MsgEnd(),
		)...)
	}
	return out
}

// threadSixelRect is the thread pane's replies region as a rectangle in
// absoluteWindowSixelPlacements' frame, with X relative to the pane's
// left edge (a.layout.MsgEnd()): the top border on row 0, the replies
// on rows 1 to the reply height, and the compose region from the row
// after, which is the bottom an image must not reach. The height is
// the one renderThreadRegion drew with, so it is read after it ran.
func (a *App) threadSixelRect(frame panelLayoutFrame) wintree.Rect {
	replies := max(a.layout.PageHeight(PanelThread), 3) // renderThreadRegion's clamp
	return wintree.Rect{X: 0, Y: 0, W: frame.ThreadWidth + frame.ThreadBorder, H: replies + 2}
}

// finalizeSixelView is the single exit point for every App.View path,
// including the early fallback. It:
//
//   - sets the real window title for non-sixel protocols;
//   - publishes an empty frame when no sixel surface is visible, so old
//     pixels erase;
//   - attaches each placement's guard from the complete screen string;
//   - publishes the frame with the themed erase background and the
//     pending resize force, then clears the force flag;
//   - marks the title with the frame ID so FrameOutput can correlate
//     the exact flushed Bubble Tea frame.
//
// It never writes to the terminal; painting happens later in
// FrameOutput after the text diff for the same frame.
//
// Under kitty emulated placement it also resolves the frame's kitty
// placeholder cells (resolveKittyFrame): the content bubbletea gets has
// spaces where the images go, and the published placements are kitty
// direct placements. Those come from the finished frame itself, so
// they are not gated on overlayActive like the sixel placements are:
// DimmedOverlay already blanks the placeholders under a backdrop, and
// the ones inside a modal (the reaction picker's emoji) must stay.
func (a *App) finalizeSixelView(v tea.View, placements []imgpkg.SixelPlacement) tea.View {
	if v.WindowTitle == "" {
		v.WindowTitle = a.windowTitle
	}
	emulated := a.kittyEmulated()
	if (a.imgProtocol != imgpkg.ProtoSixel && !emulated) || a.sixelFrames == nil {
		return v
	}
	if emulated {
		v.Content, placements = a.resolveKittyFrame(v.Content)
	} else {
		stampFrameGuards(v.Content, placements)
	}
	id := a.sixelFrames.Publish(imgpkg.SixelFrame{
		Placements:      placements,
		EraseSGR:        messages.BgANSI(),
		Force:           a.forceSixelRepaint,
		RepaintOnScroll: emulated,
	})
	if debuglog.Enabled() {
		for i := range placements {
			pl := placements[i]
			debuglog.ImgRender("sixel publish: key=%s row=%d col=%d rows=%d cols=%d volatile=%t bytes=%d",
				pl.Key, pl.Row, pl.Col, pl.Rows, pl.Cols, pl.Volatile, len(pl.Bytes))
		}
	}
	a.forceSixelRepaint = false
	v.WindowTitle = imgpkg.FrameTitle(v.WindowTitle, id)
	return v
}

// screenMemoMatches reports whether the freshly-rendered panel strings
// and status row are identical to those that produced a.lastScreen, so
// the previously composited screen can be reused without re-joining.
// On an all-cache-hit frame the panel strings share a backing array
// with the stored ones, so each comparison short-circuits in O(1).
func (a *App) screenMemoMatches(panels []string, status string, w, h int) bool {
	if !a.lastScreenValid || a.lastScreenW != w || a.lastScreenH != h {
		return false
	}
	if a.lastStatus != status || len(panels) != len(a.lastPanels) {
		return false
	}
	for i := range panels {
		if panels[i] != a.lastPanels[i] {
			return false
		}
	}
	return true
}

// storeScreenMemo records the inputs and output of a successful
// (non-overlay, non-preview) composite for reuse by the next frame.
// Panel strings are immutable and mostly cache-shared, so we retain
// references rather than copying their contents; only the slice header
// is copied (the caller reuses its backing array across frames).
func (a *App) storeScreenMemo(panels []string, status string, w, h int, screen string) {
	if cap(a.lastPanels) >= len(panels) {
		a.lastPanels = a.lastPanels[:len(panels)]
	} else {
		a.lastPanels = make([]string, len(panels))
	}
	copy(a.lastPanels, panels)
	a.lastStatus = status
	a.lastScreen = screen
	a.lastScreenW = w
	a.lastScreenH = h
	a.lastScreenValid = true
}

// cancelEdit exits edit mode, restoring the stashed draft to its
// source compose. Safe to call when no edit is active (no-op).
func (a *App) cancelEdit() {
	if !a.editing.IsActive() {
		return
	}
	stashed := a.editing.StashedDraft()
	// Saving or cancelling an edit puts back the stashed draft, a
	// different draft from the one the preview was showing: close it.
	switch a.editing.Panel() {
	case PanelMessages:
		a.compose.SetValue(stashed)
		a.compose.SetPlaceholderOverride("")
		a.compose.SetPreview(false)
	case PanelThread:
		a.threadCompose.SetValue(stashed)
		a.threadCompose.SetPlaceholderOverride("")
		a.threadCompose.SetPreview(false)
	}
	a.editing.Clear()
	a.SetMode(ModeNormal)
	a.compose.Blur()
	a.threadCompose.Blur()
}

// isOwnMessage returns whether the given message is owned by the
// current user. Bot/system messages and unauthenticated states fail.
func (a *App) isOwnMessage(m messages.MessageItem) bool {
	return a.currentUserID != "" && m.UserID == a.currentUserID
}

// selectedMessageContext returns the channel ID, message TS, text, owner
// user ID, and panel of the currently-selected message in the focused
// pane. Returns ok=false if nothing is selected or the focused panel is
// not a message-bearing pane.
func (a *App) selectedMessageContext() (channelID, ts, text, userID string, panel Panel, ok bool) {
	p, channelID, focused := a.focusedContentPane()
	if !focused {
		return "", "", "", "", 0, false
	}
	msg, sel := p.SelectedMessage()
	if !sel {
		return "", "", "", "", 0, false
	}
	return channelID, msg.TS, msg.Text, msg.UserID, a.focusedPanel, true
}

const maxAttachmentSize = 10 * 1024 * 1024 // 10 MB cap

// submitWithAttachments dispatches the pending attachments + caption
// on the given compose to the configured uploader. It refuses if an
// edit is in progress (chat.update doesn't support file attachments)
// or if there's no active channel / no uploader configured. On
// dispatch, the compose's uploading flag is set so the UI can show
// progress; the actual UploadResultMsg arm in Update clears it.
func (a *App) submitWithAttachments(c *compose.Model) tea.Cmd {
	// Second line of defence: both callers sit behind handleInsertMode's
	// upload guard, so no key reaches this while an upload is in flight.
	if a.compose.Uploading() || a.threadCompose.Uploading() {
		return toastWithClear(a, "Upload in progress", 2*time.Second)
	}
	if a.editing.IsActive() {
		return toastWithClear(a, "Cannot attach files to an edit (send a new message)", 3*time.Second)
	}
	attachments := c.Attachments()
	if len(attachments) == 0 {
		return nil
	}
	caption := strings.TrimSpace(c.Value())

	var channelID, threadTS string
	if c == &a.threadCompose {
		channelID = a.threadPanel.ChannelID()
		threadTS = a.threadPanel.ThreadTS()
	} else {
		channelID = a.activeChannelID
		threadTS = ""
	}
	if channelID == "" || a.files == nil {
		return toastWithClear(a, "Cannot upload: no active channel", 2*time.Second)
	}

	c.SetUploading(true)
	a.recordEmojiInText(caption)
	cmds := []tea.Cmd{
		teaCmd(a.files.Upload(channelID, threadTS, caption, attachments)),
		toastWithClear(a, fmt.Sprintf("Uploading 0/%d…", len(attachments)), 30*time.Second),
	}
	return tea.Batch(cmds...)
}

// smartPaste inspects the OS clipboard and dispatches:
//  1. PNG image bytes → attach as image with auto-generated filename.
//  2. Single-line file-path text → attach by path.
//  3. Anything else → insert text into the active compose.
//
// Returns a tea.Cmd that emits the appropriate status-bar toast.
// No-op if clipboard.Init() failed at startup.
func (a *App) smartPaste() tea.Cmd {
	if !a.clipboardAvailable {
		return nil
	}

	// Resolve the active compose pointer.
	target := &a.compose
	if a.focusedPanel == PanelThread && a.threadVisible {
		target = &a.threadCompose
	}

	textBytes := a.desktop.ReadClipboard(core.ClipboardText)
	if consumed, cmd := a.tryAttachFromClipboard(target, string(textBytes)); consumed {
		return cmd
	}

	// Text fallback — paste verbatim into the active compose.
	if len(textBytes) > 0 {
		target.SetValue(target.Value() + string(textBytes))
	}
	return nil
}

// tryAttachFromClipboard inspects the OS clipboard for an image and the
// supplied text for a file-path reference, attaching the first match
// to the given compose. Returns consumed=true if an attachment (or an
// explicit refusal toast) was produced; false if neither image nor
// path applied — in which case the caller should fall through to its
// own text-paste behavior.
//
// pathCandidate is the text source to test against resolveFilePath.
// For keystroke smart-paste this is the OS clipboard's text; for
// bracketed-paste this is the PasteMsg's payload.
func (a *App) tryAttachFromClipboard(target *compose.Model, pathCandidate string) (bool, tea.Cmd) {
	// 1. Image bytes from the OS clipboard.
	if imgBytes := a.desktop.ReadClipboard(core.ClipboardImage); len(imgBytes) > 0 {
		if int64(len(imgBytes)) > maxAttachmentSize {
			return true, toastWithClear(a,
				fmt.Sprintf("Image too large (%s > 10 MB limit)", humanSize(int64(len(imgBytes)))),
				3*time.Second,
			)
		}
		filename := "slk-paste-" + time.Now().Format("2006-01-02-15-04-05") + ".png"
		target.AddAttachment(core.PendingAttachment{
			Filename: filename,
			Bytes:    imgBytes,
			Mime:     "image/png",
			Size:     int64(len(imgBytes)),
		})
		return true, toastWithClear(a,
			fmt.Sprintf("Attached: %s (%s)", filename, humanSize(int64(len(imgBytes)))),
			2*time.Second,
		)
	}

	// 2. File-path text. The literal reading comes first, so a file whose
	// name really contains a backslash or quotes still attaches.
	for _, path := range filePathCandidates(pathCandidate) {
		info, err := a.desktop.Stat(path)
		if err == nil && info.Mode().IsRegular() {
			if info.Size() > maxAttachmentSize {
				return true, toastWithClear(a, "File too large (>10 MB limit)", 3*time.Second)
			}
			if info.Size() == 0 {
				return true, toastWithClear(a, "Empty file", 2*time.Second)
			}
			filename := filepath.Base(path)
			target.AddAttachment(core.PendingAttachment{
				Filename: filename,
				Path:     path,
				Mime:     mime.TypeByExtension(filepath.Ext(path)),
				Size:     info.Size(),
			})
			return true, toastWithClear(a,
				fmt.Sprintf("Attached: %s (%s)", filename, humanSize(info.Size())),
				2*time.Second,
			)
		}
	}

	return false, nil
}

// beginEditOfSelected starts editing the currently-selected message
// in the focused pane. Returns a no-op + status toast if not owned;
// returns nil if no message is selected.
func (a *App) beginEditOfSelected() tea.Cmd {
	p, channelID, focused := a.focusedContentPane()
	if !focused {
		return nil
	}
	msg, ok := p.SelectedMessage()
	if !ok {
		return nil
	}
	if !a.isOwnMessage(msg) {
		return func() tea.Msg { return statusbar.EditNotOwnMsg{} }
	}
	ts, panel := msg.TS, a.focusedPanel
	if channelID == "" || ts == "" {
		return nil
	}

	text := messages.EditSource(msg)
	var stashed string
	switch panel {
	case PanelMessages:
		stashed = a.compose.Value()
		a.compose.SetValue(a.compose.MentionsForEdit(text))
		a.compose.SetPlaceholderOverride("Editing message — Enter to save, Esc to cancel")
	case PanelThread:
		stashed = a.threadCompose.Value()
		a.threadCompose.SetValue(a.threadCompose.MentionsForEdit(text))
		a.threadCompose.SetPlaceholderOverride("Editing message — Enter to save, Esc to cancel")
	}

	a.editing.Begin(channelID, ts, panel, stashed)
	a.SetMode(ModeInsert)
	a.focusedPanel = panel
	if panel == PanelThread {
		return a.threadCompose.Focus()
	}
	return a.compose.Focus()
}

// notifyReadStateChanged invalidates the sidebar render cache,
// refreshes the workspace rail's HasUnread flags, and recomputes the
// cached terminal-window title. Call this whenever per-channel read
// state is mutated via the DB API (i.e., wherever a.sidebar.Invalidate()
// used to suffice). All three operations are downstream consumers of
// the same DB read-state change and MUST stay in lockstep -- e.g., the
// rail going stale while the sidebar updates was an earlier bug class
// this single hook prevents.
func (a *App) notifyReadStateChanged() {
	a.sidebar.Invalidate()
	a.workspaceRail.RefreshUnreads()
	a.syncWorkspaceFinder()
	a.unreadChannelIDs = a.sidebar.UnreadChannelIDs()
	active := len(a.unreadChannelIDs)
	other := a.workspaceRail.OtherUnreadCount(a.activeTeamID)
	name := a.workspaceRail.NameByID(a.activeTeamID)
	a.windowTitle = computeWindowTitle(a.activeTeamID, name, active, other)
	a.desktop.ReportStatus(active, other, a.sidebar.MentionTotal(), name, a.windowTitle)
}

// applyChannelMark updates local state for a channel-level read-state
// change. channelID is the channel; ts is the new last_read watermark.
//
// unreadCount is diagnostic only: it reaches the debug log and nothing
// else. No badge is set from it — notifyReadStateChanged invalidates
// the sidebar, which re-derives its own display from its channel
// state, and the aggregate that reaches the window title and status
// report comes from a.sidebar.UnreadChannelCount(). The parameter is
// kept rather than dropped because logging the count Slack reported
// next to the state slk derives is what makes a divergence between
// them debuggable.
//
// This ALWAYS moves the on-screen cursor. Two callers: the local
// mark-unread press (reducer_send.go's MessageMarkedUnreadMsg arm),
// which is a deliberate user action, and applyChannelMarkEcho, which
// has already decided the inbound channel_marked is not slk's own.
//
// Idempotent: calling twice with the same values is a no-op past the
// first one (the underlying setters short-circuit on equality).
func (a *App) applyChannelMark(channelID, ts string, unreadCount int) {
	debuglog.Cache("applyChannelMark: channel=%s ts=%s unread_count=%d active=%s",
		channelID, ts, unreadCount, a.activeChannelID)
	for _, mm := range a.modelsForChannel(channelID) {
		mm.SetLastReadTS(ts)
	}
	a.notifyReadStateChanged()
}

// applyChannelMarkEcho handles an inbound channel_marked WS event.
//
// Slack broadcasts channel_marked to every connected client INCLUDING
// the one that issued the mark, so this arrives both for marks made in
// another Slack client and for slk's own. Applying slk's own would drag
// the "── new ──" divider to the newest message a round trip after slk
// marked it, deleting the user's place moments after they looked at it.
// Those are suppressed: the read-state notification still runs, so the
// sidebar dot and workspace rail clear, but the cursor is left alone.
// A mark slk did not issue carries no record and still moves the
// cursor, which is correct — the user really did read the channel
// elsewhere. See selfMarkDedup.
//
// The dedup lives here rather than inside applyChannelMark because that
// helper is shared with the local mark-unread press, which must move
// the divider unconditionally. Those two can collide on ts: slk
// auto-marks at the newest message, and "mark this newest message
// unread so I deal with it later" targets that same ts. Consuming there
// would silently swallow the user's explicit action for as long as the
// self-mark record lives — one round trip normally, unbounded if the
// echo never arrives.
func (a *App) applyChannelMarkEcho(channelID, ts string, unreadCount int) {
	if a.selfMarks.consume(selfMarkKey{channelID: channelID, ts: ts}) {
		debuglog.Cache("applyChannelMarkEcho: channel=%s ts=%s self_echo=true (cursor held)",
			channelID, ts)
		a.notifyReadStateChanged()
		return
	}
	a.applyChannelMark(channelID, ts, unreadCount)
}

// applyThreadMark updates local state for a thread read-cursor move.
// Read/unread is derived by comparing the cursor against the thread's
// newest known reply — never from the subscription's `active` flag,
// which means "subscribed".
//
// This applies lastRead to the panel unconditionally whenever the panel
// is open on this thread — there is no self-echo check here. Its sole
// caller is applyThreadMarkEcho, which has already decided the inbound
// thread_marked is not slk's own. Mirrors applyChannelMark; see
// applyThreadMarkEcho for why the dedup does not live here.
func (a *App) applyThreadMark(channelID, threadTS, lastRead string) {
	debuglog.Cache("applyThreadMark: channel=%s thread_ts=%s last_read=%s active=%s",
		channelID, threadTS, lastRead, a.activeChannelID)
	if a.threadVisible &&
		a.threadPanel.ChannelID() == channelID &&
		a.threadPanel.ThreadTS() == threadTS {
		// The panel renders its "── new ──" landmark after the boundary
		// ts, so a fully-caught-up cursor renders no landmark.
		a.threadPanel.SetLastReadTS(lastRead)
	}
	a.applyThreadMarkListState(channelID, threadTS, lastRead)
}

// applyThreadMarkListState is applyThreadMark's threads-list half: it
// settles the row's unread flag and the sidebar badge against lastRead
// without touching an open thread panel's landmark.
//
// Three callers. applyThreadMark runs it as its own tail, after moving
// the landmark for a mark slk did not issue. The other two are the two
// ways slk sees its OWN mark: ThreadMarkedLocalMsg, the HTTP call
// reporting success, and applyThreadMarkEcho's suppressed branch,
// Slack's broadcast of that same mark coming back. For those two the
// panel is on screen, the user is reading it, and its boundary was
// deliberately set on open from the pre-open cursor (see
// openSelectedThreadCmd); the mark carries the cursor slk just set —
// the newest reply — so applying it to the panel would erase the
// landmark. The read state itself is real, though, so the list flag and
// the badge must still settle, which is what this does.
func (a *App) applyThreadMarkListState(channelID, threadTS, lastRead string) {
	pending := &a.pendingThreadMark
	if pending.channelID == channelID && pending.threadTS == threadTS && pending.unreadTS <= lastRead {
		pending.unreadTS = ""
	}
	if a.threadsView.MarkByThreadTSReadAt(channelID, threadTS, lastRead) {
		a.sidebar.SetThreadsUnreadCount(a.threadsView.UnreadCount())
	}
	// The cursor is already in thread_subscriptions -- markThreadRead
	// writes it before ThreadMarkedLocalMsg, OnThreadMarked before
	// ThreadMarkedRemoteMsg -- and the rail's thread half reads that
	// table (railThreadsUnread in cmd/slk), so recompute the rail here,
	// whether or not the list had a row to settle: after a workspace
	// switch the list is empty but the cursor still moved.
	//
	// This is the one thread mark site that fans out. The optimistic
	// ones -- MarkSelectedRead on open, the ThreadRepliesLoadedMsg
	// recompute, applyThreadMarkUnread -- change nothing in the DB at
	// that moment, so the rail would only re-read the answer it already
	// shows; the mark they issue, or its thread_marked echo, lands here
	// and refreshes it then.
	a.notifyReadStateChanged()
}

// applyThreadMarkEcho handles an inbound thread_marked WS event.
//
// Slack broadcasts thread_marked to every connected client INCLUDING
// the one that issued the mark, so ThreadMarkedRemoteMsg does NOT mean
// "another client": it carries slk's own marks back too, chiefly the
// mark-on-open from reducer_threads' ThreadRepliesLoadedMsg arm and the
// auto-mark from flushPendingMarks. Those echoes carry the newest
// reply, and the panel renders no landmark once its boundary reaches
// the newest reply — so applying one wipes the "── new ──" divider a
// round trip after the user opened the thread to look at it. They are
// suppressed: the threads-list flag and sidebar badge still settle, but
// the landmark is left where opening the thread put it. A mark slk did
// not issue carries no record and still moves the landmark, which is
// correct — the user really did read the thread elsewhere. See
// selfMarkDedup.
//
// "Chiefly", not "only": the thread mark-unread press is a third
// self-originated echo. MarkThreadUnread posts to the same
// subscriptions.thread.mark endpoint with read=0, so it broadcasts back
// here exactly as the read marks do. It is deliberately NOT recorded,
// so its echo is treated as foreign and moves the landmark. That is
// correct: Slack rolls the cursor back to just before the ts the user
// picked, so applying it renders the landmark exactly where the press
// asked for it. Do not "complete" the recording sites
// by adding it: that would suppress the press's own effect, the
// thread-side form of the applyChannelMark collision described below.
//
// The dedup lives here rather than inside applyThreadMark so that
// consuming a record stays a property of the echo path alone.
// applyThreadMark has no other caller today — the thread mark-unread
// press goes through applyThreadMarkUnread — but the channel pair
// records why the split is worth keeping: applyChannelMark IS shared
// with the mark-unread press, and folding the dedup into it would
// silently swallow that deliberate action whenever the two collided on
// ts. Anything later reaching applyThreadMark inherits the
// unconditional behaviour rather than the suppression.
func (a *App) applyThreadMarkEcho(channelID, threadTS, lastRead string) {
	if a.selfThreadMarks.consume(selfMarkKey{
		channelID: channelID, threadTS: threadTS, ts: lastRead,
	}) {
		debuglog.Cache("applyThreadMarkEcho: channel=%s thread_ts=%s last_read=%s self_echo=true (landmark held)",
			channelID, threadTS, lastRead)
		a.applyThreadMarkListState(channelID, threadTS, lastRead)
		return
	}
	a.applyThreadMark(channelID, threadTS, lastRead)
}

// applyThreadMarkUnread forces a thread unread from boundaryTS. Used by
// the user-initiated mark-unread flow, which knows its own intent.
// It does not go through applyThreadMark's cursor comparison: Slack sets
// the cursor to just BEFORE boundaryTS, so comparing boundaryTS against
// the newest reply would wrongly report the thread read whenever the
// boundary is that newest reply.
func (a *App) applyThreadMarkUnread(channelID, threadTS, boundaryTS string) {
	debuglog.Cache("applyThreadMarkUnread: channel=%s thread_ts=%s boundary=%s active=%s",
		channelID, threadTS, boundaryTS, a.activeChannelID)
	if a.threadVisible &&
		a.threadPanel.ChannelID() == channelID &&
		a.threadPanel.ThreadTS() == threadTS {
		a.threadPanel.SetLastReadTS(boundaryTS)
	}
	if a.threadsView.MarkByThreadTSUnread(channelID, threadTS) {
		a.sidebar.SetThreadsUnreadCount(a.threadsView.UnreadCount())
	}
}

// beginDeleteOfSelected opens the confirmation prompt for deleting the
// currently-selected message in the focused pane. Returns a no-op +
// status toast if not owned, or nil if no message is selected.
func (a *App) beginDeleteOfSelected() tea.Cmd {
	channelID, ts, text, userID, _, ok := a.selectedMessageContext()
	if !ok {
		return nil
	}
	if !a.isOwnMessage(messages.MessageItem{UserID: userID}) {
		return func() tea.Msg { return statusbar.DeleteNotOwnMsg{} }
	}
	if channelID == "" || ts == "" {
		return nil
	}

	preview := strings.ReplaceAll(text, "\n", " ")
	const maxPreview = 80
	if runes := []rune(preview); len(runes) > maxPreview {
		preview = string(runes[:maxPreview]) + "…"
	}

	a.openConfirmPrompt(
		"Delete message?",
		preview,
		func() tea.Msg {
			return DeleteMessageMsg{ChannelID: channelID, TS: ts}
		},
	)
	return nil
}

// markUnreadOfSelected rolls the read watermark backward to the message
// immediately before the currently-selected message in the focused
// pane. Channel pane → emits MarkUnreadMsg with ThreadTS="". Thread
// pane → emits MarkUnreadMsg with ThreadTS=parent ts. Returns nil
// when nothing is selected (silent no-op, matches Edit/Delete).
//
// Boundary semantics:
//   - Channel pane, selection is i-th of N loaded messages →
//     BoundaryTS = messages[i-1].TS (or "0" if i == 0)
//     UnreadCount = N - i
//   - Thread pane, selection is i-th of N replies →
//     BoundaryTS = replies[i-1].TS (or threadTS if i == 0)
//     UnreadCount = 0 (sidebar isn't updated for thread-level)
func (a *App) markUnreadOfSelected() tea.Cmd {
	channelID, ts, _, _, panel, ok := a.selectedMessageContext()
	if !ok || channelID == "" || ts == "" {
		return nil
	}

	switch panel {
	case PanelMessages:
		msgs := a.messagepane.Messages()
		idx := -1
		for i := range msgs {
			if msgs[i].TS == ts {
				idx = i
				break
			}
		}
		if idx < 0 {
			return nil
		}
		boundary := "0"
		if idx > 0 {
			boundary = msgs[idx-1].TS
		}
		unreadCount := len(msgs) - idx
		chID := channelID
		bTS := boundary
		n := unreadCount
		return func() tea.Msg {
			return MarkUnreadMsg{
				ChannelID:   chID,
				ThreadTS:    "",
				BoundaryTS:  bTS,
				UnreadCount: n,
			}
		}

	case PanelThread:
		threadTS := a.threadPanel.ThreadTS()
		replies := a.threadPanel.Replies()
		idx := -1
		for i := range replies {
			if replies[i].TS == ts {
				idx = i
				break
			}
		}
		if idx < 0 {
			return nil
		}
		boundary := threadTS
		if idx > 0 {
			boundary = replies[idx-1].TS
		}
		chID := channelID
		tTS := threadTS
		bTS := boundary
		return func() tea.Msg {
			return MarkUnreadMsg{
				ChannelID:   chID,
				ThreadTS:    tTS,
				BoundaryTS:  bTS,
				UnreadCount: 0,
			}
		}
	}
	return nil
}

// openImagePreviewOfSelected dispatches OpenImagePreviewMsg for the
// first previewable image attachment on the currently-selected message in
// the focused pane (messages or thread). An image Slack made no thumbnail
// for (SVG) has nothing to preview, so it is downloaded and opened in the
// system viewer instead, through DownloadFileMsg. Returns nil if no message
// is selected or the selected message has no image attachment.
func (a *App) openImagePreviewOfSelected() tea.Cmd {
	channelID, ts, _, _, _, ok := a.selectedMessageContext()
	if !ok {
		return nil
	}
	msgItem, found := a.findMessageInActiveChannel(channelID, ts)
	if !found {
		return nil
	}
	fallback := -1
	for i, att := range msgItem.Attachments {
		if att.Kind != "image" || att.FileID == "" {
			continue
		}
		if !hasPreviewThumb(att) {
			if fallback < 0 && att.DownloadURL != "" {
				fallback = i
			}
			continue
		}
		channel := channelID
		messageTS := ts
		idx := i
		return func() tea.Msg {
			return messages.OpenImagePreviewMsg{
				Channel: channel,
				TS:      messageTS,
				AttIdx:  idx,
			}
		}
	}
	if fallback >= 0 {
		att := msgItem.Attachments[fallback]
		return func() tea.Msg { return DownloadFileMsg{Attachment: att} }
	}
	return nil
}

// hasPreviewThumb reports whether att has a thumbnail previewFetchCmd can
// load.
func hasPreviewThumb(att messages.Attachment) bool {
	for _, t := range att.Thumbs {
		if t.URL != "" {
			return true
		}
	}
	return false
}

// submitEdit emits an EditMessageMsg if the edit text is non-empty.
// Empty text refuses with an inline toast and keeps edit mode open.
func (a *App) submitEdit(rawValue, translated string) tea.Cmd {
	if strings.TrimSpace(rawValue) == "" {
		return func() tea.Msg {
			return editEmptyToastMsg{}
		}
	}
	chID := a.editing.ChannelID()
	ts := a.editing.TS()
	return func() tea.Msg {
		return EditMessageMsg{
			ChannelID: chID,
			TS:        ts,
			NewText:   translated,
		}
	}
}

// truncateReason returns s truncated to max characters with an ellipsis.
// Used for mark excerpts, and through toastReason for status-bar error toasts.
// ansi.Truncate alone does not fit here: it measures the widest line, so a long
// message made of short lines would come back whole.
func truncateReason(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

// toastReason is truncateReason for error toasts, which share one terminal
// row: a Japanese or Chinese character takes two columns, so the result is
// also limited to max columns plus the ellipsis on screen.
func toastReason(s string, max int) string {
	return bubblesansi.Truncate(truncateReason(s, max), max+1)
}

// humanSize formats a byte count as "12 KB", "3.4 MB", or "<1 KB".
func humanSize(size int64) string {
	const kb = 1024
	const mb = 1024 * kb
	switch {
	case size >= mb:
		return fmt.Sprintf("%.1f MB", float64(size)/float64(mb))
	case size >= kb:
		return fmt.Sprintf("%d KB", size/kb)
	default:
		return "<1 KB"
	}
}

// filePathCandidates inspects clipboard text and returns the cleaned,
// absolute file paths it could name, most literal first: the text as
// it is, then with a terminal's shell quoting undone (unshellPath).
// They differ only when the text carries quotes, backslashes or a
// file:// URL. Returns nil on multi-line input, oversized input, or
// text that is not an absolute, ./-relative or ~/ path either way.
// The caller stats each in order and keeps the first regular file,
// so a name that really contains a backslash is never rewritten into
// another file's.
func filePathCandidates(text string) []string {
	s := strings.TrimSpace(text)
	if s == "" || strings.ContainsAny(s, "\n\r") || len(s) > 4096 {
		return nil
	}
	var out []string
	for _, c := range []string{s, unshellPath(s)} {
		if p, ok := resolveFilePath(c); ok && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

// resolveFilePath expands and cleans one path reading of clipboard
// text. Returns ok=false on non-absolute and non-./-relative paths, or
// paths that don't expand. The caller is responsible for the os.Stat /
// IsRegular check and the size check.
func resolveFilePath(s string) (string, bool) {
	if strings.HasPrefix(s, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", false
		}
		s = filepath.Join(home, s[2:])
	}
	if !filepath.IsAbs(s) && !strings.HasPrefix(s, "./") {
		return "", false
	}
	return filepath.Clean(s), true
}

// unshellPath undoes the quoting a terminal applies when it pastes or
// drops a file, so the path reaches resolveFilePath as it is on disk.
// Terminals make a dropped path safe to paste into a shell, each in
// its own way: Ghostty and iTerm2 escape spaces with backslashes
// (`/a/My\ File.pdf`), others wrap the path in single quotes
// (`'/a/My File.pdf'`, an apostrophe inside closing, escaping and
// reopening the quotes), and some
// paste a file URL (`file:///a/My%20File.pdf`). Text that is none of
// these comes back unchanged.
func unshellPath(s string) string { return unshellPathSep(s, filepath.Separator) }

// unshellPathSep is unshellPath for a given path separator, so tests
// can cover Windows from any OS.
func unshellPathSep(s string, sep byte) string {
	if strings.HasPrefix(s, "file://") {
		if u, err := url.Parse(s); err == nil && u.Path != "" && (u.Host == "" || u.Host == "localhost") {
			return u.Path
		}
		return s
	}
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return strings.ReplaceAll(s[1:len(s)-1], `'\''`, "'")
	}
	// A backslash is a path separator on Windows, never an escape.
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		if sep != '/' {
			return s[1 : len(s)-1]
		}
		return unescapeBackslashes(s[1 : len(s)-1])
	}
	if sep == '/' && strings.Contains(s, `\`) {
		return unescapeBackslashes(s)
	}
	return s
}

// unescapeBackslashes drops the backslash in front of every escaped
// character (`\ ` → ` `, `\\` → `\`). A trailing lone backslash stays.
func unescapeBackslashes(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// scheduleChannelSearch defers a channels/search for the finder's
// current query.
//
// The generation is bumped on every call, including the ones that
// return nil: emptying the query must cancel the request that the last
// keystroke had already scheduled, and only a bump can do that. An
// empty query issues nothing — edge.ChannelsSearch would return early
// anyway, but queueing the request and dropping it at the far end
// still leaves a timer running against a finder that is on its way
// closed.
func (a *App) scheduleChannelSearch(query string) tea.Cmd {
	a.pendingChannelSearchGen++
	if query == "" {
		return nil
	}
	gen := a.pendingChannelSearchGen
	delay := a.channelSearchDebounce
	if delay <= 0 {
		delay = channelSearchDebounceDelay
	}
	return tea.Tick(delay, func(time.Time) tea.Msg {
		return channelSearchDebounceMsg{query: query, gen: gen}
	})
}

// scheduleUserSearch defers a users/search for the new-message
// picker's current query. Same rules as scheduleChannelSearch: every
// call bumps the generation, and an empty query issues nothing.
func (a *App) scheduleUserSearch(query string) tea.Cmd {
	a.pendingUserSearchGen++
	if query == "" {
		return nil
	}
	gen := a.pendingUserSearchGen
	delay := a.channelSearchDebounce
	if delay <= 0 {
		delay = channelSearchDebounceDelay
	}
	return tea.Tick(delay, func(time.Time) tea.Msg {
		return userSearchDebounceMsg{query: query, gen: gen}
	})
}

// quoteSelected puts the selected message into the focused pane's composer
// as a "> " quote above any existing draft, then enters insert mode.
func (a *App) quoteSelected() tea.Cmd {
	if a.editing.IsActive() {
		return nil
	}
	msg, _, ok := a.selectedMessageInFocus()
	if !ok {
		return nil
	}
	toThread := a.focusedPanel == PanelThread
	c := &a.compose
	if toThread {
		c = &a.threadCompose
	}
	// Insert mode takes no keys during an upload, and a finished upload
	// resets its composer, which would erase the quote.
	if a.compose.Uploading() || a.threadCompose.Uploading() {
		return toastWithClear(a, "Upload in progress", 2*time.Second)
	}
	// beginInsertMode would refuse after the draft was already changed.
	if a.composeDisabled && !toThread {
		return toastWithClear(a, a.composeBlockedText(), 2*time.Second)
	}
	// EditSource is what the composer takes (markdown); a forward has no
	// own text, so fall back to its shared content, converted the same
	// way (rich text blocks as markdown, plain text decoded).
	text := strings.TrimSpace(messages.EditSource(msg))
	for _, la := range msg.LegacyAttachments {
		if text != "" {
			break
		}
		text = strings.TrimSpace(messages.EditSource(messages.MessageItem{Text: la.Text, Blocks: la.Blocks}))
	}
	if text == "" { // tables, attachment titles
		text = strings.TrimSpace(messages.EditSource(messages.MessageItem{Text: messages.MessageCopyText(msg)}))
	}
	if text == "" {
		return nil
	}
	text = c.MentionsForEdit(text)
	quote := quoteLines(text) + "\n\n"
	if !c.Fits(quote + c.Value()) {
		return toastWithClear(a, "Quote won't fit in the message box", 2*time.Second)
	}
	c.SetValue(quote + c.Value())
	c.MoveCursorToEnd()
	return a.beginInsertMode(toThread)
}

// quoteLines prefixes each line of text with "> ", except lines inside a
// code block: the send parser keeps fenced text as is (a prefix would land
// in the code), and "> ```" alone already sends the block as quoted code.
// Fences are found as the parser finds them (mrkdwn's fenced): one opens
// only at the start of a line (after any indent or "> " already there) and
// only if a later "```" closes it, which may be mid-line. A "```" anywhere
// else is plain text.
func quoteLines(text string) string {
	lines := strings.Split(text, "\n")
	inFence := false
	for i, l := range lines {
		if inFence {
			inFence = !strings.Contains(l, "```")
			continue
		}
		lines[i] = "> " + l
		rest, opens := strings.CutPrefix(strings.TrimLeft(l, " \t\f>"), "```")
		if opens && !strings.Contains(rest, "```") {
			inFence = strings.Contains(strings.Join(lines[i+1:], "\n"), "```")
		}
	}
	return strings.Join(lines, "\n")
}
