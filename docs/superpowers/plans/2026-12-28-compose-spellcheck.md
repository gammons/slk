# Composer Spellcheck Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Draw a squiggly underline under misspelled words in the channel and thread composers.

**Architecture:** `internal/spell` wraps go-hunspell and answers from memory, checking new words on one background goroutine. The composer asks it about each word at draw time through a `core` port, and styles the misspelled ones over the drawn textarea. `cmd/slk` loads the dictionary after the program starts.

**Tech Stack:** Go 1.27.1, `github.com/documatrix/go-hunspell` v0.1.3, bubbles v2 textarea, lipgloss v2, `charmbracelet/x/ansi`.

**Spec:** `docs/superpowers/specs/2026-12-28-compose-spellcheck-design.md`

## Global Constraints

- Go 1.27.1; go-hunspell pinned at v0.1.3, used under MPL 1.1, and imported only by `internal/spell`.
- `internal/ui` does no I/O and must not import `internal/spell`; it may import the pure `internal/spell/words`.
- Off by default. When off, nothing is loaded and `View` output is byte-identical to today's.
- Tests are stdlib `testing`, white-box, no network. Never commit golden changes for this feature.
- Before each commit: `gofmt -l .` is empty, and `go vet ./...` and the touched packages' tests pass. For `cmd/slk`, also run them with `-tags goolm,sqlite_fts5`.
- No `Co-authored-by` lines.

## Review Focus

1. A dictionary in an old encoding (many system ones are ISO8859-1): accented words are still judged correctly. (Task 3)
2. Curly apostrophes from a paste (`don’t`): treated like `don't`. (Tasks 2, 3)
3. A long paste, or a slow dictionary: drawing never waits for the checker. (Tasks 4, 6)
4. Switching workspace: the new workspace's names are accepted and the old one's are not. (Task 6)
5. Resizing with a draft open: underlines follow the new wrapping. (Task 6)

## Files

| File | Responsibility |
|---|---|
| `internal/spell/words/words.go` | Split text into checkable words; skip rules |
| `internal/spell/checker.go` | Load a dictionary, bundled words and the user's words |
| `internal/spell/async.go` | Remembered answers and the background worker |
| `internal/spell/data/` | `en_US.aff.gz`, `en_US.dic.gz`, `extra.txt`, licence texts |
| `internal/ui/compose/spell.go` | Which words to mark, where they are drawn, styling |
| `internal/ui/reducer_spell.go` | The three spelling messages |
| `cmd/slk/spell.go` | Load in the background and hand over to the App |

---

### Task 1: Go 1.27.1

**Files:** Modify `go.mod`, `flake.nix`, `flake.lock`, `wiki/Installation.md`

- [ ] **Step 1:** Run `go mod edit -go=1.27.1 && go mod tidy`. Expected: `go.mod` says `go 1.27.1`; no dependency versions change.
- [ ] **Step 2:** In `flake.nix`, change slk's `buildGo126Module` to `buildGo127Module`. Leave `vhs-sixel` on 1.26. Run `nix flake update nixpkgs`.
- [ ] **Step 3:** Run `nix build .#default`. If it reports a `vendorHash` mismatch, use the hash it prints and run it again. Expected: success. If the newer nixpkgs already contains the `libwebsockets` fix (its `--replace-fail` then fails), remove `libwebsockets-fixed` as its comment says. Do not commit the `result` symlink.
- [ ] **Step 4:** In `wiki/Installation.md`, change "Requires Go 1.22+." to "Requires Go 1.27.1+."
- [ ] **Step 5:** Run `go build ./... && go vet ./... && go test ./...`, then the same three with `-tags goolm,sqlite_fts5`, then `golangci-lint run`. Expected: all pass. Report failures that also occur on `origin/main` instead of fixing them here.
- [ ] **Step 6:** Commit: `build: require Go 1.27.1`

---

### Task 2: Split text into checkable words

**Files:** Create `internal/spell/words/words.go`, `internal/spell/words/words_test.go`

**Interfaces — Produces:**

```go
// Word is a word worth checking; Start and End are byte offsets in the text.
type Word struct { Text string; Start, End int }
func Split(text string) []Word
```

- [ ] **Step 1: Write the failing test**

```go
func TestSplit(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"plain", "helo there, wrold!", "helo there wrold"},
		{"apostrophes", "don't don’t 'quoted'", "don't don’t quoted"},
		{"hyphen stays whole", "a well-known - thing", "well-known thing"},
		{"accents", "café naïve", "café naïve"},
		{"mention and channel", "hi @grnt.a see #generl ok", "hi see ok"},
		{"emoji code", "nice :thumbsup_all: work", "nice work"},
		{"links", "see https://exmple.com/a?b=c and www.exmple.com or exmple.com now", "see and or now"},
		{"markdown link keeps label", "[my labl](https://x.io/abc) end", "my labl end"},
		{"email", "mail bob@exmple.com today", "mail today"},
		{"paths", "edit ~/confg/slk and /usr/lcal/bin or a/b/cc now", "edit and or now"},
		{"one slash is prose", "and/or", "and or"},
		{"inline code", "run `go tst` now", "run now"},
		{"fence", "before\n```\nfunc mian()\n```\nafter", "before after"},
		{"open fence", "before\n```\nfunc mian()", "before"},
		{"slash command", "/remnd me later", "me later"},
		{"digits and underscores", "v2beta foo_bar abc123 fine", "fine"},
		{"inner capitals", "API fooBar GitHub Monday", "Monday"},
		{"single letters", "I a x go", "go"},
		{"scripts without spaces", "hello 日本語 ไทย カナ", "hello"},
		{"cyrillic", "привет мир", "привет мир"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, w := range Split(tc.in) {
				if tc.in[w.Start:w.End] != w.Text {
					t.Errorf("offsets %d:%d are not %q", w.Start, w.End, w.Text)
				}
				got = append(got, w.Text)
			}
			if s := strings.Join(got, " "); s != tc.want {
				t.Errorf("got %q, want %q", s, tc.want)
			}
		})
	}
}
```

- [ ] **Step 2:** Run `go test ./internal/spell/words`. Expected: FAIL, `undefined: Split`.
- [ ] **Step 3: Implement `Split`.** First mark skipped byte ranges, in this order: code fences (an unclosed one runs to the end), inline code, a leading `/command`, the `](target)` part of markdown links, then whitespace-delimited chunks that hold `://`, start with `www.`, `@` or `#`, contain `@`, have a dot between two letters or digits, start with `/`, `~/` or `./`, or contain two or more slashes; then `:emoji_code:`. In what remains, a word is a run of letters, marks, digits and `_`, joined by single `'`, `’` or `-` between letters. Drop a word that has fewer than two letters, contains a digit or `_`, has an uppercase letter after its first letter (a letter straight after `-` does not count), or contains Han, Hiragana, Katakana, Thai, Lao, Khmer or Myanmar letters.
- [ ] **Step 4:** Run `go test ./internal/spell/words`. Expected: PASS.
- [ ] **Step 5:** Commit: `feat(spell): split composer text into checkable words`

---

### Task 3: Dictionary checker

**Files:** Create `internal/spell/checker.go`, `internal/spell/checker_test.go`, `internal/spell/data/*`. Modify `go.mod`, `go.sum`, `.goreleaser.yaml` (or its actual name), `internal/ui/boundary_test.go`

**Interfaces — Produces:**

```go
type Checker struct { /* wraps *gohunspell.Checker */ }
func (c *Checker) Spell(word string) bool

// Load opens language ("en_US" is bundled; otherwise an installed
// dictionary's name or a path) plus the user's word file. A missing
// wordFile is fine. An unreadable one is reported in wordErr, and the
// checker still works.
func Load(language, wordFile string) (c *Checker, wordErr, err error)
```

- [ ] **Step 1: Add the data.** Run `go get github.com/documatrix/go-hunspell@v0.1.3`. Take `en/en_US.aff`, `en/en_US.dic` and `en/README_en_US.txt` from one LibreOffice/dictionaries commit, and `gzip -9n` the first two. Keep the README as `LICENSE-en_US.txt`, with the source commit added at the top. Copy go-hunspell's `NOTICE` and `COPYING.MPL` as `LICENSE-go-hunspell.txt` (both, NOTICE first), with its source URL and version at the top. Write `extra.txt`, one word per line, sorted: common chat and software words the dictionary lacks. It must include `repo repos config configs async rollout backend frontend standup lol thx ok café auth permalink autocomplete unreads unicode workspace workspaces timestamp timestamps Kubernetes Slack`.
- [ ] **Step 2: Write the failing tests**

```go
func TestBundledEnglish(t *testing.T) {
	c, wordErr, err := Load("en_US", "")
	if err != nil || wordErr != nil { t.Fatal(err, wordErr) }
	for _, w := range strings.Fields("hello walked don't don’t Monday well-known repo Repo config café workspace's") {
		if !c.Spell(w) { t.Errorf("%q flagged", w) }
	}
	for _, w := range strings.Fields("helo recieve teh definately seperate") {
		if c.Spell(w) { t.Errorf("%q accepted", w) }
	}
}
```

  Also write, each using `t.TempDir()`:
  - `TestUserWords`: a file containing `flumox` makes `flumox` and `Flumox` correct.
  - `TestMissingUserWordsIsFine`: a path that does not exist gives nil errors.
  - `TestUnreadableUserWordsStillChecks`: a directory as `wordFile` gives a non-nil `wordErr`, a nil `err` and a working checker.
  - `TestDictionaryByPath`: a tiny `xx.aff` (`SET UTF-8`) and `xx.dic` (`1\nblorp\n`) load by path without extension; `blorp` is correct and `hello` is not.
  - `TestDictionaryByName`: the same files found through `t.Setenv("DICPATH", dir)` and the name `xx`.
  - `TestLatin1Dictionary`: `SET ISO8859-1` with the bytes `caf\xe9`; `café` is correct and `cafe` is not.
  - `TestMissingDictionary`: `Load("zz_ZZ", "")` errors, and the message contains `zz_ZZ`.
- [ ] **Step 3:** Run `go test ./internal/spell`. Expected: FAIL, `undefined: Load`.
- [ ] **Step 4: Implement.** Embed `data`. `en_US` always uses the bundled copy through `OpenBytes`; anything else goes through `gohunspell.Find` and `Open`. Add `extra.txt` only when the language starts with `en`, and the user's words always, both as `gohunspell.WordList`s.
- [ ] **Step 5:** Run `go test ./internal/spell`. Expected: PASS.
- [ ] **Step 6:** Add `github.com/gammons/slk/internal/spell` to `tuiBannedImports`. Add both licence files to the GoReleaser `archives.files` list, and to `nfpms.contents` under `/usr/share/doc/slk/`. Run `go test ./internal/ui -run Boundary\|ThroughCore`. Expected: PASS.
- [ ] **Step 7:** Commit: `feat(spell): Hunspell checker with bundled US English`

---

### Task 4: Background answers

**Files:** Create `internal/spell/async.go`, `internal/spell/async_test.go`. Modify `internal/core/ports.go`

**Interfaces — Produces:**

```go
// in internal/core
// SpellService says which words to underline. Misspelled is called while
// drawing, so it never blocks: a word not checked yet is reported false,
// and the TUI is told to draw again once it has been.
type SpellService interface { Misspelled(word string) bool }

// in internal/spell
type Async struct { /* ... */ }
var _ core.SpellService = (*Async)(nil)
func NewAsync(spell func(string) bool, checked func()) *Async
```

- [ ] **Step 1: Write the failing tests** (use `testing/synctest`):
  - `TestAsyncAnswersAfterChecking`: the first `Misspelled("helo")` is false; after `synctest.Wait()` it is true, and `checked` ran once.
  - `TestAsyncChecksEachWordOnce`: ask for one word 100 times before and after it is answered; `spell` ran once.
  - `TestAsyncNeverBlocks`: with `spell` blocked on a channel, 5,000 different words can be asked about and all return false; after the channel is released, all are answered.
  - `TestAsyncCallsCheckedUnlocked`: a `checked` that itself calls `Misspelled` does not deadlock.
- [ ] **Step 2:** Run `go test ./internal/spell -run Async`. Expected: FAIL, `undefined: NewAsync`.
- [ ] **Step 3: Implement.** One mutex guards a `memcache` of answers (limit 50,000, one unit each) and the pending words. `Misspelled` queues an unknown word and starts the worker if none is running. The worker takes every pending word, checks them without the lock, stores the answers, calls `checked` without the lock, and exits when nothing is pending. So an idle checker has no goroutine and needs no `Close`.
- [ ] **Step 4:** Run `go test ./internal/spell -race`. Expected: PASS.
- [ ] **Step 5:** Commit: `feat(spell): check words in the background`

---

### Task 5: Settings

**Files:** Modify `internal/config/config.go`, `internal/config/config_test.go`, `wiki/Configuration.md`

**Interfaces — Produces**, on `config.Compose`:

```go
Spellcheck          bool     `toml:"spellcheck"`
SpellcheckLanguages []string `toml:"spellcheck_languages"`
SpellcheckUnderline string   `toml:"spellcheck_underline"` // "curly" or "plain"
```

- [ ] **Step 1: Write failing tests** with `loadConfigString`: an empty config gives `false`, `["en_US"]`, `"curly"`; `spellcheck_languages = []` gives `["en_US"]`; `" Plain "` gives `"plain"`; `"wavy"` gives `"curly"`; `["~/d/de_DE"]` has `~` expanded; `["en_US", "de_DE"]` is kept as is (Task 7 reports it).
- [ ] **Step 2:** Run `go test ./internal/config -run Spellcheck`. Expected: FAIL to compile.
- [ ] **Step 3: Implement** in `Default` and `Load`, following how `SortChannels` is normalised and using `expandHome`. Set the default languages in `Load`, not only in `Default`, so an explicit empty list gets them too.
- [ ] **Step 4:** Run `go test ./internal/config`. Expected: PASS.
- [ ] **Step 5:** Document the three settings under `[compose]` in `wiki/Configuration.md`, using the spec's comments. Add: the word file `~/.config/slk/dictionary.txt` (one word per line, read at startup); installing a Hunspell package for other languages; that Chinese and Japanese are not checked; and `plain` for terminals without curly underlines.
- [ ] **Step 6:** Commit: `feat(config): composer spellcheck settings`

---

### Task 6: Draw the underlines

**Files:** Create `internal/ui/compose/spell.go`, `internal/ui/compose/spell_test.go`. Modify `internal/ui/compose/model.go`

**Interfaces**
- Consumes: `words.Split`, `core.SpellService`
- Produces: `func (m *Model) SetSpelling(svc core.SpellService, plain bool)`; nil turns it off.

Internal pieces, named so the tests can reach them:

```go
// wrapRunes is a copy of bubbles textarea's unexported wrap (v2.1.0).
func wrapRunes(runes []rune, width int) [][]rune
// cellSpan is part of a word on one wrapped row; Row counts from the
// top of the text, Start and End are display columns.
type cellSpan struct { Row, Start, End int; Text string }
func wordCells(text string, width int, ws []words.Word) []cellSpan
```

- [ ] **Step 1: Write the failing tests.** `fakeSpell` is a `map[string]bool` implementing `core.SpellService`. `underlined(view string) []string` parses the SGR sequences and returns each run of underlined text.
  - `TestWrapRunesMatchesTextarea`: 2,000 seeded random texts (ASCII words, `日本`, `🎉`, `👨‍👩‍👧`, `café`, a 34-letter word, runs of spaces, newlines) at widths 8–47. Compare the wrapped rows, right-trimmed, with a real textarea tall enough to show all of them.
  - `TestUnderlinesMisspelledWords`: `"helo there wrold ok"`, unfocused, gives exactly `helo` and `wrold`.
  - `TestWordAtCursorIsNotMarked`: focused with the cursor at the end of `"helo wrold"` gives only `helo`; after typing a space, both; unfocused, both.
  - `TestUnderlineFollowsWrapAndScroll`: 40 lines each containing `helo`, scrolled to the bottom: one underline per visible row that has one. Then `SetWidth` to a narrower width and check again.
  - `TestWordSplitAcrossRows`: a misspelled word wider than the box is underlined on each row; the parts join up to the word.
  - `TestWideCharactersBeforeWord`: `"日本 🎉 helo"` gives exactly `helo`.
  - `TestSpellingChangesOnlyStyle`: `ansi.Strip` of the view is the same with and without spelling, and with a nil service the raw view is byte-identical to before.
  - `TestUnderlineStyle`: curly output contains `4:3`; plain output contains neither `4:3` nor `58;`.
  - `TestWorkspaceNamesAreAccepted`: after `SetUsers` with `Grant Ammnos` / `gammnos`: `grant`, `Ammnos`, `Ammnos's`, `Ammnos’s` and `gammnos` are not marked. After `SetUsers` with other people, `Ammnos` is.
  - `TestSlowCheckerDoesNotBlockView`: use a real `spell.Async` whose check blocks; `View` of a 40,000-character draft returns, and nothing is marked.
- [ ] **Step 2:** Run `go test ./internal/ui/compose -run 'Wrap|Underline|Spell|Cursor|Names|Wide'`. Expected: FAIL to compile.
- [ ] **Step 3: Implement.**
  - Keep the state behind a pointer on `Model`, because `View` has a value receiver. It holds the service, the style, the split words for the last text, and the accepted names.
  - `SetUsers` only marks the names stale; the next draw rebuilds them from every letter run in `DisplayName` and `Username`, lowercased. Compare a word lowercased, with a trailing `'s` or `’s` removed.
  - In `View`, pass `m.input.View()` through a new `drawSpelling(view string, bg color.Color, focused bool) string` before the wrapper style is applied. Return the view unchanged when there is no service or nothing to mark.
  - Skip the word where `Start <= cursorPosition() <= End` when focused.
  - Visible rows start at `m.input.ScrollYOffset()`, read after `View`.
  - Before styling, check that `ansi.Strip(ansi.Cut(row, Start, End))` equals `Text`; if not, skip that span.
  - Style with `lipgloss.StyleRanges`. It replaces the range's style, so set foreground `styles.TextPrimary`, background `bg` and the underline. Curly also sets `UnderlineColor(styles.Error)`. Plain must not set a colour: older terminals misread the colour code as other attributes.
- [ ] **Step 4:** Run `go test ./internal/ui/compose ./internal/ui`. Expected: PASS, with no golden changes.
- [ ] **Step 5:** Commit: `feat(compose): underline misspelled words`

---

### Task 7: Load it and connect it

**Files:** Create `cmd/slk/spell.go`, `cmd/slk/spell_test.go`, `internal/ui/reducer_spell.go`, `internal/ui/reducer_spell_test.go`. Modify `internal/ui/msgs.go`, `internal/ui/app.go`, `cmd/slk/main.go`, `cmd/slk/matrix.go`

**Interfaces — Produces:**

```go
// internal/ui
SpellReadyMsg   struct { Service core.SpellService; Plain bool }
SpellCheckedMsg struct{} // new answers: draw again
SpellProblemMsg struct { Text string }

// cmd/slk
type spellLoader func(language, wordFile string) (*spell.Checker, error, error)
func startSpellcheck(c config.Compose, wordFile string, load spellLoader, send func(tea.Msg))
```

- [ ] **Step 1: Write failing UI tests:**
  - `SpellReadyMsg` through `Update` makes both `a.compose` and `a.threadCompose` underline a word the fake service flags.
  - `SpellCheckedMsg` is handled and returns no command.
  - `SpellProblemMsg` shows its text as a toast when nothing is loading. While `a.bootstrap` is loading it shows none and returns a command that delivers the same message again; after loading ends, that shows the toast.
- [ ] **Step 2: Write failing `cmd/slk` tests** (use `synctest`):
  - Off: the loader is never called and nothing is sent.
  - On: `SpellReadyMsg` is sent with `Plain` matching the config.
  - A load error sends only `SpellProblemMsg{"Spellcheck is off: <error>"}`.
  - A word-file error sends `SpellReadyMsg` and then `SpellProblemMsg{"Couldn't read dictionary.txt: <error>"}`.
  - Two languages: the loader is not called, and the problem is `"Spellcheck is off: only one language is supported for now"`.
  - A loader that never returns: after 10 seconds, `"Spellcheck is off: the <language> dictionary took too long to load"`; if it finishes later, nothing more is sent.
- [ ] **Step 3:** Run `go test ./internal/ui ./cmd/slk -run Spell`. Expected: FAIL to compile.
- [ ] **Step 4: Implement.** Register `reduceSpell` beside `reduceTheme`. The retry while loading is a one-second `tea.Tick`. `startSpellcheck` returns at once and does its work in a goroutine; it also logs problems through `debuglog.General`. The `Async`'s `checked` sends `SpellCheckedMsg`. Call it right after `tea.NewProgram` in `main.go` and `matrix.go` with `filepath.Join(xdgConfig(), "dictionary.txt")` and `spell.Load`. Demo mode does not call it.
- [ ] **Step 5:** Run `go test ./internal/ui ./cmd/slk -race`, then again with `-tags goolm,sqlite_fts5`. Expected: PASS.
- [ ] **Step 6:** Commit: `feat: load the composer spellchecker at startup`

---

### Task 8: Docs and a look at the real thing

**Files:** Modify `wiki/Features.md`, `AGENTS.md`

- [ ] **Step 1:** Add spellcheck to the composer section of `wiki/Features.md`. In `AGENTS.md`, add `internal/spell` to the architecture list, and helper rows for `words.Split`, `spell.Load`, `spell.Async` / `core.SpellService`, `(*compose.Model).SetSpelling`, and `wrapRunes` / `wordCells`. Add the `underlined` test helper to the test helper table.
- [ ] **Step 2:** Run the full checks: `go build ./...`, `go vet ./...`, `go test ./... -race`, the same with `-tags goolm,sqlite_fts5`, `golangci-lint run`, `gofmt -l .`, `nix build .#default`. Expected: all pass, and `gofmt` prints nothing.
- [ ] **Step 3:** Commit: `docs: composer spellcheck`
- [ ] **Step 4:** Ask Grant to run the branch with `spellcheck = true` in Ghostty under tmux, and check: squiggles are visible and red, the colour reads well on his theme, the word being typed is unmarked, and the thread composer works too. Automated tests cannot show how it looks. Do not open the PR before he confirms.
