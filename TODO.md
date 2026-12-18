# Matrix mode (`slk --matrix`) — broken / unsupported / no-op audit

Scope: keybinds, slash commands and `:` commands, checked against the Matrix
backend wiring. "UI-only" is fine for navigation/marks/layout/overlays.
It is **not** fine for anything whose whole purpose is a remote state change
(presence, stars, mark-unread, forwards, permalinks, slash commands, …).

Port status (local branches, not yet merged):

- `fix/matrix-presence` — presence, WFH/vacation and custom status written to
  Matrix; `RecentStatuses` is still nil.
- `fix/matrix-star` — `/star`, `/unstar` and the header glyph backed by
  `m.favourite` room tags, with a local mirror and live tag sync.
- `fix/matrix-notifications` — clears the homeserver's master push rule and
  honors `[notifications] on_active_channel`.
- Mute writes (`/mute` / `/unmute`) are deliberately **not** ported: mtx's
  implementation needs new shared UI/core plumbing, which this audit keeps out
  of the Matrix-only fixes.

## Test setup / caveat

- Built `slk --matrix` with `-tags 'goolm,sqlite_fts5'` and drove the TUI in tmux.
- Real login with the supplied creds reached `Logged in.` but device verification
  failed with `invalid recovery key`. For dispatch testing I used a temporary
  patched build (in `/tmp`, no repo changes) that skipped verification; that
  session stayed `● Connecting` with an empty DB (`room`, `event`, `timeline`,
  `receipt`, `room_account_data`, `account_data`, `media` all 0).
- So: dispatch/UI behaviour was observed live; **backend effects below are
  established from the service wiring** (`internal/matrix/services.go`,
  `cmd/slk/engine_services.go`) plus the no-op fallbacks in `internal/core/adapters.go`.
  Items in section 4 need a verified, synced session to confirm end-to-end.

---

## BLOCKER — prevents any real backend-effect testing

- [ ] **Cannot verify the supplied Matrix account.** Password login succeeds, but
      the recovery key in `creds.txt` is rejected (`Verification failed: invalid
      recovery key`, 3 attempts → `device verification failed`). Until a verified
      session with rooms/messages exists, the wired-but-untested items in §4 stay
      unverified and no live mutation can be observed.

---

## 1. MUST touch the Matrix backend but currently don't (real gaps)

These are not "UI-only by design": the command/key's purpose is a remote change,
but the Matrix backend leaves the corresponding port nil, so the core adapter
no-ops. Fix by wiring the closure in `(*Backend).Services()` (or `core.Services`).

### Presence / status — ported on `fix/matrix-presence`, not verified live
`internal/matrix/services.go` previously used
`core.NewPresenceService(nil, b.sendTyping, nil, nil)`. The port wires
`setPresence` and `setCustomStatus`; WFH and vacation map to a timed custom
status. `RecentStatuses` is still nil.

- [x] `/away`, `/active`, `/status away`, `/status active` — Matrix presence is
      now set instead of changing only the status bar. Needs a synced session.
- [x] `Ctrl+S` presence menu (away/active/DND/snooze/custom status/WFH/vacation) —
      now reaches Matrix. Needs a synced session.
- [ ] `RecentStatuses` (Ctrl+S menu's recent-status list) — still nil → empty list.

### Stars — ported on `fix/matrix-star`, not verified live
`ChannelService.SetStarred` was nil; `/star`, `/unstar` and the header-star glyph
click moved the sidebar row optimistically and lost the change on restart.
The port writes `m.favourite` room tags, mirrors them locally, loads tags from
hicli account data at startup and refreshes the sidebar on live tag changes.

- [x] `/star`, `/unstar`, header ⭐ click — backend write and persistence are
      wired. Needs a synced session to confirm the remote tag round trip.

### Notifications — ported on `fix/matrix-notifications`, not verified live
- [x] `[notifications] enabled` clears Matrix's global master push rule, which
      otherwise mutes every room.
- [x] `[notifications] on_active_channel = false` suppresses notifications from
      the room on screen; the default matches Slack. Set true to allow them.

### Mute writes — not ported
- [ ] `/mute` / `/unmute` — mtx adds these with a `RoomService.SetMuted` port and
      an optimistic sidebar flow. Porting them into slk would change shared UI
      and core plumbing, so they were left out of the Matrix-only fixes. The
      read side (room/account-data mutes) is already handled by `internal/matrix/mute.go`.

### Read state — `MessageService.MarkUnread` is nil
- [ ] `U` (mark unread) — `messageAdapter.MarkUnread` returns nil, so no
      `MessageMarkedUnreadMsg` is emitted and even the local read mark
      (`applyChannelMark` / `applyThreadMarkUnread`) is skipped. Total no-op.
      Needs a Matrix equivalent (e.g. `m.read.marker` account data / unread
      markers) wired into `MessageServiceFuncs.MarkUnread`.

### Message service ports left nil
`internal/matrix/services.go` wires only `Send`, `Edit`, `Delete`.

- [ ] `F` (forward) — `messageAdapter.Forward` returns
      `errors.New("message forwarding is unsupported")` → toast failure. No
      Matrix forward/reshare implementation.
- [ ] `Y`/`C` (copy permalink) — `Permalink` returns `("", nil)` → silent no-op
      (see `copyPermalinkOfSelected`). Should build a Matrix `matrix.to` URL.
- [ ] `B` (open in browser) — same empty permalink → nothing opens.
- [ ] `x` (remove link preview) — `RemoveAttachment` nil → silent no-op.

### Services not installed at all in Matrix
`installServices` sets every field of `core.Services`; Matrix's `Services()`
leaves these nil, so the App uses no-op defaults.

- [ ] **Remote / unknown slash commands** (`/shrug hello`, any app command) —
      `CommandService` nil → `/shrug failed: not available`. Matrix needs either
      a real command service or an explicit "Slash commands are unavailable in
      Matrix" refusal (currently it reads as a failure of the command).
- [ ] `b` (respond to message buttons) — `InteractionService` nil →
      `No buttons on this message`. Matrix has no Block Kit actions; consider
      refusing with a Matrix-specific message rather than a Slack one.
- [ ] `t` (app Home tab) — `AppHomeService` nil → no effect. Slack-only concept;
      needs a decision (Matrix equivalent or explicit unsupported toast).
- [ ] `K` (profile / channel info) — `ProfileService` nil and
      `ChannelService.Info` nil → `No profile for this message` / info fetch
      error. Matrix should answer from the local room/member DB.
- [ ] `ChannelService.SearchUsers` (Ctrl+N people search) — nil; only
      `pendingInvites` backs `SearchRemote`. Matrix directory search is missing.

### Other nil Channel ports worth deciding
- [ ] `ChannelService.MessagingCapability` — nil; read-only room detection is
      skipped, so the composer can attempt sends into rooms where it will fail.

---

## 2. Slack-only features surfaced in Matrix (unsupported by design — decide/implement)

These are correctly identified as unavailable, but they still appear in the UI
and produce Slack-flavoured messaging. Either implement a Matrix equivalent or
hide/refuse them when the active engine is Matrix.

- [ ] `:huddle` / `H` — copies a `https://app.slack.com/huddle/...` link; with no
      conversation it says `No conversation open`. No Matrix huddle concept.
- [ ] `:todo` / `:todos` — `todoUnavailable` toast (`Slack to-dos are unavailable
      here`). No Matrix to-do backend.
- [ ] `:drafts` / `:schedule` — `Draft sync is off ([compose] sync_drafts)`; no
      Matrix draft service, and the sidebar Drafts row does the same.
- [ ] `P` (open a pasted Slack message link) — Slack permalink router; a Matrix
      room/event link should use `matrix.to` and the local event index instead.
- [ ] `/status` with a custom status, `/leave`, `/close`, `/part` —
      `/status isn't supported in slk yet` / `/leave isn't supported in slk yet`
      etc. `/leave` is a real Matrix operation (`leaveRoom`) worth implementing;
      the others are Slack-only aliases.
- [ ] `:suppress` / `:suppressed` / `[[workspaces.<key>.suppress]]` — local config
      filter only. Fine as UI-only, but the wording says "Slack" in a few places.
- [ ] Presence menu wording and help entries are Slack-centric ("Slack to-dos",
      "Slack drafts", "Slack huddle") when shown in Matrix mode.

---

## 3. Confirmed UI-only — NOT TODO (recording so they aren't re-flagged)

No Matrix backend change is expected from these. They were exercised in the
unverified session and dispatch/UI behaviour works; leave them alone.

- Marks: `m`, `'`, `''`, `:marks`, `:delmarks` (local marks store).
- Layout / window: `:sp`, `:vsp`, `:q`, `:only`, `:on`, `Ctrl+W s/v/w/q/o`,
  `f`, `Ctrl+B`, `Ctrl+G`, `]`, `[`, `Tab`, `Shift+Tab`.
- Overlays / modes: `?`, `:help`, `:version`, `:compact`, `:ws`, `:suppressed`,
  `:`, `/`, `Esc`, `i`, `Ctrl+F`, `Ctrl+T`, `Ctrl+P`, `Ctrl+N`, `Ctrl+Y`
  (theme), `space`, `Ctrl+R` (draft preview), `Ctrl+E` (editor).
- Movement/list: `j/k`, `gg`, `G`, `PgUp/PgDn`, `Ctrl+U/D`, `n/N`, `a/A`, `z/Z`,
  `Ctrl+H/L`, `R`, `L`, `y`, `o`, `O/v`, `I`, `S`, `>`. (Their *content* may
  need Matrix data, but the keys themselves only manipulate UI state.)
- Quit paths `Ctrl+C` / `Q` were intentionally not executed.

---

## 4. Wired in Matrix but untested — needs a verified, synced session

These have real backend closures in `internal/matrix/services.go`; they only
showed no visible effect because the test session had no rooms/messages. Confirm
each with real data before adding it to §1.

- [ ] `r` (add reaction) / removing a reaction / reaction picker — `addReaction`,
      `removeReaction` wired.
- [ ] `E` (edit) / `D` (delete) — `editMessage`, `deleteMessage` wired.
- [ ] `d` (download file) / `I` (load held images) — `download` and the image
      fetcher wired.
- [ ] Compose send / thread reply / `Ctrl+O` broadcast — `sendMessage`,
      `sendReply` wired (send blocks on sync echo).
- [ ] `/open`, `/join` — `join`, `pendingInvites` wired; only lookup paths were
      exercised (`No channel named #nosuch`).
- [ ] `/msg`, `/dm` — `openConversation` wired; only usage/no-user paths tested.
- [ ] `/`, `Ctrl+F` search — `searchChannel` wired.
- [ ] `Ctrl+A` / `:activity` — `fetchActivity`, `hydrateActivity` wired; view
      opened but had no data.
- [ ] Read receipts / read state (`markRead`, `ReadStates`, `UnreadWorkspaces`)
      wired; verify with a real room.
- [ ] Threads (`fetchThread`, `threadCache`, `fetchThreads`), history paging
      (`fetchChannel`, `fetchOlder`), delivery indicators and mutes — all wired,
      none exercised against real Matrix rooms.
