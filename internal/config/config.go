package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/gammons/slk/internal/core"
	toml "github.com/pelletier/go-toml/v2"
)

type Config struct {
	General       General               `toml:"general"`
	Appearance    Appearance            `toml:"appearance"`
	Animations    Animations            `toml:"animations"`
	Notifications Notifications         `toml:"notifications"`
	Cache         CacheConfig           `toml:"cache"`
	Sidebar       Sidebar               `toml:"sidebar"`
	Compose       Compose               `toml:"compose"`
	Marks         Marks                 `toml:"marks"`
	Sections      map[string]SectionDef `toml:"sections"`
	Theme         Theme                 `toml:"theme"`
	Workspaces    map[string]Workspace  `toml:"workspaces"`
	Matrix        Matrix                `toml:"matrix"`
}

type Compose struct {
	// Editor is the Ctrl+E fallback when $VISUAL/$EDITOR are unset.
	Editor string `toml:"editor"`
	// VimMode gives the composer a vi normal mode: Esc in insert mode
	// keeps focus in the composer for vi editing (dd, cw, u...), and a
	// second Esc leaves it.
	VimMode bool `toml:"vim_mode"`
	// StayInInsertAfterSend keeps the composer focused and in insert
	// mode after Enter sends a message, so several messages can be
	// typed in a row without pressing `i` before each one. Default off:
	// sending drops back to normal mode, the vim convention.
	StayInInsertAfterSend bool `toml:"stay_in_insert_after_send"`
	// SyncDrafts makes the composer's unsent text Slack's own draft for
	// the conversation (saved while typing, restored on open, marked
	// sent on send), and enables :drafts. A *bool so unset (nil) is
	// told from an explicit false; see EffectiveSyncDrafts. Default on.
	SyncDrafts *bool `toml:"sync_drafts"`
	// Spellcheck underlines misspelled words in the composers. Default
	// off: only US English is bundled, and any other language would be
	// underlined nearly throughout.
	Spellcheck bool `toml:"spellcheck"`
	// SpellcheckLanguages names the dictionaries: "en_US" is bundled,
	// others are installed Hunspell dictionaries' names or paths. Only
	// one is supported for now; the startup reports more.
	SpellcheckLanguages []string `toml:"spellcheck_languages"`
	// SpellcheckUnderline is "curly" (default) or "plain", for terminals
	// that don't draw curly underlines.
	SpellcheckUnderline string `toml:"spellcheck_underline"`
}

// SectionDef defines a sidebar section with channel name patterns.
// Channels matching any pattern are placed in this section.
// Patterns support simple glob matching (* for any characters).
//
// Each entry in Channels may optionally carry a per-channel sort
// suffix of the form "<pattern>:<N>" where N is a non-negative
// integer. Channels matching a pattern with an explicit N are placed
// above un-annotated channels within the section, sorted by N
// ascending. Example: channels = ["general:1", "alerts:2", "random"].
// The ":N" syntax is only honored when use_slack_sections = false
// (or as a fallback when Slack's section endpoint is unreachable);
// in Slack-native mode, channels sort alphabetically within Slack's sections.
//
// An entry named after a built-in section ("Starred", "Channels",
// "Direct Messages", "Apps") needs no Channels: its Order places the
// built-in among the custom sections, which otherwise all come before
// it. A custom section without an Order sorts as 0. Collapsed sets
// whether a section starts collapsed, overriding [sidebar]
// start_collapsed and the built-in default (Channels and Apps
// collapsed). Both are only honored when use_slack_sections = false.
type SectionDef struct {
	Channels  []string `toml:"channels"`
	Order     *int     `toml:"order"` // lower = higher in sidebar
	Collapsed *bool    `toml:"collapsed"`
}

// OrderOrZero is the section's Order, or 0 when it has none.
func (d SectionDef) OrderOrZero() int {
	if d.Order == nil {
		return 0
	}
	return *d.Order
}

// parseChannelPattern splits a "<pattern>:<N>" config entry into its
// pattern and order components. If the suffix after the last ':' is
// not a non-negative integer, the whole input is returned as the
// pattern with order 0 (so e.g. accidentally-included colons in
// patterns are treated as literal characters, not orders). Slack
// channel names cannot contain ':', so well-formed configs are never
// ambiguous.
func parseChannelPattern(s string) (pattern string, order int) {
	i := strings.LastIndex(s, ":")
	if i < 0 {
		return s, 0
	}
	n, err := strconv.Atoi(s[i+1:])
	if err != nil || n < 0 {
		return s, 0
	}
	return s[:i], n
}

type General struct {
	DefaultWorkspace string `toml:"default_workspace"`
	// UseSlackSections opts in/out of using the user's actual Slack
	// sidebar sections (via users.channelSections.list + WS events)
	// instead of the config-glob [sections.*] system. Pointer so we
	// can distinguish "unset" (default true) from explicit false.
	UseSlackSections *bool `toml:"use_slack_sections"`
	// DownloadDir is where file attachments downloaded via the `d`
	// keybinding are saved. Defaults to "~/Downloads". A leading "~"
	// is expanded against the user's home directory at load time;
	// other paths (absolute or relative) are used as-is.
	DownloadDir string `toml:"download_dir"`
	// HideDeactivatedUsers hides deactivated people from the sidebar's DM
	// rows, the channel finder, the new-message picker and the @ and #
	// autocompletes, as the Slack desktop client does. A plain bool:
	// Load decodes over Default(), which sets it to true, so an explicit
	// false reads back correctly.
	HideDeactivatedUsers bool `toml:"hide_deactivated_users"`
	// WorkspacePickerVimKeys opens the :ws picker in navigation mode:
	// j/k move the highlight and / starts the name filter, as in the
	// help overlay. Default off: typing filters straight away.
	WorkspacePickerVimKeys bool `toml:"workspace_picker_vim_keys"`
	// ImageLoading decides which message images (file thumbnails, Block
	// Kit images, link-preview images) load without asking:
	//   "trusted" (default) images Slack serves (files.slack.com,
	//             *.slack-edge.com) and trusted_image_hosts load; any
	//             other host shows a "not loaded" line until allowed
	//             with I
	//   "confirm" every message image waits for I
	//   "off"     no message image loads; each stays a link
	// Avatars and custom emoji are not affected (Slack assigns their
	// URLs). An unrecognised value is treated as "confirm".
	ImageLoading string `toml:"image_loading"`
	// TrustedImageHosts are extra hosts whose images load in "trusted"
	// mode. Each entry also covers its subdomains (e.g. "githubassets.com").
	// "*" trusts every host. Only https URLs load without asking.
	TrustedImageHosts []string `toml:"trusted_image_hosts"`
}

type Appearance struct {
	Theme string `toml:"theme"`
	// TransparentBackground drops the background colour of the base
	// surfaces (panes, sidebar, rail, status bar, startup splash), so the
	// terminal's own background, and its opacity and blur, show through.
	// Selection, badges, the composer and dialogs keep their colours.
	// Default off.
	TransparentBackground bool   `toml:"transparent_background"`
	TimestampFormat       string `toml:"timestamp_format"`
	// DynamicTitle adds the visible conversation name to the terminal title.
	DynamicTitle bool `toml:"dynamic_title"`
	ShowAvatars  bool `toml:"show_avatars"`
	// ThreadAvatars also draws avatars in the thread pane (needs
	// ShowAvatars). Default on.
	ThreadAvatars bool `toml:"thread_avatars"`
	// ShowWorkspaceRail draws the workspace rail on the left. false hides
	// it at startup (ctrl+g toggles it), and the status bar then shows the
	// active workspace's initials. With one workspace the rail is never
	// drawn. Default on.
	ShowWorkspaceRail bool `toml:"show_workspace_rail"`
	// ImageProtocol controls how inline images are rendered.
	// One of: "auto", "kitty", "sixel", "halfblock", "off".
	ImageProtocol string `toml:"image_protocol"`
	// KittyPlacement says who turns kitty image placeholders into
	// pixels when the protocol is kitty: "native" (the terminal, as on
	// kitty and Ghostty), "emulated" (slk paints direct placements, for
	// terminals with kitty graphics but no unicode placeholders, such
	// as WezTerm), or "auto" (default: emulated on WezTerm, native
	// elsewhere). Always native under tmux or zellij. Clamped to those
	// three at load time.
	KittyPlacement string `toml:"kitty_placement"`
	// MaxImageRows caps the height of inline images in terminal rows.
	MaxImageRows int `toml:"max_image_rows"`
	// MaxImageCols caps the width of inline images in terminal columns.
	// If 0 or unset, defaults to 60. The image is also bounded by the
	// available message-pane width when narrower.
	MaxImageCols int `toml:"max_image_cols"`
	// MouseWheelLines controls how many lines the viewport scrolls per
	// mouse-wheel notch. Higher = faster scroll. Defaults to 3 (typical
	// terminal behavior). Clamped to >= 1 at load time.
	MouseWheelLines int `toml:"mouse_wheel_lines"`
	// ClickOpensThread makes a plain click on a message open its
	// thread, like Enter. Off: a click only selects the message, for
	// people who read with the cursor (#197). Default on; Load decodes
	// over Default(), so an explicit false reads back.
	ClickOpensThread bool `toml:"click_opens_thread"`
	// EmojiImages controls whether emoji are rendered as PNG images
	// (from Slack's CDN) via the kitty graphics protocol. One of:
	// "on" (default) or "off". On non-kitty terminals this is silently
	// treated as "off"; see internal/emoji/place.go.
	EmojiImages string `toml:"emoji_images"`
	// EmojiCells is the terminal-cell footprint reserved for each
	// emoji image (cells wide x 1 row tall). 2 (default) matches the
	// East-Asian-Wide convention; 1 is an escape hatch if 2 looks too
	// large in a given font. Clamped to {1, 2} at load time.
	EmojiCells int `toml:"emoji_cells"`
	// ColoredUsernames, when true, colors each user's name deterministically
	// by hashing their user ID — mirroring how Slack clients assign stable
	// per-user colors. Default off.
	ColoredUsernames bool `toml:"colored_usernames"`
	// ReplyAvatars draws the reply row under a thread parent as Slack
	// does: the repliers' avatars (kitty graphics only), then "N
	// replies". Needs ShowAvatars. Default off.
	ReplyAvatars bool `toml:"reply_avatars"`
	// Compact makes everything more compact: hides avatars, renders
	// user name on the same line as the message, disables extra space
	// between messages, and reduces padding wherever possible.
	Compact bool `toml:"compact"`
}

type Animations struct {
	Enabled          bool `toml:"enabled"`
	SmoothScrolling  bool `toml:"smooth_scrolling"`
	TypingIndicators bool `toml:"typing_indicators"`
	ToastTransitions bool `toml:"toast_transitions"`
	MessageFadeIn    bool `toml:"message_fade_in"`
}

type Notifications struct {
	Enabled         bool     `toml:"enabled"`
	OnMention       bool     `toml:"on_mention"`
	OnDM            bool     `toml:"on_dm"`
	OnKeyword       []string `toml:"on_keyword"`
	OnThreadReply   bool     `toml:"on_thread_reply"`
	OnActiveChannel bool     `toml:"on_active_channel"`
	QuietHours      string   `toml:"quiet_hours"`
	// NotifyCommand, when set, runs instead of the built-in OS notification.
	// It is executed via `sh -c` with the notification's title and body exposed
	// as $SLK_TITLE and $SLK_BODY. Example:
	//   notify_command = 'terminal-notifier -title "$SLK_TITLE" -message "$SLK_BODY"'
	NotifyCommand string `toml:"notify_command"`
	// StatusCommand, when set, runs on every unread-state change (a message
	// arrives, a channel is read) so an external surface (a status bar, tmux, a
	// multiplexer sidebar) can mirror slk's unread state. Executed via `sh -c`
	// with these variables set:
	//   $SLK_UNREAD        unread channels in the active workspace (mute-filtered)
	//   $SLK_OTHER_UNREAD  unread count across other workspaces
	//   $SLK_MENTIONS      mentions, @here/@channel and unread DM messages
	//                      in the active workspace (the sidebar's mention
	//                      badges added up, muted channels included)
	//   $SLK_WORKSPACE     active workspace name
	//   $SLK_TITLE         the window-title string, e.g. "slk SW (3) +1"
	StatusCommand string `toml:"status_command"`
}

type CacheConfig struct {
	MessageRetentionDays int `toml:"message_retention_days"`
	MaxDBSizeMB          int `toml:"max_db_size_mb"`
	// MaxImageCacheMB limits the on-disk image cache in MiB, not process memory.
	MaxImageCacheMB int64 `toml:"max_image_cache_mb"`
	// IdentityTTLDays is how long a resolved user or bot identity (name
	// and avatar) is trusted before the next sighting refetches it, so
	// renames and new avatars show up. 0 never refreshes.
	IdentityTTLDays int `toml:"identity_ttl_days"`
}

// Sidebar holds preferences governing what appears in the channel
// sidebar.
type Sidebar struct {
	// MentionPills floats Slack's "Unread mentions" pills on the
	// sidebar's top/bottom row while a channel with an unread mention
	// is scrolled out of view. Default off.
	MentionPills bool `toml:"mention_pills"`
	// HideInactiveAfterDays auto-hides channels (of any type) whose
	// last_read_ts is older than this many days. Set to 0 to disable.
	// Channels matching a custom [sections.*] glob, channels with
	// unread messages, and the currently-selected channel are never
	// hidden regardless of this setting.
	HideInactiveAfterDays int `toml:"hide_inactive_after_days"`
	// SortDMsByRecency orders DMs and group DMs by recent activity
	// (unread first) instead of by name, as Slack does. Default on.
	SortDMsByRecency bool `toml:"sort_dms_by_recency"`
	// SortChannels orders channels within each section: "recent" by
	// recent activity, "alphabetical" by name, or "auto" (default) as
	// the workspace's Slack sidebar setting says.
	SortChannels string `toml:"sort_channels"`
	// RightAlignBadges puts mention badges, and the Threads and Activity
	// counts drawn as badges, at the right end of their rows, as Slack
	// does. Default off.
	RightAlignBadges bool `toml:"right_align_badges"`
	Width            int  `toml:"width"`
	// ChannelIndent indents the rows under each section header by this
	// many cells, as Slack does (0-6). Default 0.
	ChannelIndent int `toml:"channel_indent"`
	// SlackStyle draws the sidebar as Slack does: no "▾" on expanded
	// headers, regular-weight headers, no unread dot, and names sorted
	// ignoring punctuation. Default off.
	SlackStyle bool `toml:"slack_style"`
	// PrivateGlyph replaces "◆" before private channels (e.g. a lock).
	PrivateGlyph string `toml:"private_glyph"`
	// ActiveOnly hides conversations with no activity in 30 days, in
	// every section, like Slack's "Active only" filter. Default off.
	ActiveOnly bool `toml:"active_only"`
	// MouseResize lets a drag of the sidebar's right border, or of the
	// one between the messages and the thread, resize them. Default off.
	MouseResize bool `toml:"mouse_resize"`
	// StartCollapsed starts every sidebar section collapsed. Default off.
	StartCollapsed bool `toml:"start_collapsed"`
	// ShowUnreadInCollapsed keeps a collapsed section's unread channels
	// (and the open channel) visible under its header. Default off.
	ShowUnreadInCollapsed bool `toml:"show_unread_in_collapsed"`
	// CatchUp shows a "Catch up" row while there are unread
	// conversations, like Slack's mobile app. Default off.
	CatchUp bool `toml:"catch_up"`
	// EnterKeepsFocus leaves focus where it is when Enter opens a
	// conversation, the Threads or Activity row, or (in the workspace
	// rail) a workspace, so j/k and Enter can skim them; l moves on.
	// Enter on a message likewise opens its thread with focus left on
	// the messages, when the thread is drawn beside them.
	// Default off: focus moves to the messages pane.
	EnterKeepsFocus bool `toml:"enter_keeps_focus"`
}

// Marks holds preferences for vim-style marks.
//
// The two options default in OPPOSITE directions, and the defaults are
// deliberately expressed differently:
//
//   - persist_all is a plain bool whose zero value (false) is already
//     the right default — lowercase marks are session-only unless
//     explicitly persisted.
//   - show_jump_overlay is a *bool so "unset" (nil, resolved to true
//     by EffectiveShowJumpOverlay) is distinguishable from an explicit
//     false, mirroring General.UseSlackSections. A plain bool would
//     give the wrong default for it.
type Marks struct {
	// PersistAll, when true, writes lowercase marks to the marks table
	// as well as the session tier, so they survive a restart. Default
	// off.
	PersistAll bool `toml:"persist_all"`
	// ShowJumpOverlay, when false, runs the ' chord as the silent
	// pending-key flow instead of opening the marks overlay. It never
	// affects :marks, which always shows the overlay. Default on.
	ShowJumpOverlay *bool `toml:"show_jump_overlay"`
}

// Workspace holds per-workspace user preferences. The TOML key for
// the surrounding map can be either a user-chosen slug (with TeamID
// set explicitly via team_id) or — for backward compatibility —
// a raw Slack team ID (with TeamID left empty; Load fills it in
// from the key).
type Workspace struct {
	TeamID string `toml:"team_id"`
	Theme  string `toml:"theme"`
	// PermalinkDomains are additional Slack workspace subdomains whose
	// archive permalinks belong to this workspace. This is needed on
	// Enterprise Grid, where a permalink can use a different domain from
	// auth.test's workspace URL.
	PermalinkDomains []string `toml:"permalink_domains"`
	// Order controls the workspace's position in the rail and the
	// digit-key mapping (1-9). Positive values are explicit positions
	// ascending; 0 or unset means "unordered" (sorts after ordered
	// workspaces, alphabetically by slug). Ties in Order break by slug.
	Order        int `toml:"order"`
	SidebarWidth int `toml:"sidebar_width"`
	// ThreadWidth is the thread pane's width in columns; 0 or unset
	// means automatic.
	ThreadWidth int `toml:"thread_width"`
	// UseSlackSections overrides [general].use_slack_sections for this
	// workspace. Nil means "fall through to global".
	UseSlackSections *bool                 `toml:"use_slack_sections"`
	Sections         map[string]SectionDef `toml:"sections"`
	// DefaultChannel names the channel opened the first time this
	// workspace is shown in a session (at startup, or on the first
	// switch to it), e.g. "general" or "#general", matched by
	// core.ChannelNameMatcher. It wins over the persisted last-visited
	// channel; later switches back to the workspace restore the channel
	// last viewed in the session, or the default when that one is gone.
	// Empty, or a name that matches no sidebar channel, keeps the
	// default behavior.
	DefaultChannel string `toml:"default_channel"`
	// VersionTS is the Slack build timestamp older versions of slk saved
	// here on every connect. It now lives in the cache
	// (cache.DB.ClientBuild) and this value is ignored. The key is still
	// parsed so workspaceStateOnly can recognise the blocks those
	// versions wrote.
	VersionTS string `toml:"version_ts"`
	// Suppress hides authors' messages in this workspace, from
	// [[workspaces.<key>.suppress]] blocks. slk appends and removes
	// these blocks itself (the :suppress and :suppressed commands).
	Suppress []SuppressRule `toml:"suppress"`
}

// SuppressRule is one [[workspaces.<key>.suppress]] block: hide
// Author's messages in Channel, or in the whole workspace when Channel
// is empty. Both are Slack IDs (an author is a user ID, or a bot ID
// for a bot that posts without a user). Note is free text for people
// reading the file.
type SuppressRule struct {
	Author  string `toml:"author"`
	Channel string `toml:"channel"`
	Note    string `toml:"note"`
}

// SuppressRules converts w's rules to the set the app matches against.
func (w Workspace) SuppressRules() *core.Suppression {
	rules := make([]core.SuppressRule, 0, len(w.Suppress))
	for _, r := range w.Suppress {
		rules = append(rules, core.SuppressRule{AuthorID: r.Author, ChannelID: r.Channel, Note: r.Note})
	}
	return core.NewSuppression(rules)
}

// Theme is defined in internal/core, which the TUI shares.
type Theme = core.Theme

func Default() Config {
	return Config{
		General: General{
			DownloadDir:          "~/Downloads",
			HideDeactivatedUsers: true,
			ImageLoading:         "trusted",
		},
		Appearance: Appearance{
			Theme:            "nord",
			TimestampFormat:  "3:04 PM",
			ShowAvatars:      true,
			ThreadAvatars:    true,
			ImageProtocol:    "auto",
			KittyPlacement:   "auto",
			MaxImageRows:     20,
			MaxImageCols:     60,
			MouseWheelLines:  3,
			ClickOpensThread: true,
			EmojiImages:      "on",
			EmojiCells:       2,
			// Hidden with one workspace regardless (#216).
			ShowWorkspaceRail: true,
		},
		Animations: Animations{
			Enabled:          true,
			SmoothScrolling:  true,
			TypingIndicators: true,
			ToastTransitions: true,
			MessageFadeIn:    true,
		},
		Notifications: Notifications{
			Enabled:   true,
			OnMention: true,
			OnDM:      true,
		},
		Cache: CacheConfig{
			MessageRetentionDays: 30,
			MaxDBSizeMB:          500,
			MaxImageCacheMB:      200,
			IdentityTTLDays:      7,
		},
		Sidebar: Sidebar{
			HideInactiveAfterDays: 30,
			SortDMsByRecency:      true,
			SortChannels:          "auto",
		},
		Compose: Compose{
			SpellcheckLanguages: []string{"en_US"},
			SpellcheckUnderline: "curly",
		},
	}
}

func Load(path string) (Config, error) {
	cfg := Default()

	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil
		}
		return cfg, err
	}

	if err := toml.Unmarshal(data, &cfg); err != nil {
		return cfg, err
	}

	if err := cfg.Matrix.validate(); err != nil {
		return cfg, err
	}

	resolved, err := resolveWorkspaceKeys(cfg.Workspaces)
	if err != nil {
		return cfg, err
	}
	cfg.Workspaces = resolved
	for key, w := range cfg.Workspaces {
		for i, r := range w.Suppress {
			if strings.TrimSpace(r.Author) == "" {
				return cfg, fmt.Errorf("workspace %q: suppress rule %d has no author", key, i+1)
			}
		}
	}

	// Clamp MouseWheelLines: 0 (unset, after a user supplied a partial
	// [appearance] block without this key) and negative values both fall
	// back to the default. >= 1 to guarantee scroll progress per notch.
	if cfg.Appearance.MouseWheelLines < 1 {
		cfg.Appearance.MouseWheelLines = 3
	}

	// Clamp EmojiCells to the documented set {1, 2}. 0 (unset after a
	// partial [appearance] block) and any other value fall back to 2.
	if cfg.Appearance.EmojiCells != 1 && cfg.Appearance.EmojiCells != 2 {
		cfg.Appearance.EmojiCells = 2
	}

	// Clamp EmojiImages to the documented set {"on", "off"}. Empty
	// (unset) and any unrecognized value fall back to "on".
	if cfg.Appearance.EmojiImages != "on" && cfg.Appearance.EmojiImages != "off" {
		cfg.Appearance.EmojiImages = "on"
	}

	// Clamp KittyPlacement to {"auto", "native", "emulated"}, ignoring
	// case and spaces. Empty (unset) and any unrecognized value fall
	// back to "auto".
	switch p := strings.ToLower(strings.TrimSpace(cfg.Appearance.KittyPlacement)); p {
	case "auto", "native", "emulated":
		cfg.Appearance.KittyPlacement = p
	default:
		cfg.Appearance.KittyPlacement = "auto"
	}

	// Clamp SortChannels to {"auto", "recent", "alphabetical"}, ignoring
	// case and spaces. Empty (unset) and any unrecognized value fall
	// back to "auto".
	switch v := strings.ToLower(strings.TrimSpace(cfg.Sidebar.SortChannels)); v {
	case "auto", "recent", "alphabetical":
		cfg.Sidebar.SortChannels = v
	default:
		cfg.Sidebar.SortChannels = "auto"
	}

	// An explicit empty list still means the bundled language.
	if len(cfg.Compose.SpellcheckLanguages) == 0 {
		cfg.Compose.SpellcheckLanguages = []string{"en_US"}
	}
	for i, l := range cfg.Compose.SpellcheckLanguages {
		if expanded, err := expandHome(l); err == nil {
			cfg.Compose.SpellcheckLanguages[i] = expanded
		}
	}
	// Clamp SpellcheckUnderline to {"curly", "plain"}, ignoring case and
	// spaces. Any other value falls back to "curly".
	if strings.ToLower(strings.TrimSpace(cfg.Compose.SpellcheckUnderline)) == "plain" {
		cfg.Compose.SpellcheckUnderline = "plain"
	} else {
		cfg.Compose.SpellcheckUnderline = "curly"
	}

	// Normalise ImageLoading. Unset means the default; an unknown value
	// (a typo of "off", say) takes the strict side, so a mistake shows
	// prompts instead of silently loading images.
	switch il := strings.ToLower(strings.TrimSpace(cfg.General.ImageLoading)); il {
	case "":
		cfg.General.ImageLoading = "trusted"
	case "trusted", "confirm", "off":
		cfg.General.ImageLoading = il
	default:
		cfg.General.ImageLoading = "confirm"
	}

	// Expand a leading "~" in download_dir against the real home
	// directory. If the home directory can't be resolved (e.g. $HOME
	// unset), fall back to the pre-configurable-directory default
	// rather than writing downloads into a literal "~" folder.
	if expanded, err := expandHome(cfg.General.DownloadDir); err == nil {
		cfg.General.DownloadDir = expanded
	} else {
		cfg.General.DownloadDir = filepath.Join(os.TempDir(), "slk-files")
	}

	return cfg, nil
}

// expandHome expands a leading "~" in path to the user's home
// directory (e.g. "~/Downloads" -> "/home/alice/Downloads"). Paths
// not beginning with "~" or "~/" are returned unchanged. Returns an
// error if path needs expansion but the home directory can't be
// resolved.
func expandHome(path string) (string, error) {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if path == "~" {
		return home, nil
	}
	return filepath.Join(home, path[2:]), nil
}

// WorkspaceByTeamID returns the configured Workspace for the given
// team ID, scanning c.Workspaces (which is keyed by either slug or
// legacy team ID). Returns false if no workspace matches.
func (c Config) WorkspaceByTeamID(teamID string) (Workspace, bool) {
	if teamID == "" {
		return Workspace{}, false
	}
	for _, ws := range c.Workspaces {
		if ws.TeamID == teamID {
			return ws, true
		}
	}
	return Workspace{}, false
}

// TeamIDForDefaultWorkspace resolves general.default_workspace to a
// team ID. The configured value can be either a slug ([workspaces.<slug>])
// or a legacy team-ID-shaped key. Returns ("", nil) if default_workspace
// is unset, and an error if it is set but does not match any
// configured workspace.
//
// A team-id key that load folded into its slug is no longer a map key.
// When default_workspace still names that key, the team id itself
// identifies the workspace that survived.
func (c Config) TeamIDForDefaultWorkspace() (string, error) {
	key := c.General.DefaultWorkspace
	if key == "" {
		return "", nil
	}
	if ws, ok := c.Workspaces[key]; ok {
		return ws.TeamID, nil
	}
	if isTeamIDKey(key) {
		if ws, ok := c.WorkspaceByTeamID(key); ok {
			return ws.TeamID, nil
		}
	}
	return "", fmt.Errorf("default_workspace %q not found in [workspaces.*]", key)
}

// MatchSection returns the section name for a given channel name in
// the context of the given workspace. If the workspace has its own
// non-empty Sections map, that fully replaces the global Sections;
// otherwise the global Sections apply. Returns "" if no pattern
// matches.
func (c Config) MatchSection(teamID, channelName string) string {
	section, _ := c.MatchSectionAndOrder(teamID, channelName)
	return section
}

// MatchSectionAndOrder is like MatchSection but also returns the
// per-channel sort order encoded in the matching pattern's ":N"
// suffix (see SectionDef). Returns ("", 0) when no pattern matches,
// and (sectionName, 0) when the matching pattern has no explicit
// order suffix.
func (c Config) MatchSectionAndOrder(teamID, channelName string) (string, int) {
	return matchSectionAndOrderIn(c.SectionsFor(teamID), channelName)
}

// SectionOrder returns the Order field for the named section,
// resolved through the same workspace-vs-global precedence as
// MatchSection. Returns 0 if the section is not defined.
func (c Config) SectionOrder(teamID, sectionName string) int {
	if def, ok := c.SectionsFor(teamID)[sectionName]; ok {
		return def.OrderOrZero()
	}
	return 0
}

// SectionsFor returns the [sections] entries that apply to a workspace:
// its own when it defines any, else the global ones. Callers must not
// write the returned map.
func (c Config) SectionsFor(teamID string) map[string]SectionDef {
	if ws, ok := c.WorkspaceByTeamID(teamID); ok && len(ws.Sections) > 0 {
		return ws.Sections
	}
	return c.Sections
}

// matchSectionAndOrderIn walks sections in Order-ascending order and
// returns the first section name whose patterns match channelName,
// along with the per-channel order encoded in the matching pattern's
// ":N" suffix (0 if absent). Patterns are stripped of any ":N" suffix
// before being passed to filepath.Match.
func matchSectionAndOrderIn(sections map[string]SectionDef, channelName string) (string, int) {
	type entry struct {
		name     string
		order    int
		patterns []string
	}
	var entries []entry
	for name, def := range sections {
		entries = append(entries, entry{name: name, order: def.OrderOrZero(), patterns: def.Channels})
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].order < entries[j].order
	})
	for _, e := range entries {
		for _, raw := range e.patterns {
			pattern, chOrder := parseChannelPattern(raw)
			if matched, _ := filepath.Match(pattern, channelName); matched {
				return e.name, chOrder
			}
		}
	}
	return "", 0
}

// EffectiveUseSlackSections returns whether Slack-native sidebar sections
// are enabled for the given workspace. Resolution: per-workspace value
// wins when set; otherwise the global [general].use_slack_sections;
// default true.
func (c Config) EffectiveUseSlackSections(teamID string) bool {
	if ws, ok := c.WorkspaceByTeamID(teamID); ok && ws.UseSlackSections != nil {
		return *ws.UseSlackSections
	}
	if c.General.UseSlackSections != nil {
		return *c.General.UseSlackSections
	}
	return true
}

// EffectiveShowJumpOverlay returns whether the ' chord shows the marks
// overlay: an explicit [marks].show_jump_overlay wins when set,
// otherwise the default is on. The :marks command ignores this — it
// always opens the overlay.
func (c Config) EffectiveShowJumpOverlay() bool {
	if c.Marks.ShowJumpOverlay != nil {
		return *c.Marks.ShowJumpOverlay
	}
	return true
}

// EffectiveSyncDrafts reports [compose] sync_drafts: an explicit value
// wins, unset is on.
func (c Config) EffectiveSyncDrafts() bool {
	if c.Compose.SyncDrafts != nil {
		return *c.Compose.SyncDrafts
	}
	return true
}

// PermalinkDomains returns a caller-owned list of additional Slack
// subdomains whose archive permalinks should route to teamID.
func (c Config) PermalinkDomains(teamID string) []string {
	ws, ok := c.WorkspaceByTeamID(teamID)
	if !ok {
		return nil
	}
	return append([]string(nil), ws.PermalinkDomains...)
}

// ThreadWidth returns the thread pane width saved for the given
// workspace, 0 (automatic) when there is none.
func (c Config) ThreadWidth(teamID string) int {
	ws, _ := c.WorkspaceByTeamID(teamID)
	return ws.ThreadWidth
}

// ResolveWidth returns the sidebar width to use for the given workspace,
// falling back to the global Sidebar.Width when no per-workspace width
// is set, and to 30 when no global width is set either.
func (c Config) ResolveWidth(teamID string) int {
	if ws, ok := c.WorkspaceByTeamID(teamID); ok && ws.SidebarWidth != 0 {
		return ws.SidebarWidth
	}
	if c.Sidebar.Width != 0 {
		return c.Sidebar.Width
	}
	return 30
}

// ResolveDefaultChannel returns the workspace's configured
// default_channel, trimmed of surrounding spaces, or "" when none is set.
// A leading "#" is left for core.ChannelNameMatcher to ignore.
func (c Config) ResolveDefaultChannel(teamID string) string {
	if ws, ok := c.WorkspaceByTeamID(teamID); ok {
		return strings.TrimSpace(ws.DefaultChannel)
	}
	return ""
}

// ResolveTheme returns the theme name to use for the given workspace,
// falling back to the global Appearance.Theme when no per-workspace theme
// is set, and to "nord" when no global theme is set either.
func (c Config) ResolveTheme(teamID string) string {
	if ws, ok := c.WorkspaceByTeamID(teamID); ok && ws.Theme != "" {
		return ws.Theme
	}
	if c.Appearance.Theme != "" {
		return c.Appearance.Theme
	}
	return "nord"
}
