package messages

import (
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// Formatting characters inside code are the code's own: a path like ~/x
// twice on a line used to lose both tildes and strike out everything
// between them.
func TestCode_FormattingCharactersStayLiteral(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"tildes in two code spans", "keep `~/a/b` and `c`, then `cp x ~/d`", "keep ~/a/b and c, then cp x ~/d"},
		{"tildes in one code span", "`cp ~/a ~/b`", "cp ~/a ~/b"},
		{"asterisks", "`a*b*c` and `ls *.go *.md`", "a*b*c and ls *.go *.md"},
		{"underscores", "`_a_` and `_b`, `c_`", "_a_ and _b, c_"},
		{"tilde in code, tilde outside", "about ~5 of `~/x`", "about ~5 of ~/x"},
		{"code block", "```cp ~/a ~/b\nls *.go *.md\n_x_ `y` ```", "cp ~/a ~/b\nls *.go *.md\n_x_ `y`"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := readAs(RenderSlackMarkdown(tc.in, nil, nil)); got != tc.want {
				t.Errorf("RenderSlackMarkdown(%q) reads\n%q, want\n%q", tc.in, got, tc.want)
			}
		})
	}
}

// Code may itself be inside a styled run. Strikethrough draws rune by
// rune, which used to cut the code's color sequence into visible text.
func TestCode_InsideAStyledRun(t *testing.T) {
	for _, tc := range []struct{ in, want, code string }{
		{"~drop `old_cmd -f` now~", "drop old_cmd -f now", "old_cmd -f"},
		{"*run `make *` first*", "run make * first", "make *"},
		{"_see `a_b` too_", "see a_b too", "a_b"},
	} {
		got := RenderSlackMarkdown(tc.in, nil, nil)
		if plain := readAs(got); plain != tc.want {
			t.Errorf("RenderSlackMarkdown(%q) reads %q, want %q", tc.in, plain, tc.want)
		}
		opening, _, _ := strings.Cut(codeStyle().Render("X"), "X")
		if !strings.Contains(got, opening+tc.code) {
			t.Errorf("RenderSlackMarkdown(%q) = %q, want %q in the code style", tc.in, got, tc.code)
		}
	}
}

// The code's own styling ends in a reset, which must not end the run
// around it.
func TestCode_StyledRunContinuesAfterCode(t *testing.T) {
	for in, style := range map[string]lipgloss.Style{
		"*bold `x` word*":   boldStyle(),
		"_italic `x` word_": italicStyle(),
		"~struck `x` word~": strikethroughStyle(),
	} {
		got := RenderSlackMarkdown(in, nil, nil)
		want := ReapplyBgAfterResets(style.Render(" word"), BgANSI()+FgANSI())
		if !strings.Contains(got, want) {
			t.Errorf("RenderSlackMarkdown(%q) = %q, want the words after the code styled as %q", in, got, want)
		}
	}
}

// A message may contain any character, including the ones that stand in
// for code.
func TestCode_StandInCharacterInTheMessage(t *testing.T) {
	in := "a\U00100000b `x` c\U00100001d `y`"
	want := "a\U00100000b x c\U00100001d y"
	if got := readAs(RenderSlackMarkdown(in, nil, nil)); got != want {
		t.Errorf("RenderSlackMarkdown(%q) reads %q, want %q", in, got, want)
	}
}

// What Slack itself marks up inside code still works.
func TestCode_LinksAndEntitiesStillResolve(t *testing.T) {
	in := "`curl <https://example.com/~me/a~b> &amp;&amp; ls ~/x`"
	want := "curl https://example.com/~me/a~b && ls ~/x"
	if got := readAs(RenderSlackMarkdown(in, nil, nil)); got != want {
		t.Errorf("RenderSlackMarkdown(%q) reads %q, want %q", in, got, want)
	}
}

// readAs is s as read on screen: no styling, no padding, no blank
// lines around a code block.
func readAs(s string) string {
	var out []string
	for _, line := range strings.Split(ansi.Strip(s), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}
