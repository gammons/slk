# Keep `version_ts` out of `config.toml`

Status: approved 2026-12-29

## Intent

`config.toml` should change only when the user changes a setting, so it
stays clean in a dotfiles repo. Today every workspace connect asks Slack for
its current build timestamp (`client.shouldReload`) and writes it into that
workspace's block, so the file changes whenever Slack ships a build.

## Goals

- Connecting to a workspace never writes `config.toml`.
- The timestamp still persists between runs, per workspace.

## Non-goals

- Moving theme, pane widths or suppress rules. Those are choices the user
  makes and stay in `config.toml`.
- Removing existing `version_ts` lines. That would be one more unrequested
  diff; users can delete them.

## Approaches

1. **SQLite cache (picked).** `cache.db` is per-machine, already open at
   connect time, and losing the value is harmless: slk refetches it.
2. **A separate state file.** Works, but needs its own locking and atomic
   writes for no gain.
3. **Beside the tokens.** That directory holds credentials; a poor fit.

## Design

- A new cache table holds one timestamp per workspace, keyed by team ID. It
  is its own table, not a column on `workspaces`, because the refresh can
  finish before that workspace's row exists.
- `connectWorkspace` seeds the request envelope from the cache and saves the
  refreshed value there. Read and write failures are logged and non-fatal.
- The code that writes `version_ts` to `config.toml` is removed.
- An existing `version_ts` line is ignored as a value, but the key is still
  parsed: `workspaceStateOnly` needs it to recognise and fold the duplicate
  workspace blocks older versions wrote (#499).
- The first launch after upgrading uses the compiled-in fallback until the
  refresh finishes, as a fresh install does.

## Testing

- Cache: round trip, overwrite, per-workspace isolation, missing value, and
  saving with no `workspaces` row.
- Connect: the seed comes from the cache, the refreshed value lands in the
  cache, and `config.toml` is byte-for-byte unchanged.
- Config: the existing #499 folding tests keep passing.

## Docs

A short note in `wiki/Configuration.md`, and the `AGENTS.md` helper tables.
