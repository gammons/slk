# Composer spellcheck: squiggles

Status: approved 2026-12-28 (go-hunspell, Go 1.27.1)

## Intent

Show misspelled words in the message box while writing, as a squiggly
underline, so typos are caught before a message is sent. This is the first
step; fixing words from inside slk comes later.

## Goals

- Red curly underline under misspelled words in the channel and thread
  composers.
- Nothing to install: the checker and a US English dictionary ship in slk.
- Few false alarms on ordinary work chat.
- Other languages work with standard Hunspell dictionaries the user installs.

## Non-goals

- Suggestions, corrections and an in-app "add to dictionary". The likely
  shape is a popup like the `@` picker, filled from the checker's `Suggest`.
- Grammar, language detection, several languages at once (the setting is a
  list so this can come later without a config change).
- Languages written without spaces between words, such as Chinese and Japanese.
- Downloading dictionaries.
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
spellcheck_languages = ["en_US"]  # en_US is bundled; another name is looked up
                                  # among installed Hunspell dictionaries, or
                                  # give a path. Only one entry for now
spellcheck_underline = "curly"  # "plain" for terminals without curly underlines
```

Off by default (our call): only US English is bundled, so on-by-default would
underline nearly everything for people writing other languages.

The user's words live in `~/.config/slk/dictionary.txt`, one per line, read at
startup. A dictionary that is missing, will not load or takes too long is
logged and shown once as a toast, and spellcheck stays off. More than one
language is a config error that says so. An unreadable word file is reported the
same way, but checking continues without it. Nothing here blocks startup or
typing.

## Approaches

1. **documatrix/go-hunspell plus a bundled dictionary (chosen).** A pure Go
   port of Hunspell, so it reads standard dictionaries. Available under MPL 1.1,
   GPL or LGPL; slk uses it under MPL 1.1 and ships its notices. Risks: v0.1.3,
   first published October 2026, few contributors. Pin the version and keep it
   behind `internal/spell`, so it can be replaced.
2. **client9/gospell.** MIT and longer-lived, and the first pick, until a direct
   comparison: slower, more memory, poor German, and the Dutch, Swedish and
   Hungarian dictionaries do not load.
3. **An installed `hunspell` or `aspell`.** Mature, but the feature would be
   absent wherever neither is installed.

## What the throwaway checks showed

Same LibreOffice dictionaries and text for both libraries. "Flagged" counts
lowercase words in one Wikipedia article, some of them really foreign or rare.

| Check | gospell v0.9.2 | go-hunspell v0.1.3 |
|---|---|---|
| English load, heap | 92 ms, 29 MB | 17 ms, 7 MB |
| Known typos flagged (codespell, single-fix), of 58,927 | 58,780 | 58,902 |
| Right fix first / in top five, of 300 | 225 / 258 | 222 / 256 |
| English flagged | 1.0% | 1.0% |
| German flagged | 6.2% | 1.7% |
| Spanish, Portuguese, Italian, Polish, Russian flagged | 0.4-2.7% | the same |
| Dutch, Swedish, Hungarian flagged | will not load | 1.9%, 1.2%, 5.9% |
| Turkish flagged | failed or timed out | 2.5% |
| Slowest single word | 66 ms (Italian) | 54 ms (Dutch) |

French loaded in both; its accuracy is untested. The bundled `en_US` dictionary
is about 190 KB compressed.

With gospell, 493 of 12,121 words in slk's README and wiki were flagged, mostly
names and jargon, which is what the bundled word list is for.

Underline placement, on random text with wrapping, scrolling, CJK and emoji:
0 of 5,017 misplaced.

## Go 1.27.1

go-hunspell requires Go 1.27.1; slk declares 1.26.1. Raise `go.mod`, move
`flake.nix` to the Go 1.27 builder (which needs a newer `flake.lock`, since the
locked nixpkgs has none), and correct the version in `wiki/Installation.md`. CI
and releases already use the latest stable Go. This lands as its own commit,
before any spellcheck code.

## How it fits

- **`internal/spell` (new):** wraps go-hunspell, embeds the compressed
  dictionary, the dictionary's and library's licence texts and the bundled word list, and owns the tokenizer and skip
  rules. It takes text and returns the ranges of misspelled words.
- **Port:** `internal/ui` does no I/O, so `cmd/slk` loads the checker in the
  background and hands it to the App through an interface in `internal/core`.
  Until it arrives, nothing is marked. Both the Slack and Matrix startups wire
  it. With the setting off, nothing is loaded.
- **Checking runs off the UI goroutine**, since a single word can take 50 ms in
  some languages. Results are remembered per word. A word with no result yet is
  not marked, and an answer for text that has since changed is harmless because
  results belong to words, not positions.
- **Composer:** misspelled ranges are cached against the text, the known results
  and the names, not recomputed per frame. `View` styles them over the drawn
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
- Config defaults, and a dictionary that is missing, broken or slow to load.
- Typing is never blocked by a slow checker.

## Left to the builder

The contents of the bundled word list, the underline's colour (the theme's
error colour unless it reads poorly), and cache structure. Update
`wiki/Configuration.md`, `wiki/Features.md` and the helper tables in
`AGENTS.md` in the same change.
