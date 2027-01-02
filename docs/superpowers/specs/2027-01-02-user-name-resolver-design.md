# One user-name resolver

Date: 2027-01-02

## Goal

slk has one place that turns a user ID into a display name, picks a
name from a profile, and looks a name up in an ID-to-name map. Callers
stop indexing those maps and stop rewriting the display-name / real-name
/ handle fallback.

This is a behavior-preserving refactor. User-visible output stays the
same except where today's copies already disagree; those cases are
listed below.

## Why a new package

`userNameStore` in `cmd/slk` is the Slack engine's concurrent store.
The UI cannot import `cmd/slk`, and it must not share that store's map:
the UI is handed a snapshot and owns it. Matrix keeps its own
`Backend.names` map. `internal/core` holds ports, not lookup helpers.
`internal/usergroups` is the existing pattern for a small pure helper
package.

Home: `internal/username`.

The Slack store stays `userNameStore`. It is not duplicated. Lookups
that already go through `Get` keep doing so. The UI snapshot stays a
map the UI owns; every read of a name from that map goes through
`internal/username`.

## API

```go
package username

// FromProfile is display name, then real name, then handle.
func FromProfile(display, real, handle string) string

// FromCache is a stored display name, then the handle. Cache rows
// already hold the resolved display name and have no real-name column.
func FromCache(display, handle string) string

// Lookup returns a recorded non-empty name.
func Lookup(names map[string]string, id string) (string, bool)

// Known is Lookup's name, or "" when the ID is unknown.
func Known(names map[string]string, id string) string

// DisplayName is the recorded name, or id when unknown. Empty id is "".
func DisplayName(names map[string]string, id string) string

// Label is DisplayName, except a non-empty selfID reads as "me".
func Label(names map[string]string, id, selfID string) string

// Resolver adapts a map to FlattenMrkdwn's (name, ok) callback.
func Resolver(names map[string]string) func(id string) (string, bool)
```

Each profile caller still passes the real-name field it uses today:
Slack `users.info` uses the top-level `RealName`; edge and boot use
`Profile.RealName`. The boot comment already records that those two
keys can differ. Merging the chain does not merge the field choice.

## What stays

- `userNameStore` Get/Set/Snapshot/NotifyFrom: concurrency and UI handoff.
- `lookupUserCached` / `resolveUserCached` / `resolveUser`: cache and
  network fetch. They call `FromCache` / `FromProfile`.
- Matrix `Backend.names` and the localpart fallback for an unknown MXID.
- Compose `reverseNames`, `TranslateMentionsForSend`, `MentionsForEdit`.
  PR #674 touches that area; reverse-map semantics stay as they are.
- Mention regexes. Render, Flatten, StripMarkup, and CommonMark keep
  their own matchers because their surrounding output differs (styles,
  labeled mentions, HTML entities, channel fallbacks). Only the name
  lookup is shared.
- Surfaces that show "me" for the current user (Threads, Activity) keep
  that label. Surfaces that show the person's name (reactions, authors)
  keep the name.

## Disagreements resolved

1. Mention rendering (`RenderSlackMarkdown`, `SlackMrkdwnToCommonMark`,
   `StripMarkup`) used a stored empty name and drew `@`. Flatten,
   `userNameFor`, and deep-link labels already treated an empty name as
   unknown and fell back to the ID. Mentions now fall back to `@ID`.
2. The two UI `resolveUser` helpers (Threads, Activity) were the same
   function written twice. They become `username.Label`.

## Guard

A test walks non-test Go files and fails when code outside
`internal/username` reads a `userNames` / `UserNames` map by index.
Writes, snapshots, and `internal/ui/compose` stay allowed: compose owns
the reverse map, and PR #674 is editing that file.
