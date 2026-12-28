# Composer spellcheck: squiggles

Status: draft, awaiting approval

## Intent

Show misspelled words in the message box while writing, as a squiggly
underline, so typos are caught before a message is sent. This is the first
step; fixing words from inside slk comes later.

## Goals

- Red curly underline under misspelled words in the channel and thread
  composers.
- Nothing to install: the checker and a US English dictionary ship in slk.
- Few false alarms on ordinary work chat.

## Non-goals

- Suggestions, corrections and an in-app "add to dictionary". The likely
  shape is a popup like the `@` picker, filled from gospell's `Suggest`.
- Grammar, language detection, several languages at once.
- Marking received messages, the draft preview, or unfocused split-window
  drafts (`DraftView`).

## Behaviour

- The word the cursor is in or touching is not marked while the composer is
  focused. It is checked once the cursor leaves it.
- Skipped: `@` mentions, `#` channels, `:emoji:`, links and email addresses,
  inline code and code fences, a leading slash command, single letters, words
  containing digits or underscores, and words with a capital after the first
  letter (`API`, `fooBar`, `GitHub`).
- Accepted as correct: the dictionary, a small bundled list of chat and tech
  words (`repo`, `config`, `async`, `backend`, `ok`, `lol`, ...), names of
  people in the active workspace, and the user's own word file.
- The underline changes no text: sending, copying, drafts and cursor movement
  are unaffected.

## Settings

```toml
[compose]
spellcheck = false              # true turns it on
spellcheck_language = "en_US"   # bundled; another name is looked up among
                                # installed Hunspell dictionaries, or give a path
spellcheck_underline = "curly"  # "plain" for terminals without curly underlines
```

Off by default (our call): only US English is bundled, so on-by-default would
underline nearly everything for people writing other languages.

The user's words live in `~/.config/slk/dictionary.txt`, one per line, read at
startup. A missing dictionary or unreadable file is logged, shown once as a
toast, and never blocks startup or typing.

## Approaches

1. **gospell plus a bundled dictionary (chosen).** MIT, pure Go, nothing to
   install. Hunspell support is less complete than the original's.
2. **documatrix/go-hunspell.** A fuller port, but LGPL, under three months old,
   and it needs Go 1.27 where slk declares 1.26.1.
3. **An installed `hunspell` or `aspell`.** Mature, but the feature would be
   absent wherever neither is installed.

## What the throwaway checks showed

gospell v0.9.2 with LibreOffice's `en_US`:

| Check | Result |
|---|---|
| Known typos flagged (codespell list, single-fix entries) | 58,780 of 58,927 |
| Words flagged in slk's README and wiki | 493 of 12,121, mostly names and jargon; `café` is flagged too |
| Load | 90 ms, about 29 MB of heap |
| Check | about 4 µs per word |
| Suggestions, for later | right fix first for 232 of 300, in the top five for 255; about 20 ms each |
| Dictionary size | about 190 KB compressed |
| Underline placement, random text with wrapping, scrolling, CJK and emoji | 0 of 5,017 misplaced |

## How it fits

- **`internal/spell` (new):** wraps gospell, embeds the compressed dictionary,
  its licence text and the bundled word list, and owns the tokenizer and skip
  rules. It takes text and returns the ranges of misspelled words.
- **Port:** `internal/ui` does no I/O, so `cmd/slk` loads the checker in the
  background and hands it to the App through an interface in `internal/core`.
  Until it arrives, nothing is marked. Both the Slack and Matrix startups wire
  it. With the setting off, nothing is loaded.
- **Composer:** misspelled ranges are cached against the text, the checker and
  the names, not recomputed per frame. `View` styles them over the drawn
  textarea, keeping the box's own colours and leaving the cursor cell alone.
- **Wrapping:** bubbles' textarea has no per-word styling and its `wrap` is
  private. Copy that function, and use it to map words to drawn rows. Walking a
  second textarea with `CursorDown` was tried and misplaced about 1%. A test
  compares the copy with the real textarea's output so a bubbles upgrade cannot
  silently break it. If drawn cells do not match the expected word, skip that
  underline.

## Tests

- Tokenizer and skip rules, table-driven, including both apostrophe styles.
- Accepted words: bundled list, workspace names, the user's file.
- Placement: wrapping, scrolling, wide characters, emoji, a word split across
  rows, the word at the cursor.
- `View` with underlines removed is the same as `View` without spellcheck.
- Config defaults, and fallback when a dictionary is missing.

## Left to the builder

The contents of the bundled word list, the underline's colour (the theme's
error colour unless it reads poorly), and cache structure. Update
`wiki/Configuration.md`, `wiki/Features.md` and the helper tables in
`AGENTS.md` in the same change.
