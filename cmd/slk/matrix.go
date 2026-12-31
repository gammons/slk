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

// openMatrixBackend opens the engine on the local account, logging to
// matrix.log in the cache directory (SLK_DEBUG raises the level).
func openMatrixBackend() (*matrix.Backend, error) {
	dataDir := matrixDataDir()
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("creating data dir: %w", err)
	}
	cacheDir := matrixCacheDir()
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		return nil, fmt.Errorf("creating cache dir: %w", err)
	}
	logFile, err := os.OpenFile(filepath.Join(cacheDir, "matrix.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("opening log: %w", err)
	}
	level := zerolog.InfoLevel
	if os.Getenv("SLK_DEBUG") != "" {
		level = zerolog.DebugLevel
	}
	logger := zerolog.New(logFile).Level(level).With().Timestamp().Logger()
	// The standard logger (used by the shared TUI packages) must never
	// write to the terminal under the TUI.
	log.SetOutput(logFile)

	key, err := matrixPickleKey(dataDir)
	if err != nil {
		return nil, fmt.Errorf("loading pickle key: %w", err)
	}
	return matrix.Open(filepath.Join(dataDir, matrixDBFiles[0]), key, logger)
}

// matrixImportKeys imports Megolm room keys from a Matrix key export file
// (the format Element uses for "Export E2E room keys") into the local
// Matrix crypto store (slk --matrix-import-keys).
func matrixImportKeys(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("reading key export: %w", err)
	}
	p := newMatrixPrompter()
	fmt.Println()
	fmt.Println(p.st.subtitle.Render("Import Matrix room keys from an Element key export."))
	fmt.Println(p.st.dim.Render("The keys are added to this device's local encrypted store."))
	fmt.Println()
	pass, err := p.secretExact("Key export passphrase")
	if err != nil {
		return err
	}

	b, err := openMatrixBackend()
	if err != nil {
		return err
	}
	defer b.Stop()
	ctx := context.Background()
	userID, err := b.Load(ctx)
	if err != nil {
		return err
	}
	if userID == "" {
		err := fmt.Errorf("not logged in to Matrix (run: slk --matrix)")
		p.errorLine(err.Error())
		return err
	}
	imported, total, err := b.ImportKeys(ctx, pass, data)
	if err != nil {
		p.errorLine("Importing keys: " + err.Error())
		return fmt.Errorf("importing keys: %w", err)
	}
	fmt.Println(p.st.success.Render(fmt.Sprintf("  Imported %d of %d room keys from %s.", imported, total, filepath.Base(path))))
	fmt.Println(p.st.dim.Render("  Restart slk --matrix to use the imported keys."))
	return nil
}

// matrixLogout ends the Matrix session on the server, then deletes the
// local account and decrypted images (slk --matrix-logout).
func matrixLogout() error {
	b, err := openMatrixBackend()
	if err != nil {
		return err
	}
	ctx := context.Background()
	userID, err := b.Load(ctx)
	if err != nil {
		return err
	}
	dataDir := matrixDataDir()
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
	for _, name := range append(append([]string{}, matrixDBFiles...), "pickle.key", "marks.db", "marks.db-wal", "marks.db-shm") {
		_ = os.Remove(filepath.Join(dataDir, name))
	}
	_ = os.RemoveAll(matrixImageCacheDir())
	fmt.Println("Logged out of Matrix and removed local data.")
	return nil
}

// runMatrix runs the TUI on a Matrix account (slk --matrix): the same
// App as Slack, with internal/matrix behind the core service ports.
func runMatrix() error {
	configPath := filepath.Join(xdgConfig(), "config.toml")
	cfg, err := config.Load(configPath)
	if err != nil {
		return fmt.Errorf("loading config: %w", err)
	}

	b, err := openMatrixBackend()
	if err != nil {
		return err
	}
	defer b.Stop()
	b.TimestampFormat = cfg.Appearance.TimestampFormat
	b.DownloadDir = cfg.General.DownloadDir
	b.RecentEmojiPath = filepath.Join(matrixDataDir(), "recent-emoji.json")
	if cfg.Notifications.Enabled {
		b.Notifier = notify.New(true, cfg.Notifications.NotifyCommand)
		b.NotifyActiveRoom = cfg.Notifications.OnActiveChannel
	}

	// Login and verification prompt on the plain terminal, so they run
	// before anything that queries the terminal: those queries read
	// replies from stdin and would swallow typed input.
	ctx := context.Background()
	userID, err := b.Load(ctx)
	if err != nil {
		return fmt.Errorf("loading account: %w", err)
	}
	p := newMatrixPrompter()
	if userID == "" {
		printMatrixOnboardingHeader(p.st, "Sign in with your Matrix account. slk verifies this device to read encrypted rooms.")
	} else if !b.Verification().IsVerified {
		printMatrixOnboardingHeader(p.st, "Verify this device to read encrypted rooms.")
	}
	password := ""
	if userID == "" {
		if password, err = matrixLogin(ctx, b, p); err != nil {
			return err
		}
	}
	if err := matrixVerify(ctx, b, p, password); err != nil {
		return err
	}
	// After login/verify so a first-login session has credentials.
	if cfg.Notifications.Enabled {
		b.EnableNotifications(ctx)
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
	marksDB, err := cache.New(filepath.Join(dataDir, "marks.db"))
	if err != nil {
		return fmt.Errorf("opening marks cache: %w", err)
	}
	defer marksDB.Close()

	app := ui.NewApp()
	applyUISettings(app, uiSettingsFromConfig(cfg))
	// A DM can start with any typed @user:server, known or not.
	app.SetTypedUserIDs(true)
	images := setupMatrixImages(cfg, app, b)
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
	avatars := setupMatrixAvatars(app, b, images.fetcher, images.proto)
	installServices(app, b.Services())

	me := b.UserID()
	app.SetCurrentUserID(string(me))
	_, server, _ := me.Parse()
	app.SetLoadingWorkspaces([]string{server})
	app.SetWorkspaces([]workspace.WorkspaceItem{{
		ID:       string(me),
		Name:     server,
		Initials: workspace.WorkspaceInitials(server),
	}})

	prog := tea.NewProgram(app, tea.WithOutput(images.output))
	startSpellcheck(cfg.Compose, filepath.Join(xdgConfig(), "dictionary.txt"), spell.Load, prog.Send)
	b.SetSender(prog.Send)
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
	go func() {
		// Restarts show the rooms already in the database right away.
		// After a fresh login there are none until the initial sync,
		// which can take a while on big accounts.
		if !b.HasRooms(ctx) {
			waitCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
			_ = b.WaitSynced(waitCtx)
			cancel()
		}
		ready, err := b.Workspace(ctx)
		if err != nil {
			log.Printf("building workspace: %v", err)
			prog.Send(ui.WorkspaceFailedMsg{TeamName: server})
			return
		}
		// The rail lists Home and the spaces, known now that the rooms
		// are loaded.
		prog.Send(ui.WorkspacesChangedMsg{Items: b.RailItems()})
		prog.Send(ready)
	}()
	_, err = prog.Run()
	return err
}
