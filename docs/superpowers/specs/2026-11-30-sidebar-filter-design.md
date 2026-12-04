# `/` filters the channel list when the sidebar has focus (#410)

## Problem

The hint bar says `/ search`, so with the sidebar focused people press `/`
expecting to narrow the channel list. It always started a message search in
the channel pane instead. `sidebar.Model.SetFilter` existed but nothing
called it.

## Behaviour change

slk starts with the sidebar focused, so `/` straight after launch now
filters the channel list instead of searching messages. Message search is
one `l` (or a click on the message pane) away. This is the point of the
issue, but it changes a habit, so it is called out here.

## Design

- `/` with the sidebar focused and visible enters `ModeSidebarFilter`
  ("FILTER" in the status bar). Any other focus keeps the old `/` path.
- Every printable key types, `j`/`k`/`n` and space included. The arrows and
  `ctrl+n`/`ctrl+p` move through the matches. Backspace deletes a character
  and stays in the filter when the query is empty.
- Matching is `SetFilter`'s own `text.Fold` contains-match on the name.
- Enter opens the highlighted conversation and clears the filter; focus
  follows `enter_keeps_focus` like a normal sidebar Enter. With no
  conversation highlighted it only closes the filter.
- Esc clears the filter and keeps the sidebar focused. Leaving the mode by
  any route (`SetMode`) clears it, as the `:` prompt does.
- The filter line is drawn at the bottom of the sidebar with
  `chrome.FilterInput`; the hint bar reads `enter open · esc clear`.
- `ctrl+t` / `ctrl+p` (the fuzzy channel switcher) are untouched.

`SetFilter` had no caller, so its behaviour is adjusted for one:

- the cursor goes to the first matching conversation (it reset to row 0,
  so Enter opened Threads);
- clearing the filter keeps the cursor on the row it was on;
- matches inside collapsed sections are shown;
- empty "standard" sections are hidden while a filter is set.

## Known gaps

- A mouse click elsewhere while filtering leaves the filter open, as the
  `/` search prompt does.
- Channels hidden by the staleness setting are not matched (existing
  `SetFilter` behaviour).

## Tests

`internal/ui/mode_sidebar_filter_test.go` and
`internal/ui/sidebar/model_test.go`. `reducer_search_test.go`'s fixture now
focuses the message pane, since `/` from the default sidebar focus filters.
