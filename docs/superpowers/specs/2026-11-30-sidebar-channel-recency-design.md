# Sidebar channel recency ordering

## Problem

Channels inside each sidebar section were always sorted by name. DMs could
already follow recent activity (`sort_dms_by_recency`), but the Slack client
also sorts channels by recency when that is the user's setting, so slk's
order differed from the official client's (#569).

## Slack's setting

`client.userBoot` returns the user's prefs, which carry the sidebar sort:
`channel_sort` (`"recent"` on accounts that sort by activity) and
`boost_unreads` (unread conversations first). `boot.Prefs` reads both. No
capture shows their JSON types, so they are decoded from raw values: a
boolean also reads from the string `"true"` or `"1"`, and an unexpected type
leaves the pref unset instead of failing the decode that carries the mute
state. `bootstrap.Result` and `WorkspaceContext` carry them, and
`WorkspaceReadyMsg` / `WorkspaceSwitchedMsg` hand them to the App with the
rest of the per-workspace sidebar state.

## Configuration

`[sidebar] sort_channels` is `"auto"` (default), `"recent"` or
`"alphabetical"`. `"auto"` sorts by recency when the workspace's
`channel_sort` is `"recent"`, and by name otherwise, including when the pref
is missing. The other two values override Slack. `boost_unreads` always
comes from Slack. `(*App).applyChannelSort` resolves the two and calls
`sidebar.Model.SetChannelSort(recent, boostUnreads)`.

## Ordering

The DM pass generalises: `sortRecentInSections` (formerly
`sortDMsInSections`) sorts the unpinned DM slots
and, with channel recency on, the unpinned `channel` / `private` slots of
each section by `recentBefore`, writing them back into the same slots. The
order is the DMs' one (newest `LatestTS`, falling back to `LastReadTS`, then
name), with unread first only for DMs and, for channels, when
`boost_unreads` is on. Pinned rows (`ChannelOrder > 0`) and every other row
keep the alphabetical sort's place, so a section mixing types stays
transitive. `Invalidate` re-sorts on a read mark when either recency is on.

A `pref_change` event for these prefs is not applied live: the order follows
a change on the next connect.

## Tests

- `internal/ui/sidebar/channel_recency_test.go`: recent order, unread first
  only with `boost_unreads`, alphabetical when off, a read mark reordering
  on `Invalidate`, and pinned channels unchanged.
- `internal/ui/sidebar_channel_sort_test.go`: `"auto"` following Slack's
  pref, and `"recent"` / `"alphabetical"` overriding it.
- `internal/slack/boot/boot_test.go`: the prefs' decode, including string
  booleans and an unexpected type next to the mute prefs.
- `internal/config/config_test.go`: the default and the clamp.