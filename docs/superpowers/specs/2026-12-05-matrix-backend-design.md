# A Matrix engine behind slk's ports (#586)

## Problem

mtx (github.com/schwagner/mtx) is a fork of slk that swapped the Slack
engine for a Matrix one. It worked because `internal/core`'s ports and
`internal/ui/boundary_test.go` keep the TUI free of engine code. Keeping it
a fork means re-merging slk's TUI by hand, and the engine boundary has no
second user to keep it honest. In #586 we agreed to fold the engine into
slk as a second backend: Andrew Wagner owns the Matrix side, Grant owns the
shared TUI and the Slack side.

## Scope of this change

- `internal/matrix`: the engine, as in mtx (gomuks' hicli on mautrix-go:
  sync, E2EE, key backup, spaces, threads, reactions, media, delivery
  ticks for bridges, mutes, OAuth device-code login).
- `cmd/slk/matrix*.go`: `slk --matrix` (run) and `slk --matrix-logout`.
  The terminal prompts (login, device verification, first-time
  cross-signing) run before the TUI starts.
- The shared TUI changes the engine needs, all inert for Slack:
  `core.Delivery` with its render and reducer, `image.Fetcher.SetDownloader`,
  `WorkspacesChangedMsg`, and typed user IDs in the Ctrl+N picker behind
  `App.SetTypedUserIDs`.
- `detectTerminalImages` (`cmd/slk/terminal_images.go`), moved out of
  `run()` unchanged so the Matrix startup shares slk's probe sequence
  instead of carrying a copy.

Not in scope: vi normal mode in the composer (#588, separate), and running
Slack workspaces and a Matrix account in one process (below).

## Decisions

**One engine per process.** `slk --matrix` builds the same `ui.App` and
wires the Matrix backend. Slack startup is untouched. Putting both engines
in one rail needs a router that dispatches each port call by workspace;
that is the natural next step, but it touches the Slack wiring, so it gets
its own issue.

**Build tags, no cgo.** mautrix's Olm defaults to cgo libolm; `goolm`
selects its pure-Go Olm. hicli will not compile without `sqlite_fts5` (or
`fts5` / `libsqlite3`). So `internal/matrix` and `cmd/slk/matrix*.go` are
`//go:build goolm && sqlite_fts5`, and `cmd/slk/matrix_off.go` makes
`--matrix` an error in an untagged build. That keeps `go install
github.com/gammons/slk/cmd/slk@latest` working as a Slack-only slk. The
Makefile, goreleaser, the flake and `.golangci.yml` set both tags. CI tests
both builds.

**modernc SQLite, not mattn.** gomuks opens its database through
litestream's `sqlite3-fk-wal`, which is mattn/go-sqlite3 and needs cgo.
slk's Linux and Windows releases are `CGO_ENABLED=0`, and slk already links
modernc.org/sqlite for its cache. dbutil takes the dialect from the driver
name's `sqlite` prefix, so the engine opens modernc's `sqlite` driver and
sets the pragmas `sqlite3-fk-wal` would (foreign keys, WAL, synchronous
NORMAL, busy_timeout 5000), plus `_txlock=immediate`. modernc includes
FTS5. `TestOpenDB_Pragmas` pins this. One gap: hicli's
`isDatabaseBusyError` recognizes only mattn's error type, so a busy error
is not retried there. `_txlock=immediate` plus busy_timeout is what
prevents those errors in the first place (`TestOpenDB_ConcurrentWritersWait`).
On cgo builds (macOS releases) litestream still links mattn. It is unused,
and the cost is binary size.

**Paths.** The account, keys and messages live in
`~/.local/share/slk/matrix/`, and the log and decrypted image cache in
`~/.cache/slk/matrix/`. Matrix shares `config.toml` and themes with Slack.
An mtx database (mattn-written) opens unchanged: the SQLite file format is
the same.

**Image loading.** `[general] image_loading` applies to Matrix too.
Matrix media is fetched through the user's own homeserver
(`Backend.FetchImage`), never from a host the sender chose, so
`image.LoadPolicy.TrustScheme("matrix-event", "your homeserver")` gives its references a
trusted host's rules: they load in `trusted` mode, ask in `confirm` mode,
and never load when `off`.

**Boundary.** `boundary_test.go` now also bans `internal/matrix`, hicli,
mautrix and mattn from `internal/ui`.

## Follow-ups

- Slack and Matrix in one rail (a per-workspace port router).
- Sixel avatars for Matrix (`core.SixelAvatarService` is Slack-only today).
- Saving a theme per Matrix space (today a switch lasts the session).
- `slk --matrix` login through SSO without device code (mtx never had it).
