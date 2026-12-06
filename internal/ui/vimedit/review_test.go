package vimedit

import (
	"math/rand"
	"testing"
)

// Cases from the review of gammons/slk#588, checked against vim.
func TestReviewCases(t *testing.T) {
	cases := []struct {
		name, from, keys, want string
		mode                   Mode
	}{
		// Text objects on an empty buffer or an empty last line must not
		// crash, and do nothing.
		{"di( on empty buffer", "|", "di(", "|", Normal},
		{"da[ on empty buffer", "|", "da[", "|", Normal},
		{"di{ on empty last line", "abc\n|", "di{", "abc\n|", Normal},
		{"ci( on empty buffer fails, like vim", "|", "ci(", "|", Normal},

		// Cursor on the closing bracket is inside that pair.
		{"di( on )", "(abc|)", "di(", "(|)", Normal},
		{"di( on inner )", "(a (b|) c)", "di(", "(a (|) c)", Normal},
		{"da( on inner )", "(a (b|) c)", "da(", "(a | c)", Normal},

		// cw changes to the end of the current word only.
		{"cw mid-word", "a|b cd", "cwX<esc>", "a|X cd", Normal},
		{"cW mid-word", "a|b.c d", "cWX<esc>", "a|X d", Normal},
		{"cw on word end", "fo|o bar", "cwX<esc>", "fo|X bar", Normal},
		{"2cw", "|ab cd ef", "2cwX<esc>", "|X ef", Normal},
		{"cw on one-char word", "a |b c", "cwX<esc>", "a |X c", Normal},

		// The last character of the buffer is a one-character range.
		{"de on last char", "fo|o", "de", "f|o", Normal},
		{"ce on last char", "fo|o", "ceX<esc>", "fo|X", Normal},
		{"cw on last char", "fo|o", "cwX<esc>", "fo|X", Normal},
		{"e on last char stays", "fo|o", "e", "fo|o", Normal},

		// Counts on text objects.
		{"d2aw", "|one two three", "d2aw", "|three", Normal},
		{"d3aw", "|one two three four", "d3aw", "|four", Normal},
		{"d2iw", "|one two three", "d2iw", "|two three", Normal},
		{"d2i(", "(a (b|c) d)", "d2i(", "(|)", Normal},
		{"d2a(", "x(a (b|c) d)y", "d2a(", "x|y", Normal},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var e Editor
			text, _, _ := parseState(t, c.from)
			e.Reset(text)
			got, mode := drive(t, &e, c.from, c.keys)
			if got != c.want || mode != c.mode {
				t.Errorf("%q + %q = %q (mode %d), want %q (mode %d)", c.from, c.keys, got, mode, c.want, c.mode)
			}
		})
	}
}

// An insert the engine did not open (the app's own i, which enters
// insert mode without asking the engine) is still what . repeats.
func TestRepeatInsertOpenedOutsideEngine(t *testing.T) {
	var e Editor
	e.Reset("")
	// The app's i, then typing "hello": the engine never sees it start.
	r := e.EndInsert("hello", 0, 5)
	if r.Text != "hello" || r.Col != 4 {
		t.Fatalf("EndInsert = %q col %d, want hello col 4", r.Text, r.Col)
	}
	r = e.Key(".", r.Text, r.Row, r.Col)
	if want := "hellhelloo"; r.Text != want {
		t.Errorf(". after an outside insert = %q, want %q", r.Text, want)
	}

	// After an earlier engine change, . must repeat the newer insert.
	e.Reset("abc")
	r = e.Key("x", "abc", 0, 0)  // last change: x
	r = e.EndInsert("Zbc", 0, 1) // app i at 0, typed Z
	r = e.Key(".", r.Text, r.Row, r.Col)
	if want := "ZZbc"; r.Text != want {
		t.Errorf(". after x then an outside insert = %q, want %q", r.Text, want)
	}
}

// Random key sequences on random buffers never panic.
func TestRandomKeysDoNotPanic(t *testing.T) {
	alphabet := []string{"h", "j", "k", "l", "w", "b", "e", "W", "B", "E", "0", "^", "$", "g", "G", "{", "}", "%",
		"f", "t", "F", "T", ";", ",", "d", "c", "y", "u", "U", "~", "i", "a", "I", "A", "o", "O", "x", "X", "D", "C",
		"s", "S", "Y", "r", "J", "p", "P", ".", "2", "3", "(", ")", "[", "]", "{", "<", ">", "\"", "'", "`",
		"esc", "ctrl+r", "backspace", "left", "right", " "}
	texts := []string{"", "\n", "\n\n", "a", "(", ")", "()", "(a (b) c)", "foo bar\nbaz\n", "x\n\n(y]\n", "\"q\" 'r'", "  \t "}
	rng := rand.New(rand.NewSource(588))
	for i := 0; i < 20000; i++ {
		var e Editor
		text := texts[rng.Intn(len(texts))]
		e.Reset(text)
		b := newBuf(text, 0, 0)
		row, col := b.rowCol(rng.Intn(len(b.t) + 1))
		var seq []string
		func() {
			defer func() {
				if p := recover(); p != nil {
					t.Fatalf("panic %v on %q at %d:%d after %q", p, text, row, col, seq)
				}
			}()
			for j := 0; j < 12; j++ {
				k := alphabet[rng.Intn(len(alphabet))]
				seq = append(seq, k)
				r := e.Key(k, text, row, col)
				text, row, col = r.Text, r.Row, r.Col
				if r.Mode == Insert {
					r = e.EndInsert(text, row, col)
					text, row, col = r.Text, r.Row, r.Col
				}
			}
		}()
	}
}
