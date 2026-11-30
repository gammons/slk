# Filter the link and file lists with `/` (#422)

## Problem

A message with dozens of links makes the `o` list (and the `d` file list,
the same `linkpicker`) slow to scan with `j`/`k`.

## Design

The triage left three choices open. This takes the ones that match the
`?` overlay, the closest existing list with a `/` search:

- **`/` first, not filter-as-you-type.** `j`, `k` and `q` keep their meaning
  until `/` is pressed; while filtering they are typed as text and only the
  arrows move.
- **Match the label and the URL**, folded with `text.Fold` (case and
  accents), so either the anchor text or a domain finds the row.
- **Both lists get it.** `o` and `d` share the picker, so leaving `d` out
  would be extra code.

Esc with a query clears it; Esc or `q` with none closes the list as before.
Enter opens the highlighted match straight from filter mode. Each edit
moves the highlight to the first match, and the index is clamped as the
list shrinks. The filter line (`chrome.FilterInput`) is drawn only while
filtering.

## Tests

`internal/bubbles/linkpicker/filter_test.go`: label match (case, accents),
URL match, Esc clears then closes, Enter on a filtered row, selection clamp,
and the filter line in the view.
