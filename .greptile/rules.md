# Reuse existing systems

Before adding a new type, package, helper, or subsystem, the PR must reuse or extend the system this repo already has for that concern. Search `AGENTS.md` (Shared code) first. The most common defect here is the same logic implemented again because the author did not look.

A parallel implementation is a **high-severity** finding. Name the existing package and entry type or function the PR should have used.

## New packages and subsystems

A new package, directory, or substantial new subsystem gets extra scrutiny. Ask:

1. Does an existing system already cover this need?
2. Does the new code belong inside an existing package?
3. Does the PR description justify a new system?

An unjustified new subsystem lowers confidence. Example: slk already has a modal system. A second modal, dialog, overlay, or confirm-prompt implementation should not exist.

## Use these, don't rebuild them

### Modal / dialog / overlay

- Dialog chrome (box, title, filter, list window, marker, scrollbar): `internal/bubbles/chrome` (`chrome.Frame`, `chrome.Box`, `chrome.List`, `chrome.Popup`, `chrome.Dialog` / `Boxed` / `Clickable`). Styles from `messages.ChromeStyles()`.
- Confirm / yes-no / N-button prompt: `internal/bubbles/confirmprompt` (`confirmprompt.Model`). Open from the App with `(*App).openConfirmPrompt` / `openConfirmChoice`.
- Center a box on a dimmed backdrop: `internal/ui/overlay` (`overlay.DimmedOverlay`, `overlay.Centered`). Stack overlays in `(*App).applyOverlays`.
- Modal modes: `ui.Mode` + `Mode.IsModalOverlay()`. Close with `(*App).closeModal`. Clicks: `internal/ui/reducer_modal_click.go`.
- Existing dialog widgets live under `internal/ui/` (`channelfinder`, `help`, `themeswitcher`, `userprofile`, `appview`, …) or `internal/bubbles/` (`confirmprompt`, `linkpicker`, `channelpicker`, `commandpicker`). Do not add another dialog framework.

### Pickers and fuzzy finders

- Channel switcher: `internal/ui/channelfinder` (`channelfinder.Model`).
- Workspace switcher: `internal/ui/workspacefinder` (`workspacefinder.Model`).
- New message / DM finder: `internal/ui/newmessagepicker` (`newmessagepicker.Model`).
- Reaction picker: `internal/ui/reactionpicker` (`reactionpicker.Model`).
- Link / file picker (`o`, `d`): `internal/bubbles/linkpicker` (`linkpicker.Model`), opened with `(*App).openLinkPicker`.
- Composer `#` autocomplete: `internal/bubbles/channelpicker`.
- Composer `/` autocomplete: `internal/bubbles/commandpicker`.
- `@` mentions: `internal/ui/mentionpicker`. Emoji autocomplete: `internal/ui/emojipicker`.
- Emoji search / frecency: `emoji.Match` and `emoji.NewFrecency` in `internal/emoji`.
- Case- and accent-insensitive matching: `text.Fold` in `internal/text`.

### Text input and compose

- Composer: `internal/ui/compose` (`compose.Model`, `compose.New`). Drafts, mention translation, and popups live there.
- Vi editing of a text buffer: `internal/ui/vimedit` (`vimedit.Editor`).
- Spellcheck tokenizer: `internal/spell/words` (`words.Split`). Checker: `spell.Load` / `spell.Checker` in `internal/spell` (the TUI may import `words`, not `spell`).

### User ID ↔ display name

Everyone reads and chooses names through `internal/username`: `FromProfile` (display, then real, then handle), `FromCache` (stored display name, then handle), and `Lookup` / `DisplayName` / `Label` / `Resolver` for an ID-to-name map. Do not index a `userNames` map, rewrite the profile fallback, or add another ID → name lookup.

Existing state, not a second resolver: Slack stores names in `wctx.UserNames` (`userNameStore.Get` / `Set` / `MentionedNames` in `cmd/slk/usernames.go`). Local lookup with the SQLite fallback is `lookupUserCached` / `resolveUserCached`; a miss that must hit Slack is `resolveUser` or `userResolver.Request` (`cmd/slk/users.go`, `cmd/slk/user_resolver.go`). The cache row is `cache.DB.GetUser`. Those paths call `username.FromProfile` / `FromCache`.

The UI never holds the store. It gets a copy via `SnapshotForUI` and late names as `UserResolvedMsg`, kept on `App.userNames` (`(*App).SetUserNames`). UI ID → name is `(*App).userNameFor`, which calls `username.DisplayName`. Do not add another ID → name map or profile fetch.

Name → ID for a typed `@Name` is the composer's `reverseNames`, built in `compose.Model.SetUsers` and applied by `TranslateMentionsForSend`. The inverse, for editing a sent message, is `MentionsForEdit`. The `@` picker matches names and handles in `mentionpicker`; it does not own a second reverse map. `reverseNames` keeps one ID per display name (last `SetUsers` write wins). A shared-name fix belongs in that compose path, not in a new lookup.

Matrix has its own store, `Backend.names` / `Backend.displayName` (`internal/matrix/backend.go`), filled from member events. It publishes into the same UI `UserNames` map. Slack code must not grow a Matrix-style name cache, and Matrix must not call `userNameStore`.

Mention substitution still has separate regexes in `messages.RenderSlackMarkdown`, `messages.FlattenMrkdwn`, `slackfmt.StripMarkup`, and `messages.SlackMrkdwnToCommonMark`, because their surrounding output differs. The name lookup those paths share is `username.DisplayName` / `username.Resolver`. New plain-text mention rendering should call `FlattenMrkdwn` or `slackfmt.StripMarkup`, not a new regex plus map lookup.

### Keybindings, modes, commands

- Key registry and help labels: `ui.KeyMap` / `DefaultKeyMap` in `internal/ui/keys.go`. Help overlay: `internal/ui/help`.
- Per-mode keys: `modeHandlers` in `internal/ui/mode_handlers.go`, one `mode_*.go` file per mode. Do not add a second key-dispatch table.
- `App.Update` routes through the reducer chain (`dispatchReducers`, `internal/ui/reducers.go`). Add behavior in a `reducer_*.go` file.
- `:` commands: the `commands` map in `internal/ui/command.go`. Slash built-ins: `slashCommands` in `internal/ui/slash_command.go`. Status-bar `:` line: `(*App).setCmdline`.

### Config, theming, styles

- TOML load: `internal/config` (`config.Load`, `config.Default`, `config.Config`). Disk writes of `config.toml` go through `writeConfigAtomic` in `cmd/slk/save_theme.go`. UI persistence is `core.SettingsService` (`SaveTheme`, `SaveSidebarWidth`, `SaveThreadWidth`).
- Theme apply: `styles.Apply` / `styles.CurrentTheme` in `internal/ui/styles`. Custom theme files: `styles.ParseCustomThemes` / `RegisterCustomThemes`. Inside the App, change theme with `(*App).applyTheme`.
- Dialog chrome styles: `messages.ChromeStyles()`.

### Truncation, width, wrapping, lists

- Display width: `emoji.Width`. Plain-line width: `entrylist.DisplayWidth` (`messages.DisplayWidthOfPlain` delegates).
- Truncate to a cell budget: `ansi.Truncate` / `ansi.TruncateLeft` / `ansi.Cells` in `internal/bubbles/ansi`.
- Word wrap: `messages.WordWrap`.
- Scrollable message lists: `internal/bubbles/entrylist` (`entrylist.New`). Channel and thread panes own it; do not add a third pane list.
- Pane scrollbar: `internal/bubbles/scrollbar` (`scrollbar.Overlay`).
- Card lists (Threads, Drafts): `internal/ui/cardlist`. Centered item dialogs (`:drafts`, `:todos`): `internal/ui/itemlist`.

### Emoji and images

- Shortcodes, glyphs, width, matching, image placement: `internal/emoji` (`emoji.Sprint`, `emoji.Width`, `emoji.Match`, `emoji.PlaceShortcode`).
- Image fetch / cache / protocol: `internal/image` (`image.Fetcher`, `image.NewFetcher`). Avatars: `internal/avatar` (`avatar.Cache`, `avatar.NewCache`).
- In-memory LRU: `memcache.New` in `internal/memcache`.

### Engine ports, cache, logging, HTTP

- TUI I/O ports: `internal/core` (`core.Services` and the `*Service` interfaces in `ports.go`). `internal/ui` and `internal/bubbles` must not import Slack, Matrix, SQLite, `net/http`, or the filesystem. `internal/ui/boundary_test.go` enforces this.
- SQLite cache (not a source of truth): `internal/cache` (`cache.DB`, `cache.New`).
- Debug log: `internal/debuglog` (`debuglog.Init` and the category functions). Status-bar toasts: `toastWithClear` in `internal/ui/reducer_io.go`.
- Slack HTTP headers and transport: `internal/slackhttp` (`slackhttp.BrowserTransport`). Do not add a second Slack HTTP client.
- Slack Web API + WebSocket: `internal/slack` (`slackclient.Client`, `slackclient.NewClient`). Edge API: `internal/slack/edge` (`edge.New`).
- Matrix engine: `internal/matrix` (`matrix.Backend`, `matrix.Open`), build tags `goolm,sqlite_fts5`. Wired by `cmd/slk/matrix*.go`. One process, one engine. Both engines implement `core.Services` and are installed with `installServices` in `cmd/slk/engine_services.go`.
- Typed IDs at service seams: `internal/ids`.
- Desktop notifications: `internal/notify` (`notify.Notifier`, `notify.New`).
