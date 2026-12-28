package sidebar

import (
	"fmt"
	"io"
	"maps"
	"sort"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	bubblesansi "github.com/gammons/slk/internal/bubbles/ansi"
	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/debuglog"
	emojiutil "github.com/gammons/slk/internal/emoji"
	imgpkg "github.com/gammons/slk/internal/image"
	"github.com/gammons/slk/internal/text"
	"github.com/gammons/slk/internal/ui/messages"
	"github.com/gammons/slk/internal/ui/peerstatus"
	"github.com/gammons/slk/internal/ui/styles"
	"github.com/muesli/reflow/truncate"
)

// Default section names used when an item has no custom Section assigned.
// These always sort after any user-defined custom sections.
const (
	// defaultStarredSection holds conversations flagged IsStarred when no
	// Slack-native sections provider is active (Matrix, or Slack's
	// config-glob fallback). Slack's own Starred section arrives through
	// the provider with Type "stars".
	defaultStarredSection  = "Starred"
	defaultChannelsSection = "Channels"
	defaultDMSection       = "Direct Messages"
	// defaultAppsSection groups DMs whose peer is a Slack app or bot,
	// matching the behavior of the official Slack desktop client. Falls
	// between "Direct Messages" (humans) and "Channels" (firehose).
	defaultAppsSection = "Apps"
)

// mentionBadgeCap matches Slack: counts above it render as "99+", which
// bounds the badge text at three characters. The badge replaces the
// trailing unread dot, so the row's width budget must account for
// whichever is present; View computes that cost exactly from the
// rendered text rather than always charging the three-digit maximum.
const mentionBadgeCap = 99

// formatMentionBadge renders n as Slack does: the bare number up to
// mentionBadgeCap, then "99+". Returns "" for n <= 0.
func formatMentionBadge(n int) string {
	switch {
	case n <= 0:
		return ""
	case n > mentionBadgeCap:
		return fmt.Sprintf("%d+", mentionBadgeCap)
	default:
		return fmt.Sprintf("%d", n)
	}
}

type ChannelItem struct {
	ID   string
	Name string
	Type string // channel, dm, group_dm, private, app
	// Topic is the conversation's topic when the engine exposes one
	// (Matrix room topic); the message pane's header draws it.
	Topic        string
	Section      string // section name for grouping (e.g. "Engineering", "Starred")
	SectionOrder int    // sort order from config; lower = higher in sidebar (custom sections only)
	// ChannelOrder is the per-channel sort position within a section,
	// sourced from the SectionDef "<pattern>:<N>" suffix syntax. >0
	// means the channel sorts ahead of un-annotated peers (which fall
	// back to alphabetical order); among annotated channels, lower wins.
	// Always 0 in Slack-native sections mode (config-glob feature only).
	ChannelOrder int
	IsStarred    bool
	Presence     string // for DMs: active, away, dnd
	DMUserID     string // for DMs: the user ID of the other party
	// Status is the DM peer's custom status and DND state, kept current
	// by UpdateStatusByUser / UpdateDNDByUser the same way Presence is.
	Status peerstatus.Status
	// IsMuted reports whether the user has muted this channel (via
	// Slack's muted_channels user pref). Muted channels render with a
	// dimmer foreground and suppress their unread dot; they also do
	// not contribute to the unread half of a collapsed section
	// header's aggregate.
	//
	// They DO contribute to the mention half, on both the row and the
	// header: muting silences chatter, not someone naming you. See
	// MentionBadge, which deliberately does not consult this field.
	//
	// Sourced from service.MuteStore in buildChannelItem.
	IsMuted bool
}

// IsVisiblyUnread reports whether this channel should render the unread
// DOT -- DB-level HasUnread AND the user hasn't muted it. This is the
// single source of truth for the "unread dot" predicate; the sidebar
// View, section aggregates, and the App's tab-title counter MUST consult
// this helper rather than re-deriving the rule.
//
// Scoped to the dot deliberately: mentions pierce mute. See MentionBadge.
func (item ChannelItem) IsVisiblyUnread(state core.ReadState) bool {
	return state.HasUnread && !item.IsMuted
}

// MentionBadge reports the direct-mention count to render on this row, or
// 0 for no badge. It is the single source of truth for the badge
// predicate, the counterpart to IsVisiblyUnread.
//
// Two differences from IsVisiblyUnread:
//
//   - It ignores IsMuted. Slack keeps a muted channel grey and unbolded
//     for ordinary traffic but still badges an explicit @-mention; that
//     escape hatch is what makes muting safe on a busy channel.
//   - It requires HasUnread, so a stale non-zero mention_count cannot
//     outlive the unread flag that justifies it.
//
// The 99+ cap is applied by the renderer, not here: the DB keeps the true
// count so a later refresh below 100 shows the real number.
func (item ChannelItem) MentionBadge(state core.ReadState) int {
	if !state.HasUnread {
		return 0
	}
	if state.MentionCount < 0 {
		return 0
	}
	return state.MentionCount
}

// sectionFor is the package-level back-compat shim for callers
// (including tests) that don't have a *Model. It always uses
// config-mode logic. The Slack-mode dispatcher is *Model.sectionFor.
func sectionFor(item ChannelItem) string {
	return sectionForLegacy(item)
}

// isDMRow reports whether item is a one-to-one or group DM, the rows
// whose order follows activity rather than name.
func isDMRow(item ChannelItem) bool {
	return item.Type == "dm" || item.Type == "group_dm"
}

func isChannelRow(item ChannelItem) bool {
	return item.Type == "channel" || item.Type == "private"
}

// sectionForLegacy returns the config-mode section name an item belongs
// to, applying default fallback rules for items that have no explicit
// Section set. A configured Section wins; otherwise starred items land
// in Starred, then type-default sections. The Slack-mode dispatcher is
// the *Model.sectionFor method; this function is the back-compat path
// for callers without a Model and the implementation Slack-mode
// delegates to when no provider is wired.
func sectionForLegacy(item ChannelItem) string {
	if item.Section != "" {
		return item.Section
	}
	if item.IsStarred {
		return defaultStarredSection
	}
	if item.Type == "app" {
		return defaultAppsSection
	}
	if item.Type == "dm" || item.Type == "group_dm" {
		return defaultDMSection
	}
	return defaultChannelsSection
}

// orderedSections is the package-level back-compat shim. Tests and
// other call sites that don't have a *Model continue to use this; it
// always uses config-mode logic. The Slack-mode dispatcher is
// *Model.modelOrderedSections.
func orderedSections(items []ChannelItem, filtered []int) []string {
	return orderedSectionsLegacy(items, filtered, nil)
}

// SectionDefault is what a [sections."<name>"] entry says about a
// config-mode section beyond its patterns. A built-in section
// ("Starred", "Channels", "Direct Messages", "Apps") with an Order is
// placed among the custom ones; without one it stays at the end.
// Collapsed, when set, is the section's state until the user toggles it.
type SectionDefault struct {
	Order     *int
	Collapsed *bool
}

// orderedSectionsLegacy returns the section names in display order given the
// currently filtered items. Custom (user-defined) sections, and built-in
// sections that have an order in defaults, come first, sorted by order
// ascending then by first-appearance for ties. The remaining built-in
// fallback sections are appended at the end in this order: "Starred",
// "Direct Messages" (humans you talk to one-on-one), "Apps" (Slack apps
// and bots), then "Channels" (the firehose).
func orderedSectionsLegacy(items []ChannelItem, filtered []int, defaults map[string]SectionDefault) []string {
	type placedInfo struct {
		name      string
		order     int
		firstSeen int
	}
	var placed []placedInfo
	placedSeen := map[string]int{} // name -> index into placed
	trailing := map[string]bool{}

	for pos, idx := range filtered {
		item := items[idx]
		name := sectionForLegacy(item)
		order := item.SectionOrder

		if item.Section == "" {
			def := defaults[name]
			if def.Order == nil {
				trailing[name] = true
				continue
			}
			order = *def.Order
		}

		if existing, ok := placedSeen[name]; ok {
			placed[existing].order = min(placed[existing].order, order)
			continue
		}
		placedSeen[name] = len(placed)
		placed = append(placed, placedInfo{name: name, order: order, firstSeen: pos})
	}

	sort.SliceStable(placed, func(i, j int) bool {
		if placed[i].order != placed[j].order {
			return placed[i].order < placed[j].order
		}
		return placed[i].firstSeen < placed[j].firstSeen
	})

	out := make([]string, 0, len(placed)+4)
	for _, p := range placed {
		out = append(out, p.name)
	}
	for _, name := range []string{defaultStarredSection, defaultDMSection, defaultAppsSection, defaultChannelsSection} {
		if _, isPlaced := placedSeen[name]; trailing[name] && !isPlaced {
			out = append(out, name)
		}
	}
	return out
}

// syntheticView is a destination of the message pane that is not a channel.
// Adding one means adding a value here and a synthetic row that View() draws
// as active when it is the model's activeView.
type syntheticView int

const (
	viewNone syntheticView = iota
	viewThreads
	viewDrafts
	viewActivity
)

// navKind identifies the type of stop the cursor is sitting on. The
// sidebar is a flat list of stops (threads row, section headers, and
// channel rows), and the cursor is just an index into that list.
type navKind int

const (
	navThreads navKind = iota
	navDrafts
	navActivity
	navFindDM
	navCatchUp
	navHeader
	navChannel
)

// navItem is one selectable stop in the sidebar. Inter-section blank
// rows are NOT navItems — only things the user can land on with j/k.
type navItem struct {
	kind   navKind
	header string // section name when kind == navHeader
	fi     int    // index into m.filtered when kind == navChannel
}

type Model struct {
	items    []ChannelItem
	width    int // configurable panel width; 0 means defaultWidth
	yOffset  int // own scroll state -- replaces bubbles/viewport
	filter   string
	filtered []int // indices into items that match filter

	// presenceByUser is the authoritative live presence for DM peers,
	// keyed by DMUserID ("active"/"away"). It is updated by presence_change
	// WS events (UpdatePresenceByUser) and re-applied onto items on every
	// SetItems, so a sidebar rebuild (sections refresh, DM-name resolution,
	// workspace-ready) can't wipe live presence back to the "away" default
	// that freshly-built ChannelItems carry. Cleared on workspace switch
	// via ResetPresence. Also remembers events that arrive before their DM
	// item exists (startup race) so they apply once the item is set.
	presenceByUser map[string]string
	// statusByUser is presenceByUser's counterpart for custom status and
	// DND, with the same survive-rebuilds contract.
	statusByUser map[string]peerstatus.Status

	// Flat list of navigable stops in display order: threads row,
	// section headers, and channel rows belonging to expanded sections.
	// cursor indexes into nav and is the single source of truth for what
	// is currently selected. nav is rebuilt by rebuildNav() any time
	// items, filter, or collapse state changes.
	nav    []navItem
	cursor int

	// collapsed maps section name -> true when the section is collapsed.
	// Children of collapsed sections are excluded from nav and from the
	// rendered output; the section header still renders with a glyph
	// indicating collapse state and an aggregate unread badge when any
	// child has unreads.
	collapsed map[string]bool

	// sectionsProvider is the Slack-native sections data source. Nil
	// means "use config-glob behavior". When non-nil and Ready, the
	// orderedSections function returns the provider's verbatim order
	// and headers are keyed by section ID instead of name.
	sectionsProvider SectionsProvider
	// readStateReader returns the per-channel read state map for the
	// active workspace, keyed by channel ID. Set by App via
	// SetReadStateReader. May be nil — nil means "treat everything as
	// no-unread" (used during early construction).
	readStateReader func() map[string]core.ReadState
	// revealShown is revealUnreadHidden's scratch membership slice,
	// kept to avoid an allocation per Invalidate.
	revealShown []bool
	// collapseByID parallels `collapsed` for Slack-mode (ID-keyed).
	// Renames preserve collapse state because the ID is stable.
	// Populated lazily; lookups treat nil as empty. Used in Task 9.
	collapseByID map[string]bool
	// sectionDefaults holds the config-mode [sections] entries by name.
	sectionDefaults map[string]SectionDefault
	// startCollapsed is the state of a section never toggled
	// ([sidebar] start_collapsed).
	startCollapsed bool
	// showUnreadInCollapsed keeps unread rows (and the active channel)
	// of a collapsed section visible ([sidebar] show_unread_in_collapsed).
	showUnreadInCollapsed bool
	// catchUp turns on the "Catch up" row ([sidebar] catch_up).
	// catchUpCount is how many conversations NextUnread can reach, as of
	// the last rebuildNav; the row is there while it is above zero.
	catchUp      bool
	catchUpCount int
	// revealID is a channel SelectByID showed inside a collapsed
	// section before it became active; SetActiveChannelID clears it.
	revealID string

	// rightAlignBadges puts mention badges at the row's right end
	// ([sidebar] right_align_badges).
	rightAlignBadges bool
	// channelIndent shifts rows under a section header right by that
	// many cells ([sidebar] channel_indent).
	channelIndent int
	// slackStyle draws headers and rows as Slack does and sorts names
	// ignoring punctuation ([sidebar] slack_style).
	slackStyle bool
	// privateGlyph replaces "◆" before private channels when set
	// ([sidebar] private_glyph).
	privateGlyph string
	// activeOnly hides conversations inactive for activeOnlyWindow in
	// every section, like Slack's "Active only" ([sidebar] active_only).
	activeOnly bool
	// sortDMsByRecency orders dm/group_dm rows by activity instead of
	// by name, as Slack does ([sidebar] sort_dms_by_recency). The
	// Direct Messages header's control toggles it at runtime.
	sortDMsByRecency bool
	// sortChannelsByRecency orders channel/private rows by activity
	// ([sidebar] sort_channels, or Slack's channel_sort pref), and
	// boostUnreads puts the unread ones first (Slack's boost_unreads).
	sortChannelsByRecency bool
	boostUnreads          bool

	// Staleness filter: items whose last_read_ts (from the read-state
	// DB, fetched via readStateReader in rebuildFilter) is older than
	// staleThreshold are dropped from `filtered` (i.e. hidden from the
	// rendered sidebar). 0 disables the feature. activeID names the
	// channel currently displayed in the message pane and is always
	// exempt from staleness so the user doesn't lose track of it. nowFn
	// is injectable for deterministic tests; defaults to time.Now.
	staleThreshold time.Duration
	activeID       string
	// deactivated is the set of user IDs whose DM and app rows are hidden.
	// The App owns it: it is published whole and never written here, and
	// nil shows everyone (the option is off). The active conversation is
	// exempt, like staleness.
	deactivated map[string]bool
	// activeView is the synthetic view currently displayed in the message
	// pane, if any. While the cursor is on a different row, its row
	// renders with the same orange "active" indicator used for active
	// channels, and no channel row does.
	activeView syntheticView
	nowFn      func() time.Time

	// snappedSelection lets View() avoid snapping yOffset back to the
	// selected row on every render. While snappedSelection == cursor,
	// mouse-wheel / programmatic scrolls (ScrollUp/ScrollDown) are
	// preserved.
	snappedSelection int
	hasSnapped       bool
	// mentionPills enables the "Unread mentions" pills
	// ([sidebar] mention_pills).
	mentionPills bool
	// mentionAbove/Below index the nearest cacheRows row with an
	// unread mention above/below the window View() last drew, -1 for
	// none. Their pills cover window rows pillTop and pillBottom.
	mentionAbove, mentionBelow int
	pillTop, pillBottom        int

	// lastHeight is the viewport height of the most recent View() call.
	// PageDown/PageUp need it to know whether the viewport can still
	// scroll before deciding where the cursor lands.
	lastHeight int

	// version increments on every state change that could alter the rendered
	// View() output. The App layer caches the WRAPPED panel output (border +
	// exactSize) keyed on version + layout, so on compose keystrokes (where
	// version is unchanged) we reuse the previous frame's wrapped string.
	version int64

	// Render cache. cacheRows holds the pre-rendered (normal / selected) string
	// variants for every visible row including section headers and inter-section
	// blanks. Each row is exactly one rendered line, so we can build the visible
	// window by slicing this slice -- no string parsing, no width measurement.
	cacheRows   []renderRow
	cacheValid  bool
	cacheWidth  int
	cacheFiller string // pre-rendered empty row for vertical padding

	// Synthetic "Threads" row state. The Threads row is rendered at the
	// very top of the sidebar and is the first entry in nav. It is
	// selectable via j/k like a channel, but it is NOT a channel — when
	// the cursor sits on it, SelectedItem/SelectedID return zero / empty
	// and the App layer activates the threads view instead.
	threadsUnread int

	// Synthetic "Drafts" row state. Rendered directly below the Threads
	// row. Like the Threads row it is selectable via j/k but is NOT a
	// channel — when the cursor sits on it, SelectedItem/SelectedID
	// return zero / empty and the App layer activates the Drafts view.
	// draftsCount is how many drafts the workspace has (the badge), not
	// an unread count.
	draftsCount int

	// Synthetic "Activity" row state. Rendered directly below the
	// Drafts row. Like the Threads row it is selectable via j/k but is
	// NOT a channel — when the cursor sits on it, SelectedItem/SelectedID
	// return zero / empty and the App layer activates the Activity view.
	activityUnread int

	// focused tracks whether this panel currently has user focus. When
	// false, the cursor "▌" glyph dims from Accent to TextMuted (via
	// styles.SelectionBorderColor) so the unfocused selection doesn't
	// compete visually with the focused panel. Set by SetFocused() from
	// the App layer.
	focused bool

	// emojiCtx draws section header and DM status emoji as images when
	// image mode is on (SetEmojiContext, SetEmojiCustoms).
	// pendingFlushes holds the kitty uploads the placements of the last
	// buildCache need; View fires them right after that build.
	emojiCtx       messages.EmojiContext
	pendingFlushes []func(io.Writer) error
	// emojiCold reports that the last buildCache placed at least one
	// emoji image that is still loading (its cells reserved), so an
	// emoji fetch landing may change what the sidebar draws.
	emojiCold bool
}

// SetEmojiContext configures emoji-image rendering for section headers
// and DM status emoji. Invalidates the row cache.
func (m *Model) SetEmojiContext(ctx messages.EmojiContext) {
	if ctx.Cells != 1 && ctx.Cells != 2 {
		ctx.Cells = 2
	}
	m.emojiCtx = ctx
	m.cacheValid = false
	m.dirty()
}

// SetEmojiCustoms replaces only the workspace custom emoji map, so
// custom emoji that arrive after startup (CustomEmojisLoadedMsg) resolve
// to their artwork. Invalidates the row cache.
func (m *Model) SetEmojiCustoms(customs map[string]string) {
	m.emojiCtx.Customs = customs
	m.cacheValid = false
	m.dirty()
}

// HandleEmojiImageReady rebuilds the cached rows after an emoji image
// fetch finished (or failed), so a cold reservation becomes the image,
// or the glyph fallback. The URL is unused: every row is rebuilt, but
// only when the rows hold a cold reservation. Any surface's fetch lands
// here, and a warm image cannot change (new custom emoji go through
// SetEmojiCustoms).
func (m *Model) HandleEmojiImageReady(string) {
	if !m.emojiCold {
		return
	}
	m.cacheValid = false
	m.dirty()
}

// placeEmoji places the emoji a shortcode names as an image, collecting
// its upload for View. ok is false when it can't be placed (image mode
// off, no fetcher, unknown name, failed fetch); the caller then uses
// its glyph or text form. The placement is emojiCells() wide.
func (m *Model) placeEmoji(name string) (string, bool) {
	placement, flush, ok := emojiutil.PlaceShortcode(m.emojiCtx.PlaceCtx, name, m.emojiCtx.Customs, m.emojiCells())
	if !ok {
		return "", false
	}
	if strings.TrimSpace(placement) == "" {
		m.emojiCold = true
	}
	if flush != nil {
		m.pendingFlushes = append(m.pendingFlushes, flush)
	}
	return placement, true
}

func (m *Model) emojiCells() int {
	if m.emojiCtx.Cells == 1 {
		return 1
	}
	return 2
}

// flushEmojiUploads sends the kitty uploads the last buildCache's
// placements need. Each upload runs at most once however often it is
// fired, and uploading an image for a row scrolled out of view is
// harmless, so every one is sent.
func (m *Model) flushEmojiUploads() {
	for _, fl := range m.pendingFlushes {
		_ = fl(imgpkg.KittyOutput)
	}
	m.pendingFlushes = nil
}

// SetSectionsProvider injects a Slack-native sections data source.
// When non-nil and Ready, the sidebar renders sections in the
// provider's order and keys collapse state by section ID. Pass nil
// to revert to config-glob behavior.
func (m *Model) SetSectionsProvider(p SectionsProvider) {
	key, hadKey := m.currentCursorKey()
	m.sectionsProvider = p
	m.rebuildFilter()
	m.rebuildNavWithCursor(key, hadKey)
	m.cacheValid = false
	m.dirty()
}

// SetReadStateReader installs a callback that returns the per-channel
// read state map for the workspace currently presented by this sidebar.
// Called by View() at render time. Setting it invalidates the row cache
// so the next render reflects the new source.
func (m *Model) SetReadStateReader(f func() map[string]core.ReadState) {
	m.readStateReader = f
	m.cacheValid = false
	m.dirty()
}

// UnreadChannelIDs returns the IDs of the channels currently in the
// sidebar that render as unread (HasUnread && !IsMuted, via
// ChannelItem.IsVisiblyUnread), leaving out hidden deactivated DMs.
// Empty when no reader is installed. The channel finder's unread group
// uses it, so the finder matches the dots exactly.
func (m *Model) UnreadChannelIDs() map[string]bool {
	ids := map[string]bool{}
	if m.readStateReader == nil {
		return ids
	}
	state := m.readStateReader()
	for _, item := range m.items {
		// A hidden deactivated DM has no row to show the dot on.
		if item.IsVisiblyUnread(state[item.ID]) && !m.hidesPeer(item) {
			ids[item.ID] = true
		}
	}
	return ids
}

// UnreadChannelCount is the number of UnreadChannelIDs. Used by the App
// to compute the window title's active-workspace count, so it matches
// the dot population exactly.
func (m *Model) UnreadChannelCount() int {
	return len(m.UnreadChannelIDs())
}

// MentionTotal is the sum of the mention badges in the sidebar
// (ChannelItem.MentionBadge): @-mentions, broadcasts and unread DMs,
// muted channels included, hidden deactivated DMs left out. 0 when no
// reader is installed. status_command gets it as $SLK_MENTIONS.
func (m *Model) MentionTotal() int {
	if m.readStateReader == nil {
		return 0
	}
	state := m.readStateReader()
	total := 0
	for _, item := range m.items {
		if !m.hidesPeer(item) {
			total += item.MentionBadge(state[item.ID])
		}
	}
	return total
}

// hidesPeer reports whether item is a DM or app row whose peer is
// deactivated and so stays hidden, whatever its read state. The active
// conversation is the one exemption.
func (m *Model) hidesPeer(item ChannelItem) bool {
	return item.ID != m.activeID && core.IsHiddenPeerConversation(item.Type, item.DMUserID, m.deactivated)
}

// NextUnread returns the visibly-unread channel (HasUnread && !IsMuted)
// that follows afterID, wrapping around, and the fields the App needs to
// raise a ChannelSelectedMsg. afterID itself is always skipped so
// repeated calls advance through the unread set; pass the currently-open
// channel ID. dir > 0 walks forward (next), dir < 0 walks backward
// (previous). ok is false when no *other* channel is unread (an empty
// inbox, or afterID is the only unread one).
//
// Walk order is m.filtered -- the section-sorted order the sidebar renders
// in -- so a/A traverse unread channels top-to-bottom rather than raw feed
// order. Unread channels are never removed by the staleness filter
// (IsStale returns false whenever hasUnread), so every unread channel is
// reachable.
//
// m.filtered is built by rebuildFilter, which does NOT apply collapse
// state (collapse is handled later, in rebuildNav). So the walk deliberately
// includes unread channels inside collapsed sections, even though those
// rows aren't currently visible -- and since the default layout collapses
// the "Channels" firehose, a/A will jump into it and the caller's
// SelectByID shows the target under the collapsed header. This matches the
// desktop client, which also surfaces unread channels regardless of
// section collapse; it's an intentional "catch up on all unreads" skim,
// not just "what's on screen".
func (m *Model) NextUnread(afterID string, dir int) (id, name, chType string, ok bool) {
	return m.nextMatching(afterID, dir, ChannelItem.IsVisiblyUnread)
}

// NextMention is NextUnread restricted to rows that show a mention badge
// (ChannelItem.MentionBadge > 0): @-mentions, broadcasts and unread DMs.
// Like the badge, it ignores mute, so a muted channel that named you is
// still reachable. Walk order, wrapping and the afterID skip match
// NextUnread.
func (m *Model) NextMention(afterID string, dir int) (id, name, chType string, ok bool) {
	return m.nextMatching(afterID, dir, func(item ChannelItem, state core.ReadState) bool {
		return item.MentionBadge(state) > 0
	})
}

// nextMatching walks m.filtered from afterID in direction dir, wrapping
// around, and returns the first other row that match accepts.
func (m *Model) nextMatching(afterID string, dir int, match func(ChannelItem, core.ReadState) bool) (id, name, chType string, ok bool) {
	if m.readStateReader == nil {
		return "", "", "", false
	}
	n := len(m.filtered)
	if n == 0 {
		return "", "", "", false
	}
	state := m.readStateReader()
	step := 1
	if dir < 0 {
		step = -1
	}
	// Anchor one step *behind* afterID so the loop's first probe (off=1)
	// is afterID's neighbour in the walk direction. When afterID isn't in
	// the visible set, the sentinel (-1 forward / n backward) makes the
	// first press land on the top / bottom row: the ((start+step*off)%n+n)%n
	// normalization maps -1+1 -> 0 and n-1 -> n-1.
	start := -1
	if step < 0 {
		start = n
	}
	for pos, idx := range m.filtered {
		if m.items[idx].ID == afterID {
			start = pos
			break
		}
	}
	for off := 1; off <= n; off++ {
		item := m.items[m.filtered[((start+step*off)%n+n)%n]]
		if item.ID == afterID {
			continue
		}
		if match(item, state[item.ID]) {
			return item.ID, item.Name, item.Type, true
		}
	}
	return "", "", "", false
}

// Invalidate forces the next View() call to re-read read state from
// the installed reader. Called by App.Update on ReadStateChangedMsg.
//
// It also reveals hidden items that have turned unread. The staleness
// filter otherwise runs only when items, settings, the name filter or
// the active channel change, so a DM that arrived hidden -- e.g. upserted
// by im_created before its first message, with no last_read yet --
// stayed hidden after that message made it unread. The reveal only adds
// rows: an item that has gone stale stays put until the next full
// rebuild, rather than vanishing from under the cursor.
func (m *Model) Invalidate() {
	if m.readStateReader != nil {
		state := m.readStateReader()
		key, hadKey := m.currentCursorKey()
		revealed := false
		if len(m.filtered) < len(m.items) {
			revealed = m.revealUnreadHidden(state)
		}
		// A read mark changes DM and channel recency, so the order has
		// to follow even when no hidden row was revealed.
		if revealed || m.sortDMsByRecency || m.sortChannelsByRecency {
			m.sortFiltered(state)
			m.rebuildNavWithCursor(key, hadKey)
		}
	}
	if m.showUnreadInCollapsed || m.catchUp {
		// Read state decides which collapsed rows, and whether the Catch
		// up row, show.
		m.rebuildNavPreserveCursor()
	}
	m.cacheValid = false
	m.dirty()
	// active_only: a dormant channel that gets a new message comes back.
	if m.activeOnly {
		m.refilter()
	}
}

// revealUnreadHidden appends to m.filtered every hidden item that has
// unread messages, which exempts it from the staleness filter, and
// reports whether it added any. Items the name filter excludes stay
// hidden. The caller re-sorts m.filtered.
func (m *Model) revealUnreadHidden(state map[string]core.ReadState) bool {
	if cap(m.revealShown) < len(m.items) {
		m.revealShown = make([]bool, len(m.items))
	}
	shown := m.revealShown[:len(m.items)]
	clear(shown)
	for _, idx := range m.filtered {
		shown[idx] = true
	}
	lower := text.Fold(m.filter)
	revealed := false
	for i, item := range m.items {
		if shown[i] || !state[item.ID].HasUnread {
			continue
		}
		// A deactivated peer's DM is hidden on purpose, not as stale: an
		// unread message (an old one, usually) does not bring it back.
		if m.hidesPeer(item) {
			continue
		}
		if m.filter != "" && !strings.Contains(text.Fold(item.Name), lower) {
			continue
		}
		m.filtered = append(m.filtered, i)
		revealed = true
	}
	return revealed
}

// SetCatchUp sets whether a "Catch up" row counts the unread
// conversations below Activity while there are any.
func (m *Model) SetCatchUp(on bool) {
	if m.catchUp == on {
		return
	}
	m.catchUp = on
	m.rebuildNavPreserveCursor()
	m.cacheValid = false
	m.dirty()
}

// SetShowUnreadInCollapsed sets whether a collapsed section still shows
// its unread channels and the active channel.
func (m *Model) SetShowUnreadInCollapsed(on bool) {
	if m.showUnreadInCollapsed == on {
		return
	}
	m.showUnreadInCollapsed = on
	m.rebuildNavPreserveCursor()
	m.cacheValid = false
	m.dirty()
}

// hiddenByCollapse reports whether item's row is left out of nav because
// its section is collapsed. buildCache draws what nav holds.
func (m *Model) hiddenByCollapse(section string, item ChannelItem, readState map[string]core.ReadState) bool {
	// A name filter shows every match: a collapsed section must not hide
	// the row the user typed for.
	if m.filter != "" || !m.IsCollapsed(section) || item.ID == m.activeID || item.ID == m.revealID {
		return false
	}
	if !m.showUnreadInCollapsed {
		return true
	}
	state := readState[item.ID]
	return !item.IsVisiblyUnread(state) && item.MentionBadge(state) == 0
}

// useSlackSections reports whether Slack-mode rendering is active.
// True iff a non-nil provider is set AND it currently Ready.
func (m *Model) useSlackSections() bool {
	return m.sectionsProvider != nil && m.sectionsProvider.Ready()
}

// sectionFor returns the section key (Slack section ID in Slack mode,
// section name in config mode) an item belongs to. Items without an
// explicit Section get a default based on type: in Slack mode, the
// default is whichever provider-returned section has the matching
// type (direct_messages / recent_apps / channels). In config mode,
// the existing string constants apply.
func (m *Model) sectionFor(item ChannelItem) string {
	if item.Section != "" {
		return item.Section
	}
	if m.useSlackSections() {
		// Find the appropriate default-type section in the provider.
		var dmID, appsID, channelsID string
		for _, meta := range m.sectionsProvider.OrderedSlackSections() {
			switch meta.Type {
			case "direct_messages":
				if dmID == "" {
					dmID = meta.ID
				}
			case "recent_apps":
				if appsID == "" {
					appsID = meta.ID
				}
			case "channels":
				if channelsID == "" {
					channelsID = meta.ID
				}
			}
		}
		switch item.Type {
		case "app":
			if appsID != "" {
				return appsID
			}
		case "dm", "group_dm":
			if dmID != "" {
				return dmID
			}
		}
		return channelsID // may be ""; rare edge case
	}
	return sectionForLegacy(item)
}

// modelOrderedSections returns the section keys in display order for
// the current model state. Slack mode: provider's verbatim list,
// returning IDs of sections that have at least one filtered item OR
// are standard-typed. Config mode: legacy algorithm.
func (m *Model) modelOrderedSections(filtered []int) []string {
	if !m.useSlackSections() {
		return orderedSectionsLegacy(m.items, filtered, m.sectionDefaults)
	}
	metas := m.sectionsProvider.OrderedSlackSections()
	hasItem := map[string]bool{}
	for _, idx := range filtered {
		hasItem[m.sectionFor(m.items[idx])] = true
	}
	out := make([]string, 0, len(metas))
	for _, meta := range metas {
		// An empty standard section still shows, except under a name
		// filter, where it would be a header with no matches.
		if (meta.Type == "standard" && m.filter == "") || hasItem[meta.ID] {
			out = append(out, meta.ID)
		}
	}
	return out
}

// SetFocused records whether the sidebar currently holds user focus and
// invalidates the render cache so the cursor glyph re-renders with the
// appropriate color (Accent when focused, TextMuted when not). The cursor
// color is baked into cacheRows during buildCache, so a focus change
// requires a full rebuild — but only when the value actually flips, to
// avoid spurious cache invalidations on every render.
func (m *Model) SetFocused(focused bool) {
	if m.focused == focused {
		return
	}
	m.focused = focused
	m.cacheValid = false
	m.dirty()
}

// InvalidateCache forces the render cache to be rebuilt on next View().
// Call this after theme changes.
func (m *Model) InvalidateCache() {
	m.cacheValid = false
	m.version++
}

// now returns the current time, using the injected clock if set so
// tests can produce deterministic staleness results.
func (m *Model) now() time.Time {
	if m.nowFn != nil {
		return m.nowFn()
	}
	return time.Now()
}

// SetNowFunc injects a clock for tests. Pass nil to revert to time.Now.
func (m *Model) SetNowFunc(fn func() time.Time) {
	key, hadKey := m.currentCursorKey()
	m.nowFn = fn
	m.rebuildFilter()
	m.rebuildNavWithCursor(key, hadKey)
	m.cacheValid = false
	m.dirty()
}

// SetMentionPills turns the "Unread mentions" pills on or off.
func (m *Model) SetMentionPills(enabled bool) {
	m.mentionPills = enabled
	m.dirty()
}

// SetStaleThreshold sets the maximum age for a channel's LastReadTS
// before the channel is auto-hidden from the sidebar. Pass 0 (or
// negative) to disable. Re-runs the filter immediately so the change
// is reflected on the next View().
func (m *Model) SetStaleThreshold(d time.Duration) {
	if m.staleThreshold == d {
		return
	}
	key, hadKey := m.currentCursorKey()
	m.staleThreshold = d
	m.rebuildFilter()
	m.rebuildNavWithCursor(key, hadKey)
	m.cacheValid = false
	m.dirty()
}

// SetRightAlignBadges puts mention badges at the right end of their rows.
func (m *Model) SetRightAlignBadges(enabled bool) {
	m.rightAlignBadges = enabled
	m.cacheValid = false
	m.dirty()
}

// SetChannelIndent indents the rows under each section header by n
// cells, clamped to [0, maxChannelIndent].
func (m *Model) SetChannelIndent(n int) {
	m.channelIndent = min(max(n, 0), maxChannelIndent)
	m.cacheValid = false
	m.dirty()
}

// maxChannelIndent keeps an indented name readable in the narrowest
// sidebar.
const maxChannelIndent = 6

// SetSlackStyle turns on Slack's sidebar look: no "▾" on expanded
// headers, regular-weight headers, no unread dot (bold is enough), and
// names sorted ignoring punctuation.
func (m *Model) SetSlackStyle(enabled bool) {
	m.slackStyle = enabled
	m.refilter()
}

// SetPrivateGlyph sets the glyph drawn before private channels; ""
// keeps "◆".
func (m *Model) SetPrivateGlyph(glyph string) {
	m.privateGlyph = glyph
	m.cacheValid = false
	m.dirty()
}

// SetActiveOnly hides conversations with no activity in
// activeOnlyWindow, whatever their section, as Slack's "Active only"
// sidebar filter does.
func (m *Model) SetActiveOnly(enabled bool) {
	m.activeOnly = enabled
	m.refilter()
}

// SetSortDMsByRecency orders Direct Messages and group DMs by recent
// activity (unread first) instead of by name.
func (m *Model) SetSortDMsByRecency(enabled bool) {
	if m.sortDMsByRecency == enabled {
		return
	}
	m.sortDMsByRecency = enabled
	m.refilter()
}

// SetChannelSort orders channels and private channels by recent
// activity instead of by name, with unread ones first when boostUnreads
// is set.
func (m *Model) SetChannelSort(recent, boostUnreads bool) {
	if m.sortChannelsByRecency == recent && m.boostUnreads == boostUnreads {
		return
	}
	m.sortChannelsByRecency = recent
	m.boostUnreads = boostUnreads
	m.refilter()
}

// ToggleSortDMsByRecency flips the DM ordering and returns the new
// state. The Direct Messages header's sort control calls it.
func (m *Model) ToggleSortDMsByRecency() bool {
	m.SetSortDMsByRecency(!m.sortDMsByRecency)
	return m.sortDMsByRecency
}

// SetDeactivatedUsers sets the user IDs whose DM and app rows are hidden;
// nil shows everyone. The map is kept, not copied, so the caller must not
// write it afterwards. Keeps the cursor on the same item.
func (m *Model) SetDeactivatedUsers(users map[string]bool) {
	m.deactivated = users
	m.refilter()
}

// refilter re-runs the filter and sort, keeping the cursor on its row.
func (m *Model) refilter() {
	key, hadKey := m.currentCursorKey()
	m.rebuildFilter()
	m.rebuildNavWithCursor(key, hadKey)
	m.cacheValid = false
	m.dirty()
}

// SetActiveChannelID names the channel currently shown in the message
// pane. The active channel is always exempt from staleness hiding so
// the user can never have the visible chat disappear from the sidebar
// while they're reading it.
func (m *Model) SetActiveChannelID(id string) {
	if m.activeID == id {
		return
	}
	key, hadKey := m.currentCursorKey()
	m.activeID = id
	m.revealID = "" // the active channel shows itself now
	m.rebuildFilter()
	m.rebuildNavWithCursor(key, hadKey)
	m.cacheValid = false
	m.dirty()
}

// SetThreadsActive marks the synthetic "Threads" row as the active
// destination in the message pane. Mirrors SetActiveChannelID for normal
// channels.
func (m *Model) SetThreadsActive() { m.setViewActive(viewThreads) }

// SetDraftsActive marks the synthetic "Drafts" row as the active
// destination in the message pane.
func (m *Model) SetDraftsActive() { m.setViewActive(viewDrafts) }

// SetActivityActive marks the synthetic "Activity" row as the active
// destination in the message pane.
func (m *Model) SetActivityActive() { m.setViewActive(viewActivity) }

// ClearActiveView hands the active marker back to the active channel,
// for when the message pane returns to it from a synthetic view.
func (m *Model) ClearActiveView() { m.setViewActive(viewNone) }

// setViewActive makes v the displayed synthetic view, replacing any other.
func (m *Model) setViewActive(v syntheticView) {
	if m.activeView == v {
		return
	}

	m.activeView = v
	m.dirty()
}

// isActiveRow reports whether r is the destination the message pane shows.
func (m *Model) isActiveRow(r renderRow) bool {
	if r.active == "" {
		return false
	}

	switch m.activeView {
	case viewThreads:
		return r.isThreadsRow
	case viewDrafts:
		return r.isDraftsRow
	case viewActivity:
		return r.isActivityRow
	default:
		return r.channelID != "" && r.channelID == m.activeID
	}
}

// Version returns a counter that increments any time the View() output could
// change. Callers can compare against a previously-seen version to know
// whether to recompute downstream layout / wrapping.
func (m *Model) Version() int64 { return m.version }

// dirty bumps the version. Called from every state-mutating method.
func (m *Model) dirty() { m.version++ }

func New(items []ChannelItem) Model {
	m := Model{items: items, mentionAbove: -1, mentionBelow: -1}
	m.rebuildFilter()
	m.rebuildNav()
	// Default selection is the synthetic Threads row at the top.
	m.cursor = 0
	return m
}

// IsThreadsSelected reports whether the synthetic "Threads" row is the
// selected entry.
func (m *Model) IsThreadsSelected() bool {
	if m.cursor < 0 || m.cursor >= len(m.nav) {
		return false
	}
	return m.nav[m.cursor].kind == navThreads
}

// SelectThreadsRow moves the cursor to the synthetic Threads row.
func (m *Model) SelectThreadsRow() {
	for i, n := range m.nav {
		if n.kind == navThreads {
			if m.cursor != i {
				m.cursor = i
				m.dirty()
			}
			return
		}
	}
}

// IsDraftsSelected reports whether the synthetic "Drafts" row is the
// selected entry. Mirrors IsThreadsSelected.
func (m *Model) IsDraftsSelected() bool {
	if m.cursor < 0 || m.cursor >= len(m.nav) {
		return false
	}
	return m.nav[m.cursor].kind == navDrafts
}

// SelectDraftsRow moves the cursor to the synthetic Drafts row.
func (m *Model) SelectDraftsRow() {
	for i, n := range m.nav {
		if n.kind == navDrafts {
			if m.cursor != i {
				m.cursor = i
				m.dirty()
			}
			return
		}
	}
}

// IsActivitySelected reports whether the synthetic "Activity" row is
// the selected entry. Mirrors IsThreadsSelected.
func (m *Model) IsActivitySelected() bool {
	if m.cursor < 0 || m.cursor >= len(m.nav) {
		return false
	}
	return m.nav[m.cursor].kind == navActivity
}

// IsFindDMSelected reports whether the cursor is on the "Find a DM..."
// row above Direct Messages.
func (m *Model) IsFindDMSelected() bool {
	if m.cursor < 0 || m.cursor >= len(m.nav) {
		return false
	}
	return m.nav[m.cursor].kind == navFindDM
}

// IsCatchUpSelected reports whether the "Catch up" row is the selected
// entry.
func (m *Model) IsCatchUpSelected() bool {
	return m.cursor >= 0 && m.cursor < len(m.nav) && m.nav[m.cursor].kind == navCatchUp
}

// SelectActivityRow moves the cursor to the synthetic Activity row.
func (m *Model) SelectActivityRow() {
	for i, n := range m.nav {
		if n.kind == navActivity {
			if m.cursor != i {
				m.cursor = i
				m.dirty()
			}
			return
		}
	}
}

// IsSectionHeaderSelected reports whether the cursor is on a section
// header. When ok is true, name is the section name (e.g. "Channels",
// "Direct Messages", or a custom section name).
func (m *Model) IsSectionHeaderSelected() (name string, ok bool) {
	if m.cursor < 0 || m.cursor >= len(m.nav) {
		return "", false
	}
	n := m.nav[m.cursor]
	if n.kind != navHeader {
		return "", false
	}
	return n.header, true
}

// IsCollapsed reports whether the named section is currently collapsed.
// In Slack mode, the section parameter is a section ID and lookup uses
// collapseByID (so renames preserve state). In config mode, it's a
// section name and lookup uses collapsed. A config-mode section never
// toggled takes its [sections] entry's collapsed value when set. Failing
// that, the firehose "Channels" and the "Apps" sections are collapsed so
// the sidebar opens on pinned sections and human DMs, and any other
// section is collapsed iff [sidebar] start_collapsed is on.
func (m *Model) IsCollapsed(section string) bool {
	if c, ok := m.collapseState()[section]; ok {
		return c
	}

	if !m.useSlackSections() {
		if c := m.sectionDefaults[section].Collapsed; c != nil {
			return *c
		}
		if section == defaultChannelsSection || section == defaultAppsSection {
			return true
		}
	}
	return m.startCollapsed
}

// SetSectionDefaults replaces the config-mode [sections] entries of the
// workspace on screen. The model keeps the map; callers never write it
// afterwards.
func (m *Model) SetSectionDefaults(defaults map[string]SectionDefault) {
	key, hadKey := m.currentCursorKey()
	m.sectionDefaults = defaults
	m.rebuildFilter()
	m.rebuildNavWithCursor(key, hadKey)
	m.cacheValid = false
	m.dirty()
}

// collapseState is the toggled-state map for the current mode.
func (m *Model) collapseState() map[string]bool {
	if m.useSlackSections() {
		if m.collapseByID == nil {
			m.collapseByID = map[string]bool{}
		}
		return m.collapseByID
	}
	if m.collapsed == nil {
		m.collapsed = map[string]bool{}
	}
	return m.collapsed
}

// SetStartCollapsed sets whether sections the user has not toggled
// start collapsed ([sidebar] start_collapsed).
func (m *Model) SetStartCollapsed(on bool) {
	if m.startCollapsed == on {
		return
	}
	m.startCollapsed = on
	m.rebuildNavPreserveCursor()
	m.cacheValid = false
	m.dirty()
}

// SetCollapsedSections restores toggles from an earlier session, keyed as
// ToggleCollapse keys them. Both modes get all of them: a Slack section ID
// is never also a config section's name.
func (m *Model) SetCollapsedSections(collapsed map[string]bool) {
	m.collapseByID = maps.Clone(collapsed)
	m.collapsed = maps.Clone(collapsed)
	m.rebuildNavPreserveCursor()
	m.cacheValid = false
	m.dirty()
}

// ToggleCollapse flips the collapsed state of the named section. The
// cursor stays on the section's header (if it was already there) so a
// subsequent toggle just expands again. Dispatches to collapseByID in
// Slack mode (ID-keyed; survives renames), collapsed in config mode.
func (m *Model) ToggleCollapse(section string) {
	collapsed := m.IsCollapsed(section)
	m.collapseState()[section] = !collapsed
	// Rebuild nav since the set of selectable rows changed. Preserve
	// the cursor's logical target (header / threads / channel ID) so
	// the user keeps their place.
	m.rebuildNavPreserveCursor()
	m.cacheValid = false
	m.dirty()
}

// ToggleCollapseSelected toggles the section currently under the cursor.
// No-op if the cursor isn't on a section header.
func (m *Model) ToggleCollapseSelected() bool {
	name, ok := m.IsSectionHeaderSelected()
	if !ok {
		return false
	}
	m.ToggleCollapse(name)
	return true
}

// SetThreadsUnreadCount updates the badge count shown next to the Threads row.
// Invalidates the render cache when the count changes.
func (m *Model) SetThreadsUnreadCount(n int) {
	if n < 0 {
		n = 0
	}
	if m.threadsUnread != n {
		m.threadsUnread = n
		m.cacheValid = false
		m.dirty()
	}
}

// ThreadsUnreadCount returns the current Threads-row unread badge count.
func (m *Model) ThreadsUnreadCount() int { return m.threadsUnread }

// SetDraftsCount updates the badge count shown next to the Drafts row.
// Zero hides the badge, the same as an unread count of zero.
func (m *Model) SetDraftsCount(n int) {
	if n < 0 {
		n = 0
	}
	if m.draftsCount != n {
		m.draftsCount = n
		m.cacheValid = false
		m.dirty()
	}
}

// DraftsCount returns the current Drafts-row badge count.
func (m *Model) DraftsCount() int { return m.draftsCount }

// SetActivityUnreadCount updates the badge count shown next to the
// Activity row. Mirrors SetThreadsUnreadCount.
func (m *Model) SetActivityUnreadCount(n int) {
	if n < 0 {
		n = 0
	}
	if m.activityUnread != n {
		m.activityUnread = n
		m.cacheValid = false
		m.dirty()
	}
}

// ActivityUnreadCount returns the current Activity-row unread badge count.
func (m *Model) ActivityUnreadCount() int { return m.activityUnread }

// SetItems replaces the sidebar's channel list. It does NOT reset the
// cursor to the Threads row — SetItems is called on every routine
// refresh (presence updates, unread changes, channel-list resync, etc.)
// and clobbering selection on those refreshes would be wrong. Callers
// that want to reset selection to the default Threads row on a major
// context change (e.g. workspace switch) should explicitly call
// SelectThreadsRow() after SetItems.
func (m *Model) SetItems(items []ChannelItem) {
	// Capture identity before replacing either items or filtered indices.
	// Looking it up after a reorder can silently select a different peer.
	key, hadKey := m.currentCursorKey()
	m.items = items
	m.applyPresence()
	m.rebuildFilter()
	m.rebuildNavWithCursor(key, hadKey)
	m.cacheValid = false
	m.dirty()
}

// applyPresence overwrites each DM item's Presence and Status with the
// authoritative live values from presenceByUser and statusByUser, so a
// rebuild that supplies stale/default state doesn't clobber the real
// state. No-op when nothing is known.
func (m *Model) applyPresence() {
	if len(m.presenceByUser) == 0 && len(m.statusByUser) == 0 {
		return
	}
	for i := range m.items {
		uid := m.items[i].DMUserID
		if uid == "" {
			continue
		}
		if p, ok := m.presenceByUser[uid]; ok {
			m.items[i].Presence = p
		}
		if st, ok := m.statusByUser[uid]; ok {
			m.items[i].Status = st
		}
	}
}

// ResetPresence forgets all remembered per-user presence, status and
// DND. Called on workspace switch so the newly-active workspace starts
// from its own cache-seeded items rather than the previous workspace's
// peers.
func (m *Model) ResetPresence() {
	m.presenceByUser = nil
	m.statusByUser = nil
}

// UpsertItem inserts a new ChannelItem keyed by ID, or updates an existing
// item in place if the ID is already present. On update, all descriptive
// fields are overwritten from the supplied item. Read state (HasUnread,
// LastReadTS) is no longer mirrored on ChannelItem -- it lives exclusively
// in the read-state DB and is read at render time via the readStateReader
// callback, so there's nothing to preserve here.
//
// Re-runs the staleness filter so a freshly-added item (or one whose
// staleness state may have changed) is reflected in the visible list
// immediately.
func (m *Model) UpsertItem(item ChannelItem) {
	key, hadKey := m.currentCursorKey()
	// Seed the incoming item with known live presence so a DM opened at
	// runtime shows the right dot immediately instead of the "away"
	// default it was built with.
	if item.DMUserID != "" {
		if p, ok := m.presenceByUser[item.DMUserID]; ok {
			item.Presence = p
		}
		if st, ok := m.statusByUser[item.DMUserID]; ok {
			item.Status = st
		}
	}
	for i := range m.items {
		if m.items[i].ID == item.ID {
			m.items[i] = item
			m.rebuildFilter()
			m.rebuildNavWithCursor(key, hadKey)
			m.cacheValid = false
			m.dirty()
			return
		}
	}
	m.items = append(m.items, item)
	m.rebuildFilter()
	m.rebuildNavWithCursor(key, hadKey)
	m.cacheValid = false
	m.dirty()
}

// SetItemStarred moves channelID's row into or out of the Starred
// section: the optimistic half of /star and /unstar, applied before
// Slack answers and reverted by the ChannelStarSetMsg arm when it
// refuses. Starring sets the item's IsStarred flag always. In
// Slack-native sections mode it also sets the item's Section to the
// provider's stars section (the engine side updates the same
// membership in its SectionStore); config mode (Matrix, glob sections)
// groups an unsectioned starred row under the built-in "Starred"
// header from the flag. Un-starring clears the Section in Slack mode
// and drops the row into its type's default section — a channel that
// was in a custom section before it was starred lands there instead,
// until the next section refresh re-resolves it. Without a provider a
// configured Section is left alone, so starring it does not erase the
// configured section and silently ungroup the row; an unsectioned row
// still moves to the built-in Starred group. Reports whether the item
// was found.
func (m *Model) SetItemStarred(channelID string, starred bool) bool {
	found := false
	key, hadKey := m.currentCursorKey()
	starsID := m.starsSectionID()
	for i := range m.items {
		if m.items[i].ID != channelID {
			continue
		}
		m.items[i].IsStarred = starred
		if starsID != "" {
			if starred {
				m.items[i].Section = starsID
			} else {
				m.items[i].Section = ""
			}
		}
		found = true
		break
	}
	if !found {
		return false
	}
	m.rebuildFilter()
	m.rebuildNavWithCursor(key, hadKey)
	m.cacheValid = false
	m.dirty()
	return true
}

// ItemStarState returns channelID's starred flag and section, for the
// star paths that snapshot a row before an optimistic move and restore
// it when Slack refuses.
func (m *Model) ItemStarState(channelID string) (starred bool, section string, ok bool) {
	for i := range m.items {
		if m.items[i].ID == channelID {
			return m.items[i].IsStarred, m.items[i].Section, true
		}
	}
	return false, "", false
}

// SetItemStarState restores channelID's starred flag and section in
// one step, rebuilding the nav like SetItemStarred. Reports whether
// the item was found.
func (m *Model) SetItemStarState(channelID string, starred bool, section string) bool {
	found := false
	key, hadKey := m.currentCursorKey()
	for i := range m.items {
		if m.items[i].ID != channelID {
			continue
		}
		m.items[i].IsStarred = starred
		m.items[i].Section = section
		found = true
		break
	}
	if !found {
		return false
	}
	m.rebuildFilter()
	m.rebuildNavWithCursor(key, hadKey)
	m.cacheValid = false
	m.dirty()
	return true
}

// starsSectionID returns the provider's stars section ID, or "" when
// there is none (no Slack sections, or the workspace has no stars
// section). An empty ID leaves the item's Section empty, so a star in
// a workspace without the section changes nothing visually - matching
// what the section store does with the membership.
func (m *Model) starsSectionID() string {
	if !m.useSlackSections() || m.sectionsProvider == nil {
		return ""
	}
	for _, meta := range m.sectionsProvider.OrderedSlackSections() {
		if meta.Type == "stars" {
			return meta.ID
		}
	}
	return ""
}

// IsItemStarred reports channelID's starred flag, and whether the
// item was found at all. The toggle paths read it to decide which way
// to flip.
func (m *Model) IsItemStarred(channelID string) (starred, ok bool) {
	for i := range m.items {
		if m.items[i].ID == channelID {
			return m.items[i].IsStarred, true
		}
	}
	return false, false
}

// AllItems returns a copy of the full unfiltered item slice, including
// items currently hidden by the staleness filter. Use this when you need
// to inspect every conversation the model knows about (e.g. tests, or
// upsert paths that key off ID); use VisibleItems for what's actually
// rendered. The returned slice is a defensive copy — mutations do not
// affect the model. Items() (uncopied) is the cheaper read-only choice
// on hot production paths.
func (m *Model) AllItems() []ChannelItem {
	out := make([]ChannelItem, len(m.items))
	copy(out, m.items)
	return out
}

func (m *Model) SelectedID() string {
	if m.cursor < 0 || m.cursor >= len(m.nav) {
		return ""
	}
	n := m.nav[m.cursor]
	if n.kind != navChannel {
		return ""
	}
	if n.fi < 0 || n.fi >= len(m.filtered) {
		return ""
	}
	return m.items[m.filtered[n.fi]].ID
}

func (m *Model) SelectedItem() (ChannelItem, bool) {
	if m.cursor < 0 || m.cursor >= len(m.nav) {
		return ChannelItem{}, false
	}
	n := m.nav[m.cursor]
	if n.kind != navChannel {
		return ChannelItem{}, false
	}
	if n.fi < 0 || n.fi >= len(m.filtered) {
		return ChannelItem{}, false
	}
	return m.items[m.filtered[n.fi]], true
}

func (m *Model) MoveDown() {
	if m.cursor+1 < len(m.nav) {
		m.cursor++
		m.dirty()
	}
}

func (m *Model) MoveUp() {
	if m.cursor > 0 {
		m.cursor--
		m.dirty()
	}
}

// ScrollUp moves the viewport up by n rows without changing the selection.
// Marks the current cursor as already-snapped so View() leaves yOffset alone
// on the next render -- prevents the snap branch from yanking the viewport
// back to keep the (unchanged) selection visible.
func (m *Model) ScrollUp(n int) {
	if n <= 0 {
		return
	}
	m.yOffset -= n
	if m.yOffset < 0 {
		m.yOffset = 0
	}
	m.snappedSelection = m.cursor
	m.hasSnapped = true
	m.dirty()
}

// ScrollDown moves the viewport down by n rows. View() clamps to the
// max valid offset for the current content height. See ScrollUp for the
// snap-guard rationale.
func (m *Model) ScrollDown(n int) {
	if n > 0 {
		m.yOffset += n
		m.snappedSelection = m.cursor
		m.hasSnapped = true
		m.dirty()
	}
}

// ViewportAtTop reports whether the sidebar viewport is scrolled to the top.
func (m *Model) ViewportAtTop() bool {
	return m.yOffset == 0
}

// PageDown is the keyboard half-page/page scroll (ctrl+d, PgDn) with vim
// semantics: the viewport and the cursor both move down n rows, so the
// cursor keeps its screen position and lands on whichever row now sits
// there. When the viewport is already at the bottom and cannot move, the
// cursor jumps to the last navigable row instead. Contrast ScrollDown,
// the mouse-wheel scroll, which leaves the cursor alone until it would
// leave the window.
func (m *Model) PageDown(n int) { m.pageBy(n) }

// PageUp is PageDown's mirror (ctrl+u, PgUp): viewport and cursor move up
// together; at the top, the cursor jumps to the first navigable row.
func (m *Model) PageUp(n int) { m.pageBy(-n) }

func (m *Model) pageBy(delta int) {
	if delta == 0 || len(m.nav) == 0 {
		return
	}
	dir := 1
	if delta < 0 {
		dir = -1
	}

	// Without a rendered layout (a key before the first frame) there is
	// no row geometry to keep; step the cursor by nav items instead.
	if !m.cacheValid || len(m.cacheRows) == 0 || m.lastHeight <= 0 {
		m.cursor += delta
		if m.cursor < 0 {
			m.cursor = 0
		}
		if m.cursor > len(m.nav)-1 {
			m.cursor = len(m.nav) - 1
		}
		m.dirty()
		return
	}

	maxOffset := len(m.cacheRows) - m.lastHeight
	if maxOffset < 0 {
		maxOffset = 0
	}
	newOffset := m.yOffset + delta
	if newOffset < 0 {
		newOffset = 0
	}
	if newOffset > maxOffset {
		newOffset = maxOffset
	}

	var targetLine int
	if newOffset == m.yOffset {
		// Nothing left to scroll: jump the cursor to the end.
		if dir > 0 {
			targetLine = len(m.cacheRows) - 1
		} else {
			targetLine = 0
		}
	} else {
		// Keep the cursor's screen row: shift it by exactly what the
		// viewport moved.
		line := -1
		for i, r := range m.cacheRows {
			if r.navIdx == m.cursor {
				line = i
				break
			}
		}
		if line < 0 {
			return
		}
		targetLine = line + (newOffset - m.yOffset)
	}

	// Land on a navigable row: continue in the scroll direction past
	// blank separators, and fall back to the other direction at the
	// list's edge.
	newCursor := m.nearestNavigable(targetLine, dir)
	if newCursor < 0 {
		newCursor = m.nearestNavigable(targetLine, -dir)
	}

	m.yOffset = newOffset
	if newCursor >= 0 {
		m.cursor = newCursor
	}
	m.snappedSelection = m.cursor
	m.hasSnapped = true
	m.dirty()
}

// nearestNavigable returns the nav index of the first navigable cacheRow
// at or beyond line in direction dir (+1 down, -1 up), or -1 if none.
func (m *Model) nearestNavigable(line, dir int) int {
	for i := line; i >= 0 && i < len(m.cacheRows); i += dir {
		if m.cacheRows[i].navIdx >= 0 {
			return m.cacheRows[i].navIdx
		}
	}
	return -1
}

func (m *Model) GoToTop() {
	if m.cursor != 0 && len(m.nav) > 0 {
		m.cursor = 0
		m.dirty()
	}
}

func (m *Model) GoToBottom() {
	if last := len(m.nav) - 1; last >= 0 && m.cursor != last {
		m.cursor = last
		m.dirty()
	}
}

// Items returns all channel items.
func (m *Model) Items() []ChannelItem {
	return m.items
}

// Item returns the channel item with the given ID, if present.
func (m *Model) Item(channelID string) (ChannelItem, bool) {
	for _, it := range m.items {
		if it.ID == channelID {
			return it, true
		}
	}
	return ChannelItem{}, false
}

// SetFilter narrows the list to items whose folded name contains the
// folded filter (text.Fold: case- and accent-insensitive). While a
// filter is set the cursor goes to the first matching channel, so Enter
// opens it; clearing the filter keeps the cursor on the row it was on, revealing
// it when its section is collapsed.
func (m *Model) SetFilter(filter string) {
	key, hadKey := m.currentCursorKey()
	m.filter = filter
	m.rebuildFilter()
	if filter == "" {
		m.rebuildNavWithCursor(key, hadKey)
		if hadKey && key.kind == navChannel {
			// A match inside a collapsed section drops out of nav now;
			// reveal it so the cursor stays on it, not the header.
			m.SelectByID(key.id)
		}
	} else {
		m.rebuildNav()
		m.cursor = 0
		for i, n := range m.nav {
			if n.kind == navChannel {
				m.cursor = i
				break
			}
		}
	}
	m.cacheValid = false
	m.dirty()
}

// Filter returns the name filter SetFilter last set.
func (m *Model) Filter() string { return m.filter }

func (m *Model) VisibleItems() []ChannelItem {
	var result []ChannelItem
	for _, idx := range m.filtered {
		result = append(result, m.items[idx])
	}
	return result
}

// PresenceByUser returns the authoritative live presence last recorded
// for userID via UpdatePresenceByUser, and whether one has been
// recorded at all. Used by the user-profile dialog, which shows
// presence only when it is known.
func (m *Model) PresenceByUser(userID string) (string, bool) {
	if p, ok := m.presenceByUser[userID]; ok {
		return p, true
	}
	// A workspace switch clears presenceByUser and restores the cached
	// value onto the items; read it from the DM row in that window.
	for i := range m.items {
		if m.items[i].DMUserID == userID && m.items[i].Presence != "" {
			return m.items[i].Presence, true
		}
	}
	return "", false
}

// DisplayPresenceFor returns the presence each of userIDs shows at now:
// the authoritative live value when one is recorded, else the value on
// the user's DM row, with DND overriding both while its deadline holds.
// It walks the item list once, so seeding a picker for a whole workspace
// does not rescan the list once per user. Users with no row and no live
// value get "".
func (m *Model) DisplayPresenceFor(userIDs []string, now time.Time) map[string]string {
	out := make(map[string]string, len(userIDs))
	if len(userIDs) == 0 {
		return out
	}
	itemPresence := make(map[string]string, len(m.items))
	itemStatus := make(map[string]peerstatus.Status, len(m.items))
	for i := range m.items {
		uid := m.items[i].DMUserID
		if uid == "" {
			continue
		}
		if p := m.items[i].Presence; p != "" {
			if _, ok := itemPresence[uid]; !ok {
				itemPresence[uid] = p
			}
		}
		if _, ok := itemStatus[uid]; !ok {
			itemStatus[uid] = m.items[i].Status
		}
	}
	for _, uid := range userIDs {
		p, ok := m.presenceByUser[uid]
		if !ok {
			p = itemPresence[uid]
		}
		st, ok := m.statusByUser[uid]
		if !ok {
			st = itemStatus[uid]
		}
		if st.InDND(now) {
			p = "dnd"
		}
		out[uid] = p
	}
	return out
}

// DNDByUser reports whether the user is in Do Not Disturb at now,
// including a status whose deadline has not passed yet.
func (m *Model) DNDByUser(userID string, now time.Time) bool {
	return m.statusFor(userID).InDND(now)
}

// UpdatePresenceByUser records the authoritative live presence for a user
// and updates any DM item whose DMUserID matches. Recording in
// presenceByUser (even when no item matches yet) makes the value survive
// later SetItems rebuilds and applies it to items that appear afterward
// (startup race).
func (m *Model) UpdatePresenceByUser(userID, presence string) {
	if userID == "" {
		return
	}
	if m.presenceByUser == nil {
		m.presenceByUser = make(map[string]string)
	}
	m.presenceByUser[userID] = presence
	for i := range m.items {
		if m.items[i].DMUserID == userID {
			if m.items[i].Presence != presence {
				m.items[i].Presence = presence
				m.cacheValid = false
				m.dirty()
			}
			return
		}
	}
}

// UpdateStatusByUser records a user's custom status with
// UpdatePresenceByUser's contract: remembered across SetItems rebuilds
// and applied to DM rows that appear later. DND is left as it was.
func (m *Model) UpdateStatusByUser(userID, emoji, text string, expires time.Time) {
	if userID == "" {
		return
	}
	m.setStatus(userID, m.statusFor(userID).WithStatus(emoji, text, expires))
}

// UpdateHuddleByUser records a user's huddle state; see
// UpdateStatusByUser. Status and DND are left as they were.
func (m *Model) UpdateHuddleByUser(userID, state string, expires time.Time) {
	if userID == "" {
		return
	}
	m.setStatus(userID, m.statusFor(userID).WithHuddle(state, expires))
}

// UpdateDNDByUser records a user's DND state; see UpdateStatusByUser.
// The custom status is left as it was.
func (m *Model) UpdateDNDByUser(userID string, on bool, end time.Time) {
	if userID == "" {
		return
	}
	m.setStatus(userID, m.statusFor(userID).WithDND(on, end))
}

// statusFor is the current status for userID: the remembered live value,
// else the cache-seeded value on its DM row.
func (m *Model) statusFor(userID string) peerstatus.Status {
	if st, ok := m.statusByUser[userID]; ok {
		return st
	}
	for i := range m.items {
		if m.items[i].DMUserID == userID {
			return m.items[i].Status
		}
	}
	return peerstatus.Status{}
}

func (m *Model) setStatus(userID string, st peerstatus.Status) {
	if m.statusByUser == nil {
		m.statusByUser = make(map[string]peerstatus.Status)
	}
	m.statusByUser[userID] = st
	for i := range m.items {
		if m.items[i].DMUserID == userID && m.items[i].Status != st {
			m.items[i].Status = st
			m.cacheValid = false
			m.dirty()
		}
	}
}

// ExpireStatuses drops custom statuses and DND whose deadline has passed
// and reports whether any DM row changed, so a periodic tick repaints
// only when something actually expired.
func (m *Model) ExpireStatuses(now time.Time) bool {
	for uid, st := range m.statusByUser {
		if st.Expired(now) {
			m.statusByUser[uid] = st.Clear(now)
		}
	}
	changed := false
	for i := range m.items {
		if st := m.items[i].Status; st.Expired(now) {
			m.items[i].Status = st.Clear(now)
			changed = true
		}
	}
	if changed {
		m.cacheValid = false
		m.dirty()
	}
	return changed
}

func (m *Model) SelectByID(id string) {
	// Fast path: the channel is already in nav (its section is expanded).
	for i, n := range m.nav {
		if n.kind != navChannel {
			continue
		}
		if m.items[m.filtered[n.fi]].ID == id {
			if m.cursor != i {
				m.cursor = i
				m.dirty()
			}
			return
		}
	}
	// Slow path: the channel is in m.filtered but its section is
	// collapsed and was therefore omitted from nav. Reveal just that
	// row under the header (the rest stays collapsed) and re-select.
	for fi, idx := range m.filtered {
		if m.items[idx].ID != id {
			continue
		}
		if m.IsCollapsed(m.sectionFor(m.items[idx])) {
			m.revealID = id
			m.rebuildNavPreserveCursor()
			m.cacheValid = false
			m.dirty()
		}
		// Now find the channel in the freshly-rebuilt nav.
		for i, n := range m.nav {
			if n.kind == navChannel && n.fi == fi {
				if m.cursor != i {
					m.cursor = i
					m.dirty()
				}
				return
			}
		}
		return
	}
}

func (m *Model) rebuildFilter() {
	// Perf instrumentation: rebuildFilter calls readStateReader (a
	// synchronous SQLite GetWorkspaceReadState) and runs a sort over the
	// channel list. It's called on every channel switch via
	// SetActiveChannelID -- one of two readStateReader hits per switch
	// (the other is inside buildCache). SLK_DEBUG-gated.
	var perfStart time.Time
	if debuglog.Enabled() {
		perfStart = time.Now()
		defer func() {
			debuglog.Perf("sidebar.rebuildFilter items=%d filtered=%d took=%s",
				len(m.items), len(m.filtered), time.Since(perfStart))
		}()
	}
	m.filtered = nil
	lower := text.Fold(m.filter)
	now := m.now()
	// Fetch read state once for the whole filter pass so IsStale can
	// see the same hasUnread/lastReadTS the rest of the sidebar does.
	// nil-safe: when no reader is installed (early construction, some
	// tests) every lookup returns the zero value and IsStale's
	// type-aware empty-LastReadTS branch handles it.
	var readState map[string]core.ReadState
	if m.readStateReader != nil {
		readState = m.readStateReader()
	}
	for i, item := range m.items {
		if m.filter != "" && !strings.Contains(text.Fold(item.Name), lower) {
			continue
		}
		// Deactivated peers are hidden before staleness so they stay
		// hidden whatever their read state, starred or not. The active
		// conversation is the only exemption.
		if m.hidesPeer(item) {
			continue
		}
		// Staleness filter: drop items the user hasn't read in a long
		// time, with the active channel always exempt so it can't
		// disappear out from under them.
		state := readState[item.ID]
		if item.ID != m.activeID && IsStale(item, state.HasUnread, state.LastReadTS, m.staleThreshold, now) {
			continue
		}
		if item.ID != m.activeID && m.activeOnly && isInactive(item, state, now) {
			continue
		}
		m.filtered = append(m.filtered, i)
	}
	m.sortFiltered(readState)
}

// sortFiltered sorts m.filtered into the order the sidebar renders.
func (m *Model) sortFiltered(readState map[string]core.ReadState) {
	// Sort filtered indices to match the visual section display order so that
	// j/k navigation traverses items in the same order they're rendered.
	// Within the stars section, channels form one block before
	// people/app/group conversations. Within each block (and other sections):
	//   1. Channels with ChannelOrder > 0 come first, sorted ascending
	//      (from SectionDef "<pattern>:<N>" suffixes; config-mode only).
	//   2. Channels with equal ChannelOrder sort alphabetically by name.
	//      A second pass (sortRecentInSections) then reorders the unpinned
	//      DM slots by activity when sortDMsByRecency is on, and the
	//      unpinned channel slots when sortChannelsByRecency is on.
	//      Section order is preserved.
	// Snapshot star identities once per rebuild, not inside the comparator.
	// Slack mode takes them from the provider's stars section; config mode
	// (Matrix, glob sections) has the built-in Starred section.
	stars := make(map[string]bool)
	if m.useSlackSections() {
		for _, sec := range m.sectionsProvider.OrderedSlackSections() {
			if sec.Type == "stars" {
				stars[sec.ID] = true
			}
		}
	} else {
		stars[defaultStarredSection] = true
	}
	sectionOrder := m.modelOrderedSections(m.filtered)
	rank := make(map[string]int, len(sectionOrder))
	for i, name := range sectionOrder {
		rank[name] = i
	}
	sort.SliceStable(m.filtered, func(a, b int) bool {
		ia, ib := m.filtered[a], m.filtered[b]
		sa, sb := m.sectionFor(m.items[ia]), m.sectionFor(m.items[ib])
		ra, rb := rank[sa], rank[sb]
		if ra != rb {
			return ra < rb
		}
		if sa == sb && stars[sa] {
			ca := m.items[ia].Type == "channel" || m.items[ia].Type == "private"
			cb := m.items[ib].Type == "channel" || m.items[ib].Type == "private"
			if ca != cb {
				return ca
			}
		}
		// Within a section: annotated (ChannelOrder > 0) before
		// un-annotated; among annotated, lower wins.
		oa, ob := m.items[ia].ChannelOrder, m.items[ib].ChannelOrder
		if (oa > 0) != (ob > 0) {
			return oa > 0
		}
		if oa != ob {
			return oa < ob
		}
		na, nb := text.Fold(m.items[ia].Name), text.Fold(m.items[ib].Name)
		if m.slackStyle {
			if ka, kb := slackSortKey(na), slackSortKey(nb); ka != kb {
				return ka < kb
			}
		}
		return na < nb
	})
	m.sortRecentInSections(readState)
}

// sortRecentInSections reorders only the unpinned DM slots of each
// section when sortDMsByRecency is on, and the unpinned channel slots
// when sortChannelsByRecency is on, leaving every other row where the
// alphabetical sort put it.
// Sorting DMs inside the main comparator would make the order
// intransitive in a section mixing DMs with channels or apps: the
// name comparisons around the DM would contradict its recency
// comparison with another DM.
func (m *Model) sortRecentInSections(readState map[string]core.ReadState) {
	if !m.sortDMsByRecency && !m.sortChannelsByRecency {
		return
	}
	for start := 0; start < len(m.filtered); {
		section := m.sectionFor(m.items[m.filtered[start]])
		end := start + 1
		for end < len(m.filtered) && m.sectionFor(m.items[m.filtered[end]]) == section {
			end++
		}
		if m.sortDMsByRecency {
			m.sortRecentSlots(m.filtered[start:end], isDMRow, true, readState)
		}
		if m.sortChannelsByRecency {
			m.sortRecentSlots(m.filtered[start:end], isChannelRow, m.boostUnreads, readState)
		}
		start = end
	}
}

// sortRecentSlots sorts the unpinned rows matching match in slots (a
// contiguous slice of m.filtered belonging to one section) by
// recentBefore, writing the result back into the same slots. Pinned
// rows keep the position the ChannelOrder sort gave them.
func (m *Model) sortRecentSlots(slots []int, match func(ChannelItem) bool, unreadFirst bool, readState map[string]core.ReadState) {
	var at []int
	for i, idx := range slots {
		if match(m.items[idx]) && m.items[idx].ChannelOrder == 0 {
			at = append(at, i)
		}
	}
	if len(at) < 2 {
		return
	}
	ordered := make([]int, len(at))
	for i, pos := range at {
		ordered[i] = slots[pos]
	}
	sort.SliceStable(ordered, func(a, b int) bool {
		return m.recentBefore(m.items[ordered[a]], m.items[ordered[b]], unreadFirst, readState)
	})
	for i, pos := range at {
		slots[pos] = ordered[i]
	}
}

// recentBefore orders two rows by activity: unread first when
// unreadFirst is set, then the newest recorded message (LatestTS),
// falling back to LastReadTS, then name.
func (m *Model) recentBefore(a, b ChannelItem, unreadFirst bool, readState map[string]core.ReadState) bool {
	da, db := readState[a.ID], readState[b.ID]
	if unreadFirst && da.HasUnread != db.HasUnread {
		return da.HasUnread
	}
	ta, oka := parseSlackTS(dmActivityTS(da))
	tb, okb := parseSlackTS(dmActivityTS(db))
	if oka && okb && !ta.Equal(tb) {
		return ta.After(tb)
	}
	if oka != okb {
		return oka
	}
	na, nb := text.Fold(a.Name), text.Fold(b.Name)
	if m.slackStyle {
		if ka, kb := slackSortKey(na), slackSortKey(nb); ka != kb {
			return ka < kb
		}
	}
	return na < nb
}

// dmActivityTS is the timestamp a DM's recency order uses: the newest
// message the cache saw, else the last read mark when no message time
// is known.
func dmActivityTS(state core.ReadState) string {
	if state.LatestTS != "" {
		return state.LatestTS
	}
	return state.LastReadTS
}

// cursorKey captures what the cursor is logically pointing at, in a
// form that survives a rebuild of m.nav. After rebuildNav() we look the
// key up in the new nav and re-set the cursor so the user keeps their
// place across collapse toggles, item refreshes, etc.
type cursorKey struct {
	kind   navKind
	header string // for navHeader
	id     string // channel ID for navChannel
}

func (m *Model) currentCursorKey() (cursorKey, bool) {
	if m.cursor < 0 || m.cursor >= len(m.nav) {
		return cursorKey{}, false
	}
	n := m.nav[m.cursor]
	switch n.kind {
	case navThreads:
		return cursorKey{kind: navThreads}, true
	case navDrafts:
		return cursorKey{kind: navDrafts}, true
	case navActivity:
		return cursorKey{kind: navActivity}, true
	case navFindDM:
		return cursorKey{kind: navFindDM}, true
	case navCatchUp:
		return cursorKey{kind: navCatchUp}, true
	case navHeader:
		return cursorKey{kind: navHeader, header: n.header}, true
	case navChannel:
		if n.fi < 0 || n.fi >= len(m.filtered) {
			return cursorKey{}, false
		}
		return cursorKey{kind: navChannel, id: m.items[m.filtered[n.fi]].ID}, true
	}
	return cursorKey{}, false
}

// rebuildNav rebuilds m.nav from the current items, filter, and
// collapse state. m.cursor is left unchanged; callers that want to
// preserve the user's selection across rebuilds should use
// rebuildNavPreserveCursor instead.
func (m *Model) rebuildNav() {
	sectionOrder := m.modelOrderedSections(m.filtered)

	// Bucket filter indices by section in display order.
	bucket := map[string][]int{}
	for fi, idx := range m.filtered {
		key := m.sectionFor(m.items[idx])
		bucket[key] = append(bucket[key], fi)
	}

	var readState map[string]core.ReadState
	if (m.showUnreadInCollapsed || m.catchUp) && m.readStateReader != nil {
		readState = m.readStateReader()
	}

	nav := make([]navItem, 0, 5+len(sectionOrder))
	nav = append(nav, navItem{kind: navThreads})
	nav = append(nav, navItem{kind: navDrafts})
	nav = append(nav, navItem{kind: navActivity})
	// Catch up belongs directly under Activity, like Slack's mobile app.
	m.catchUpCount = 0
	if m.catchUp {
		for _, idx := range m.filtered {
			// The open conversation is being read, and NextUnread skips it.
			if item := m.items[idx]; item.ID != m.activeID && item.IsVisiblyUnread(readState[item.ID]) {
				m.catchUpCount++
			}
		}
	}
	if m.catchUpCount > 0 {
		nav = append(nav, navItem{kind: navCatchUp})
	}
	if !m.hasDMSection(sectionOrder) {
		nav = append(nav, navItem{kind: navFindDM})
	}
	for _, name := range sectionOrder {
		if m.isDMSection(name) {
			nav = append(nav, navItem{kind: navFindDM})
		}
		nav = append(nav, navItem{kind: navHeader, header: name})
		for _, fi := range bucket[name] {
			if m.hiddenByCollapse(name, m.items[m.filtered[fi]], readState) {
				continue
			}
			nav = append(nav, navItem{kind: navChannel, fi: fi})
		}
	}
	m.nav = nav
	if m.cursor < 0 || m.cursor >= len(m.nav) {
		m.cursor = 0
	}
}

// rebuildNavPreserveCursor rebuilds m.nav and tries to keep the cursor
// pointing at the same logical target (Threads / a section header / a
// specific channel). Falls back to the Threads row when the previous
// target no longer exists.
func (m *Model) rebuildNavPreserveCursor() {
	key, hadKey := m.currentCursorKey()
	m.rebuildNavWithCursor(key, hadKey)
}

// rebuildNavWithCursor restores an identity captured before an item/filter
// mutation. hadKey=false leaves normal cursor clamping in place; a removed
// target falls back to Threads. Callers that reorder items must capture the
// key before mutation rather than interpreting old nav indices afterward.
func (m *Model) rebuildNavWithCursor(key cursorKey, hadKey bool) {
	m.rebuildNav()
	if !hadKey {
		return
	}
	for i, n := range m.nav {
		switch {
		case key.kind == navThreads && n.kind == navThreads:
			m.cursor = i
			return
		case key.kind == navDrafts && n.kind == navDrafts:
			m.cursor = i
			return
		case key.kind == navActivity && n.kind == navActivity:
			m.cursor = i
			return
		case key.kind == navFindDM && n.kind == navFindDM:
			m.cursor = i
			return
		case key.kind == navCatchUp && n.kind == navCatchUp:
			m.cursor = i
			return
		case key.kind == navHeader && n.kind == navHeader && n.header == key.header:
			m.cursor = i
			return
		case key.kind == navChannel && n.kind == navChannel:
			if n.fi >= 0 && n.fi < len(m.filtered) && m.items[m.filtered[n.fi]].ID == key.id {
				m.cursor = i
				return
			}
		}
	}
	// Previous target gone. A channel still in m.filtered was hidden by
	// its collapsed section: fall back to that section's header. Anything
	// else (e.g. filtered out) falls back to the Threads row.
	m.cursor = 0
	if key.kind != navChannel {
		return
	}
	for _, idx := range m.filtered {
		if m.items[idx].ID != key.id {
			continue
		}
		section := m.sectionFor(m.items[idx])
		for i, n := range m.nav {
			if n.kind == navHeader && n.header == section {
				m.cursor = i
				return
			}
		}
		return
	}
}

// aggregateForSection returns the two figures a collapsed section
// header displays for the named section, over the items currently in
// m.filtered. Both come from one walk of the same read state, so they
// cannot disagree about which channels the section contains.
//
// unread is the count of channels-with-unreads. Muted channels are
// excluded so the aggregate matches the per-row treatment (no dot, dim
// foreground) — the user has explicitly asked Slack to ignore those
// channels' unread activity. After the read-state sync rewrite, integer
// unread counts are abandoned in favor of a boolean has_unread per
// channel; this aggregate counts channels-with-unreads instead of
// summing per-channel counts. The DB (read via readStateReader) is the
// source of truth.
//
// mentions is the SUM of per-channel MentionBadge values, not a count
// of channels with mentions. The row-level badge answers "how many
// times was I named here"; a header answering a different question with
// the same glyph would teach the user the wrong thing.
//
// The two deliberately disagree about mute: MentionBadge ignores
// IsMuted, so a muted channel feeds mentions but not unread. That is
// the same asymmetry the rows already show — muting silences chatter,
// not someone naming you.
// allMuted reports whether every mention counted came from a muted
// channel. A collapsed header dims its badge only in that case: if any
// unmuted channel in the section is holding a mention, the header must
// shout as loudly as that row would.
func (m *Model) aggregateForSection(section string) (unread, mentions int, allMuted bool) {
	var readState map[string]core.ReadState
	if m.readStateReader != nil {
		readState = m.readStateReader()
	}
	allMuted = true
	for _, idx := range m.filtered {
		item := m.items[idx]
		if m.sectionFor(item) != section {
			continue
		}
		state := readState[item.ID]
		if item.IsVisiblyUnread(state) {
			unread++
		}
		if n := item.MentionBadge(state); n > 0 {
			mentions += n
			if !item.IsMuted {
				allMuted = false
			}
		}
	}
	return unread, mentions, allMuted
}

// mentionBadgeStyleFor picks the badge style for a row or header.
// Muted mentions still render -- muting silences chatter, not someone
// naming you -- but at a lower volume than an unmuted one.
func mentionBadgeStyleFor(muted bool) lipgloss.Style {
	if muted {
		return styles.MutedMentionBadgeStyle()
	}
	return styles.MentionBadgeStyle()
}

// renderRow describes a single rendered row in the sidebar.
//
// For navigable rows (Threads, section headers, channel items) we
// pre-render BOTH the selected and unselected variants in buildCache
// so that selection movement (j/k) needs no lipgloss work in View().
// For inter-section blank rows the two variants are identical.
//
// navIdx links the row back to its entry in m.nav so View() can find
// the selected row in O(1) using the cursor. -1 means "not navigable"
// (blank separators, the optional 'No channels' placeholder).
type renderRow struct {
	normal   string // rendered as a non-selected row
	selected string // rendered with the selection cursor + selected style
	active   string // rendered with the orange "currently-entered" indicator; empty when not applicable
	height   int    // rendered terminal height (always 1 for headers/blanks)
	navIdx   int    // index into m.nav, or -1
	// channelID is set on channel rows and used by View() to swap in the
	// `active` variant when the row matches m.activeID. Empty for headers,
	// blanks, and the Threads row.
	channelID string
	// isThreadsRow flags the synthetic Threads row so View() can swap in
	// the `active` variant whenever m.activeView is viewThreads (mirroring
	// the channelID-based check used for channels).
	isThreadsRow bool
	// mention marks a row carrying an unread-mention badge (a channel,
	// or a collapsed header summing them), for the "Unread mentions"
	// pills View() floats over the edges when one is scrolled away.
	mention bool
	// isDraftsRow flags the synthetic Drafts row so View() can swap in
	// the `active` variant whenever m.activeView is viewDrafts.
	isDraftsRow bool
	// isActivityRow flags the synthetic Activity row so View() can swap
	// in the `active` variant whenever m.activeView is viewActivity.
	isActivityRow bool
	// isFindDMRow flags the "Find a DM..." row above Direct Messages.
	isFindDMRow bool
	// sortStart/sortEnd are the row columns of a section header's sort
	// control. Both 0 when the row has none.
	sortStart, sortEnd int
}

// buildCache rebuilds m.cacheRows for the given width. Expensive; runs only
// when items, filter, width, or theme change.
//
// Each entry in m.nav corresponds to exactly one renderRow with
// row.navIdx == nav index. View() uses this to find the selected line
// and to substitute the "selected" variant in O(1).
func (m *Model) buildCache(width int) {
	// Perf instrumentation: buildCache walks m.nav, calls readStateReader
	// (second SQLite GetWorkspaceReadState per channel switch), and
	// produces a styled row per visible item. Called on every channel
	// switch via View() after the cache is invalidated by
	// SetActiveChannelID. SLK_DEBUG-gated.
	var perfStart time.Time
	if debuglog.Enabled() {
		perfStart = time.Now()
		defer func() {
			debuglog.Perf("sidebar.buildCache width=%d items=%d nav=%d rows=%d took=%s",
				width, len(m.items), len(m.nav), len(m.cacheRows), time.Since(perfStart))
		}()
	}
	m.cacheValid = true
	m.cacheWidth = width
	m.cacheRows = m.cacheRows[:0]
	m.pendingFlushes = nil
	m.emojiCold = false
	m.cacheFiller = lipgloss.NewStyle().Width(width).Background(styles.SidebarBackground).Render("")

	// Per-channel read state for the active workspace. The DB is the
	// source of truth for unread indicators; ChannelItem.UnreadCount
	// is no longer consulted by rendering. A nil reader (early
	// construction, tests without wiring) means "treat everything as
	// no-unread" — lookups on a nil map return the zero ReadState.
	var readState map[string]core.ReadState
	if m.readStateReader != nil {
		readState = m.readStateReader()
	}

	// Reverse-index nav by section name and by filter idx so we can map
	// each rendered row back to its nav index. Headers are uniquely
	// keyed by section name; channels by their filter idx.
	headerNavIdx := map[string]int{}
	channelNavIdx := map[int]int{} // filter idx -> nav idx
	threadsIdx := -1
	draftsIdx := -1
	activityIdx := -1
	findDMIdx := -1
	catchUpIdx := -1
	for i, n := range m.nav {
		switch n.kind {
		case navThreads:
			threadsIdx = i
		case navDrafts:
			draftsIdx = i
		case navActivity:
			activityIdx = i
		case navFindDM:
			findDMIdx = i
		case navCatchUp:
			catchUpIdx = i
		case navHeader:
			headerNavIdx[n.header] = i
		case navChannel:
			channelNavIdx[n.fi] = i
		}
	}

	sectionOrder := m.modelOrderedSections(m.filtered)

	// Combine sidebar bg + fg so styled glyphs (private/DM prefixes, cursor,
	// unread dots) restore both colors after their ANSI reset.
	bgAnsi := messages.SidebarBgANSI() + messages.SidebarFgANSI() // compute once outside loop

	// Style objects allocated once per cache build.
	cursorStyle := lipgloss.NewStyle().Foreground(styles.SelectionBorderColor(m.focused))
	activeBorderStyle := lipgloss.NewStyle().Foreground(styles.Warning)
	dotStyle := lipgloss.NewStyle().Foreground(styles.Primary)
	privateStyle := lipgloss.NewStyle().Foreground(styles.Warning)

	cursorSelected := cursorStyle.Render("▌")
	activeBorder := activeBorderStyle.Render("▌")
	pillAttrs := messages.SidebarSelectedANSI()
	if pillAttrs != "" {
		pillAttrs += "\x1b[1m"
	}
	unreadDotStr := dotStyle.Render("●")
	privateGlyph := "◆"
	if m.privateGlyph != "" {
		privateGlyph = m.privateGlyph
	}
	privatePrefix := privateStyle.Render(privateGlyph + " ")
	// Read private channels use a *plain* "◆ " glyph (no inline ANSI
	// styling) so the prefix inherits the surrounding row style the
	// same way the public-channel "# " does. Inline-styled prefixes
	// emit an ANSI reset; ReapplyBgAfterResets then re-injects the
	// brighter SidebarFgANSI for everything after the reset, which
	// overrides ChannelNormal's TextMuted foreground and made read
	// private rows appear lighter than read public rows.
	privatePrefixMuted := privateGlyph + " "
	if m.slackStyle {
		privatePrefix = privatePrefixMuted
	}
	dmActivePrefix := styles.PresenceOnline.Render("● ")
	dmAwayPrefix := styles.PresenceAway.Render("○ ")
	// DND replaces the presence dot, like Slack's badge on the avatar.
	dmDNDPrefix := lipgloss.NewStyle().Foreground(styles.Warning).Render(peerstatus.DNDGlyph + " ")
	statusNow := time.Now()
	// Apps use a filled square glyph to visually distinguish them from
	// human DMs (which use a circle). No presence concept for apps --
	// they're always "available". Two variants mirror the private-channel
	// treatment: a styled (warning-colored) glyph for unread rows that
	// pop, and a plain glyph for read rows so they inherit
	// ChannelNormal's muted foreground without the SidebarFgANSI
	// reset-and-reinject bumping the row text brighter than read
	// public/dm rows.
	appPrefix := lipgloss.NewStyle().Foreground(styles.Warning).Render("▣ ")
	appPrefixMuted := "▣ "
	groupDMPrefix := styles.PresenceAway.Render("● ")

	// unreadRow draws a synthetic row whose count is of unread things:
	// bold with a badge while there are any.
	unreadRow := func(name string, count int) renderRow {
		label, base, attrs := " "+name, styles.ChannelNormal, bgAnsi
		badge := ""
		if count > 0 {
			badge = m.countBadge(label, count, width, dotStyle)
			base = styles.ChannelUnread
			attrs += "\x1b[1m"
		}
		draw := func(style lipgloss.Style, text string) string {
			return style.Width(width - 2).Render(messages.ReapplyBgAfterResets(text+badge, attrs))
		}
		selected := draw(styles.ChannelSelected, cursorSelected+name)
		if pillAttrs != "" {
			selected = pillRow(label+badge, width, pillAttrs)
		}
		return renderRow{
			normal:   draw(base, label),
			selected: selected,
			active:   draw(styles.ChannelSelected, activeBorder+name),
			height:   1,
		}
	}

	// Synthetic "Threads" row, always rendered at the very top of the sidebar
	// (before any section). Selectable like a channel; the App layer activates
	// the threads view when IsThreadsSelected() is true.
	threadsRow := unreadRow("⚑ Threads", m.threadsUnread)
	threadsRow.navIdx = threadsIdx
	threadsRow.isThreadsRow = true
	m.cacheRows = append(m.cacheRows, threadsRow)

	// Synthetic "Drafts" row, rendered directly below Threads. The App
	// activates the Drafts view when IsDraftsSelected() is true. The
	// count is how many drafts exist, not an unread: it stays in the
	// row's own style (no bold, no ChannelUnread, no accent "•"),
	// however large it is. Selection and the active-view bar still use
	// their own styles, below.
	draftsLabel := " ✎ Drafts"
	draftsCursor := cursorSelected + "✎ Drafts"
	draftsActiveLabel := activeBorder + "✎ Drafts"
	if m.draftsCount > 0 {
		suffix := " " + fmt.Sprintf("%d", m.draftsCount)
		draftsLabel += suffix
		draftsCursor += suffix
		draftsActiveLabel += suffix
	}
	draftsAttrs := bgAnsi
	draftsPill := draftsLabel
	draftsLabel = messages.ReapplyBgAfterResets(draftsLabel, draftsAttrs)
	draftsCursor = messages.ReapplyBgAfterResets(draftsCursor, draftsAttrs)
	draftsActiveLabel = messages.ReapplyBgAfterResets(draftsActiveLabel, draftsAttrs)
	draftsNormal := styles.ChannelNormal.Width(width - 2).Render(draftsLabel)
	draftsSelectedRow := styles.ChannelSelected.Width(width - 2).Render(draftsCursor)
	if pillAttrs != "" {
		draftsSelectedRow = pillRow(draftsPill, width, pillAttrs)
	}
	draftsActiveRow := styles.ChannelSelected.Width(width - 2).Render(draftsActiveLabel)
	m.cacheRows = append(m.cacheRows, renderRow{
		normal:      draftsNormal,
		selected:    draftsSelectedRow,
		active:      draftsActiveRow,
		height:      1,
		navIdx:      draftsIdx,
		isDraftsRow: true,
	})

	// Synthetic "Activity" row, rendered directly below the Drafts row.
	// Same treatment as the Threads row (see above): the App layer
	// activates the Activity view when IsActivitySelected() is true.
	activityRow := unreadRow("◉ Activity", m.activityUnread)
	activityRow.navIdx = activityIdx
	activityRow.isActivityRow = true
	m.cacheRows = append(m.cacheRows, activityRow)

	// "Catch up" row, below Activity and only while nav holds it. It opens
	// a conversation rather than a view, so it is never the active row.
	if catchUpIdx >= 0 {
		catchUpRow := unreadRow("⇣ Catch up", m.catchUpCount)
		catchUpRow.navIdx = catchUpIdx
		m.cacheRows = append(m.cacheRows, catchUpRow)
	}

	// With no Direct Messages section, the finder sits just above the
	// first section, still reachable after Activity.
	if !m.hasDMSection(sectionOrder) {
		m.cacheRows = append(m.cacheRows, m.findDMRow(width, bgAnsi, cursorSelected, findDMIdx))
	}

	// Blank separator between the Threads/Drafts/Activity rows and the first
	// section (or below them when there are no channels at all).
	m.cacheRows = append(m.cacheRows, renderRow{height: 1, navIdx: -1})

	// Pre-build the per-section channel rows so we can flatten with
	// section headers below. Channels in a collapsed section are still
	// pre-rendered? No — they're not in nav, so we skip them entirely
	// here to avoid wasted work.
	type sectionGroup struct {
		name string
		rows []renderRow
	}
	sectionMap := map[string]*sectionGroup{}
	for _, name := range sectionOrder {
		sectionMap[name] = &sectionGroup{name: name}
	}

	for fi, idx := range m.filtered {
		item := m.items[idx]
		sectionName := m.sectionFor(item)
		// Draw only what nav holds, so a row is never shown unselectable.
		if _, inNav := channelNavIdx[fi]; m.IsCollapsed(sectionName) && !inNav {
			continue
		}
		// Defense-in-depth: if sectionFor returns a section name that
		// modelOrderedSections didn't include (e.g. an item carries a
		// stale Section ID for a section that has been deleted or
		// filtered out as non-renderable), skip it rather than
		// nil-dereferencing sectionMap[sectionName] below. The user
		// will see the channel reappear once the next refresh cycle
		// (WS event or workspace switch) re-resolves its Section.
		if _, ok := sectionMap[sectionName]; !ok {
			continue
		}

		// hasUnread is the rendering-facing boolean: "should this row
		// pop visually?" It's a function of the DB's has_unread for
		// this channel AND the user's mute pref. Muted channels never
		// pop, even when they have new messages — Slack's contract is
		// "muted = no notification surface". The dimmer ChannelMuted
		// style below distinguishes muted-with-unreads from a fully
		// read row visually. Predicate lives on ChannelItem so the
		// App's tab-title counter and section aggregates agree.
		hasUnread := item.IsVisiblyUnread(readState[item.ID])

		// Trailing indicator: a mention badge when the channel has
		// unread direct mentions, otherwise the unread dot, otherwise
		// blank. Never both -- the badge subsumes the dot, matching
		// Slack and costing no extra glyph slot.
		//
		// badgeText is computed from item.MentionBadge rather than
		// hasUnread because the two predicates disagree on muted rows
		// by design: a muted channel suppresses the dot but keeps the
		// badge.
		//
		// The badge text is rendered by ONE Render call so no ANSI
		// reset lands between the digits, which is what lets tests find
		// the literal substring in View() output. The Threads row badge
		// at the top of this function does the same for the same
		// reason. (lipgloss does split Padding(0, 1) into separate
		// spans around the text, but the text itself stays contiguous.)
		unreadDot := " "
		hasBadge := false
		trailerCells := 2 // worst-case cost of the dot glyph
		if badgeText := formatMentionBadge(item.MentionBadge(readState[item.ID])); badgeText != "" {
			unreadDot = mentionBadgeStyleFor(item.IsMuted).Render(badgeText)
			hasBadge = true
			// Exact, not worst-case. The 2-cell padding above is a
			// hedge against East-Asian-Ambiguous glyphs, whose column
			// count lipgloss cannot predict. badgeText has no such
			// problem: formatMentionBadge emits only ASCII digits and
			// '+', so one byte is one column, and the only other cost
			// is the single space Padding(0, 1) adds on each side.
			// Charging a 1-digit badge the 3-digit worst case would
			// truncate a name by two columns for nothing.
			trailerCells = len(badgeText) + 2
		} else if hasUnread && !m.slackStyle {
			unreadDot = unreadDotStr
		}

		var prefix string
		switch item.Type {
		case "dm":
			switch {
			case item.Status.InDND(statusNow):
				prefix = dmDNDPrefix
			case item.Presence == "active":
				prefix = dmActivePrefix
			default:
				prefix = dmAwayPrefix
			}
		case "group_dm":
			prefix = groupDMPrefix
		case "private":
			// Muted channels use the plain glyph regardless of unread
			// state so the row reads as quiet across all of its parts.
			if hasUnread {
				prefix = privatePrefix
			} else {
				prefix = privatePrefixMuted
			}
		case "app":
			if hasUnread {
				prefix = appPrefix
			} else {
				prefix = appPrefixMuted
			}
		default:
			prefix = "# "
		}

		// Truncate name to fit sidebar width.
		// Unicode chars like ● (U+25CF), ○, ◆, ▌ have East Asian Width
		// "Ambiguous" — terminals may render them as 2 columns wide, but
		// lipgloss.Width() reports them as 1. We can't trust lipgloss
		// measurements for these chars, so use a conservative budget
		// assuming worst-case 2-col rendering for every ambiguous char:
		//
		//   cursor(2) + prefix(3) + space(1) + trailer = rowChromeCells
		//
		// trailer is 2 for the dot and len(badgeText)+2 for a badge,
		// computed per row above. Charging every row the badge's width
		// would truncate names on rows that have no badge, so this
		// stays inside the loop.
		const rowChromeExcludingTrailer = 6 // cursor(2) + prefix(3) + space(1)
		name := item.Name
		// A DM peer's status emoji follows the name after a space. It is
		// charged to the name's budget so a long name truncates instead
		// of pushing the emoji or the trailer off the row.
		// In image mode the emoji is drawn as an image, charged its
		// cell footprint. It is appended after the name is truncated,
		// so truncation never cuts it. A glyph is charged the wider of
		// lipgloss's count and GlyphWidth: in image mode emoji.Width
		// counts an emoji as the image footprint, which with 1-cell
		// images is narrower than the glyph a failed fetch falls back
		// to.
		statusGlyph := item.Status.Glyph(statusNow)
		statusCells := 0
		if statusGlyph != "" {
			statusCells = 1 + max(item.Status.GlyphWidth(statusNow), lipgloss.Width(statusGlyph))
			if placed, ok := m.placeEmoji(item.Status.GlyphShortcode(statusNow)); ok {
				statusGlyph = placed
				statusCells = 1 + m.emojiCells()
			}
		}
		// The indent and a prefix wider than the default 2 cells (a custom
		// private_glyph) come out of the name's budget, so the prefix's
		// 3-cell charge keeps its ambiguous-width hedge; the indent shrinks
		// first so the 5-cell floor never overflows the row.
		budget := (width - 2) - rowChromeExcludingTrailer - trailerCells - statusCells - max(lipgloss.Width(prefix)-2, 0)
		indent := min(m.channelIndent, max(budget-5, 0))
		prefix = strings.Repeat(" ", indent) + prefix
		maxNameLen := max(budget-indent, 5)
		if lipgloss.Width(name) > maxNameLen {
			name = truncate.StringWithTail(name, uint(maxNameLen), "…")
		}
		if statusGlyph != "" {
			name += " " + statusGlyph
		}

		// Three label variants: selected (cursor, green ▌), active
		// (entered/open channel, orange ▌), and normal (just a space).
		// View() picks: selected if cursor is on this row, else active
		// if this row's channelID matches activeID, else normal. The
		// cursor takes precedence so j/k feedback stays unambiguous.
		gap := " "
		if hasBadge && m.rightAlignBadges {
			gap = badgeGap(width, " "+prefix+name, unreadDot)
		}
		labelNormal := " " + prefix + name + gap + unreadDot
		labelSelected := cursorSelected + prefix + name + gap + unreadDot
		labelActive := activeBorder + prefix + name + gap + unreadDot

		// Re-apply theme attrs after ANSI resets emitted by inline styled
		// glyphs (cursor, prefix, unread dot) so the outer lipgloss
		// style isn't overwritten for the post-reset span. We need
		// THREE separate reapply payloads because each label variant
		// uses a different outer style and therefore a different
		// foreground:
		//
		//   labelNormal   → ChannelNormal (muted fg) / ChannelUnread
		//                   (bright fg + bold) / ChannelMuted (muted)
		//   labelSelected → ChannelSelected (bright fg + bold)
		//   labelActive   → ChannelSelected (bright fg + bold)
		//
		// The loop-invariant `bgAnsi` carries the bright SidebarFgANSI
		// (suitable for the Selected/Active variants), so we override
		// the foreground component for labelNormal whenever the row's
		// base style is muted (read or globally-muted rows). Without
		// this override, styled DM presence prefixes like green ●
		// reset the bright sidebar fg back in and the trailing name
		// renders visibly brighter than read public channels which
		// have no inline ANSI in their prefix at all.
		boldAttr := ""
		if hasUnread {
			boldAttr = "\x1b[1m"
		}
		normalFg := messages.SidebarMutedFgANSI()
		if hasUnread {
			normalFg = messages.SidebarFgANSI()
		}
		normalAttrs := messages.SidebarBgANSI() + normalFg + boldAttr
		selectedAttrs := bgAnsi + boldAttr
		labelNormal = messages.ReapplyBgAfterResets(labelNormal, normalAttrs)
		labelSelected = messages.ReapplyBgAfterResets(labelSelected, selectedAttrs)
		labelActive = messages.ReapplyBgAfterResets(labelActive, selectedAttrs)

		// Pick base style for non-selected state. Muted always wins
		// over Unread/Normal so muted-with-unreads renders dim, not
		// bright-and-bold. (hasUnread already excludes muted, but
		// keep the explicit IsMuted arm first for clarity.)
		var baseStyle lipgloss.Style
		switch {
		case item.IsMuted:
			baseStyle = styles.ChannelMuted
		case hasUnread:
			baseStyle = styles.ChannelUnread
		default:
			baseStyle = styles.ChannelNormal
		}

		rowNormal := baseStyle.Width(width - 2).Render(labelNormal)
		rowSelected := styles.ChannelSelected.Width(width - 2).Render(labelSelected)
		if pillAttrs != "" {
			rowSelected = pillRow(" "+prefix+name+gap+unreadDot, width, pillAttrs)
		}
		// Active uses the same bright/bold treatment as Selected so the
		// entered channel reads as "current" even when its unread count
		// is zero (which is the common case after MarkChannel runs).
		rowActive := styles.ChannelSelected.Width(width - 2).Render(labelActive)

		ni, ok := channelNavIdx[fi]
		if !ok {
			ni = -1
		}
		sectionMap[sectionName].rows = append(sectionMap[sectionName].rows, renderRow{
			normal:    rowNormal,
			selected:  rowSelected,
			active:    rowActive,
			height:    1, // every channel row is exactly one line
			navIdx:    ni,
			channelID: item.ID,
			mention:   item.MentionBadge(readState[item.ID]) > 0,
		})
	}

	// When there are no channel items at all, render a single muted
	// "No channels" placeholder below the Threads row + separator so the
	// Threads row remains globally visible even on an empty workspace.
	if len(m.items) == 0 {
		placeholder := styles.SectionHeader.Render("No channels")
		m.cacheRows = append(m.cacheRows, renderRow{
			normal:   placeholder,
			selected: placeholder,
			height:   1,
			navIdx:   -1,
		})
	}

	// Flatten into a single row list with section headers.
	// Add a blank line between sections for visual separation.
	headerStyle := styles.SectionHeader
	if m.slackStyle {
		headerStyle = headerStyle.Bold(false)
	}
	for i, name := range sectionOrder {
		if i > 0 {
			m.cacheRows = append(m.cacheRows, renderRow{height: 1, navIdx: -1})
		}
		if m.isDMSection(name) {
			m.cacheRows = append(m.cacheRows, m.findDMRow(width, bgAnsi, cursorSelected, findDMIdx))
		}
		group := sectionMap[name]
		headerLabel, headerLabelSelected, headerMentions, sortStart, sortEnd := m.renderSectionHeaderLabel(name, width, cursorSelected, dotStyle, bgAnsi)
		ni, ok := headerNavIdx[name]
		if !ok {
			ni = -1
		}
		m.cacheRows = append(m.cacheRows, renderRow{
			normal:    headerStyle.Width(width - 2).Render(headerLabel),
			selected:  headerStyle.Width(width - 2).Render(headerLabelSelected),
			height:    1,
			navIdx:    ni,
			mention:   headerMentions > 0,
			sortStart: sortStart,
			sortEnd:   sortEnd,
		})
		m.cacheRows = append(m.cacheRows, group.rows...)
	}
}

// findDMRow is the always-visible "Find a DM..." search box above the
// Direct Messages header. It is not a section header or a conversation;
// clicking it opens the finder.
func (m *Model) findDMRow(width int, bgAnsi, cursor string, navIdx int) renderRow {
	style := styles.SectionHeader.Bold(false)
	normal := style.Width(width - 2).Render(
		messages.ReapplyBgAfterResets(" 🔍 Find a DM...", bgAnsi))
	selected := style.Width(width - 2).Render(
		messages.ReapplyBgAfterResets(cursor+"🔍 Find a DM...", bgAnsi))
	return renderRow{
		normal:      normal,
		selected:    selected,
		height:      1,
		navIdx:      navIdx,
		isFindDMRow: true,
	}
}

// sectionDisplayMeta returns the user-visible name and emoji shortcode
// for a section as currently identified in the nav. In Slack mode the
// nav header is the section ID; in config mode it's the section name
// (no emoji available).
func (m *Model) sectionDisplayMeta(sectionKey string) (name, emoji string) {
	if m.useSlackSections() {
		for _, meta := range m.sectionsProvider.OrderedSlackSections() {
			if meta.ID == sectionKey {
				name = meta.Name
				if name == "" {
					// Built-in sections Slack sends without a user-set
					// name need a friendly fallback. Today only "stars"
					// reaches this branch (other unnamed system types
					// are filtered by SectionStore.includeInSidebar).
					if meta.Type == "stars" {
						name = "Starred"
					} else {
						name = "(unnamed)"
					}
				}
				return name, meta.Emoji
			}
		}
		// ID not found in provider (shouldn't happen if nav is fresh).
		return sectionKey, ""
	}
	return sectionKey, ""
}

// renderSectionHeaderLabel returns the (normal, selected) label
// strings for a section header. Headers show a triangle indicating
// expand/collapse state and, when collapsed, the two aggregates
// described on aggregateForSection: channels-with-unreads and summed
// direct mentions, both sourced from the read-state DB via
// readStateReader.
//
// In Slack mode, the `name` parameter is a section ID — we look up the
// user-visible name and (if any) emoji shortcode from the provider and
// prepend the resolved emoji: an image in image mode (custom emoji
// included), else the glyph, else the ":code:" text.
//
// The label fits one line of a sidebar `width` wide: see
// fitSectionHeader for what gives way when it does not.
func (m *Model) renderSectionHeaderLabel(name string, width int, cursor string, dotStyle lipgloss.Style, bgAnsi string) (string, string, int, int, int) {
	displayName, emojiCode := m.sectionDisplayMeta(name)
	// lipgloss expands a tab and breaks the line at a newline after the
	// label was measured, so neither may reach it.
	displayName = headerSpaceReplacer.Replace(displayName)
	emojiPrefix := ""
	emojiPrefixSelected := ""
	emojiCells := 0
	textFallback := false
	if placed, ok := m.placeEmoji(emojiCode); ok {
		// A placement ends by resetting the foreground ("\x1b[39m"),
		// which ReapplyBgAfterResets does not catch, so re-assert the
		// foreground each variant had before the image (as
		// messages.ReactionPillText does for a pill's count): the
		// header's own on the normal label; on the selected one, what
		// ReapplyBgAfterResets put back after the cursor glyph's reset.
		emojiPrefix = placed + bubblesansi.ForegroundSGR(styles.SectionHeader.GetForeground()) + " "
		emojiPrefixSelected = placed + bgAnsi + " "
		// Charged the footprint it was placed with, never measured.
		emojiCells = m.emojiCells() + 1
	} else if emojiCode != "" {
		// The glyph only when it is one codepoint, as reaction pills
		// and message bodies draw it: terminals draw VS16, ZWJ and
		// skin-toned sequences at widths lipgloss does not predict,
		// which shifts the row. Anything else (those, and unknown or
		// custom emoji) is its ":code:" text, skin tone stripped.
		code := emojiutil.StripSkinTone(emojiCode)
		if glyph := emojiutil.CodeMap()[":"+code+":"]; emojiutil.ShouldRenderUnicode(glyph) {
			emojiPrefix = glyph + " "
		} else {
			emojiPrefix = ":" + code + ": "
			textFallback = true
		}
		emojiPrefixSelected = emojiPrefix
		emojiCells = bubblesansi.Cells(emojiPrefix)
	}

	glyph := "▾" // expanded
	if m.slackStyle {
		glyph = " "
	}
	if m.IsCollapsed(name) {
		glyph = "▸"
	}

	// A collapsed header carries two independent figures, never merged:
	// "•N" channels-with-unreads, and a mention badge summing the
	// section's direct mentions. Either may be absent; zero renders
	// nothing rather than an empty pill.
	//
	// Built once and appended to BOTH label variants. The aggregates
	// are also computed once: two walks that must agree is how they
	// drift apart, and the cursor landing on a header must not change
	// what the header reports.
	aggregates := ""
	mentions := 0
	if m.IsCollapsed(name) {
		var unread int
		var mentionsAllMuted bool
		unread, mentions, mentionsAllMuted = m.aggregateForSection(name)
		if unread > 0 {
			aggregates += " " + dotStyle.Render("•"+fmt.Sprintf("%d", unread))
		}
		if badgeText := formatMentionBadge(mentions); badgeText != "" {
			// One Render call so no ANSI reset lands between the
			// digits, matching the channel rows and the Threads row --
			// tests find the badge as a literal substring of View().
			// The explicit separator space mirrors the rows' trailer
			// (`name + " " + unreadDot`); the pill's own Padding(0, 1)
			// supplies the rest of the gap.
			aggregates += " " + mentionBadgeStyleFor(mentionsAllMuted).Render(badgeText)
		}
	}

	// The Direct Messages header carries a small control that switches
	// the section between recent-activity and alphabetical order. It is
	// right-aligned, so reserve its cells before fitting the name.
	control, sortReserve := "", 0
	if m.isDMSection(name) {
		if m.sortDMsByRecency {
			control = " ⇅"
		} else {
			control = " A-Z"
		}
		sortReserve = bubblesansi.Cells(control)
	}

	aggregateCells := bubblesansi.Cells(aggregates)
	// The ":code:" text tells the user less than the name, so it gives way before the name is cut.
	// A glyph stays.
	if textFallback && bubblesansi.Cells(displayName) > sectionHeaderNameBudget(width, emojiCells, aggregateCells+sortReserve) {
		emojiPrefix, emojiPrefixSelected = "", ""
		emojiCells = 0
	}
	var keepEmoji, keepAggregates bool
	displayName, keepEmoji, keepAggregates = fitSectionHeader(width, displayName, emojiCells, aggregateCells+sortReserve)
	if !keepEmoji {
		emojiPrefix, emojiPrefixSelected = "", ""
	}
	if !keepAggregates {
		aggregates = ""
	}

	label := " " + glyph + " " + emojiPrefix + displayName + aggregates
	selected := cursor + glyph + " " + emojiPrefixSelected + displayName + aggregates
	sortStart, sortEnd := 0, 0
	if control != "" {
		controlCells := bubblesansi.Cells(control)
		// Content starts after the row's left padding (x=1) and is
		// width-4 cells wide. Right-align the control within it.
		pad := width - 4 - controlCells - bubblesansi.Cells(label)
		padSelected := width - 4 - controlCells - bubblesansi.Cells(selected)
		if pad >= 0 && padSelected >= 0 {
			label += strings.Repeat(" ", pad) + control
			selected += strings.Repeat(" ", padSelected) + control
			sortStart = 1 + width - 4 - controlCells
			sortEnd = sortStart + controlCells
		}
	}
	// The selected variant re-applies bold after the cursor glyph's
	// reset, as the channel rows do: SectionHeader is bold, and bgAnsi
	// alone would draw the rest of the header regular. Not on the normal
	// variant: there it would also land inside the mention badge's
	// padding resets and make its digits bold. Slack style headers are
	// never bold.
	selectedAttrs := bgAnsi
	if !m.slackStyle {
		selectedAttrs += "\x1b[1m"
	}
	return messages.ReapplyBgAfterResets(label, bgAnsi),
		messages.ReapplyBgAfterResets(selected, selectedAttrs), mentions, sortStart, sortEnd
}

// isDMSection reports whether section is the Direct Messages section,
// whose header carries the sort control.
func (m *Model) isDMSection(section string) bool {
	if !m.useSlackSections() {
		return section == defaultDMSection
	}
	for _, meta := range m.sectionsProvider.OrderedSlackSections() {
		if meta.ID == section {
			return meta.Type == "direct_messages"
		}
	}
	return false
}

// hasDMSection reports whether order contains the Direct Messages
// section. When it does not, the Find a DM row takes the slot just
// above the first section instead.
func (m *Model) hasDMSection(order []string) bool {
	for _, name := range order {
		if m.isDMSection(name) {
			return true
		}
	}
	return false
}

// headerSpaceReplacer turns the characters lipgloss would not keep on
// one line into spaces.
var headerSpaceReplacer = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ")

// sectionHeaderChromeCells is what a header label spends before the
// emoji: the cursor "▌" or a space (2, since "▌" is East Asian
// Ambiguous and may draw 2 wide, hedged as the channel rows hedge it),
// then the triangle and its space (2).
const sectionHeaderChromeCells = 4

// fitSectionHeader fits a section header into one line of a sidebar
// `width` wide. buildCache draws the label through
// styles.SectionHeader.Width(width-2), whose Padding(0, 1) leaves
// width-4 columns, and lipgloss wraps whatever does not fit into a
// second line of a row counted as one.
//
// emojiCells and aggregateCells are the widths of the emoji prefix and
// the collapsed aggregates. Neither is ever cut. When the header does
// not fit, the name is truncated with "…"; with no column left for it,
// it is dropped, then the emoji, then the aggregates. A header that
// fits returns its name unchanged.
func fitSectionHeader(width int, name string, emojiCells, aggregateCells int) (fitted string, keepEmoji, keepAggregates bool) {
	avail := width - 4
	nameBudget := sectionHeaderNameBudget(width, emojiCells, aggregateCells)
	if bubblesansi.Cells(name) <= nameBudget {
		return name, true, true
	}
	if nameBudget >= 1 {
		return bubblesansi.Truncate(name, nameBudget), true, true
	}
	used := sectionHeaderChromeCells + emojiCells + aggregateCells
	if used <= avail {
		return "", true, true
	}
	used -= emojiCells
	return "", false, used <= avail
}

// sectionHeaderNameBudget is the cells left for a section header's
// name in a sidebar `width` wide, after the chrome, the emoji and the
// aggregates (see fitSectionHeader). It may be negative.
func sectionHeaderNameBudget(width, emojiCells, aggregateCells int) int {
	return width - 4 - sectionHeaderChromeCells - emojiCells - aggregateCells
}

// countBadge is the Threads or Activity count after left: "•N" (one
// span, so tests find it), or the mention badge at the row's end under
// right_align_badges, as Slack draws it.
func (m *Model) countBadge(left string, n, width int, dotStyle lipgloss.Style) string {
	if !m.rightAlignBadges {
		return " " + dotStyle.Render("•"+fmt.Sprintf("%d", n))
	}
	badge := styles.MentionBadgeStyle().Render(formatMentionBadge(n))
	return badgeGap(width, left, badge) + badge
}

// badgeGap is the run of spaces that pushes badge to the right end of a
// row starting with left, keeping one spare cell for an ambiguous-width
// glyph a terminal draws two cells wide.
func badgeGap(width int, left, badge string) string {
	n := (width - 4) - lipgloss.Width(left) - lipgloss.Width(badge) - 1
	return strings.Repeat(" ", max(n, 1))
}

// pillRow renders a cursor row as the theme's sidebar_selected_bg pill,
// inset one column from each edge so its text lines up with the other
// rows. label starts with the cursor slot; attrs is re-applied after
// every ANSI reset inside it.
func pillRow(label string, width int, attrs string) string {
	edge := lipgloss.NewStyle().Background(styles.SidebarBackground).Render(" ")
	pill := lipgloss.NewStyle().Background(styles.SidebarSelectedBg).
		Foreground(styles.SidebarSelectedFg).Bold(true).Width(width - 4)
	return edge + pill.Render(messages.ReapplyBgAfterResets(label, attrs)) + edge
}

func (m *Model) View(height, width int) string {
	// Note: we no longer early-return on len(m.items)==0. The synthetic
	// Threads row is globally present (even on an empty workspace), so we
	// always go through buildCache, which handles the empty-items case by
	// emitting a muted "No channels" placeholder below the Threads row.
	if !m.cacheValid || m.cacheWidth != width {
		m.buildCache(width)
		m.flushEmojiUploads()
	}
	m.lastHeight = height

	// Each cacheRow is exactly one rendered line, so the line index of a
	// row is just its slice index. Find the selected row by matching the
	// cursor's nav index against renderRow.navIdx.
	selectedLine := -1
	for i, r := range m.cacheRows {
		if r.navIdx == m.cursor {
			selectedLine = i
			break
		}
	}

	// Snap yOffset to keep the selected row visible only when the
	// cursor has actually changed since the last snap. This preserves
	// mouse-wheel / programmatic scroll positions across renders.
	if selectedLine >= 0 && (!m.hasSnapped || m.snappedSelection != m.cursor) {
		if selectedLine >= m.yOffset+height {
			m.yOffset = selectedLine - height + 1
		}
		if selectedLine < m.yOffset {
			m.yOffset = selectedLine
		}
		m.snappedSelection = m.cursor
		m.hasSnapped = true
	}
	if m.yOffset < 0 {
		m.yOffset = 0
	}
	maxOffset := len(m.cacheRows) - height
	if maxOffset < 0 {
		maxOffset = 0
	}
	if m.yOffset > maxOffset {
		m.yOffset = maxOffset
	}

	// Clamp the cursor to the visible window so it follows scrolling
	// (mouse wheel / page keys), mirroring the messages pane: when a
	// viewport scroll pushes the selected row off-screen, drag the cursor
	// to the nearest still-visible navigable row -- topmost when the row
	// went above the window, bottommost when it went below. No-op when
	// the selected row is already on screen, so the j/k snap path above
	// is unaffected. Rows with navIdx < 0 (blank separators, the "No
	// channels" placeholder) are never selectable and are skipped.
	if selectedLine >= 0 {
		visibleTop := m.yOffset
		visibleBottom := m.yOffset + height
		selectionAbove := selectedLine < visibleTop
		selectionBelow := selectedLine >= visibleBottom
		if selectionAbove || selectionBelow {
			newCursor := -1
			for i := visibleTop; i < visibleBottom && i < len(m.cacheRows); i++ {
				if m.cacheRows[i].navIdx < 0 {
					continue
				}
				newCursor = m.cacheRows[i].navIdx
				if selectionAbove {
					break // topmost visible row
				}
				// selectionBelow: keep going to land on the bottommost.
			}
			if newCursor >= 0 && newCursor != m.cursor {
				m.cursor = newCursor
				m.snappedSelection = m.cursor
			}
		}
	}

	// Build visible window by slicing cacheRows. No lipgloss work per frame.
	end := m.yOffset + height
	if end > len(m.cacheRows) {
		end = len(m.cacheRows)
	}

	visible := make([]string, 0, height)
	cursorLine := -1
	for i := m.yOffset; i < end; i++ {
		r := m.cacheRows[i]
		switch {
		case r.navIdx >= 0 && r.navIdx == m.cursor:
			cursorLine = len(visible)
			if !m.focused && m.isActiveRow(r) {
				visible = append(visible, r.active)
			} else {
				visible = append(visible, r.selected)
			}
		case m.isActiveRow(r):
			visible = append(visible, r.active)
		case r.normal == "":
			// Inter-section blank row -- emit a width-sized themed blank so
			// the panel background remains continuous.
			visible = append(visible, m.cacheFiller)
		default:
			visible = append(visible, r.normal)
		}
	}
	for len(visible) < height {
		visible = append(visible, m.cacheFiller)
	}

	m.mentionAbove, m.mentionBelow = -1, -1
	if m.mentionPills && height >= 3 {
		for i := min(m.yOffset, len(m.cacheRows)) - 1; i >= 0; i-- {
			if m.cacheRows[i].mention {
				m.mentionAbove = i
				break
			}
		}
		for i := end; i < len(m.cacheRows); i++ {
			if m.cacheRows[i].mention {
				m.mentionBelow = i
				break
			}
		}
	}
	// The pills never cover the cursor row: j/k scrolling keeps it on
	// the window's edge.
	m.pillTop, m.pillBottom = 0, height-1
	if cursorLine == m.pillTop {
		m.pillTop++
	}
	if cursorLine == m.pillBottom {
		m.pillBottom--
	}
	if m.mentionAbove >= 0 {
		visible[m.pillTop] = mentionPill("↑", width)
	}
	if m.mentionBelow >= 0 {
		visible[m.pillBottom] = mentionPill("↓", width)
	}

	return strings.Join(visible, "\n")
}

// mentionPill is Slack's "Unread mentions" pill, centred on a sidebar row,
// pointing at a mentioned channel scrolled out of view.
func mentionPill(arrow string, width int) string {
	badge := styles.MentionBadgeStyle().Bold(true)
	pill := badge.Render(arrow + " Unread mentions")
	if lipgloss.Width(pill) > width-2 {
		pill = badge.Render(arrow + " Mentions")
	}
	return lipgloss.PlaceHorizontal(width-2, lipgloss.Center, pill,
		lipgloss.WithWhitespaceStyle(lipgloss.NewStyle().Background(styles.SidebarBackground)))
}

// HitTestFindDM reports whether y is the "Find a DM..." row.
func (m *Model) HitTestFindDM(y int) bool {
	// View() replaces these rows with the "Unread mentions" pills.
	if (y == m.pillTop && m.mentionAbove >= 0) || (y == m.pillBottom && m.mentionBelow >= 0) {
		return false
	}
	absoluteY := y + m.yOffset
	if absoluteY < 0 || absoluteY >= len(m.cacheRows) {
		return false
	}
	return m.cacheRows[absoluteY].isFindDMRow
}

// HitTestSectionSort reports whether (y, x) is a section header's sort
// control. x is a column in the sidebar's rendered rows.
func (m *Model) HitTestSectionSort(y, x int) bool {
	// View() replaces these rows with the "Unread mentions" pills; the
	// header underneath must not answer for them.
	if (y == m.pillTop && m.mentionAbove >= 0) || (y == m.pillBottom && m.mentionBelow >= 0) {
		return false
	}
	absoluteY := y + m.yOffset
	if absoluteY < 0 || absoluteY >= len(m.cacheRows) {
		return false
	}
	r := m.cacheRows[absoluteY]
	return r.sortEnd > r.sortStart && x >= r.sortStart && x < r.sortEnd
}

// ClickAt handles a mouse click at the given y-coordinate (relative to
// sidebar content top). Updates the cursor to whatever sits at that
// position. Returns the channel item and true ONLY when the click
// landed on a channel row; section-header / threads-row / blank clicks
// return (zero, false). Callers consult IsThreadsSelected /
// IsSectionHeaderSelected after this call when ok == false.
func (m *Model) ClickAt(y int) (ChannelItem, bool) {
	// A click on an "Unread mentions" pill selects the nearest mentioned
	// row that way; View() scrolls it into sight.
	target := -1
	switch {
	case y == m.pillTop && m.mentionAbove >= 0:
		target = m.mentionAbove
	case y == m.pillBottom && m.mentionBelow >= 0:
		target = m.mentionBelow
	}
	if target >= 0 {
		if ni := m.cacheRows[target].navIdx; ni >= 0 && ni != m.cursor {
			m.cursor = ni
			m.dirty()
		}
		return ChannelItem{}, false
	}
	absoluteY := y + m.yOffset
	if absoluteY < 0 || absoluteY >= len(m.cacheRows) {
		return ChannelItem{}, false
	}
	r := m.cacheRows[absoluteY]
	if r.navIdx < 0 || r.navIdx >= len(m.nav) {
		// Inter-section blank or "No channels" placeholder.
		return ChannelItem{}, false
	}
	if m.cursor != r.navIdx {
		m.cursor = r.navIdx
		m.dirty()
	}
	n := m.nav[r.navIdx]
	if n.kind != navChannel {
		// Threads row or section header — nothing to return; caller
		// inspects IsThreadsSelected / IsSectionHeaderSelected.
		return ChannelItem{}, false
	}
	if n.fi < 0 || n.fi >= len(m.filtered) {
		return ChannelItem{}, false
	}
	return m.items[m.filtered[n.fi]], true
}

const (
	defaultWidth = 30
	minWidth     = 20
	maxWidth     = 60
	widthStep    = 5
)

func (m Model) Width() int {
	if m.width == 0 {
		return defaultWidth
	}
	return m.width
}

func (m *Model) SetWidth(w int) {
	if w < minWidth {
		w = minWidth
	}
	if w > maxWidth {
		w = maxWidth
	}
	m.width = w
	m.cacheValid = false
	m.dirty()
}

func (m *Model) GrowWidth() {
	w := m.Width()
	if w+widthStep <= maxWidth {
		m.width = w + widthStep
		m.cacheValid = false
		m.dirty()
	}
}

func (m *Model) ShrinkWidth() {
	w := m.Width()
	if w-widthStep >= minWidth {
		m.width = w - widthStep
		m.cacheValid = false
		m.dirty()
	}
}
