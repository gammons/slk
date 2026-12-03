package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/gammons/slk/internal/avatar"
	"github.com/gammons/slk/internal/cache"
	"github.com/gammons/slk/internal/config"
	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/core/blocks"
	"github.com/gammons/slk/internal/debuglog"
	"github.com/gammons/slk/internal/editor"
	emojiwidth "github.com/gammons/slk/internal/emoji"
	"github.com/gammons/slk/internal/export"
	"github.com/gammons/slk/internal/filedl"
	"github.com/gammons/slk/internal/ids"
	imgpkg "github.com/gammons/slk/internal/image"
	"github.com/gammons/slk/internal/notify"
	"github.com/gammons/slk/internal/service"
	slackclient "github.com/gammons/slk/internal/slack"
	"github.com/gammons/slk/internal/slackdesktop"
	"github.com/gammons/slk/internal/slackhttp"
	"github.com/gammons/slk/internal/text"
	"github.com/gammons/slk/internal/ui"
	"github.com/gammons/slk/internal/ui/imgrender"
	"github.com/gammons/slk/internal/ui/messages"
	"github.com/gammons/slk/internal/ui/presencemenu"
	"github.com/gammons/slk/internal/ui/styles"
	"github.com/gammons/slk/internal/ui/themeswitcher"
	"github.com/gammons/slk/internal/ui/workspace"
	versionpkg "github.com/gammons/slk/internal/version"
	"github.com/gammons/slk/internal/wake"
	"golang.design/x/clipboard"
	"golang.org/x/term"
)

// Build-time version info, injected via -ldflags by GoReleaser.
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func main() {
	// `slk --open` talks to the running TUI and exits. It runs before the
	// debug log is set up: debuglog.Init truncates slk-debug.log in the
	// cwd, which would erase the running session's log on every link.
	if len(os.Args) > 1 && os.Args[1] == "--open" {
		if err := openViaControlSocket(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	// Debug log: when SLK_DEBUG is set, debuglog.Init opens
	// slk-debug.log in cwd (truncating any prior session) and routes
	// both the package-internal logger and the global stdlib log to
	// it. When unset, stdlib log is routed to io.Discard so spurious
	// log.Printf calls don't bleed into the user's altscreen TUI.
	if debugFile, err := debuglog.Init(); err != nil {
		fmt.Fprintf(os.Stderr, "slk: could not open debug log: %v\n", err)
	} else if debugFile != nil {
		// Defer fires only on the clean main() return path; os.Exit
		// in the flag-handling block below skips it. That's fine —
		// the OS reclaims the FD on process exit and stdlib log
		// writes are unbuffered, so no log lines are lost.
		defer debugFile.Close()
		debuglog.General("=== slk debug session started ===")
	}
	// Handle simple flags before anything else
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "--version", "-v", "version":
			fmt.Println(versionpkg.Line(version, commit, date))
			fmt.Println("Unofficial Slack client. Not affiliated with Slack Technologies, LLC.")
			fmt.Println("Uses Slack's internal browser protocol; may violate Slack's TOS. Use at your own risk.")
			return
		case "--help", "-h", "help":
			printHelp()
			return
		case "--add-workspace", "--browser":
			browser, err := addWorkspaceArgs(os.Args[1:])
			if err == nil {
				err = addWorkspace(browser)
			}
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				os.Exit(1)
			}
			return
		case "--remove-workspace":
			if err := removeWorkspace(); err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				os.Exit(1)
			}
			return
		case "--list-workspaces":
			if err := listWorkspaces(); err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				os.Exit(1)
			}
			os.Exit(0)
		case "export":
			if err := exportChannel(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				os.Exit(1)
			}
			os.Exit(0)
		case "--dump-sections":
			if err := dumpSections(); err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				os.Exit(1)
			}
			os.Exit(0)
		case "--dump-prefs":
			if err := dumpPrefs(); err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				os.Exit(1)
			}
			os.Exit(0)
		case "--demo":
			// Hidden: recording mode for the README GIFs. Deliberately
			// not in printHelp. Runs before the config pre-load below,
			// so it never reads the user's config.
			scenario := "hero"
			if len(os.Args) > 2 {
				scenario = os.Args[2]
			}
			if err := runDemo(scenario); err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				os.Exit(1)
			}
			return
		}
	}

	// Load config early (best-effort) so we can pre-detect the image
	// rendering protocol and decide whether to skip the emoji width
	// probe. run() loads config independently as the source of truth;
	// this duplicate load mirrors the best-effort pattern used at the
	// bottom of this file (search for "best-effort" near config.Load).
	// Plan-deviation note: the original plan assumed cfg was available
	// pre-probe, but config.Load actually lives in run() (line 467).
	// Loading here adds ~1ms and lets the probe-skip decision happen
	// before the ~30s probe runs.
	preCfgPath := filepath.Join(xdgConfig(), "config.toml")
	preCfg, preCfgErr := config.Load(preCfgPath)
	if preCfgErr != nil {
		debuglog.ImgRender("pre-probe config load failed: %v (continuing without image-mode pre-detect)", preCfgErr)
	}

	// Pre-detect the image rendering protocol (env-based; non-interactive)
	// so we can decide whether to skip the emoji width probe entirely.
	// Image mode is active when the user has requested it AND we have
	// reasonable confidence kitty will be the final protocol. The
	// interactive kitty version probe in run() may still downgrade
	// kitty→halfblock; in that rare case the user has already paid the
	// probe-skip and will see lipgloss-fallback widths for non-trivial
	// clusters. Acceptable tradeoff for the common-case startup win.
	if preCfgErr == nil {
		preDetectedProto := imgpkg.Detect(imgpkg.CaptureEnv(), preCfg.Appearance.ImageProtocol)
		imageMode := preCfg.Appearance.EmojiImages == "on" && preDetectedProto == imgpkg.ProtoKitty
		emojiwidth.SetImageMode(imageMode, preCfg.Appearance.EmojiCells)
		if imageMode {
			debuglog.ImgRender("emoji image mode: ON (pre-detected proto=%s, emoji_images=%q)",
				preDetectedProto, preCfg.Appearance.EmojiImages)
		} else {
			debuglog.ImgRender("emoji image mode: OFF (pre-detected proto=%s, emoji_images=%q)",
				preDetectedProto, preCfg.Appearance.EmojiImages)
		}
	}

	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

func printHelp() {
	fmt.Printf(`slk %s -- a blazingly fast Slack TUI

Usage:
  slk                    Launch the TUI
  slk --add-workspace     Add a Slack workspace (interactive)
  slk --add-workspace --browser
                          Add one from a browser session (no desktop app)
  slk --remove-workspace  Remove a configured workspace (interactive)
  slk --list-workspaces   List configured workspaces (TeamID, Slug, Name)
  slk --open <permalink>  Open a Slack message link in the running slk
  slk --dump-sections     Dump raw users.channelSections.list JSON (diagnostic)
  slk export [flags]      Export a channel's messages and threads to Markdown
                          (see 'slk export --help')
  slk --version          Print version and exit
  slk --help             Show this help

Config:  ~/.config/slk/config.toml
Data:    ~/.local/share/slk/
Cache:   ~/.cache/slk/

Docs:    https://github.com/gammons/slk
`, version)
}

// newImageHTTPClient builds the HTTP client the avatar/thumbnail
// fetcher uses.
//
// Split out of run() so a test can pin the wiring: the difference
// between this and the XHR client is invisible at the call site but
// changes every asset request on the wire.
func newImageHTTPClient() *http.Client {
	c := slackhttp.NewImageHTTPClient(nil)
	c.Timeout = 10 * time.Second
	return c
}

func run() error {
	// Resolve XDG paths
	configDir := xdgConfig()
	dataDir := xdgData()
	cacheDir := xdgCache()

	// Load config
	configPath := filepath.Join(configDir, "config.toml")
	cfg, err := config.Load(configPath)
	if err != nil {
		return fmt.Errorf("loading config: %w", err)
	}

	// <!date tokens render their {time} clock with the same
	// timestamp_format the message stamps use, so every clock in the
	// TUI follows one setting.
	messages.SetDateTokenTimeLayout(cfg.Appearance.TimestampFormat)

	// Load custom themes and apply the active theme
	themesDir := filepath.Join(configDir, "themes")
	startThemeReload := watchThemeReloadSignal()
	styles.LoadCustomThemes(os.DirFS(themesDir))
	// Before the first Apply: every Apply reads it, theme switches too.
	styles.SetTransparentBackground(cfg.Appearance.TransparentBackground)
	// At startup we apply the global default. The per-workspace theme
	// for the initial active workspace is then re-applied via
	// WorkspaceReadyMsg.Theme once that workspace finishes connecting,
	// which avoids a flash of the wrong theme without needing to know
	// the active TeamID up front (workspaces connect in goroutines).
	styles.Apply(cfg.Appearance.Theme, cfg.Theme)

	styles.ApplyCompact(cfg.Appearance.Compact)

	notifier := notify.New(cfg.Notifications.Enabled, cfg.Notifications.NotifyCommand)

	// Initialize the OS clipboard for paste-to-upload.
	//
	// Wayland sessions: golang.design/x/clipboard is X11-only and does
	// not see images placed on the clipboard by Wayland-native apps
	// (even with XWayland), so we shell out to `wl-paste` instead.
	// Requires the `wl-clipboard` package.
	//
	// Otherwise (X11 / macOS / Windows) use the native library.
	clipboardOK := true
	useWaylandClipboard := false
	if IsWayland() {
		if HasWlPaste() {
			useWaylandClipboard = true
		} else {
			log.Printf("Warning: WAYLAND_DISPLAY set but wl-paste not on PATH; install wl-clipboard for paste-to-upload. Ctrl+V image paste disabled.")
			clipboardOK = false
		}
	} else {
		if err := clipboard.Init(); err != nil {
			log.Printf("Warning: clipboard init failed (%v); Ctrl+V image paste disabled", err)
			clipboardOK = false
		}
	}

	// Initialize cache database
	dbPath := filepath.Join(dataDir, "cache.db")
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return fmt.Errorf("creating data dir: %w", err)
	}
	db, err := cache.New(dbPath)
	if err != nil {
		return fmt.Errorf("opening cache: %w", err)
	}
	defer db.Close()

	// Ensure image cache dir exists
	imgCacheDir := filepath.Join(cacheDir, "images")
	os.MkdirAll(imgCacheDir, 0700)

	// Load tokens
	tokenDir := filepath.Join(dataDir, "tokens")
	tokenStore := slackclient.NewTokenStore(tokenDir)
	tokens, err := tokenStore.List()
	if err != nil || len(tokens) == 0 {
		// No workspaces configured -- launch onboarding automatically
		if err := addWorkspace(false); err != nil {
			return err
		}
		// Reload tokens after onboarding
		tokens, err = tokenStore.List()
		if err != nil || len(tokens) == 0 {
			return fmt.Errorf("no workspaces configured after onboarding")
		}
		// Onboarding appended [workspaces.<slug>] after cfg was loaded.
		// version_ts, theme and sidebar width resolve their TOML key
		// from this map and otherwise fall back to the team id, which
		// writes a second block for the same workspace (#499).
		cfg, err = config.Load(configPath)
		if err != nil {
			return fmt.Errorf("loading config: %w", err)
		}
	}

	// Re-mint tokens from the live desktop cookie so every launch starts
	// with fresh xoxc tokens (they expire; the desktop cookie is the source
	// of truth). Falls back to cached tokens when offline / desktop absent.
	tokens = remintTokens(context.Background(), tokens,
		slackdesktop.Cookie,
		slackdesktop.Tokens,
		slackclient.MintToken,
		tokenStore.Save,
	)

	// Initialize services
	wsMgr := service.NewWorkspaceManager(db)
	msgSvc := service.NewMessageService(db)
	_ = msgSvc // will wire for send/receive

	// Create app
	app := ui.NewApp()
	// Frame-correlated sixel output: the App publishes immutable
	// placement snapshots into sixelFrames; terminalOutput strips the
	// internal frame marker from Bubble Tea's window title, takes the
	// exact flushed frame, and paints its sixel operations after the
	// text diff. Kitty uploads share the same serialized writer so
	// byte streams from different goroutines can't interleave.
	sixelFrames := imgpkg.NewSixelFrameStore()
	terminalOutput := imgpkg.NewFrameOutput(os.Stdout, sixelFrames)
	imgpkg.KittyOutput = terminalOutput.SideChannel()
	app.SetSixelFrameStore(sixelFrames)
	app.SetClipboardAvailable(clipboardOK)
	app.SetClipboardWriter(newClipboardWriter(runtime.GOOS, os.Getenv, writeMacOSClipboard))
	desktop := core.DesktopServiceFuncs{
		Open:          launchOS,
		ReadClipboard: nativeClipboardRead,
		Stat:          os.Stat,
		SaveThread:    export.SaveThread,
	}
	if sr := notify.NewStatusReporter(cfg.Notifications.StatusCommand); sr != nil {
		// Enqueue never blocks a render: it hands the state to the reporter's
		// single worker, which serializes runs and coalesces bursts so the
		// external surface can't end up pinned to a stale count by an
		// out-of-order subprocess.
		desktop.ReportStatus = sr.Enqueue
	}
	if useWaylandClipboard {
		desktop.ReadClipboard = WaylandClipboardReader()
	}
	app.SetDesktopService(core.NewDesktopService(desktop))

	// Connect to workspaces
	ctx := context.Background()
	tsFormat := cfg.Appearance.TimestampFormat

	// Initialize shared image cache (used for avatars and inline images).
	imagesDir := filepath.Join(cacheDir, "images")
	imageCache, err := imgpkg.NewCache(imagesDir, cfg.Cache.MaxImageCacheMB)
	if err != nil {
		log.Fatalf("image cache: %v", err)
	}
	// Slack file thumbnails on files.slack.com require BOTH an
	// `Authorization: Bearer <xoxc-token>` header and the workspace's
	// 'd' cookie. The d cookie alone returns Slack's web login page;
	// the Bearer alone returns 403. Both are per-workspace, since each
	// token file carries its own xoxc + cookie. The URL embeds the
	// team ID, so the fetcher attaches the matching team's auth.
	//
	// Slack Connect / shared channels add a wrinkle: those files are
	// hosted on a partner workspace's team ID that we don't have a
	// token for. The fetcher tries each registered team's auth in
	// order until one succeeds, then caches that mapping so subsequent
	// fetches for the same foreign team go directly to the right auth.
	auths := make([]imgpkg.TeamAuth, 0, len(tokens))
	for _, t := range tokens {
		auths = append(auths, imgpkg.TeamAuth{
			TeamID:  t.TeamID,
			Token:   t.AccessToken,
			DCookie: t.Cookie,
		})
		log.Printf("image fetcher: registered team %q (%s) for file auth", t.TeamName, t.TeamID)
	}
	imageFetcher := imgpkg.NewFetcher(imageCache, newImageHTTPClient())
	imageFetcher.SetAuths(auths)
	// Which message images load without asking. The fetcher refuses
	// what the policy does not allow; the panes read the same policy
	// to draw a "not loaded" line instead of fetching.
	imageMode, _ := imgpkg.ParseLoadMode(cfg.General.ImageLoading)
	imagePolicy := imgpkg.NewLoadPolicy(imageMode, cfg.General.TrustedImageHosts)
	imageFetcher.SetLoadPolicy(imagePolicy)

	// File attachment downloads (`d` keybinding) share the image
	// fetcher's auth mechanism via slackhttp.AuthResolver. The
	// downloader gets its own resolver instance; it learns foreign-team
	// (Slack Connect) auth independently of the image fetcher.
	// Destination directory is configurable via [general].download_dir
	// (default "~/Downloads", expanded by config.Load).
	fileDownloader := filedl.New(slackhttp.NewAuthResolver(auths),
		cfg.General.DownloadDir)

	// Migrate old avatar cache (one-time, idempotent).
	oldAvatarDir := filepath.Join(cacheDir, "avatars")
	if n, err := imgpkg.MigrateAvatars(oldAvatarDir, imagesDir); err != nil {
		log.Printf("avatar migration: %v", err)
	} else if n > 0 {
		log.Printf("migrated %d avatars to %s", n, imagesDir)
	}

	// Detect image rendering protocol BEFORE constructing the avatar
	// cache so the cache can pick the right rendering path (kitty
	// graphics for sharp pixels, halfblock otherwise).
	termEnv := imgpkg.CaptureEnv()
	proto := imgpkg.Detect(termEnv, cfg.Appearance.ImageProtocol)
	debuglog.ImgRender("image protocol detect: cfg=%q result=%s", cfg.Appearance.ImageProtocol, proto)

	// Kitty placement: who turns placeholder cells into pixels. On a
	// terminal with kitty graphics but no unicode placeholders (WezTerm)
	// slk paints direct placements itself, which needs a cell size the
	// terminal knows: WezTerm refuses images without one, and its last
	// stable release can crash. So the cell size is measured here,
	// before the kitty probe, and kept for image encoding below. Without
	// one, fall back to the protocol such a terminal had before
	// emulation existed (sixel in auto mode).
	placement := imgpkg.KittyNative
	var pxW, pxH int // set here for emulated placement, else further down
	if proto == imgpkg.ProtoKitty {
		placement = imgpkg.ChooseKittyPlacement(termEnv, cfg.Appearance.KittyPlacement)
		if placement == imgpkg.KittyEmulated {
			var measured bool
			pxW, pxH, measured = startupCellPixels(proto)
			usable := measured && emulationAllowed(runtime.GOOS, cfg.Appearance.KittyPlacement)
			proto, placement = emulatedPlacementIfMeasured(usable, imgpkg.IsAutoProtocol(cfg.Appearance.ImageProtocol))
			switch {
			case !measured:
				debuglog.ImgRender("kitty emulated placement needs a measured cell size; using %s", proto)
			case !usable:
				debuglog.ImgRender("kitty emulated placement is not tried on %s unless set; using %s", runtime.GOOS, proto)
			}
		}
		debuglog.ImgRender("kitty placement: cfg=%q result=%s", cfg.Appearance.KittyPlacement, placement)
	}

	// Optional: run kitty version probe if detected as kitty AND stdin is a TTY.
	// Must happen BEFORE bubbletea takes over the terminal. Emulated
	// placement probes with a query: WezTerm does not answer the upload
	// ProbeKittyGraphics sends.
	if proto == imgpkg.ProtoKitty && term.IsTerminal(int(os.Stdin.Fd())) {
		state, err := term.MakeRaw(int(os.Stdin.Fd()))
		if err != nil {
			debuglog.ImgRender("kitty probe skipped: cannot enter raw mode: %v", err)
		} else {
			probe := imgpkg.ProbeKittyGraphics
			if placement == imgpkg.KittyEmulated {
				probe = imgpkg.ProbeKittyQuery
			}
			ok := probe(os.Stdout, os.Stdin, 200*time.Millisecond)
			if rerr := term.Restore(int(os.Stdin.Fd()), state); rerr != nil {
				debuglog.ImgRender("term restore after kitty probe: %v", rerr)
			}
			if !ok {
				debuglog.ImgRender("kitty probe failed, downgrading to halfblock")
				proto = imgpkg.ProtoHalfBlock
			}
		}
	}

	// Sixel capability probe (issue #116). Detect only knows the handful
	// of terminals it can name from $TERM / $TERM_PROGRAM, so plenty of
	// sixel-capable terminals (xterm -ti vt340, DomTerm, toyterm, foot
	// behind a generic TERM, …) land on halfblock and render the blocky
	// mosaic even though real pixels would work. Ask the terminal
	// directly via DA1 before settling for halfblock.
	//
	// Only in auto mode — an explicit image_protocol=halfblock must stay
	// half-block — and never inside a multiplexer: tmux keeps sixel off
	// by policy (see Detect's doc comment) and zellij has no sixel path
	// at all, so probing there only risks paying the full timeout for an
	// answer we would ignore.
	if proto == imgpkg.ProtoHalfBlock &&
		imgpkg.IsAutoProtocol(cfg.Appearance.ImageProtocol) &&
		os.Getenv("TMUX") == "" && os.Getenv("ZELLIJ") == "" &&
		term.IsTerminal(int(os.Stdin.Fd())) {
		state, err := term.MakeRaw(int(os.Stdin.Fd()))
		if err != nil {
			debuglog.ImgRender("sixel probe skipped: cannot enter raw mode: %v", err)
		} else {
			ok := imgpkg.ProbeSixel(os.Stdout, os.Stdin, 200*time.Millisecond)
			if rerr := term.Restore(int(os.Stdin.Fd()), state); rerr != nil {
				debuglog.ImgRender("term restore after sixel probe: %v", rerr)
			}
			if ok {
				debuglog.ImgRender("sixel probe succeeded, upgrading halfblock to sixel")
				proto = imgpkg.ProtoSixel
			}
		}
	}
	if proto != imgpkg.ProtoKitty &&
		imgpkg.IsAutoProtocol(cfg.Appearance.ImageProtocol) &&
		os.Getenv("TMUX") == "" && os.Getenv("ZELLIJ") == "" &&
		term.IsTerminal(int(os.Stdin.Fd())) {
		state, err := term.MakeRaw(int(os.Stdin.Fd()))
		if err != nil {
			debuglog.ImgRender("kitty probe skipped: cannot enter raw mode: %v", err)
		} else {
			ok := imgpkg.ProbeKittyGraphics(os.Stdout, os.Stdin, 200*time.Millisecond)
			if rerr := term.Restore(int(os.Stdin.Fd()), state); rerr != nil {
				debuglog.ImgRender("term restore after kitty probe: %v", rerr)
			}
			if ok {
				proto = imgpkg.ProtoKitty
				placement = imgpkg.KittyNative
				if emulationAllowed(runtime.GOOS, cfg.Appearance.KittyPlacement) {
					if w, h, measured := startupCellPixels(proto); measured {
						pxW, pxH = w, h
						placement = imgpkg.KittyEmulated
					}
				}
				debuglog.ImgRender("kitty probe succeeded; preferring kitty over sixel/halfblock placement=%s", placement)
			}
		}
	}
	debuglog.ImgRender("image protocol: %s", proto)

	// Ask the terminal itself whether it measures text by grapheme
	// cluster (DECRQM 2027). The emoji glyph rule needs the terminal's
	// own answer: on a wcwidth terminal a VS16 emoji draws narrower than
	// lipgloss measures, which is what the one-codepoint rule protects.
	// bubbletea's mode report cannot be trusted for this — slk
	// synthesizes one (declareGraphemeWidths, internal/ui) to force the
	// renderer onto every terminal, and the reducer cannot tell it from
	// a real one. Same multiplexer guard as the sixel probe: under tmux
	// or zellij the answer would not be the terminal's.
	if os.Getenv("TMUX") == "" && os.Getenv("ZELLIJ") == "" &&
		term.IsTerminal(int(os.Stdin.Fd())) {
		state, err := term.MakeRaw(int(os.Stdin.Fd()))
		if err != nil {
			debuglog.ImgRender("2027 probe skipped: cannot enter raw mode: %v", err)
		} else {
			value, ok := imgpkg.ProbeDECRQM(os.Stdout, os.Stdin, 2027, 200*time.Millisecond)
			if rerr := term.Restore(int(os.Stdin.Fd()), state); rerr != nil {
				debuglog.ImgRender("term restore after 2027 probe: %v", rerr)
			}
			emojiwidth.SetGraphemeClusters(ok && (value == 1 || value == 3))
			debuglog.ImgRender("unicode core (2027) probe: ok=%v value=%d", ok, value)
		}
	}
	// Record the placement mode before anything can upload (the avatar
	// cache below, the first View). A probe that downgraded kitty takes
	// emulation with it.
	if proto != imgpkg.ProtoKitty {
		placement = imgpkg.KittyNative
	}
	imgpkg.SetKittyPlacement(placement)
	debuglog.ImgRender("kitty placement: %s", placement)

	// Reconcile the emoji-as-images flag with the post-probe protocol.
	// The pre-probe block in main() (search for emojiwidth.SetImageMode)
	// turns image mode ON based on env-only detection so the emoji width
	// probe can be skipped at startup. If the interactive kitty probe
	// just above downgraded us to halfblock (zellij; tmux with
	// allow-passthrough=off), image mode must be turned back OFF or:
	//   - every emoji.Place() call misses the prerender memo (it
	//     hard-codes ProtoKitty) and falls into a fetch→ready-msg→
	//     re-render loop that pins the UI thread (see issue #50);
	//   - every emoji.Width() call runs uniseg grapheme segmentation
	//     instead of delegating to lipgloss.Width().
	// Conversely, if we landed on ProtoKitty after the probe AND the
	// user has emoji_images=on, make sure image mode is on — covers the
	// case where pre-probe detection was conservative (e.g. preCfg load
	// failed) but the real detect path succeeded.
	reconciledImageMode := proto == imgpkg.ProtoKitty && cfg.Appearance.EmojiImages == "on"
	emojiwidth.SetImageMode(reconciledImageMode, cfg.Appearance.EmojiCells)
	// Inline emoji on a sixel terminal ride the placement pipeline
	// instead of the kitty placeholder path; both obey emoji_images.
	emojiwidth.SetSixelInlineMode(proto == imgpkg.ProtoSixel && cfg.Appearance.EmojiImages == "on",
		cfg.Appearance.EmojiCells)
	debuglog.ImgRender("emoji image mode: reconciled=%v (final proto=%s, emoji_images=%q)",
		reconciledImageMode, proto, cfg.Appearance.EmojiImages)

	// Avatars use kitty graphics when available (sharper), sixel on a
	// sixel terminal, and half-block elsewhere. A sixel avatar is placed
	// like an inline image, so the painter sends it once per slot rather
	// than on every redraw.
	avatarCache := avatar.NewCache(imageFetcher, imgpkg.KittyRendererInstance(), proto == imgpkg.ProtoKitty)
	avatarCache.SetSixel(proto == imgpkg.ProtoSixel)

	// Cell pixel metrics for image encoding. Sixel uses them for its
	// absolute raster dimensions; kitty places by cell but uses them to
	// transmit enough source pixels for the terminal's native cell
	// resolution. See startupCellPixels for where the size comes from.
	// Emulated kitty placement measured it already, above.
	if pxW == 0 {
		pxW, pxH, _ = startupCellPixels(proto)
	}
	debuglog.ImgRender("cell pixels: %dx%d", pxW, pxH)
	imgpkg.SetCellPixels(pxW, pxH)

	// Wire the inline-image pipeline into the messages pane. SendMsg
	// stays nil here because tea.NewProgram has not run yet; we re-call
	// SetImageContext after `p` is constructed to populate it (see
	// below). Both calls share buildImgCtx so the only difference is
	// the SendMsg callback.
	buildImgCtx := func(send func(tea.Msg)) imgrender.ImageContext {
		return imgrender.ImageContext{
			Protocol:    proto,
			Fetcher:     imageFetcher,
			KittyRender: imgpkg.KittyRendererInstance(),
			CellPixels:  image.Pt(pxW, pxH),
			MaxRows:     cfg.Appearance.MaxImageRows,
			MaxCols:     cfg.Appearance.MaxImageCols,
			Policy:      imagePolicy,
			SendMsg:     send,
		}
	}
	// buildPlaceCtx mirrors buildImgCtx for emoji-image placements.
	// The Fetcher is the same instance (one cache, one prerender
	// pipeline). SendMsg dispatches EmojiImageReadyMsg through
	// bubbletea so reducers can invalidate per-surface caches.
	buildPlaceCtx := func(send func(tea.Msg)) emojiwidth.PlaceContext {
		return emojiwidth.PlaceContext{
			Fetcher: imageFetcher,
			SendMsg: func(v any) {
				if send != nil {
					if msg, ok := v.(tea.Msg); ok {
						send(msg)
					}
				}
			},
		}
	}
	app.SetImageContext(buildImgCtx(nil))
	app.SetImageFetcher(imageFetcher)
	app.SetImageProtocol(proto)

	// Emoji-image rendering. Active only on kitty (per ImageMode
	// gate set earlier in startup). When inactive the messages pane
	// uses the legacy glyph/shortcode-text rendering path.
	app.SetEmojiContext(messages.EmojiContext{
		PlaceCtx: buildPlaceCtx(nil), // SendMsg refreshed below once Program exists
		Cells:    cfg.Appearance.EmojiCells,
		Customs:  nil, // populated by CustomEmojisLoadedMsg
	})

	// Apply user-configured workspace ordering to tokens before
	// building the rail. The rail and digit-key (1-9) mapping both
	// follow this order, so a stable sort here is what makes
	// `1` always go to the same workspace across runs.
	//
	// `tokens` remains the authoritative slice for order-insensitive
	// operations (image-auth registration, default_workspace lookup);
	// `orderedTokens` is only for user-facing iteration order.
	orderedTokens := config.OrderTokens(tokens, cfg)

	// Build workspace rail items for all tokens, in configured order.
	var wsItems []workspace.WorkspaceItem
	for _, ot := range orderedTokens {
		wsItems = append(wsItems, workspace.WorkspaceItem{
			ID:       ot.Token.TeamID,
			Name:     ot.Token.TeamName,
			Initials: workspace.WorkspaceInitials(ot.Token.TeamName),
		})
	}

	// Set up loading overlay with workspace names, in the same order
	// so the loading list visually matches the rail.
	var wsNames []string
	for _, ot := range orderedTokens {
		wsNames = append(wsNames, ot.Token.TeamName)
	}
	app.SetLoadingWorkspaces(wsNames)
	app.SetWorkspaces(wsItems)
	// The rail reader asks these workspaces about unread threads: the
	// configured set, not the connected one, so a workspace still
	// connecting keeps last session's thread dot the way it keeps its
	// channel dot.
	railTeamIDs := make([]string, 0, len(wsItems))
	for _, it := range wsItems {
		railTeamIDs = append(railTeamIDs, it.ID)
	}
	applyUISettings(app, uiSettingsFromConfig(cfg))
	app.SetEditorService(core.NewEditorService(editor.WriteDraft, editor.Edit, editor.TakeDraft))
	if editor, ok := ui.ResolveEditor(cfg.Compose.Editor); ok {
		app.SetComposeEditor(editor)
	}

	// AvatarFunc is wired below, after `router` is declared, because
	// the lazy-fetch path needs router.Active().AvatarURLs to look up
	// the avatar URL on cache misses.

	// Declare p before wiring callbacks so closures can capture it
	var p *tea.Program
	workspacesStore := newWorkspaceConfigStore(cfg)

	// router holds the program-wide active workspace pointer.
	// Most wireCallbacks-registered callbacks read router.Active() at
	// invocation time; forwarding instead uses the captured team ID.
	router := newWorkspaceRouter()

	// Wire avatar rendering with a lazy-fetch path. AvatarFunc is
	// called by the messages/thread panes on the bubbletea Update
	// goroutine for every message authored row. The fast path is a
	// straight map lookup; on miss, we trigger a background Preload
	// keyed by the workspace's AvatarURLs (populated at connect time
	// from the local user cache and from the boot response).
	// The avatar.Cache's inflight dedup ensures only one Preload runs
	// per userID regardless of how many redraws hit the miss path
	// before completion. On completion, Cache.SetOnReady (wired below
	// once `p` exists) sends an AvatarReadyMsg that invalidates the
	// pane caches so the next View() picks up the rendered avatar.
	//
	// This replaces the prior eager bulk-Preload over every cached
	// user in the workspace, which on large workspaces (tens of
	// thousands of users) wrote ~100MB of kitty graphics APC escape
	// data to stdout at startup and produced a multi-minute hang on
	// terminals that decode kitty graphics (kitty, ghostty).
	// show_avatars = false leaves the service unset, so messages render
	// through the no-avatar path and no avatar fetches are started.
	app.SetShowWorkspaceRail(cfg.Appearance.ShowWorkspaceRail)
	if cfg.Appearance.ShowAvatars {
		var sixelAvatar func(userID string) (string, []byte, bool)
		if proto == imgpkg.ProtoSixel {
			// Read only after Avatar has started any load it needed, so
			// this is a lookup.
			sixelAvatar = avatarCache.GetSixel
		}
		app.SetAvatarService(core.NewSixelAvatarService(func(userID string) string {
			return lazyAvatar(router.Active(), avatarCache, userID)
		}, func(userID string) string {
			if small := avatarCache.GetSmall(userID); small != "" {
				return small
			}
			lazyAvatar(router.Active(), avatarCache, userID)
			return ""
		}, sixelAvatar))
	}

	// Wire theme switcher: dispatch to the appropriate saver based on scope.
	// A workspace save names its workspace instead of reading
	// router.Active(): a switch moves router.Active() before the UI shows
	// the new workspace, and the choice belongs to the one it showed.
	saveTheme := func(teamID, name string, scope core.ThemeScope) {
		switch scope {
		case themeswitcher.ScopeWorkspace:
			if teamID == "" {
				return // no workspace was showing yet
			}
			teamName := teamID
			if wctx := router.ByID(teamID); wctx != nil && wctx.TeamName != "" {
				teamName = wctx.TeamName
			}
			tomlKey := workspacesStore.SaveTheme(teamID, name)
			// Persist.
			if err := saveWorkspaceTheme(configPath, tomlKey, teamID, teamName, name); err != nil {
				log.Printf("save workspace theme: %v", err)
			}
		case themeswitcher.ScopeGlobal:
			cfg.Appearance.Theme = name
			if err := saveGlobalTheme(configPath, name); err != nil {
				log.Printf("save global theme: %v", err)
			}
		}
	}

	// Wire sidebar width saver: always persist to the active workspace.
	saveSidebarWidth := func(width int) {
		active := router.Active()
		if active == nil {
			return
		}
		teamID := active.TeamID
		teamName := teamID
		if wctx := router.ByID(teamID); wctx != nil && wctx.TeamName != "" {
			teamName = wctx.TeamName
		}
		tomlKey := workspacesStore.SaveSidebarWidth(teamID, width)
		if err := saveWorkspaceWidth(configPath, tomlKey, teamID, teamName, width); err != nil {
			log.Printf("save workspace sidebar width: %v", err)
		}
	}
	app.SetSettingsService(core.NewSettingsService(saveTheme, saveSidebarWidth))

	// Suppression rules (:suppress, [[workspaces.<key>.suppress]]):
	// the store is the one copy, read by every workspace's event
	// handler and by the UI, written through the UI's port.
	suppressor := newSuppressStore(cfg, configPath, workspacesStore.KeyFor, func(teamID string) string {
		if wctx := router.ByID(teamID); wctx != nil {
			return wctx.TeamName
		}
		return ""
	})
	app.SetSuppressionService(core.NewSuppressionService(suppressor.Rules, suppressor.Add, suppressor.Remove))

	// Wire presence/DND status setter. Resolves the active team ID
	// through the router at invocation so the closure always targets
	// the currently-active workspace context.
	setStatus := func(action core.PresenceAction, snoozeMinutes int) {
		wctx := router.Active()
		if wctx == nil || wctx.Client == nil {
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			var err error
			switch action {
			case presencemenu.ActionSetActive:
				err = wctx.Client.SetUserPresence(ctx, "auto")
			case presencemenu.ActionSetAway:
				err = wctx.Client.SetUserPresence(ctx, "away")
			case presencemenu.ActionSnooze:
				_, err = wctx.Client.SetSnooze(ctx, snoozeMinutes)
			case presencemenu.ActionSetWFH:
				err = wctx.Client.SetCustomStatus(ctx, "Working from home", ":house:", presencemenu.EndOfDay(time.Now()))
			case presencemenu.ActionSetVacation:
				err = wctx.Client.SetCustomStatus(ctx, "On vacation", ":palm_tree:", 0)
			case presencemenu.ActionClearStatus:
				err = wctx.Client.SetCustomStatus(ctx, "", "", 0)
			case presencemenu.ActionEndDND:
				// End any active manual snooze AND any active scheduled
				// DND session. Either may be a no-op depending on the
				// source of the current DND state; calling both ensures
				// we exit any form of DND the user can dismiss
				// client-side. Slack's dnd.endDnd ends the current DND
				// session for the rest of the day; the user's DND
				// schedule (if any) re-engages on its next window.
				_, snoozeErr := wctx.Client.EndSnooze(ctx)
				dndErr := wctx.Client.EndDND(ctx)
				if dndErr != nil {
					err = dndErr
				} else {
					err = snoozeErr
				}
			}
			if err != nil && p != nil {
				p.Send(ui.ToastMsg{Text: "Status change failed: " + err.Error()})
			}
		}()
	}

	// setCustomStatus sets a status from the status dialog on the active
	// workspace, off the UI goroutine, with the same failure toast.
	setCustomStatus := func(text, emoji string, expiration int64) {
		wctx := router.Active()
		if wctx == nil || wctx.Client == nil {
			return
		}
		client := wctx.Client
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := client.SetCustomStatus(ctx, text, emoji, expiration); err != nil && p != nil {
				p.Send(ui.ToastMsg{Text: "Status change failed: " + err.Error()})
			}
		}()
	}
	recentStatuses := func(teamID string) ([]core.RecentStatus, error) {
		wctx := router.ByID(teamID)
		if wctx == nil || wctx.Client == nil {
			return nil, fmt.Errorf("workspace %s not connected", teamID)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return wctx.Client.ListRecentStatuses(ctx)
	}

	// wireCallbacks installs all App callbacks once at startup. Most
	// callbacks read router.Active() at invocation time, so the
	// effective workspace tracks the user's current Ctrl-N selection
	// without any per-switch closure rebinding.
	//
	// Goroutines launched from inside a callback must capture
	// workspace-scoped values (Client, UserNames, ...) into local
	// vars BEFORE the `go func()` so they are not affected by a
	// concurrent router.Set during the goroutine's lifetime.
	// The rail's thread half, kept off the UI goroutine (see
	// railThreadsCache). Its notifier is installed once p exists.
	railThreads := newRailThreadsCache(railThreadsUnread(db))

	wireCallbacks := func(router *workspaceRouter) {
		channelReadStates := func() map[string]cache.ReadState {
			wctx := router.Active()
			if wctx == nil {
				return nil
			}
			state, err := db.GetWorkspaceReadState(wctx.TeamID)
			if err != nil {
				log.Printf("Warning: GetWorkspaceReadState for %s: %v", wctx.TeamID, err)
				return nil
			}
			return state
		}

		unreadWorkspaces := func() []string {
			unread, err := db.UnreadChannels()
			if err != nil {
				log.Printf("Warning: UnreadChannels: %v", err)
				return nil
			}
			return railUnreadWorkspaces(unread, railTeamIDs, router.ByID, railThreads.Unread)
		}
		app.SetUnreadService(core.NewUnreadService(channelReadStates, unreadWorkspaces))

		app.SetChannelService(core.NewChannelService(core.ChannelServiceFuncs{
			RecordVisit: func(channelID ids.ChannelID) {
				chIDStr := string(channelID)
				wctx := router.Active()
				if wctx == nil {
					return
				}
				wctx.LastVisitedByChannel[chIDStr] = time.Now().Unix()
				teamID := wctx.TeamID
				go func() {
					if err := db.RecordChannelVisit(teamID, chIDStr); err != nil {
						log.Printf("warning: recording channel visit %s/%s: %v", teamID, chIDStr, err)
					}
				}()
			},
			Lookup: func(channelID ids.ChannelID) (string, string, bool) {
				chIDStr := string(channelID)
				wctx := router.Active()
				if wctx == nil {
					return "", "", false
				}
				// Sidebar (joined channels + Slack-native sections).
				for _, ch := range wctx.Channels {
					if ch.ID == chIDStr {
						return ch.Name, ch.Type, true
					}
				}
				// Finder items (joined + browseable). Covers DMs/group DMs
				// that aren't in the sidebar pre-conversation, and any
				// browseable public channels.
				for _, it := range wctx.FinderItems {
					if it.ID == chIDStr {
						return it.Name, it.Type, true
					}
				}
				return "", "", false
			},
			ReadCache: func(channelID ids.ChannelID) []messages.MessageItem {
				wctx := router.Active()
				if wctx == nil {
					return nil
				}
				items := loadCachedMessages(db, wctx.Client.UserID(), string(channelID), wctx.UserNames, tsFormat, router)
				wctx.Subteams.RequestItems(items)
				return items
			},
			ReadCacheRange: func(channelID ids.ChannelID, oldestTS, newestTS ids.MessageTS) []messages.MessageItem {
				wctx := router.Active()
				if wctx == nil {
					return nil
				}
				return loadCachedMessagesRange(db, wctx.Client.UserID(), string(channelID), string(oldestTS), string(newestTS), wctx.UserNames, tsFormat, router)
			},
			SyncedAt: func(channelID ids.ChannelID) int64 {
				return db.GetChannelSyncedAt(string(channelID))
			},
			// The finder's non-joined results. Debounced by the App
			// (see scheduleChannelSearch) and only ever called for a
			// non-empty query, so this runs once per typing pause
			// rather than once per boot per workspace, which is what
			// the conversations.list walk it replaced did.
			SearchRemote: func(query string) []core.ChannelFinderItem {
				wctx := router.Active()
				if wctx == nil {
					return nil
				}
				return searchChannelsRemote(ctx, wctx.Edge, wctx.LastVisitedByChannel, query)
			},
			MembershipFetch: func(channelID ids.ChannelID) {
				wctx := router.Active()
				if wctx == nil || wctx.Membership == nil {
					return
				}
				// Note: EnsureFresh synchronously calls pushSnapshot, which
				// invokes p.Send(ChannelMembershipMsg). bubbletea v2's program
				// channel is unbuffered (charm.land/bubbletea/v2 tea.go:598),
				// so p.Send blocks until the Update goroutine receives. The
				// App invokes this fetcher in a goroutine for exactly that
				// reason (see app.go ChannelSelectedMsg handler) — we can
				// call EnsureFresh synchronously here because we're already
				// off the Update goroutine.
				wctx.Membership.EnsureFresh(context.Background(), string(channelID))
			},
			OpenConversation: func(userIDs []string, requestID uint64) core.Cmd {
				wctx := router.Active()
				if wctx == nil {
					return func() core.Msg {
						return ui.NewMessageFailedMsg{
							RequestID: requestID,
							Err:       fmt.Errorf("no active workspace"),
						}
					}
				}
				client := wctx.Client
				return func() core.Msg {
					channelID, alreadyOpen, err := client.OpenConversation(ctx, userIDs)
					if err != nil {
						return ui.NewMessageFailedMsg{
							RequestID: requestID,
							Err:       err,
						}
					}
					return ui.NewMessageOpenedMsg{
						ChannelID:   channelID,
						AlreadyOpen: alreadyOpen,
						UserIDs:     userIDs,
						RequestID:   requestID,
					}
				}
			},
			MessagingCapability: func(channelID ids.ChannelID) core.Cmd {
				wctx := router.Active()
				if wctx == nil || wctx.Client == nil {
					return nil
				}
				client := wctx.Client
				chIDStr := string(channelID)
				return func() core.Msg {
					return probeMessagingCapability(ctx, client.PostForm, chIDStr)
				}
			},
			SetStarred: func(teamID ids.TeamID, channelID ids.ChannelID, starred bool) core.Cmd {
				// Resolve by the REQUESTED workspace, not router.Active():
				// a workspace switch runs in the background and flips
				// the router before the UI sees WorkspaceSwitchedMsg, so
				// Active() can answer with the workspace the user just
				// switched TO while their click targeted the one still
				// on screen. The requesting path passes the displayed
				// workspace; a shared conversation then stars through
				// its own session, not the newcomer's.
				wctx := router.ByID(string(teamID))
				chIDStr := string(channelID)
				if wctx == nil || wctx.Client == nil {
					return func() core.Msg {
						return ui.ChannelStarSetMsg{TeamID: string(teamID), ChannelID: chIDStr, Starred: starred,
							Err: fmt.Errorf("no connected workspace")}
					}
				}
				client := wctx.Client
				sectionStore := wctx.SectionStore
				// The starred flag this request is made against, read
				// off the (locked) store here at request time: the
				// queued apply compares it against the row on the event
				// owner, so a delayed HTTP reply whose outcome a newer
				// star event (an unstar in another client) already
				// superseded is skipped rather than written back.
				prev, prevKnown := false, false
				if sectionStore != nil {
					prev, prevKnown = sectionStore.IsStarred(chIDStr), true
				}
				return func() core.Msg {
					starCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
					defer cancel()
					var err error
					if starred {
						err = client.StarsAdd(starCtx, chIDStr)
					} else {
						err = client.StarsRemove(starCtx, chIDStr)
					}
					if err != nil {
						return ui.ChannelStarSetMsg{ChannelID: chIDStr, Starred: starred, Err: err}
					}
					// Slack accepted it, and its star_added echo will
					// arrive on the event owner and finish the
					// engine-side sync (section store, channel row,
					// cache, sidebar refresh). Queue the whole engine
					// half for the owner - serialized with the echoes,
					// compare-and-skip against newer events - so a
					// socket-down window cannot leave the workspace's
					// rows predating the star (a switch away and back
					// would rebuild the sidebar stale), and a slow reply
					// cannot overwrite a newer echo.
					wctx.RTMHandler.queueStarApply(chIDStr, starred, prev, prevKnown)
					return ui.ChannelStarSetMsg{TeamID: string(teamID), ChannelID: chIDStr, Starred: starred}
				}
			},
			Fetch: func(channelID ids.ChannelID, channelName string) core.Msg {
				chIDStr := string(channelID)
				wctx := router.Active()
				if wctx == nil || wctx.Client == nil {
					return nil
				}
				msgItems := fetchChannelMessages(wctx.Client, chIDStr, db, wctx.UserNames, tsFormat, avatarCache, router)
				wctx.Subteams.RequestItems(msgItems)

				state, _ := db.GetChannelReadState(chIDStr)
				lastReadTS := state.LastReadTS

				// Mark channel as read up to the latest message
				markedTS := ""
				if len(msgItems) > 0 {
					markedTS = msgItems[len(msgItems)-1].TS
					markChannelReadAsync(ctx, wctx.Client, db, p, chIDStr, markedTS)
				}

				return ui.MessagesLoadedMsg{
					ChannelID:  chIDStr,
					Messages:   msgItems,
					LastReadTS: lastReadTS,
					// Reported so the reducer can record it on the
					// Update goroutine and suppress the echo of this
					// mark; see ui.MessagesLoadedMsg.MarkedTS.
					MarkedTS: markedTS,
				}
			},
			MarkRead: func(channelID ids.ChannelID, ts ids.MessageTS) core.Msg {
				wctx := router.Active()
				if wctx == nil || wctx.Client == nil {
					return nil
				}
				markChannelReadAsync(ctx, wctx.Client, db, p, string(channelID), string(ts))
				return nil // ChannelMarkedReadMsg is emitted from inside the goroutine
			},
			FetchOlder: func(channelID ids.ChannelID, oldestTS ids.MessageTS) core.Msg {
				chIDStr := string(channelID)
				wctx := router.Active()
				if wctx == nil {
					return nil
				}
				msgItems := fetchOlderMessages(wctx.Client, chIDStr, string(oldestTS), db, wctx.UserNames, tsFormat, router)
				wctx.Subteams.RequestItems(msgItems)
				return ui.OlderMessagesLoadedMsg{
					ChannelID: chIDStr,
					AnchorTS:  string(oldestTS),
					Messages:  msgItems,
				}
			},
			FetchAround: func(channelID ids.ChannelID, ts ids.MessageTS) core.Msg {
				chIDStr := string(channelID)
				wctx := router.Active()
				if wctx == nil {
					return nil
				}
				msgItems := fetchMessagesAround(wctx.Client, chIDStr, string(ts), db, wctx.UserNames, tsFormat, router)
				wctx.Subteams.RequestItems(msgItems)
				if msgItems == nil {
					return ui.MessagesAroundLoadedMsg{ChannelID: chIDStr, TargetTS: string(ts), Err: errors.New("history fetch failed")}
				}
				return ui.MessagesAroundLoadedMsg{ChannelID: chIDStr, TargetTS: string(ts), Messages: msgItems}
			},
			Join: func(channelID ids.ChannelID, channelName string) core.Msg {
				chIDStr := string(channelID)
				wctx := router.Active()
				if wctx == nil {
					return nil
				}
				ctx := context.Background()
				if err := wctx.Client.JoinChannel(ctx, chIDStr); err != nil {
					return ui.ChannelJoinFailedMsg{ID: chIDStr, Name: channelName, Err: err}
				}
				return ui.ChannelJoinedMsg{ID: chIDStr, Name: channelName}
			},
		}))

		app.SetSearchService(core.NewSearchService(core.SearchServiceFuncs{
			SearchChannel: func(channelID ids.ChannelID, query string) core.Msg {
				wctx := router.Active()
				if wctx == nil {
					// Returning nil would leave the `/query  …` spinner
					// stuck; surface the failure like searchWorkspaceFunc.
					return ui.ChannelSearchResultsMsg{ChannelID: string(channelID), Query: query, Err: errors.New("no active workspace")}
				}
				terms := strings.Fields(query)
				folded := make([]string, 0, len(terms))
				for _, t := range terms {
					folded = append(folded, text.Fold(t))
				}
				tses, err := db.SearchChannelMessages(string(channelID), wctx.Client.TeamID(), query)
				return ui.ChannelSearchResultsMsg{
					ChannelID: string(channelID),
					Query:     query,
					Terms:     folded,
					TSes:      tses,
					Err:       err,
				}
			},
			SearchWorkspace: searchWorkspaceFunc(router, db, tsFormat),
		}))

		app.SetMessageService(core.NewMessageService(core.MessageServiceFuncs{
			Forward: func(ctx context.Context, teamID string, sourceChannelID ids.ChannelID, ts ids.MessageTS, threadTS ids.ThreadTS, destinationChannelID ids.ChannelID) (core.ForwardResult, error) {
				// The user may have switched workspaces since starting the action.
				wctx := router.ByID(teamID)
				if wctx == nil || wctx.Client == nil {
					return core.ForwardResult{}, fmt.Errorf("forwarding message: workspace %q is unavailable", teamID)
				}
				postedTS, permalink, err := wctx.Client.ForwardMessage(ctx, string(sourceChannelID), string(ts), string(threadTS), string(destinationChannelID))
				if err != nil {
					return core.ForwardResult{}, err
				}
				return core.ForwardResult{TS: ids.MessageTS(postedTS), Text: permalink}, nil
			},
			Send: func(channelID ids.ChannelID, text string) core.Msg {
				chIDStr := string(channelID)
				wctx := router.Active()
				if wctx == nil {
					return ui.MessageSendFailedMsg{ChannelID: chIDStr, Reason: "no active workspace"}
				}
				client := wctx.Client
				userNames := wctx.UserNames
				ctx := context.Background()
				ts, sentMrkdwn, err := sendWithDraft(ctx, client, wctx.Drafts, chIDStr, "", text, false)
				if err != nil {
					log.Printf("Warning: failed to send message: %v", err)
					return ui.MessageSendFailedMsg{ChannelID: chIDStr, Reason: err.Error()}
				}
				userName := "you"
				if resolved, ok := userNames.Get(client.UserID()); ok {
					userName = resolved
				}
				return ui.MessageSentMsg{
					ChannelID: chIDStr,
					Message: messages.MessageItem{
						TS:        ts,
						UserID:    client.UserID(),
						UserName:  userName,
						Text:      sentMrkdwn,
						Timestamp: formatTimestamp(ts, tsFormat),
					},
				}
			},
			Edit: func(channelID ids.ChannelID, ts ids.MessageTS, text string) core.Msg {
				chIDStr, tsStr := string(channelID), string(ts)
				wctx := router.Active()
				if wctx == nil {
					return nil
				}
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				// EditMessage returns the converted mrkdwn but we ignore
				// it here: the message_changed WS echo updates the local
				// copy with the server-stored text via UpdateMessageInPlace.
				// MessageEditedMsg only carries success/fail status.
				_, err := wctx.Client.EditMessage(ctx, chIDStr, tsStr, text)
				if err != nil {
					log.Printf("Warning: failed to edit message %s/%s: %v", chIDStr, tsStr, err)
				}
				return ui.MessageEditedMsg{ChannelID: chIDStr, TS: tsStr, Err: err}
			},
			Delete: func(channelID ids.ChannelID, ts ids.MessageTS) core.Msg {
				chIDStr, tsStr := string(channelID), string(ts)
				wctx := router.Active()
				if wctx == nil {
					return nil
				}
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				err := wctx.Client.RemoveMessage(ctx, chIDStr, tsStr)
				if err != nil {
					log.Printf("Warning: failed to delete message %s/%s: %v", chIDStr, tsStr, err)
				}
				return ui.MessageDeletedMsg{ChannelID: chIDStr, TS: tsStr, Err: err}
			},
			RemoveAttachment: func(teamID string, channelID ids.ChannelID, ts ids.MessageTS, attachmentID int) core.Msg {
				// The user may have switched workspaces since pressing the key.
				var client attachmentRemover
				if wctx := router.ByID(teamID); wctx != nil && wctx.Client != nil {
					client = wctx.Client
				}
				return removeAttachment(context.Background(), client, teamID, channelID, ts, attachmentID)
			},
			MarkUnread: func(channelID ids.ChannelID, threadTS ids.ThreadTS, boundaryTS ids.MessageTS, unreadCount int) core.Msg {
				chIDStr := string(channelID)
				threadTSStr := string(threadTS)
				boundaryTSStr := string(boundaryTS)
				wctx := router.Active()
				if wctx == nil {
					return nil
				}
				client := wctx.Client
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()

				var err error
				if threadTSStr == "" {
					err = client.MarkChannelUnread(ctx, chIDStr, boundaryTSStr)
					if err == nil {
						if dbErr := db.UpdateChannelReadState(chIDStr, boundaryTSStr, true); dbErr != nil {
							log.Printf("Warning: failed to update read state on mark-unread %s/%s: %v", chIDStr, boundaryTSStr, dbErr)
						}
						// Recount the badge from the new boundary.
						//
						// This used to write 0 and wait for Slack's
						// echoed *_marked event to supply the real
						// number. The echo does not carry one: marking
						// a direct mention unread left the channel
						// showing a plain dot, losing exactly the
						// signal the user was trying to preserve.
						//
						// Counting the cached messages at or after the
						// boundary is not the invented number that
						// comment was avoiding — the user picked the
						// boundary off their own screen, so those
						// messages are cached. A failure here leaves
						// the previous count rather than zeroing it,
						// since a stale badge beats a vanished one.
						chType := ""
						if wctx.RTMHandler != nil {
							chType = wctx.RTMHandler.channelTypes[chIDStr]
						}
						n, cntErr := countMentionsSince(db, chType, chIDStr, boundaryTSStr, wctx.Client.UserID())
						if cntErr != nil {
							log.Printf("Warning: failed to count mentions on mark-unread %s: %v", chIDStr, cntErr)
						} else if dbErr := db.SetChannelMentionCount(chIDStr, n); dbErr != nil {
							log.Printf("Warning: failed to set mention count on mark-unread %s: %v", chIDStr, dbErr)
						}
					} else {
						log.Printf("Warning: failed to mark channel %s as unread (boundary %s): %v", chIDStr, boundaryTSStr, err)
					}
				} else {
					err = client.MarkThreadUnread(ctx, chIDStr, threadTSStr, boundaryTSStr)
					if err != nil {
						log.Printf("Warning: failed to mark thread %s/%s as unread (boundary %s): %v", chIDStr, threadTSStr, boundaryTSStr, err)
					}
					// No SQLite write here for thread-level — the
					// thread_subscriptions row's last_read is the
					// source of truth and gets updated when Slack
					// echoes back a thread_marked event. The UI
					// updates immediately via applyThreadMarkUnread; on
					// next refresh cache.ListSubscribedThreads will
					// reconcile from the persisted subscription row.
				}
				return ui.MessageMarkedUnreadMsg{
					ChannelID:   chIDStr,
					ThreadTS:    threadTSStr,
					BoundaryTS:  boundaryTSStr,
					UnreadCount: unreadCount,
					Err:         err,
				}
			},
			Permalink: func(ctx context.Context, channelID ids.ChannelID, ts ids.MessageTS, threadTS ids.ThreadTS) (string, error) {
				wctx := router.Active()
				if wctx == nil {
					return "", nil
				}
				return wctx.Client.GetPermalink(ctx, string(channelID), string(ts), string(threadTS))
			},
		}))

		profileFetch := newProfileFetch(func(teamID string) (func(context.Context, string) (*slackclient.UserProfile, error), bool) {
			wctx := router.ByID(teamID)
			if wctx == nil || wctx.Client == nil {
				return nil, false
			}
			// The dialog's fetch bypasses the full-profile writers, so the
			// deactivated flag is recorded here. p is nil until the program
			// starts and the fetch only runs from the UI, hence the closure.
			return func(ctx context.Context, userID string) (*slackclient.UserProfile, error) {
				u, err := wctx.Client.GetUserProfileContext(ctx, userID)
				if err == nil {
					recordUserDeleted(db, func(msg tea.Msg) { p.Send(msg) }, userID, u.Deleted)
				}
				return u, err
			}, true
		})
		profiles := newProfileCache(5*time.Minute, time.Now, profileFetch)
		app.SetProfileService(core.NewProfileService(core.ProfileServiceFuncs{
			// Profile always fetches; Cached lets the dialog show the last
			// result instantly while that refresh runs.
			Profile: profiles.Fresh,
			Cached:  profiles.Cached,
		}))

		upload := func(channelID, threadTS, caption string, attachments []core.PendingAttachment) core.Cmd {
			return func() core.Msg {
				wctx := router.Active()
				if wctx == nil {
					return nil
				}
				client := wctx.Client
				ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
				defer cancel()

				// One files.completeUploadExternal for the whole batch, so
				// Slack posts one message carrying every attachment.
				files := make([]slackclient.FileUpload, 0, len(attachments))
				var opened []*os.File
				defer func() {
					for _, f := range opened {
						f.Close()
					}
				}()
				for _, att := range attachments {
					var reader io.Reader
					if att.Bytes != nil {
						reader = bytes.NewReader(att.Bytes)
					} else {
						f, err := os.Open(att.Path)
						if err != nil {
							return ui.UploadResultMsg{Err: fmt.Errorf("opening %s: %w", att.Filename, err)}
						}
						opened = append(opened, f)
						reader = f
					}
					files = append(files, slackclient.FileUpload{
						Filename: att.Filename,
						Reader:   reader,
						Size:     att.Size,
					})
				}
				err := client.UploadFiles(ctx, channelID, threadTS, caption, files, func(done, total int) {
					p.Send(ui.UploadProgressMsg{Done: done, Total: total})
				})
				if err != nil {
					return ui.UploadResultMsg{Err: err}
				}
				return ui.UploadResultMsg{Err: nil}
			}
		}
		app.SetFileService(core.NewFileService(upload, fileDownloader.Download))

		app.SetThreadService(core.NewThreadService(core.ThreadServiceFuncs{
			Fetch: func(channelID ids.ChannelID, threadTS ids.ThreadTS) core.Msg {
				chIDStr, threadTSStr := string(channelID), string(threadTS)
				wctx := router.Active()
				if wctx == nil {
					return nil
				}
				replies := fetchThreadReplies(wctx.Client, chIDStr, threadTSStr, db, wctx.UserNames, tsFormat, avatarCache, router)
				wctx.Subteams.RequestItems(replies)
				return ui.ThreadRepliesLoadedMsg{
					ThreadTS: threadTSStr,
					Replies:  replies,
				}
			},
			CacheRead: func(channelID ids.ChannelID, threadTS ids.ThreadTS) []messages.MessageItem {
				wctx := router.Active()
				if wctx == nil {
					return nil
				}
				items := loadCachedThreadReplies(db, wctx.Client.UserID(), string(channelID), string(threadTS), wctx.UserNames, tsFormat, router)
				wctx.Subteams.RequestItems(items)
				return items
			},
			Mark: func(channelID ids.ChannelID, threadTS ids.ThreadTS, ts ids.MessageTS) core.Cmd {
				chIDStr, threadTSStr, tsStr := string(channelID), string(threadTS), string(ts)
				wctx := router.Active()
				if wctx == nil {
					return nil
				}
				client := wctx.Client
				teamID := wctx.TeamID
				return func() core.Msg {
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer cancel()
					// markThreadRead persists the cursor only after
					// Slack accepts; see its doc comment.
					if err := markThreadRead(ctx, client, db, teamID, chIDStr, threadTSStr, tsStr); err != nil {
						log.Printf("Warning: MarkThread(%s, %s): %v", chIDStr, threadTSStr, err)
						return ui.ThreadMarkedLocalMsg{
							ChannelID: chIDStr, ThreadTS: threadTSStr, TS: tsStr, Err: err,
						}
					}
					return ui.ThreadMarkedLocalMsg{
						ChannelID: chIDStr, ThreadTS: threadTSStr, TS: tsStr,
					}
				}
			},
			SendReply: func(channelID ids.ChannelID, threadTS ids.ThreadTS, text string, broadcast bool) core.Msg {
				chIDStr, threadTSStr := string(channelID), string(threadTS)
				wctx := router.Active()
				if wctx == nil {
					return ui.ThreadReplySendFailedMsg{ChannelID: chIDStr, ThreadTS: threadTSStr, Reason: "no active workspace"}
				}
				client := wctx.Client
				userNames := wctx.UserNames
				ctx := context.Background()
				ts, sentMrkdwn, err := sendWithDraft(ctx, client, wctx.Drafts, chIDStr, threadTSStr, text, broadcast)
				if err != nil {
					log.Printf("Warning: failed to send thread reply: %v", err)
					return ui.ThreadReplySendFailedMsg{ChannelID: chIDStr, ThreadTS: threadTSStr, Reason: err.Error()}
				}
				userName := "you"
				if resolved, ok := userNames.Get(client.UserID()); ok {
					userName = resolved
				}
				// Broadcast replies surface in the parent channel feed as
				// thread_broadcast rows; flag the authoritative copy so the
				// reducer's channel-pane swap renders the same label the WS
				// echo would have carried.
				subtype := ""
				if broadcast {
					subtype = "thread_broadcast"
				}
				return ui.ThreadReplySentMsg{
					ChannelID: chIDStr,
					ThreadTS:  threadTSStr,
					Broadcast: broadcast,
					Message: messages.MessageItem{
						TS:        ts,
						UserID:    client.UserID(),
						UserName:  userName,
						Text:      sentMrkdwn,
						Timestamp: formatTimestamp(ts, tsFormat),
						ThreadTS:  threadTSStr,
						Subtype:   subtype,
					},
				}
			},
			ListFetch: func(teamID ids.TeamID) core.Msg {
				teamIDStr := string(teamID)
				wctx := router.Active()
				if wctx == nil {
					return nil
				}
				summaries, err := db.ListSubscribedThreads(teamIDStr, wctx.Client.UserID())
				if err != nil {
					log.Printf("Warning: ListSubscribedThreads(%s): %v", teamIDStr, err)
					return ui.ThreadsListLoadedMsg{
						TeamID:                 teamIDStr,
						Summaries:              nil,
						SubscriptionsAvailable: wctx.SubscriptionsAvailable,
					}
				}
				// With per-thread last_read in thread_subscriptions, the Unread
				// flag is now authoritative — the old ThreadsHasUnreads
				// suppression heuristic that protected against stale
				// channels.last_read_ts is no longer needed.
				return ui.ThreadsListLoadedMsg{
					TeamID:                 teamIDStr,
					Summaries:              summaries,
					SubscriptionsAvailable: wctx.SubscriptionsAvailable,
				}
			},
			// Workspace-ready (boot) is the primary trigger, with
			// Threads-view activation as the safety net; the gate
			// inside ensureThreadSubscriptions collapses both to one
			// throttled, staggered getView sweep per workspace.
			// Returns immediately; the list renders from cache and
			// refreshes via ThreadsListDirtyMsg when the fetch lands.
			//
			// ByID, not Active: boot fires this for every workspace
			// as it connects, including background ones the user may
			// never activate this session — on Enterprise Grid those
			// are exactly the workspaces whose threads would
			// otherwise stay stale.
			EnsureSubscriptions: func(teamID ids.TeamID) {
				wctx := router.ByID(string(teamID))
				if wctx == nil || wctx.Client == nil {
					return
				}
				ensureWorkspaceThreadSubs(ctx, wctx, db, p.Send, router)
			},
			ThreadLastRead: func(channelID ids.ChannelID, threadTS ids.ThreadTS) string {
				wctx := router.Active()
				if wctx == nil {
					return ""
				}
				lastRead, err := db.GetThreadLastRead(wctx.TeamID, string(channelID), string(threadTS))
				if err != nil {
					debuglog.Cache("ThreadLastRead: %s/%s: %v", channelID, threadTS, err)
					return ""
				}
				return lastRead
			},
		}))

		app.SetActivityService(core.NewActivityService(core.ActivityServiceFuncs{
			Fetch:   activityFetchFunc(router),
			Hydrate: activityHydrateFunc(router),
			SetRead: activitySetReadFunc(router),
		}))

		app.SetMarksPersistStore(ui.NewMarksPersistStore(ui.MarksPersistStoreFuncs{
			Upsert: func(teamID, letter string, m ui.Mark) error {
				return db.UpsertMark(teamID, letter, cache.Mark{
					ChannelID:   string(m.ChannelID),
					MessageTS:   string(m.MessageTS),
					ThreadTS:    string(m.ThreadTS),
					ChannelName: m.ChannelName,
					ChannelType: m.ChannelType,
					AuthorName:  m.AuthorName,
					Excerpt:     m.Excerpt,
				})
			},
			List: func(teamID string) ([]ui.Mark, error) {
				rows, err := db.ListMarks(teamID)
				if err != nil {
					return nil, err
				}
				out := make([]ui.Mark, 0, len(rows))
				for _, r := range rows {
					out = append(out, ui.Mark{
						Location: ui.Location{
							TeamID:    ids.TeamID(r.WorkspaceID),
							ChannelID: ids.ChannelID(r.ChannelID),
							MessageTS: ids.MessageTS(r.MessageTS),
							ThreadTS:  ids.ThreadTS(r.ThreadTS),
						},
						Letter:      r.Letter,
						ChannelName: r.ChannelName,
						ChannelType: r.ChannelType,
						AuthorName:  r.AuthorName,
						Excerpt:     r.Excerpt,
					})
				}
				return out, nil
			},
			Delete: func(teamID, letter string) error {
				return db.DeleteMark(teamID, letter)
			},
		}))
		// [marks] options: persist_all (default off) and
		// show_jump_overlay (default on, resolved from the *bool so an
		// explicit false is distinguishable from unset).
		app.SetMarksPersistAll(cfg.Marks.PersistAll)
		app.SetShowJumpOverlay(cfg.EffectiveShowJumpOverlay())

		app.SetReactionService(core.NewReactionService(
			func(channelID ids.ChannelID, messageTS ids.MessageTS, emojiName string) error {
				wctx := router.Active()
				if wctx == nil {
					return nil
				}
				return wctx.Client.AddReaction(ctx, string(channelID), string(messageTS), emojiName)
			},
			func(channelID ids.ChannelID, messageTS ids.MessageTS, emojiName string) error {
				wctx := router.Active()
				if wctx == nil {
					return nil
				}
				return wctx.Client.RemoveReaction(ctx, string(channelID), string(messageTS), emojiName)
			},
			// LoadFrecent: not workspace-specific, captures only db.
			func(limit int) []core.EmojiEntry {
				names, err := db.GetFrecentEmoji(limit)
				if err != nil {
					return nil
				}
				codeMap := emojiwidth.CodeMap()
				var entries []core.EmojiEntry
				for _, name := range names {
					unicode := codeMap[":"+name+":"]
					entries = append(entries, core.EmojiEntry{
						Name:    name,
						Unicode: unicode,
					})
				}
				return entries
			},
			// RecordFrecent: not workspace-specific, captures only db.
			func(emojiName string) {
				_ = db.RecordEmojiUse(emojiName)
			},
		))

		app.SetInteractionService(core.NewInteractionService(core.InteractionServiceFuncs{
			PressAttachmentAction: func(channelID ids.ChannelID, messageTS ids.MessageTS,
				attachmentID int, callbackID, serviceID string, action blocks.LegacyAction, ephemeral bool) error {
				wctx := router.Active()
				if wctx == nil {
					return errors.New("no active workspace")
				}
				ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
				defer cancel()
				return pressAttachmentAction(ctx, wctx.Client, channelID, messageTS, attachmentID, callbackID, serviceID, action, ephemeral)
			},
			PressBlockAction: func(teamID string, channelID ids.ChannelID, messageTS ids.MessageTS, serviceID, blockID string, action blocks.ActionElement) error {
				// The workspace the button was chosen in: the user may
				// have switched since.
				wctx := router.ByID(teamID)
				if wctx == nil || wctx.Client == nil {
					return fmt.Errorf("pressing %s: workspace %q is unavailable", action.Label, teamID)
				}
				ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
				defer cancel()
				// Org-served on a Grid member workspace, as for app Home.
				return pressBlockAction(ctx, orgOrOwnClient(router, wctx), channelID, messageTS, serviceID, blockID, action)
			},
		}))

		app.SetCommandService(core.NewCommandService(core.CommandServiceFuncs{
			Run: func(teamID string, channelID ids.ChannelID, threadTS ids.ThreadTS, command, args string) error {
				// The user may have switched workspaces since pressing Enter.
				wctx := router.ByID(teamID)
				if wctx == nil || wctx.Client == nil {
					return fmt.Errorf("running %s: workspace %q is unavailable", command, teamID)
				}
				ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
				defer cancel()
				return runCommand(ctx, wctx.Client, channelID, threadTS, command, args, wctx.AppCommands())
			},
			List: func() []core.SlashCommand {
				wctx := router.Active()
				if wctx == nil {
					return nil
				}
				return wctx.AppCommands()
			},
		}))

		app.SetAppHomeService(core.NewAppHomeService(core.AppHomeServiceFuncs{
			Fetch: func(teamID string, channelID ids.ChannelID) core.Msg {
				wctx := router.ByID(teamID)
				if wctx == nil || wctx.Client == nil {
					return ui.AppHomeLoadedMsg{
						TeamID: teamID, ChannelID: string(channelID),
						Err: fmt.Errorf("workspace %q is unavailable", teamID),
					}
				}
				ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
				defer cancel()
				// conversations.info is org-served on a Grid member
				// workspace, like blocks.actions below; both go
				// through the same-user org session when one exists.
				return fetchAppHome(ctx, orgOrOwnClient(router, wctx), teamID, string(channelID))
			},
			Press: func(teamID string, channelID ids.ChannelID, viewID, serviceID string, action core.AppHomeAction) error {
				wctx := router.ByID(teamID)
				if wctx == nil || wctx.Client == nil {
					return fmt.Errorf("app home: workspace %q is unavailable", teamID)
				}
				ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
				defer cancel()
				// blocks.actions is team_is_restricted on a Grid member
				// workspace's own session; the org-level one dispatches
				// the press.
				return pressAppHomeAction(ctx, orgOrOwnClient(router, wctx), viewID, serviceID, action)
			},
		}))

		app.SetAppViewService(core.NewAppViewService(core.AppViewServiceFuncs{
			Fetch: func(teamID, viewID string) core.Msg {
				wctx := router.ByID(teamID)
				if wctx == nil || wctx.Client == nil {
					return ui.AppViewLoadedMsg{
						TeamID: teamID, ViewID: viewID,
						Err: fmt.Errorf("workspace %q is unavailable", teamID),
					}
				}
				ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
				defer cancel()
				// views.get is org-served on a Grid member workspace,
				// like the Home tab's conversations.info fetch.
				return fetchAppView(ctx, orgOrOwnClient(router, wctx), teamID, viewID)
			},
			Press: func(teamID, viewID, serviceID string, action core.AppHomeAction) error {
				wctx := router.ByID(teamID)
				if wctx == nil || wctx.Client == nil {
					return fmt.Errorf("app view: workspace %q is unavailable", teamID)
				}
				ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
				defer cancel()
				return pressAppHomeAction(ctx, orgOrOwnClient(router, wctx), viewID, serviceID, action)
			},
		}))

		if cfg.EffectiveSyncDrafts() {
			app.SetDraftService(draftService(router))
		}

		sendTyping := func(channelID string) {
			wctx := router.Active()
			if wctx == nil {
				return
			}
			_ = wctx.Client.SendTyping(channelID)
		}
		app.SetPresenceService(core.NewPresenceService(setStatus, sendTyping, setCustomStatus, recentStatuses))

	}

	// Bind all callbacks once. They read router.Active() at invocation.
	wireCallbacks(router)

	// Wire workspace switcher
	app.SetWorkspaceService(core.NewWorkspaceService(func(teamID string) core.Msg {
		wctx := router.ByID(teamID)
		if wctx == nil {
			return nil
		}

		// Update active pointer; callbacks read router.Active() at
		// invocation time, so no closure rebinding is needed. Theme/
		// SidebarWidth below still go through workspacesStore, not the
		// outer cfg, for the same reason.
		router.Set(wctx)

		// Profiles are cached globally; classification is relative to the
		// workspace being displayed, not the profile's first cache owner.
		// Best-effort: nil on error (the picker shows no external flags).
		external, _ := db.ExternalUsers(wctx.TeamID)
		// Global, not per workspace: the cache's whole set plus this
		// workspace's IM peers Slack flagged.
		deactivated, deactivatedAsOf := deactivatedUsers(db)

		// Statuses and presence are re-read from the cache, which live
		// changes keep current, rather than the connect-time items. DND
		// is not cached; RefreshPeerDND below fetches it after the switch
		// applies, so the switch itself returns without waiting on the
		// network.
		statuses := cachedPeerStatuses(db, wctx.TeamID)
		wctx.PeerStatus.SeedHuddles(statuses)
		channels := withCachedPresence(db, withPeerStatuses(wctx.Channels, statuses))

		snap := workspacesStore.Snapshot()
		// switchNames goes to the UI, which owns (and writes) it from
		// then on; only switchSeq is kept for AfterSwitch.
		switchNames, switchSeq := wctx.UserNames.SnapshotForUI()
		switchChannels, switchChannelSeq := wctx.ChannelResolver.nameStore().SnapshotForUI()
		return ui.WorkspaceSwitchedMsg{
			TeamID:           wctx.TeamID,
			TeamName:         wctx.TeamName,
			Domain:           wctx.Client.TeamSubdomain(),
			PermalinkDomains: snap.PermalinkDomains(teamID),
			UserHandles:      userIDHandles(db),
			Theme:            snap.ResolveTheme(teamID),
			SidebarWidth:     snap.ResolveWidth(teamID),
			Channels:         channels,
			FinderItems:      wctx.FinderItems,
			// A private copy: the UI must never share a map with the
			// engine's goroutines (see userNameStore).
			UserNames:        switchNames,
			ChannelNames:     switchChannels,
			UserStatuses:     statuses,
			ExternalUsers:    external,
			DeactivatedUsers: deactivated,
			DeactivatedSeq:   deactivatedAsOf,
			UserID:           wctx.UserID,
			CustomEmoji:      wctx.CustomEmoji(),
			UserGroups:       wctx.UserGroups(),
			SelfUserGroups:   wctx.SelfUserGroups(),
			SectionsProvider: sectionsProviderAdapter{store: wctx.SectionStore},
			SectionDefaults:  wctx.SectionDefaults,
			ChannelSort:      wctx.ChannelSort,
			BoostUnreads:     wctx.BoostUnreads,
			DefaultChannel:   snap.ResolveDefaultChannel(teamID),
			// Ordered by reduceWorkspaceSwitched to run after
			// ResetPresence and the activeTeamID update, so its
			// UserDNDChangeMsg result isn't wiped or dropped as stale.
			RefreshPeerDND: func() tea.Msg {
				ctx, cancel := context.WithTimeout(context.Background(), dndRefreshTimeout)
				defer cancel()
				wctx.PeerStatus.RefreshDND(ctx, workspacePresenceIDs(wctx))
				return nil
			},
			// Reports every name this workspace learned since
			// the switch snapshot was taken (including while it was inactive,
			// when its UserResolvedMsgs were dropped), then keeps
			// reporting. Run by the reducer after the switch applies.
			AfterSwitch: func() tea.Msg {
				wctx.UserNames.NotifyFrom(switchSeq, uiNameNotifier(wctx.TeamID, p.Send))
				wctx.ChannelResolver.nameStore().NotifyFrom(switchChannelSeq, uiChannelNameNotifier(wctx.TeamID, p.Send))
				return nil
			},
		}
	}))

	// Resolve general.default_workspace if set. We honor it only if
	// the matching token is actually configured; otherwise fall back
	// to "first workspace to connect wins" with a warning.
	defaultTeamID, err := cfg.TeamIDForDefaultWorkspace()
	if err != nil {
		log.Printf("Warning: %v; ignoring default_workspace setting", err)
		defaultTeamID = ""
	}
	if defaultTeamID != "" {
		found := false
		for _, t := range tokens {
			if t.TeamID == defaultTeamID {
				found = true
				break
			}
		}
		if !found {
			log.Printf("Warning: default_workspace resolves to team %q but no token is configured for it; ignoring", defaultTeamID)
			defaultTeamID = ""
		}
	}

	// firstReady gates the "first workspace to connect wins" logic when
	// no default_workspace is configured. sync.Once ensures exactly one
	// connect goroutine claims the initial active slot, eliminating the
	// race where two simultaneous WorkspaceReadyMsgs both observed no
	// active workspace yet and both set InitialActive=true.
	var firstReady sync.Once

	// One event dedupe per Enterprise Grid, shared by every session of
	// that grid: the grid delivers each event to every connected
	// session, so without this a user with the org workspace plus
	// member workspaces processes each grid event once per socket.
	// Five seconds covers cross-socket delivery skew (observed in the
	// low milliseconds) while staying far under the reconnect backfill
	// window, where a redelivered frame is a duplicate by definition.
	gridGates := newGridEventGates(5 * time.Second)

	// Start the TUI immediately (shows loading overlay). All output —
	// every protocol — flows through the frame-correlated writer: it is
	// a serialized pass-through for non-sixel frames (no marker present)
	// and the sixel paint site for marked frames.
	p = tea.NewProgram(app, tea.WithOutput(terminalOutput))

	// `slk --open <permalink>` from another terminal lands here.
	if ctl, err := startControlSocket(controlSocketPath(), p.Send); err != nil {
		debuglog.General("control socket disabled: %v", err)
	} else if ctl != nil {
		defer ctl.Close()
	}

	// A palette generator may rewrite a custom theme file. Read the files
	// here, off the UI goroutine, and register them there: the theme
	// registry is UI state.
	startThemeReload(func() {
		p.Send(ui.CustomThemesReloadedMsg{Themes: styles.ParseCustomThemes(os.DirFS(themesDir))})
	})

	// A changed thread-unread answer re-runs the rail refresh, which
	// then reads the new answer from the cache.
	railThreads.SetNotify(func(teamID string) {
		p.Send(ui.ReadStateChangedMsg{WorkspaceID: teamID})
	})

	// Now that `p` exists, re-install the ImageContext with a real
	// SendMsg callback so the prefetcher can dispatch ImageReadyMsg
	// back into the program loop. This must happen before any
	// rendering kicks off prefetches whose completions would otherwise
	// be dropped on the floor.
	app.SetImageContext(buildImgCtx(p.Send))
	// Refresh the emoji PlaceContext with the real SendMsg so cold-
	// path emoji fetches dispatch EmojiImageReadyMsg into the loop
	// and surfaces re-render with the now-warm placement.
	app.SetEmojiContext(messages.EmojiContext{
		PlaceCtx: buildPlaceCtx(p.Send),
		Cells:    cfg.Appearance.EmojiCells,
		Customs:  nil, // CustomEmojisLoadedMsg fills this in
	})

	// Wire avatar-ready callback so the lazy AvatarFunc path's
	// background fetches invalidate the messages/thread caches and
	// re-render with the now-cached avatar. The callback fires from
	// the avatar.Cache worker goroutine; p.Send is safe to call
	// concurrently. Workspace-coarse: a single AvatarReadyMsg per
	// user (the inflight dedup in avatar.Cache ensures this).
	avatarCache.SetOnReady(func(userID string) {
		p.Send(messages.AvatarReadyMsg{UserID: userID})
	})

	// On a sixel terminal, keep the cached cell size in pixels honest:
	// the one-shot startup read races terminals that resolve their font
	// scale after spawning the client (foot on a fractional-scaled
	// output reports a 2x cell size for its first tens of milliseconds),
	// and sixel encodes every image against it. Re-measure on the
	// settle's SIGWINCH and re-point the encoders when it differs. The
	// watcher must start after `p` exists; p.Send is goroutine-safe.
	if proto == imgpkg.ProtoSixel {
		go watchCellPixels(p.Send, avatarCache)
	}

	// Launch workspace connections in background goroutines
	// Results are sent to the TUI via p.Send()
	for _, ot := range orderedTokens {
		go func(tok slackclient.Token) {
			// cfg as this goroutine currently receives it: a value
			// copy from workspacesStore, taken once at connect time.
			cfgSnap := workspacesStore.Snapshot()
			wctx, err := connectWorkspace(ctx, tok, db, cfgSnap, avatarCache, p, configPath)
			if err != nil {
				// Log it. WorkspaceFailedMsg carries only the team
				// name, so without this the reason never reaches the
				// user OR the debug log, and a workspace that fails to
				// connect is indistinguishable from one that connected
				// and found nothing: empty sidebar, no threads, and
				// "no active workspace" from every service closure.
				//
				// That cost a full round trip with a Grid user in #5,
				// whose users.conversations call was being rejected
				// with enterprise_is_restricted while slk reported
				// nothing at all.
				log.Printf("workspace %s failed to connect: %v", tok.TeamName, err)
				debuglog.General("workspace %s failed to connect: %v", tok.TeamName, err)
				p.Send(ui.WorkspaceFailedMsg{TeamName: tok.TeamName})
				return
			}

			router.Add(wctx)
			wsMgr.AddWorkspace(wctx.TeamID, wctx.TeamName, "")

			// Decide whether this workspace becomes the active one.
			// If default_workspace resolved to a team ID, only that
			// workspace claims active. Otherwise the first to connect
			// claims it.
			isInitial := false
			if defaultTeamID != "" {
				if wctx.TeamID == defaultTeamID {
					isInitial = true
					router.Set(wctx)
				}
				// else: not the configured default; never claim.
			} else {
				firstReady.Do(func() {
					isInitial = true
					router.Set(wctx)
				})
			}

			// Build channel lookup maps for notifications
			channelNames := make(map[string]string, len(wctx.Channels))
			channelTypes := make(map[string]string, len(wctx.Channels))
			for _, ch := range wctx.Channels {
				channelNames[ch.ID] = ch.Name
				channelTypes[ch.ID] = ch.Type
			}

			// Start WebSocket for this workspace. On a grid, gate the
			// socket's frames through the shared dedupe (installed
			// after the handler is built, just above the connection
			// manager, so a dropped message frame can still run that
			// handler's message-driven conversation discovery).
			teamID := wctx.TeamID
			gridEnt := wctx.Client.EnterpriseID()
			handler := &rtmEventHandler{
				program:     p,
				userNames:   wctx.UserNames,
				tsFormat:    tsFormat,
				db:          db,
				workspaceID: teamID,
				emojiLister: wctx.Client,
				isActive:    func() bool { a := router.Active(); return a != nil && a.TeamID == teamID },
				// Every session of this handler's grid, read at event
				// time so late-connecting siblings are included:
				// OnMessage uses it to tell whether it is on a grid
				// with another session (its rail refresh is a single
				// message, not a per-sibling fan-out).
				gridSiblings: func() []string {
					ent := wctx.Client.EnterpriseID()
					if ent == "" {
						return nil
					}
					var ids []string
					for _, w := range router.All() {
						if w.Client != nil && w.Client.EnterpriseID() == ent {
							ids = append(ids, w.TeamID)
						}
					}
					return ids
				},
				notifier:        notifier,
				notifyCfg:       cfgSnap.Notifications,
				currentUserID:   wctx.UserID,
				channelNames:    channelNames,
				channelTypes:    channelTypes,
				workspaceName:   wctx.TeamName,
				activeChannelID: func() string { return app.ActiveChannelID() },
				suppressed: func(channelID, authorID string) bool {
					return suppressor.Hides(teamID, channelID, authorID)
				},
				cfg:          cfgSnap,
				wsCtx:        wctx,
				backfillGate: dedupeGate{window: 30 * time.Second},
				// The reconnect refresh, deliberately NOT the
				// ChannelService.Fetch closure: that one also marks the
				// channel read, which is right when the user just
				// clicked into it and wrong here, where slk is catching
				// up on messages that arrived while it was offline and
				// the user may not have looked at the terminal for
				// hours.
				refreshChannel: func(ctx context.Context, channelID string) {
					msgItems := fetchChannelMessages(wctx.Client, channelID, db, wctx.UserNames, tsFormat, avatarCache, router)
					state, _ := db.GetChannelReadState(channelID)
					p.Send(ui.MessagesLoadedMsg{
						ChannelID:  channelID,
						Messages:   msgItems,
						LastReadTS: state.LastReadTS,
					})
				},
				// Reconnect/wake kick for the throttled thread-
				// subscription sync; the gate inside decides whether a
				// getView sweep actually runs.
				ensureThreadSubs: func() {
					ensureWorkspaceThreadSubs(context.Background(), wctx, db, p.Send, router)
				},
				resolveConversation: conversationResolverFor(router, wctx),
				starWake:            make(chan struct{}, 1),
			}
			wctx.RTMHandler = handler
			// The resolver's wake joins the handler's shared channel,
			// so PendingEvents hands the dispatcher one channel that
			// both wake sources signal.
			if wctx.UserResolver != nil {
				wctx.UserResolver.resolvedWake = handler.starWake
			}
			// The grid gate, installed here so it can reach the
			// handler: sibling sessions of the same grid receive the
			// same events, the active workspace is the only handler
			// that renders them (gridFrameGate keeps its delivery
			// ungated), and a message frame dropped on THIS session
			// still runs its conversation discovery through the
			// handler's serialized owner.
			if gridEnt != "" {
				isActive := func() bool { a := router.Active(); return a != nil && a.TeamID == teamID }
				wctx.Client.SetWSEventGate(gridFrameGate(gridGates.forGrid(gridEnt, wctx.Client.UserID()), isActive, handler.discoverAndPublish))
			}
			wctx.ConnMgr = slackclient.NewConnectionManager(wctx.Client, handler)

			// Use the same workspace-relative cache projection as switching,
			// including profiles first cached by a different workspace.
			// Best-effort: nil on error, until live resolution fills the flags.
			external, _ := db.ExternalUsers(wctx.TeamID)
			// Bootstrap revalidation has already refreshed the cache's
			// deactivated flags by now.
			deactivated, deactivatedAsOf := deactivatedUsers(db)

			readyStatuses := cachedPeerStatuses(db, wctx.TeamID)
			wctx.PeerStatus.SeedHuddles(readyStatuses)
			// readyNames goes to the UI, which owns (and writes) it from
			// then on; only readySeq is kept for NotifyFrom below.
			readyNames, readySeq := wctx.UserNames.SnapshotForUI()
			readyChannels, readyChannelSeq := wctx.ChannelResolver.nameStore().SnapshotForUI()
			p.Send(ui.WorkspaceReadyMsg{
				TeamID:           wctx.TeamID,
				TeamName:         wctx.TeamName,
				Domain:           wctx.Client.TeamSubdomain(),
				PermalinkDomains: cfgSnap.PermalinkDomains(wctx.TeamID),
				UserHandles:      userIDHandles(db),
				Theme:            cfgSnap.ResolveTheme(wctx.TeamID),
				SidebarWidth:     cfgSnap.ResolveWidth(wctx.TeamID),
				// Detach both UI snapshots before the event owner starts.
				Channels:    slices.Clone(wctx.Channels),
				FinderItems: slices.Clone(wctx.FinderItems),
				// A private copy: the UI must never share a map with
				// the engine's goroutines (see userNameStore).
				UserNames:        readyNames,
				ChannelNames:     readyChannels,
				UserStatuses:     readyStatuses,
				ExternalUsers:    external,
				DeactivatedUsers: deactivated,
				DeactivatedSeq:   deactivatedAsOf,
				UserID:           wctx.UserID,
				CustomEmoji:      wctx.CustomEmoji(), // cached set plus bootstrap subset; replaced below unless fresh
				UserGroups:       wctx.UserGroups(),  // empty at this point; filled by the goroutine below
				SelfUserGroups:   wctx.SelfUserGroups(),
				SectionsProvider: sectionsProviderAdapter{store: wctx.SectionStore},
				SectionDefaults:  wctx.SectionDefaults,
				ChannelSort:      wctx.ChannelSort,
				BoostUnreads:     wctx.BoostUnreads,
				InitialActive:    isInitial,
				LastChannelID:    mostRecentlyVisitedChannelAmong(wctx.LastVisitedByChannel, channelIDSet(wctx.Channels)),
				DefaultChannel:   cfgSnap.ResolveDefaultChannel(wctx.TeamID),
			})
			// From here on every name the store learns reaches the UI.
			// p.Send above has returned, so the Update loop has taken
			// the Ready message; anything the notifier sends is
			// processed after it.
			wctx.UserNames.NotifyFrom(readySeq, uiNameNotifier(wctx.TeamID, p.Send))
			wctx.ChannelResolver.nameStore().NotifyFrom(readyChannelSeq, uiChannelNameNotifier(wctx.TeamID, p.Send))

			// A workspace that just connected may be the org-level
			// session its grid's member workspaces need: a member whose
			// subscription sync ran before any org session existed
			// failed with errNoOrgSessionYet (its own token is
			// team_is_restricted) and unburned its gate, so re-ensure
			// the members now. The gate alone decides whether a sync
			// runs - SubscriptionsAvailable is a plain bool the sync's
			// callback writes on another goroutine, and reading it here
			// would race; the gate's window already encodes "a retry is
			// wanted" (a real failure keeps the burn, a no-org-yet
			// failure unburned, a success burns until the interval
			// lapses).
			if wctx.Client != nil && wctx.Client.EnterpriseID() != "" {
				for _, sibling := range router.All() {
					if sibling == wctx || sibling.Client == nil || !sibling.Client.IsGridMember() {
						continue
					}
					if sibling.Client.EnterpriseID() != wctx.Client.EnterpriseID() {
						continue
					}
					ensureWorkspaceThreadSubs(context.Background(), sibling, db, p.Send, router)
				}
			}

			// Live repairs may mutate workspace slices. Start their owner only
			// after cloning and handing off the startup snapshots above.
			go wctx.ConnMgr.Run(ctx)

			// Fetch the workspace's custom emoji in the background: now,
			// or when the persisted set goes stale, then once per TTL.
			// When done, a follow-up message makes rendering and the
			// emoji picker pick up the full set. See fetchWorkspaceEmoji
			// for why the bootstrap subset alone must not be treated as
			// an answer.
			go refreshWorkspaceEmoji(ctx, wctx, wctx.Client, db, p, wctx.TeamID, wctx.customEmojiFreshFor)

			// Slash-command completion. One fetch per connect, not
			// stored: the picker reads the pointer when it opens.
			// A failure leaves the list empty and commands still run.
			if wctx.Client != nil {
				go fetchAppCommands(ctx, wctx, wctx.Client)
			}

			// Fetch workspace usergroups in the background. When done,
			// send a follow-up so render caches and compose pickers can
			// refresh for the active workspace. Best-effort: failure leaves
			// bare subteam mentions rendered as "@group".
			go func(teamID string) {
				// Then the groups usergroups.list leaves out (a Grid
				// member workspace's, on an org-level session) that the
				// cached messages mention, via subteams.info.
				defer func() {
					texts, err := db.SubteamMentionTexts(teamID)
					if err != nil {
						log.Printf("scanning cached subteam mentions for %s: %v", wctx.TeamName, err)
						return
					}
					var ids []string
					for _, t := range texts {
						ids = append(ids, subteamIDsInText(t)...)
					}
					wctx.Subteams.Request(ids)
				}()
				groups, err := wctx.Client.GetUserGroups(ctx)
				if err != nil {
					log.Printf("usergroups fetch for %s failed: %v (subteam mentions will render as @group)", wctx.TeamName, err)
					return
				}
				wctx.MergeUserGroups(usergroupHandles(groups))
				wctx.SetSelfUserGroups(selfUserGroups(groups, wctx.UserID))
				wctx.PublishUserGroups(p.Send)
			}(wctx.TeamID)

			// Resolve unknown DM user names in background
			if len(wctx.UnresolvedDMs) > 0 {
				go resolveDMNames(wctx, db, avatarCache, func(msg tea.Msg) {
					if p != nil {
						p.Send(msg)
					}
				})
			}
		}(ot.Token)
	}

	// Wake-from-sleep detector. The WS read deadline is 60 s; sleeps
	// shorter than that don't tear down the TCP connection, so
	// OnConnect never fires and the read-state catch-up in
	// runChannelPhase doesn't run. The clock-jump heuristic catches
	// these short sleeps and forces a backfill per workspace.
	wakeCtx, wakeCancel := context.WithCancel(context.Background())
	defer wakeCancel()
	go wake.New(10*time.Second, 5*time.Second, func(elapsed time.Duration) {
		debuglog.Backfill("wake detected: elapsed=%v — triggering catch-up across all workspaces", elapsed)
		for _, wctx := range router.All() {
			if wctx == nil || wctx.RTMHandler == nil {
				continue
			}
			wctx.RTMHandler.syncOnReconnect("wake")
		}
	}).Run(wakeCtx)

	_, err = p.Run()
	shutdown(app, router)

	return err
}
