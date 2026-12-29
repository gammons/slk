# `version_ts` in the Cache Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Connecting to a workspace never writes `config.toml`; Slack's build timestamp persists in `cache.db` instead.

**Architecture:** A new `client_builds` table in `internal/cache` holds one timestamp per workspace. `connectWorkspace` seeds from it and refreshes into it, and loses its `configPath` parameter, so it has no path to write to. The TOML writer and its helpers are deleted.

**Tech Stack:** Go, modernc.org/sqlite, stdlib `testing`.

**Spec:** `docs/superpowers/specs/2026-12-29-version-ts-in-cache-design.md`

## Global Constraints

- Theme, pane width and suppress writers keep writing `config.toml`, unchanged.
- Never remove or rewrite an existing `version_ts` line.
- `config.Workspace.VersionTS` stays parsed: `workspaceStateOnly` needs it to fold #499's duplicate blocks. Its value is never sent to Slack.
- Cache read and write failures are logged with `debuglog.General` and are non-fatal.
- Branch `fix/version-ts-in-cache`; no `Co-authored-by` lines in commits.

## Review Focus

1. Refresh finishes before the `workspaces` row exists: the save still succeeds (Task 1).
2. Several workspaces: one refresh does not change another's value (Task 1).
3. Slack's refresh fails: the saved and in-use values both survive (Task 2).
4. Old config still has `version_ts`: it loads, and its value is not used (Task 2).
5. The cache cannot be read or written: seeding keeps the fallback, a refresh still updates the running session, nothing panics (Task 2).

---

### Task 1: Store the timestamp in the cache

**Files:**
- Create: `internal/cache/client_builds.go`
- Modify: `internal/cache/db.go` (schema string in `migrate`, after `custom_emoji_meta`)
- Test: `internal/cache/client_builds_test.go`

**Interfaces:**
- Produces: `func (db *DB) SetClientBuild(workspaceID, versionTS string) error`
- Produces: `func (db *DB) ClientBuild(workspaceID string) (string, error)`; `""` with a nil error when nothing is saved.

- [ ] **Step 1: Write the failing test**

```go
// No workspaces row is created: the refresh can finish before it exists.
func TestClientBuild_PerWorkspaceSurvivesReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.db")
	db, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []struct{ team, ts string }{
		{"T1", "1111111111"}, {"T2", "2222222222"}, {"T1", "1785403654"},
	} {
		if err := db.SetClientBuild(s.team, s.ts); err != nil {
			t.Fatalf("SetClientBuild(%s): %v", s.team, err)
		}
	}
	db.Close()

	db, err = New(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for team, want := range map[string]string{"T1": "1785403654", "T2": "2222222222", "T9": ""} {
		if got, err := db.ClientBuild(team); err != nil || got != want {
			t.Errorf("ClientBuild(%s) = %q, %v; want %q", team, got, err, want)
		}
	}
}
```

- [ ] **Step 2: Run it and see it fail**

Run: `go test ./internal/cache -run TestClientBuild`
Expected: build failure, `SetClientBuild` undefined.

- [ ] **Step 3: Implement**

Add to the schema, with no foreign key:

```sql
CREATE TABLE IF NOT EXISTS client_builds (
	workspace_id TEXT PRIMARY KEY,
	version_ts   TEXT NOT NULL
);
```

`SetClientBuild` upserts. `ClientBuild` maps `sql.ErrNoRows` to `"", nil`, as `CustomEmojiFetchedAt` does. Wrap other errors with `%w`.

- [ ] **Step 4: Run the package**

Run: `go test ./internal/cache`
Expected: ok

- [ ] **Step 5: Commit**

```bash
git add internal/cache/client_builds.go internal/cache/client_builds_test.go internal/cache/db.go
git commit -m "feat(cache): store Slack's client build per workspace"
```

### Task 2: Connect through the cache and delete the config writer

**Files:**
- Create: `cmd/slk/version_ts.go`, `cmd/slk/version_ts_test.go`
- Delete: `cmd/slk/save_version_ts.go`, `cmd/slk/save_version_ts_test.go`
- Modify: `cmd/slk/connect.go`, `cmd/slk/main.go` (the `connectWorkspace` call; the #499 comment after onboarding)
- Modify: `cmd/slk/save_theme.go` (comments on `configWriteMu` and `writeConfigAtomic`)
- Modify: `cmd/slk/save_atomic_test.go`, `cmd/slk/save_width_test.go`
- Modify: `internal/config/config.go`, `internal/config/workspaces.go` (comments only)
- Modify: `wiki/Configuration.md`, `AGENTS.md`

**Interfaces:**
- Consumes: `SetClientBuild`, `ClientBuild` from Task 1.
- Produces: `func seedVersionTS(env *slackhttp.Envelope, db *cache.DB, teamID string)`
- Produces: `func refreshVersionTS(ctx context.Context, client *slackclient.Client, db *cache.DB, teamID string)`; applies `shouldReloadTimeout` itself.
- Produces: `connectWorkspace` without its last parameter, `configPath`.

- [ ] **Step 1: Write the failing tests** in `cmd/slk/version_ts_test.go`

Use `newTestDB(t)`, `newFakeSlack(t, bodies)` and `newTestClient(t, srv.Server)`. The endpoint is `/api/client.shouldReload`; a good body is `{"ok":true,"recommended_build_version":1799999999}`.

| Test | Setup | Assertions |
|---|---|---|
| `TestSeedVersionTS_UsesCachedValue` | cache T1 = `1799999999` | `env.VersionTS() == "1799999999"` |
| `TestSeedVersionTS_KeepsFallback` | subtests: nothing cached; cache closed first | `env.VersionTS() == slackhttp.DefaultVersionTS` |
| `TestSeedVersionTS_NilEnvelope` | `env == nil` | does not panic |
| `TestRefreshVersionTS_SavesToCacheNotConfig` | `XDG_CONFIG_HOME` set to a temp dir whose `slk/config.toml` has a comment, `[workspaces.acme]`, `team_id = "T1"`, `version_ts = "1111111111"`; good body | envelope and `db.ClientBuild("T1")` are both `1799999999`; `config.toml` bytes are identical |
| `TestRefreshVersionTS_FailureKeepsValues` | cache and envelope at `1788888888`; body `{"ok":false,"error":"fatal_error"}` | both still `1788888888` |
| `TestRefreshVersionTS_CacheFailureStillUpdatesSession` | cache closed first; good body | envelope is `1799999999` |

- [ ] **Step 2: Run them and see them fail**

Run: `go test ./cmd/slk -run 'VersionTS'`
Expected: build failure, `refreshVersionTS` undefined.

- [ ] **Step 3: Implement and remove the old path**

- Write the two functions in `version_ts.go`, moving over the existing comments about the fallback and the unbounded HTTP client. `refreshVersionTS` updates the envelope before saving.
- `connectWorkspace` calls `seedVersionTS(client.Envelope(), db, token.TeamID)` before `Connect`, and `go refreshVersionTS(ctx, client, db, client.TeamID())` after it. Drop `configPath` from the signature and the call.
- Delete `save_version_ts.go` and its test file. `workspaceTOMLKey`, `workspaceBlockStart`, `workspaceTableHeader` and `assignsTeamID` have no other callers and go too.
- In `save_atomic_test.go`, remove the `saveWorkspaceVersionTS` writer. In `save_width_test.go`, remove the `version_ts` case, keep the line in the seed, and expect `ws.VersionTS == "1"`: the other savers must leave it alone.

- [ ] **Step 4: Correct comments and docs**

- `config.go`, on `VersionTS`: older versions of slk wrote it; its value is ignored; it is parsed so `workspaceStateOnly` can recognise their blocks.
- `workspaces.go`, `save_theme.go`, `main.go`: stop saying slk writes `version_ts`; say older versions did where the history explains the code.
- `wiki/Configuration.md`, after the opening paragraph: "slk writes to this file only when you change something it stores there, such as a theme, a pane width or a hidden author. Older versions also saved a `version_ts` line for each workspace; it is no longer used, and you can delete it."
- `AGENTS.md`: drop `version_ts` from the `tableEnd` row; add a row for `ClientBuild` / `SetClientBuild` with `seedVersionTS` / `refreshVersionTS`.

- [ ] **Step 5: Verify**

Run: `grep -rn 'saveWorkspaceVersionTS\|workspaceTOMLKey\|workspaceBlockStart' --include='*.go' .`
Expected: no output.

Run: `go build ./... && go vet ./... && go test ./... -race && golangci-lint run && gofmt -l .`
Expected: all pass; `gofmt` prints nothing. The existing #499 tests in `internal/config` pass unedited.

Run: `go build -tags goolm,sqlite_fts5 ./... && go vet -tags goolm,sqlite_fts5 ./...`
Expected: no errors.

- [ ] **Step 6: Commit**

```bash
git add -A cmd/slk internal/config wiki/Configuration.md AGENTS.md
git commit -m "fix: stop writing version_ts to config.toml on connect"
```
