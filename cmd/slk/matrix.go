//go:build goolm && sqlite_fts5

package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/rs/zerolog"
	"golang.design/x/clipboard"

	"github.com/gammons/slk/internal/cache"
	"github.com/gammons/slk/internal/config"
	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/editor"
	"github.com/gammons/slk/internal/export"
	"github.com/gammons/slk/internal/ids"
	imgpkg "github.com/gammons/slk/internal/image"
	"github.com/gammons/slk/internal/matrix"
	"github.com/gammons/slk/internal/notify"
	"github.com/gammons/slk/internal/spell"
	"github.com/gammons/slk/internal/ui"
	"github.com/gammons/slk/internal/ui/messages"
	"github.com/gammons/slk/internal/ui/styles"
	"github.com/gammons/slk/internal/ui/workspace"
)

// matrixDataDir holds the Matrix account: hicli's database (session,
// encryption keys, rooms, messages) and the key that encrypts the
// Olm/Megolm secrets in it.
func matrixDataDir() string { return filepath.Join(xdgData(), "matrix") }

// matrixCacheDir holds the engine's log and its image cache.
func matrixCacheDir() string { return filepath.Join(xdgCache(), "matrix") }

// matrixDBFiles are the database and its WAL companions, under
// matrixDataDir.
var matrixDBFiles = []string{"matrix.db", "matrix.db-wal", "matrix.db-shm"}

// matrixMarksFiles are the marks database and its WAL companions, under
// the Matrix root: one database for every account, keyed by workspace.
var matrixMarksFiles = []string{"marks.db", "marks.db-wal", "marks.db-shm"}

// matrixPickleKey returns the key that encrypts the Olm/Megolm secrets
// in the database, creating it on first run.
func matrixPickleKey(dataDir string) ([]byte, error) {
	path := filepath.Join(dataDir, "pickle.key")
	if key, err := os.ReadFile(path); err == nil && len(key) == 32 {
		return key, nil
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	return key, os.WriteFile(path, key, 0o600)
}

// openMatrixLog opens the engine's log, matrix.log in the cache
// directory (SLK_DEBUG raises the level), shared by every account.
func openMatrixLog() (zerolog.Logger, error) {
	cacheDir := matrixCacheDir()
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		return zerolog.Logger{}, fmt.Errorf("creating cache dir: %w", err)
	}
	logFile, err := os.OpenFile(filepath.Join(cacheDir, "matrix.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return zerolog.Logger{}, fmt.Errorf("opening log: %w", err)
	}
	level := zerolog.InfoLevel
	if os.Getenv("SLK_DEBUG") != "" {
		level = zerolog.DebugLevel
	}
	// The standard logger (used by the shared TUI packages) must never
	// write to the terminal under the TUI.
	log.SetOutput(logFile)
	return zerolog.New(logFile).Level(level).With().Timestamp().Logger(), nil
}

// openMatrixBackend opens the engine on the account in a.dir.
func openMatrixBackend(a matrixAccount, logger zerolog.Logger) (*matrix.Backend, error) {
	if err := os.MkdirAll(a.dir, 0o700); err != nil {
		return nil, fmt.Errorf("creating data dir: %w", err)
	}
	if a.name != "" {
		logger = logger.With().Str("account", a.name).Logger()
	}
	key, err := matrixPickleKey(a.dir)
	if err != nil {
		return nil, fmt.Errorf("loading pickle key: %w", err)
	}
	return matrix.Open(filepath.Join(a.dir, matrixDBFiles[0]), key, logger)
}

// loadMatrixAccounts reads the config's [matrix] accounts.
func loadMatrixAccounts() (config.Config, []matrixAccount, error) {
	cfg, err := config.Load(filepath.Join(xdgConfig(), "config.toml"))
	if err != nil {
		return cfg, nil, fmt.Errorf("loading config: %w", err)
	}
	accts, err := matrixAccounts(matrixDataDir(), cfg.Matrix.Accounts)
	return cfg, accts, err
}

// matrixLogout ends a Matrix session on the server, then deletes its
// local data and the decrypted images (slk --matrix-logout [account]).
func matrixLogout(args []string) error {
	_, accts, err := loadMatrixAccounts()
	if err != nil {
		return err
	}
	acct, err := pickMatrixAccount(accts, args)
	if err != nil {
		return err
	}
	logger, err := openMatrixLog()
	if err != nil {
		return err
	}
	b, err := openMatrixBackend(acct, logger)
	if err != nil {
		return err
	}
	ctx := context.Background()
	userID, err := b.Load(ctx)
	if err != nil {
		return err
	}
	dataDir := acct.dir
	if userID == "" {
		b.Stop()
		fmt.Printf("Not logged in to Matrix (no account in %s).\n", dataDir)
		return nil
	}
	// The local data is the only way to end the session from here, so
	// it stays until the server has ended it.
	if err := b.Logout(ctx); err != nil {
		b.Stop()
		hint := "remove the session in another client"
		if u := b.AccountManagementURL(ctx); u != "" {
			hint = "remove the session at " + u
		}
		return fmt.Errorf("server logout failed: %w\nLocal data kept in %s; run slk --matrix-logout again, or %s and delete that directory", err, dataDir, hint)
	}
	b.Stop()
	files := matrixAccountFiles
	if acct.name == "" {
		// The unnamed account's directory is the Matrix root, where the
		// marks database shared by every account lives; with no named
		// accounts it is this account's alone.
		files = append(slices.Clone(files), matrixMarksFiles...)
	}
	for _, name := range files {
		_ = os.Remove(filepath.Join(dataDir, name))
	}
	if acct.name != "" {
		_ = os.Remove(dataDir) // only if empty
	}
	_ = os.RemoveAll(matrixImageCacheDir())
	fmt.Printf("Logged out of %s (%s) and removed its local data.\n", userID, acct.label())
	return nil
}

// runMatrix runs the TUI on a Matrix account (slk --matrix): the same
// App as Slack, with internal/matrix behind the core service ports.
func runMatrix() error {
	cfg, accts, err := loadMatrixAccounts()
	if err != nil {
		return err
	}
	logger, err := openMatrixLog()
	if err != nil {
		return err
	}
	var notifier matrix.Notifier
	if cfg.Notifications.Enabled {
		notifier = notify.New(true, cfg.Notifications.NotifyCommand)
	}
	for i := range accts {
		b, err := openMatrixBackend(accts[i], logger)
		if err != nil {
			return fmt.Errorf("%s: %w", accts[i].label(), err)
		}
		defer b.Stop()
		b.TimestampFormat = cfg.Appearance.TimestampFormat
		b.DownloadDir = cfg.General.DownloadDir
		b.RecentEmojiPath = filepath.Join(accts[i].dir, "recent-emoji.json")
		b.Notifier = notifier
		b.NotifyActiveRoom = cfg.Notifications.OnActiveChannel
		accts[i].b = b
	}

	// Login and verification prompt on the plain terminal, so they run
	// before anything that queries the terminal: those queries read
	// replies from stdin and would swallow typed input.
	ctx := context.Background()
	p := newMatrixPrompter()
	for _, a := range accts {
		userID, err := a.b.Load(ctx)
		if err != nil {
			return fmt.Errorf("loading %s: %w", a.label(), err)
		}
		prompts := true
		if userID == "" {
			printMatrixOnboardingHeader(p.st, "Sign in with your Matrix account. slk verifies this device to read encrypted rooms.")
		} else if !a.b.Verification().IsVerified {
			printMatrixOnboardingHeader(p.st, "Verify this device to read encrypted rooms.")
		} else {
			prompts = false
		}
		// With several accounts, say which one the questions are about.
		if prompts && len(accts) > 1 {
			fmt.Printf("%s:\n", a.label())
		}
		password := ""
		if userID == "" {
			if password, err = matrixLogin(ctx, a.b, p); err != nil {
				return err
			}
		}
		if err := matrixVerify(ctx, a.b, p, password); err != nil {
			return err
		}
	}
	// Each account is an engine behind one set of service ports: the
	// first opens, the others wait in the background until the user
	// switches to one of their workspaces.
	engines := make([]*engine, len(accts))
	for i, a := range accts {
		engines[i] = &engine{services: a.b.Services(), owns: a.b.Owns, background: a.b.SetBackground}
	}
	router := newEngineRouter(engines...)
	// After login/verify so a first-login session has credentials.
	if cfg.Notifications.Enabled {
		for _, a := range accts {
			a.b.EnableNotifications(ctx)
		}
	}

	styles.LoadCustomThemes(os.DirFS(filepath.Join(xdgConfig(), "themes")))
	// Before the first Apply: every Apply reads it, theme switches too.
	styles.SetTransparentBackground(cfg.Appearance.TransparentBackground)
	styles.Apply(cfg.Appearance.Theme, cfg.Theme)
	imgpkg.SetEncodeBackground(styles.ThemeBackground())
	styles.ApplyCompact(cfg.Appearance.Compact)
	// The date-token clock follows timestamp_format, like message stamps.
	messages.SetDateTokenTimeLayout(cfg.Appearance.TimestampFormat)

	clipboardOK := true
	useWayland := false
	if IsWayland() {
		useWayland = HasWlPaste()
		clipboardOK = useWayland
	} else if err := clipboard.Init(); err != nil {
		log.Printf("clipboard init failed: %v", err)
		clipboardOK = false
	}

	dataDir := matrixDataDir()
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return fmt.Errorf("creating data dir: %w", err)
	}
	marksDB, err := cache.New(filepath.Join(dataDir, matrixMarksFiles[0]))
	if err != nil {
		return fmt.Errorf("opening marks cache: %w", err)
	}
	defer marksDB.Close()
	// A space's workspace ID used to be its bare room ID ("!…"). Those
	// marks are the first account's: it is the one that was there before
	// accounts had names.
	if err := marksDB.PrefixMarkWorkspaces("!", string(accts[0].b.UserID())+"/"); err != nil {
		log.Printf("matrix: %v", err)
	}

	app := ui.NewApp()
	applyUISettings(app, uiSettingsFromConfig(cfg))
	// A DM can start with any typed @user:server, known or not.
	app.SetTypedUserIDs(true)
	images := setupMatrixImages(cfg, app, matrixFetchImage(accts, router.activeIndex))
	app.SetClipboardAvailable(clipboardOK)
	app.SetClipboardWriter(newClipboardWriter(runtime.GOOS, os.Getenv, writeMacOSClipboard))
	desktop := core.DesktopServiceFuncs{
		Open:          launchOS,
		ReadClipboard: nativeClipboardRead,
		Stat:          os.Stat,
		SaveThread:    export.SaveThread,
	}
	if sr := notify.NewStatusReporter(cfg.Notifications.StatusCommand); sr != nil {
		desktop.ReportStatus = sr.Enqueue
	}
	if useWayland {
		desktop.ReadClipboard = WaylandClipboardReader()
	}
	app.SetDesktopService(core.NewDesktopService(desktop))
	app.SetEditorService(core.NewEditorService(editor.WriteDraft, editor.Edit, editor.TakeDraft))
	if ed, ok := ui.ResolveEditor(cfg.Compose.Editor); ok {
		app.SetComposeEditor(ed)
	}
	app.SetShowWorkspaceRail(cfg.Appearance.ShowWorkspaceRail)
	app.SetShowJumpOverlay(cfg.EffectiveShowJumpOverlay())
	app.SetMarksPersistStore(ui.NewMarksPersistStore(ui.MarksPersistStoreFuncs{
		Upsert: func(teamID, letter string, m ui.Mark) error {
			return marksDB.UpsertMark(teamID, letter, cache.Mark{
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
			rows, err := marksDB.ListMarks(teamID)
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
			return marksDB.DeleteMark(teamID, letter)
		},
	}))
	app.SetMarksPersistAll(cfg.Marks.PersistAll)
	// Themes are not saved per space yet: a switch lasts the session.
	app.SetSettingsService(core.NewSettingsService(func(string, string, core.ThemeScope) {}, func(string, int) {}, func(string, int) {}))
	avatars := setupMatrixAvatars(app, matrixAvatars{accts: accts, active: router.activeIndex}, images.fetcher, images.proto)
	installServices(app, router.Services())
	app.SetWorkspaceActivated(func(teamID string) { installServices(app, router.ServicesFor(teamID)) })

	// Until each account's rooms are loaded, the rail lists their homes.
	var homes []workspace.WorkspaceItem
	for _, a := range accts {
		me := a.b.UserID()
		_, server, _ := me.Parse()
		homes = append(homes, workspace.WorkspaceItem{
			ID:       string(me),
			Name:     server,
			Initials: workspace.WorkspaceInitials(server),
		})
	}
	// The startup overlay waits for the first account only: it is the
	// one that opens.
	app.SetCurrentUserID(string(accts[0].b.UserID()))
	app.SetLoadingWorkspaces([]string{homes[0].Name})
	app.SetWorkspaces(homes)

	prog := tea.NewProgram(app, tea.WithOutput(images.output))
	startSpellcheck(cfg.Compose, filepath.Join(xdgConfig(), "dictionary.txt"), spell.Load, prog.Send)
	parts := make([][]workspace.WorkspaceItem, len(accts))
	for i := range accts {
		parts[i] = homes[i : i+1]
	}
	rail := newRailMerger(parts...)
	for i, a := range accts {
		a.b.SetSender(rail.sender(i, prog.Send))
	}
	if avatars != nil {
		avatars.SetOnReady(func(userID string) { prog.Send(messages.AvatarReadyMsg{UserID: userID}) })
	}
	// Fetched images report back to the program, which exists only now.
	app.SetImageContext(images.context(prog.Send))
	// Keep sixel's cell size honest, as the Slack startup does: a font
	// change or a terminal settling its scale changes it after startup.
	if images.proto == imgpkg.ProtoSixel {
		go watchCellPixels(prog.Send, avatars)
	}
	for i, a := range accts {
		go startMatrixAccount(ctx, a, i == 0, router, engines[i], rail.sender(i, prog.Send))
	}
	_, err = prog.Run()
	return err
}

// startMatrixAccount loads an account's rooms and puts its workspaces on
// the rail; the first account (open) also opens its workspace, unless the
// user has switched to another by then.
func startMatrixAccount(ctx context.Context, a matrixAccount, open bool, router *engineRouter, e *engine, send func(tea.Msg)) {
	// Restarts show the rooms already in the database right away.
	// After a fresh login there are none until the initial sync,
	// which can take a while on big accounts.
	if !a.b.HasRooms(ctx) {
		waitCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		_ = a.b.WaitSynced(waitCtx)
		cancel()
	}
	ready, err := a.b.Workspace(ctx)
	if err != nil {
		log.Printf("building workspace for %s: %v", a.label(), err)
		_, server, _ := a.b.UserID().Parse()
		if open {
			send(ui.WorkspaceFailedMsg{TeamName: server})
		} else {
			send(ui.ToastMsg{Text: fmt.Sprintf("Could not load %s (%s); see matrix.log", a.label(), server)})
		}
		return
	}
	// The rail lists Home and the spaces, known now that the rooms
	// are loaded.
	send(ui.WorkspacesChangedMsg{Items: a.b.RailItems()})
	if open {
		router.finishStartup(e, &ready, send)
	} else {
		router.finishStartup(e, nil, send)
	}
}
