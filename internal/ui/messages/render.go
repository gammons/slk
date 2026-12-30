package messages

import (
	"fmt"
	"image/color"
	"io"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	bubblesansi "github.com/gammons/slk/internal/bubbles/ansi"
	"github.com/gammons/slk/internal/bubbles/entrylist"
	emojiutil "github.com/gammons/slk/internal/emoji"
	imgpkg "github.com/gammons/slk/internal/image"
	"github.com/gammons/slk/internal/linkscheme"
	"github.com/gammons/slk/internal/slackurl"
	"github.com/gammons/slk/internal/ui/styles"
)

var (
	// Slack formatting patterns. italic is NOT a regex because Go's
	// RE2 doesn't support lookahead/lookbehind, and the correct
	// "intra-word `_` is literal" rule needs to know what's on either
	// side of the delimiter. See renderItalics below.
	boldRe          = regexp.MustCompile(`\*([^*\n]+)\*`)
	strikethroughRe = regexp.MustCompile(`~([^~\n]+)~`)
	inlineCodeRe    = regexp.MustCompile("`([^`\n]+)`")
	codeBlockRe     = regexp.MustCompile("(?s)```(.+?)```")
	longFenceRe     = regexp.MustCompile("`{4,}")

	// Slack link patterns: <url|label> or <url>.
	// linkWithLabelRe matches URLs whose scheme is in linkscheme (http(s),
	// ftp(s), sftp, ssh, file, tel, and mailto: addresses, which Slack
	// auto-linkifies from typed emails into <mailto:X|X> form). The scheme
	// allowlist means we do NOT match javascript:/data: targets, channel
	// mentions <#CHANNEL_ID|name>, group mentions <!subteam^...|@team>, or
	// other Slack-internal angle-bracket forms — those are handled by
	// dedicated regexes below.
	linkWithLabelRe = regexp.MustCompile(`<((?:` + linkscheme.Alternation + `)[^|>]+)\|([^>]+)>`)
	linkBareRe      = regexp.MustCompile(`<((?:` + linkscheme.Alternation + `)[^>]+)>`)

	// Slack user/channel mentions: <@U1234> <#C1234|channel-name>
	userMentionRe = regexp.MustCompile(`<@([A-Z0-9]+)>`)
	// channelMentionRe matches both wire forms Slack accepts:
	//   <#CHANNELID>          — bare ID (sometimes emitted by other clients,
	//                           and what we used to emit ourselves)
	//   <#CHANNELID|name>     — ID with embedded display name
	// Group 1 is the ID; group 2 (optional) is the embedded name. When
	// group 2 is empty we fall back to the channelNames map and finally
	// to "channel" so the user sees something readable rather than the
	// raw <#CID> token.
	channelMentionRe = regexp.MustCompile(`<#([A-Z0-9]+)(?:\|([^>]+))?>`)

	// Slack date tokens: <!date^TIMESTAMP^FORMAT|FALLBACK> (Slack's
	// canonical wire form is |FALLBACK|LINK; some senders use a
	// caret-form ^LINK instead). Common in bot/unfurl content
	// (Linear, Jira, GitHub, calendar apps). Group 1 is the body
	// between <!date^ and >; renderDateToken expands the FORMAT
	// string in the local timezone, falling back to FALLBACK on
	// malformed input.
	dateTokenRe = regexp.MustCompile(`<!date\^([^>]*)>`)

	// Slack escapes &, <, > in user-typed text per
	// https://api.slack.com/reference/surfaces/formatting#escaping.
	// We decode AFTER all markup regexes (which consume legitimate
	// <...> markers) so escaped user input doesn't get reinterpreted
	// as Slack markup. Using a NewReplacer rather than html.UnescapeString
	// to avoid decoding entities Slack does not produce.
	slackEntityDecoder = strings.NewReplacer(
		"&lt;", "<",
		"&gt;", ">",
		"&amp;", "&",
	)
)

// Render styles -- functions that read current theme colors so they
// update correctly when the theme changes.
//
// Inline styles (bold, italic, link, mention) intentionally omit
// .Background() -- the outer MessageText style provides the background.
// They DO set Foreground(TextPrimary) explicitly: lipgloss emits an
// ANSI reset (\x1b[m) at the end of each styled span which clears the
// surrounding foreground, so without an explicit fg the styled text
// would render in the terminal's default foreground (often light gray)
// instead of the theme's text color. This is especially visible on
// light-background themes (e.g. Slack Default) with italic system
// messages like "has joined the channel".
// Code styles use styles.Surface (a different bg) so they keep their own.
func boldStyle() lipgloss.Style {
	return lipgloss.NewStyle().Bold(true).Foreground(styles.TextPrimary)
}
func italicStyle() lipgloss.Style {
	return lipgloss.NewStyle().Italic(true).Foreground(styles.TextPrimary)
}
func strikethroughStyle() lipgloss.Style {
	return lipgloss.NewStyle().Strikethrough(true).Foreground(styles.TextPrimary)
}
func codeStyle() lipgloss.Style {
	return lipgloss.NewStyle().
		Foreground(styles.Warning).
		Background(styles.Surface)
}
func codeBlockStyle() lipgloss.Style {
	return lipgloss.NewStyle().
		Foreground(styles.Warning).
		Background(styles.Surface).
		Padding(0, 1)
}
func linkStyle() lipgloss.Style {
	return lipgloss.NewStyle().
		Foreground(styles.Primary).
		Underline(true)
}
func mentionStyle() lipgloss.Style {
	return lipgloss.NewStyle().
		Foreground(styles.Primary).
		Bold(true)
}

// selfMentionStyle is mentionStyle for a mention that reaches the user.
func selfMentionStyle() lipgloss.Style {
	bg, fg := styles.SelfMentionColors()
	return lipgloss.NewStyle().
		Background(bg).
		Foreground(fg).
		Bold(true)
}

// SelfMentions is who "me" is when deciding whether a mention reaches
// the user: their user ID and the usergroups they belong to. The zero
// value (no UserID) matches nothing, so surfaces that never set it
// render every mention alike.
type SelfMentions struct {
	UserID string
	Groups map[string]bool // usergroup IDs the user is a member of
}

// InText reports whether text mentions the user directly, through
// @here/@channel/@everyone, or through one of their usergroups. It
// matches the forms renderInlineFormattingWith styles, so a message is
// highlighted exactly when one of its mentions is.
func (s SelfMentions) InText(text string) bool {
	if s.UserID == "" {
		return false
	}
	if strings.Contains(text, "<@"+s.UserID+">") || specialMentionRe.MatchString(text) {
		return true
	}
	for _, m := range usergroupMentionRe.FindAllStringSubmatch(text, -1) {
		if s.Groups[m[1]] {
			return true
		}
	}
	return false
}
func blockquoteStyle() lipgloss.Style {
	return lipgloss.NewStyle().
		Foreground(styles.TextMuted).
		BorderStyle(lipgloss.ThickBorder()).
		BorderLeft(true).
		BorderForeground(styles.TextMuted).
		PaddingLeft(1)
}

// RenderAttachments returns a styled string with one line per attachment,
// each prefixed with a [Image] or [File] marker followed by the URL. The
// whole line is wrapped in an OSC 8 hyperlink escape so it's clickable in
// modern terminals. Returns "" if there are no attachments.
//
// The filename is the link label; the raw URL is not shown (it's in
// the OSC 8 escape). Attachments with no name fall back to the URL.
//
// Output format per attachment:
//
//	[Image] photo.png
//
// Callers must pass the result through WordWrap before composing it into
// a width-bounded layout, since file URLs frequently exceed the panel
// content width.
func RenderAttachments(attachments []Attachment) string {
	if len(attachments) == 0 {
		return ""
	}
	lines := make([]string, 0, len(attachments))
	for _, a := range attachments {
		lines = append(lines, renderSingleAttachment(a))
	}
	return strings.Join(lines, "\n")
}

// renderSingleAttachment formats one attachment as the single-line
// "[Image] <name>" / "[File] <name>" form, with the name wrapped in an
// OSC 8 hyperlink to the URL. Falls back to the URL as label when the
// attachment has no name. The messages-pane image-rendering pipeline
// uses this when no inline renderer is available (ProtoOff, missing
// thumbs) and the thread pane uses it via RenderAttachments for all
// attachments.
func renderSingleAttachment(a Attachment) string {
	markerStyle := lipgloss.NewStyle().Foreground(styles.TextMuted).Bold(true)
	urlStyle := linkStyle()
	marker := "[File]"
	if a.Kind == "image" {
		marker = "[Image]"
	}
	label := a.Name
	if label == "" {
		label = a.URL
	}
	body := markerStyle.Render(marker) + " " + urlStyle.Render(label)
	return osc8Hyperlink(a.URL, body)
}

// osc8Hyperlink wraps the rendered label in an OSC 8 hyperlink escape so
// terminals that support it (alacritty >=0.11, kitty, iterm2, wezterm, foot,
// recent gnome-terminal) make `label` clickable. Terminals without OSC 8
// support display only the label (they ignore the escape sequence).
//
// The format is: ESC ] 8 ;; URL ESC \ LABEL ESC ] 8 ;; ESC \
//
// We use the BEL terminator (\x07) instead of ESC \ for compatibility with
// some terminals that mishandle the latter; both are valid per the spec.
func osc8Hyperlink(url, label string) string {
	return "\x1b]8;;" + url + "\x1b\\" + label + "\x1b]8;;\x1b\\"
}

// channelLinkURL is the internal address a rendered #channel mention
// carries. The App handles the slack:// scheme: it opens the channel in
// this workspace, asking to join when the user is not a member. The
// name travels along so a join can report the channel it is joining;
// it is not an authority, only a label.
func channelLinkURL(channelID, name string) string {
	q := url.Values{"id": {channelID}}
	if name != "" {
		q.Set("name", name)
	}
	return "slack://channel?" + q.Encode()
}

// DMLinkURL is slk's internal address for "open the DM with userID",
// what the link picker offers for an @user mention.
func DMLinkURL(userID string) string {
	return "slack://dm?" + url.Values{"id": {userID}}.Encode()
}

// deepLink is a slack:// token as the panes draw and offer it.
type deepLink struct {
	url   string // what a click or `o` opens
	text  string // the text drawn, still entity-escaped as on the wire
	label string // the wire label decoded, for the link picker ("" when none)
	kind  string // slackurl.DeepLink.Kind, "" when unparseable
}

// deepLinkTarget resolves the parts of a <slack://…|label> token. The
// target loses its &amp; escape (Go's query parser drops a pair holding
// ';', so the id would vanish). A channel link becomes the channelLinkURL
// a <#C|name> mention draws, carrying its name so an unjoined channel can
// be joined; every other kind keeps its own address, which the App opens
// in-app or refuses (it never reaches the OS).
//
// text is left escaped so it is decoded exactly once, wherever the
// caller decodes the rest of the line: decoded early, a label holding
// &lt;@U…&gt; would become a mention to the passes after it.
func deepLinkTarget(raw, label string, userNames, channelNames map[string]string) deepLink {
	decoded := slackEntityDecoder.Replace(label)
	dl := deepLink{
		url:   slackurl.DecodeDeepLink(raw),
		text:  slackurl.DeepLinkLabel(raw, label, slackurl.MapLookup(userNames), slackurl.MapLookup(channelNames)),
		label: decoded,
	}
	parsed, ok := slackurl.ParseDeepLink(raw)
	if !ok {
		return dl
	}
	dl.kind = parsed.Kind
	if parsed.Kind == "channel" && parsed.ID != "" {
		name := strings.TrimPrefix(decoded, "#")
		if name == "" {
			name = channelNames[parsed.ID]
		}
		dl.url = channelLinkURL(parsed.ID, name)
		if dl.label == "" && name != "" {
			dl.label = "#" + name
		}
	}
	return dl
}

// reapplyBgAfterResets post-processes ANSI text to re-apply a background
// color after every ANSI reset sequence (\033[0m). This prevents inline
// styled text (bold, link, mention) from clearing the outer background
// when their ANSI reset fires.
// WordWrap wraps text to the given width using lipgloss.Width() for
// measurement. This is critical because muesli/reflow/wordwrap uses
// go-runewidth internally, which miscounts VS16 variation selector emoji.
// lipgloss v2 uses clipperhouse/displaywidth which handles these correctly.
func WordWrap(s string, limit int) string {
	if limit <= 0 {
		return s
	}
	var result strings.Builder
	for i, line := range strings.Split(s, "\n") {
		if i > 0 {
			result.WriteByte('\n')
		}
		wrapLine(&result, line, limit)
	}
	return result.String()
}

// wrapLine wraps a single line at word boundaries using lipgloss.Width.
// Words wider than limit are hard-broken via ansi.Hardwrap so no output line
// exceeds the limit. Leaving an overlong line intact would cause the
// terminal to soft-wrap it on its own, which lipgloss height arithmetic
// can't see and which would push downstream layout (e.g. the thread
// compose box) over content above it.
func wrapLine(buf *strings.Builder, line string, limit int) {
	// Keep fitting lines byte-for-byte. The reflow below intentionally
	// normalizes overlong prose with strings.Fields; applying it here
	// would destroy code indentation and fragment ANSI-styled runs.
	if lipgloss.Width(line) <= limit {
		buf.WriteString(line)
		return
	}

	words := strings.Fields(line)
	if len(words) == 0 {
		return
	}

	var out strings.Builder
	currentWidth := 0
	writeWord := func(w string) {
		// w may itself be wider than limit; hard-break by display columns.
		// ansi.Hardwrap is ANSI-aware and grapheme-aware.
		wWidth := lipgloss.Width(w)
		if wWidth <= limit {
			out.WriteString(w)
			currentWidth = wWidth
			return
		}
		wrapped := ansi.Hardwrap(w, limit, false)
		out.WriteString(wrapped)
		// Track width of the trailing segment so a following word can
		// share its line if it fits.
		if nl := strings.LastIndexByte(wrapped, '\n'); nl >= 0 {
			currentWidth = lipgloss.Width(wrapped[nl+1:])
		} else {
			currentWidth = lipgloss.Width(wrapped)
		}
	}

	for i, word := range words {
		wordWidth := lipgloss.Width(word)
		if i == 0 {
			writeWord(word)
			continue
		}
		// +1 for the space before the word
		if currentWidth+1+wordWidth > limit {
			out.WriteByte('\n')
			writeWord(word)
		} else {
			out.WriteByte(' ')
			out.WriteString(word)
			currentWidth += 1 + wordWidth
		}
	}
	buf.WriteString(reopenOsc8Lines(out.String()))
}

// reopenOsc8Lines makes every line of a wrapped hyperlink carry its own
// OSC 8 open and close marker. ansi.Hardwrap leaves the original opener
// on the first segment and the closer on the last, so the middle rows
// have no marker of their own: ScanOsc8Spans cannot register them and a
// click falls through to the message. Reopening each row makes every
// wrapped segment a complete span, with the label - not the pane border
// or avatar gutter - as its columns.
func reopenOsc8Lines(s string) string {
	lines := strings.Split(s, "\n")
	carry := ""
	changed := false
	for i, line := range lines {
		start := carry
		active := osc8StateAfter(line, start)
		if start == "" && active == "" {
			continue
		}
		changed = true
		var b strings.Builder
		if start != "" {
			b.WriteString(osc8Open + start + "\x1b\\")
		}
		b.WriteString(line)
		if active != "" {
			b.WriteString("\x1b]8;;\x1b\\")
		}
		lines[i] = b.String()
		carry = active
	}
	if !changed {
		return s
	}
	return strings.Join(lines, "\n")
}

// osc8StateAfter returns the hyperlink open at the end of line, starting
// with active. An empty URL closes the link.
func osc8StateAfter(line, active string) string {
	rest := line
	for {
		i := strings.Index(rest, osc8Open)
		if i < 0 {
			return active
		}
		payload := rest[i+len(osc8Open):]
		st := strings.Index(payload, "\x1b\\")
		if st < 0 {
			return active
		}
		if payload[:st] == "" {
			active = ""
		} else {
			active = payload[:st]
		}
		rest = payload[st+2:]
	}
}

// ReapplyBgAfterResets re-emits style after every SGR reset in text. It
// delegates to bubblesansi.ReapplyAfterResets, which holds the one
// implementation and documents the style argument; new code, and anything
// under internal/bubbles, should call that directly.
func ReapplyBgAfterResets(text string, style string) string {
	return bubblesansi.ReapplyAfterResets(text, style)
}

var (
	cachedBgANSI              string
	cachedBgColor             color.Color
	cachedSolidBgANSI         string
	cachedSolidBgColor        color.Color
	cachedSidebarBgANSI       string
	cachedSidebarBgColor      color.Color
	cachedFgANSI              string
	cachedFgColor             color.Color
	cachedSidebarFgANSI       string
	cachedSidebarFgColor      color.Color
	cachedSidebarMutedFgANSI  string
	cachedSidebarMutedFgColor color.Color

	// cachedBgTransparent is the transparent switch the three bg caches
	// above were filled under: bgANSIFor(NoColor) depends on it.
	cachedBgTransparent bool

	// Selection-tint ANSI cache, focused/unfocused. Recomputed when
	// the underlying SelectionTintColor changes (via Apply()).
	cachedSelTintBgFocusedANSI    string
	cachedSelTintBgFocusedColor   color.Color
	cachedSelTintBgUnfocusedANSI  string
	cachedSelTintBgUnfocusedColor color.Color
)

// SelectionTintBgANSI returns the ANSI 24-bit bg escape for the current
// SelectionTintColor at the given focus state. Used by the messages and
// thread panels to repaint inner explicit-bg styles (Username, Timestamp,
// MessageText, RenderSlackMarkdown's reset-reapplications, etc.) so the
// tint reaches every cell of the selected row, not just the trailing
// whitespace and gutter.
func SelectionTintBgANSI(focused bool) string {
	c := styles.SelectionTintColor(focused)
	if focused {
		if c == cachedSelTintBgFocusedColor && cachedSelTintBgFocusedANSI != "" {
			return cachedSelTintBgFocusedANSI
		}
		cachedSelTintBgFocusedANSI = bgANSIFor(c)
		cachedSelTintBgFocusedColor = c
		return cachedSelTintBgFocusedANSI
	}
	if c == cachedSelTintBgUnfocusedColor && cachedSelTintBgUnfocusedANSI != "" {
		return cachedSelTintBgUnfocusedANSI
	}
	cachedSelTintBgUnfocusedANSI = bgANSIFor(c)
	cachedSelTintBgUnfocusedColor = c
	return cachedSelTintBgUnfocusedANSI
}

// RepaintBgToSelectionTint replaces every occurrence of the theme
// background SGR parameters in s with the SelectionTintColor parameters.
// Used to rebuild a selected-message variant from a rendered "normal"
// message string without re-running the full render pipeline.
//
// Inner styles like Username/Timestamp/MessageText set Background(styles.Background)
// explicitly, and RenderSlackMarkdown emits BgANSI()+FgANSI() after every
// \x1b[m reset to avoid dark patches around inline-styled spans. Those
// theme-bg escapes show through as dark cells on the tinted row unless
// we substitute them. styles.Surface (used by code blocks) is intentionally
// untouched — code blocks keep their distinct surface background even on
// a selected row.
//
// Implementation note: lipgloss/v2 combines multiple SGR codes into a
// single escape sequence (e.g. "\x1b[1;38;2;R;G;B;48;2;R;G;Bm" for
// bold + fg + bg), so the substitution must reach the bg parameter
// even when it's bundled with other attributes. We delegate to
// substituteBgSGR, which is grammar-aware: it walks each SGR sequence
// and substitutes only complete bg tokens. Grammar awareness also
// makes ANSI 16 bg params like "40" safe to substitute — a naive
// substring replacement would collide with literal digits in content
// and with 256-color sub-arguments such as "38;5;40".
//
// With the transparent background on, the base spans carry no bg token
// at all, and a reset drops the row back to the default background. So
// the default-bg escape ("49", from BgANSI) is swapped for the tint, and
// the tint is also put at the start and after every reset.
func RepaintBgToSelectionTint(s string, focused bool) string {
	return repaintBg(s, SelectionTintBgANSI(focused))
}

// RepaintBgToMentionTint is RepaintBgToSelectionTint for the
// highlight of a message that mentions the user.
func RepaintBgToMentionTint(s string) string {
	return repaintBg(s, MentionTintBgANSI())
}

// MentionTintBgANSI returns the background ANSI for a row that mentions
// the user.
func MentionTintBgANSI() string {
	return bgANSIFor(styles.MentionHighlightBg())
}

// MarginBgANSI returns the background for the blank cells a sixel
// avatar's cursor advance leaves right of and below the image: the
// selected row's tint, a mention row's tint, or the theme background.
func MarginBgANSI(selected, focused, mentionsSelf bool) string {
	if selected {
		return SelectionTintBgANSI(focused)
	}
	if mentionsSelf {
		return MentionTintBgANSI()
	}
	return BgANSI()
}

// repaintBg is RepaintBgToSelectionTint for any tint, given as its bg
// ANSI escape (bgANSIFor).
func repaintBg(s, tint string) string {
	from := bgSGRParams(BgANSI())
	to := bgSGRParams(tint)
	if from == "" || from == to {
		return s
	}
	s = substituteBgSGR(s, from, to)
	if styles.TransparentBackground() {
		s = tint + bubblesansi.ReapplyAfterResets(s, tint)
	}
	return s
}

// bgSGRParams strips the "\x1b[" prefix and "m" suffix from a bg ANSI
// escape, returning just the parameter substring (e.g. "48;2;26;26;46").
// Returns "" if the input doesn't have the expected framing.
func bgSGRParams(ansi string) string {
	const prefix = "\x1b["
	const suffix = "m"
	if !strings.HasPrefix(ansi, prefix) || !strings.HasSuffix(ansi, suffix) {
		return ""
	}
	return ansi[len(prefix) : len(ansi)-len(suffix)]
}

// substituteBgSGR walks s, finds every SGR sequence (\x1b[...m), tokenizes
// its parameter list with awareness of extended-color groups (38;5;N,
// 38;2;R;G;B, 48;5;N, 48;2;R;G;B), and substitutes any bg-token whose
// stringified form equals from with to. Non-SGR text and SGR sequences
// that don't contain a matching bg token are passed through unchanged.
//
// Grammar awareness matters because a bg token can be a single param
// ("40"–"47", "100"–"107") that may otherwise collide with arbitrary
// digit substrings — both inside non-SGR content and as arguments to
// 256-color FG codes like "38;5;40". Splitting on ";" without grammar
// knowledge would corrupt those.
//
// If from == to the input is returned unchanged.
func substituteBgSGR(s, from, to string) string {
	if from == "" || from == to {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	i := 0
	for i < len(s) {
		start := strings.Index(s[i:], "\x1b[")
		if start < 0 {
			b.WriteString(s[i:])
			break
		}
		// Copy plain text before the escape verbatim.
		b.WriteString(s[i : i+start])
		seqStart := i + start
		// Find the terminating 'm'. SGR parameters are digits and ';';
		// anything else (e.g. another '\x1b') means this isn't a well-formed
		// SGR sequence and we bail back to plain copy.
		j := seqStart + 2
		for j < len(s) && s[j] != 'm' {
			c := s[j]
			if c != ';' && (c < '0' || c > '9') {
				break
			}
			j++
		}
		if j >= len(s) || s[j] != 'm' {
			// Not an SGR; copy "\x1b[" and continue scanning past it.
			b.WriteString("\x1b[")
			i = seqStart + 2
			continue
		}
		// s[seqStart+2:j] is the param list, s[j] == 'm'.
		params := splitSGRParams(s[seqStart+2 : j])
		out := make([]string, 0, len(params))
		for _, p := range params {
			if p.isBg && p.text == from {
				out = append(out, to)
			} else {
				out = append(out, p.text)
			}
		}
		b.WriteString("\x1b[")
		b.WriteString(strings.Join(out, ";"))
		b.WriteString("m")
		i = j + 1
	}
	return b.String()
}

// sgrParam is one logical SGR parameter. For extended-color groups
// (38;5;N, 38;2;R;G;B, 48;5;N, 48;2;R;G;B) text contains the joined
// form (e.g. "48;5;40" or "48;2;26;26;46") and isBg is true for any
// bg variant. For single parameters text is just the number (e.g.
// "40", "1", "31") and isBg is true only when the number is in the
// basic bg range (40–47, 100–107).
type sgrParam struct {
	text string
	isBg bool
}

// splitSGRParams tokenizes an SGR parameter list with awareness of
// extended-color sub-sequences so a "40" appearing as an argument to
// "38;5" is not mistaken for a standalone bg-black token.
func splitSGRParams(params string) []sgrParam {
	if params == "" {
		return nil
	}
	parts := strings.Split(params, ";")
	out := make([]sgrParam, 0, len(parts))
	for i := 0; i < len(parts); i++ {
		p := parts[i]
		switch p {
		case "38", "48":
			isBg := p == "48"
			// Look ahead for "5;N" or "2;R;G;B".
			if i+1 < len(parts) {
				switch parts[i+1] {
				case "5":
					if i+2 < len(parts) {
						out = append(out, sgrParam{
							text: strings.Join(parts[i:i+3], ";"),
							isBg: isBg,
						})
						i += 2
						continue
					}
				case "2":
					if i+4 < len(parts) {
						out = append(out, sgrParam{
							text: strings.Join(parts[i:i+5], ";"),
							isBg: isBg,
						})
						i += 4
						continue
					}
				}
			}
			// Malformed — treat as a bare param so we don't drop data.
			out = append(out, sgrParam{text: p, isBg: false})
		default:
			out = append(out, sgrParam{
				text: p,
				isBg: isBasicBgParam(p),
			})
		}
	}
	return out
}

// isBasicBgParam reports whether s is a single SGR parameter representing
// a basic 16-color background ("40"–"47" or "100"–"107") or the default
// background ("49", what BgANSI is with the transparent background on).
func isBasicBgParam(s string) bool {
	switch s {
	case "40", "41", "42", "43", "44", "45", "46", "47", "49",
		"100", "101", "102", "103", "104", "105", "106", "107":
		return true
	}
	return false
}

// bgANSIFor returns the ANSI background-color escape for c.
// For ansi.BasicColor it emits the native 16-color SGR (\x1b[40m–\x1b[47m,
// \x1b[100m–\x1b[107m) so the user's terminal palette is honored.
// For ansi.IndexedColor it emits the 256-color form (\x1b[48;5;Nm).
// Otherwise it falls back to truecolor (\x1b[48;2;R;G;Bm).
//
// With the transparent background on, lipgloss.NoColor (what the base
// colours are then) is the default background, \x1b[49m. Without that
// check it would fall through to RGBA, which is all zeros, and paint
// black. With the option off it does fall through, as before, so a
// theme colour that doesn't parse renders the same as it always did.
func bgANSIFor(c color.Color) string {
	if _, ok := c.(lipgloss.NoColor); ok && styles.TransparentBackground() {
		return "\x1b[49m"
	}
	switch v := c.(type) {
	case ansi.BasicColor:
		if v < 8 {
			return fmt.Sprintf("\x1b[%dm", 40+int(v))
		}
		if v < 16 {
			return fmt.Sprintf("\x1b[%dm", 100+int(v-8))
		}
		// out-of-range BasicColor: fall through to RGBA
	case ansi.IndexedColor:
		return fmt.Sprintf("\x1b[48;5;%dm", int(v))
	}
	r, g, b, _ := c.RGBA()
	return fmt.Sprintf("\x1b[48;2;%d;%d;%dm", r>>8, g>>8, b>>8)
}

// fgANSIFor returns the ANSI foreground-color escape for c.
// See bgANSIFor for the type-switch rationale.
func fgANSIFor(c color.Color) string {
	switch v := c.(type) {
	case ansi.BasicColor:
		if v < 8 {
			return fmt.Sprintf("\x1b[%dm", 30+int(v))
		}
		if v < 16 {
			return fmt.Sprintf("\x1b[%dm", 90+int(v-8))
		}
	case ansi.IndexedColor:
		return fmt.Sprintf("\x1b[38;5;%dm", int(v))
	}
	r, g, b, _ := c.RGBA()
	return fmt.Sprintf("\x1b[38;2;%d;%d;%dm", r>>8, g>>8, b>>8)
}

// BgANSI returns the ANSI escape sequence for the current theme background.
// Exported so sidebar and other packages can use it.
// The result is cached and only recomputed when the background color changes.
func BgANSI() string {
	syncBgCaches()
	bg := styles.Background
	if bg == cachedBgColor && cachedBgANSI != "" {
		return cachedBgANSI
	}
	cachedBgANSI = bgANSIFor(bg)
	cachedBgColor = bg
	return cachedBgANSI
}

// syncBgCaches drops the bg escape caches when the transparent switch
// changed since they were filled, since the escape for a NoColor
// background depends on it.
func syncBgCaches() {
	if on := styles.TransparentBackground(); on != cachedBgTransparent {
		cachedBgANSI, cachedSolidBgANSI, cachedSidebarBgANSI = "", "", ""
		cachedBgTransparent = on
	}
}

// SolidBgANSI is BgANSI for surfaces that keep the theme's background
// with the transparent background on (dialogs). Same as BgANSI when off.
func SolidBgANSI() string {
	syncBgCaches()
	bg := styles.ThemeBackground()
	if bg == cachedSolidBgColor && cachedSolidBgANSI != "" {
		return cachedSolidBgANSI
	}
	cachedSolidBgANSI = bgANSIFor(bg)
	cachedSolidBgColor = bg
	return cachedSolidBgANSI
}

// SidebarBgANSI returns the ANSI escape sequence for the current theme's
// sidebar background. The sidebar uses this instead of BgANSI so that
// inline-styled glyphs (private/DM prefixes, cursor, unread dots) re-apply
// the correct sidebar color after their ANSI reset, rather than leaking
// the message-pane background through (most visible on themes like
// Slack Default where the sidebar bg differs from the message bg).
func SidebarBgANSI() string {
	syncBgCaches()
	bg := styles.SidebarBackground
	if bg == cachedSidebarBgColor && cachedSidebarBgANSI != "" {
		return cachedSidebarBgANSI
	}
	cachedSidebarBgANSI = bgANSIFor(bg)
	cachedSidebarBgColor = bg
	return cachedSidebarBgANSI
}

// FgANSI returns the ANSI escape for the current theme's primary text
// foreground. Combine with BgANSI when re-applying styles after resets so
// plain text following an inline-styled span (e.g. text after a mention or
// an italic system phrase like "has joined the channel") keeps the theme's
// text color instead of falling back to the terminal default.
func FgANSI() string {
	fg := styles.TextPrimary
	if fg == cachedFgColor && cachedFgANSI != "" {
		return cachedFgANSI
	}
	cachedFgANSI = fgANSIFor(fg)
	cachedFgColor = fg
	return cachedFgANSI
}

// SidebarFgANSI is like FgANSI but for the sidebar's primary text color.
func SidebarFgANSI() string {
	fg := styles.SidebarText
	if fg == cachedSidebarFgColor && cachedSidebarFgANSI != "" {
		return cachedSidebarFgANSI
	}
	cachedSidebarFgANSI = fgANSIFor(fg)
	cachedSidebarFgColor = fg
	return cachedSidebarFgANSI
}

// SidebarMutedFgANSI is the muted sidebar foreground escape — the
// counterpart of SidebarFgANSI for rows styled as ChannelNormal or
// ChannelMuted. Callers in the sidebar pass this to
// ReapplyBgAfterResets so the dimmer foreground survives an inline
// ANSI reset emitted by a styled prefix glyph (DM presence, group_dm,
// etc.). Without it, the post-reset span falls back to the bright
// SidebarFgANSI and read rows render visibly brighter than they
// should.
func SidebarMutedFgANSI() string {
	fg := styles.SidebarTextMuted
	if fg == cachedSidebarMutedFgColor && cachedSidebarMutedFgANSI != "" {
		return cachedSidebarMutedFgANSI
	}
	cachedSidebarMutedFgANSI = fgANSIFor(fg)
	cachedSidebarMutedFgColor = fg
	return cachedSidebarMutedFgANSI
}

// SidebarSelectedANSI is the bg+fg escape of the sidebar's selected pill,
// "" when the theme sets no sidebar_selected_bg.
func SidebarSelectedANSI() string {
	if styles.SidebarSelectedBg == nil {
		return ""
	}
	return bgANSIFor(styles.SidebarSelectedBg) + fgANSIFor(styles.SidebarSelectedFg)
}

// RenderSlackMarkdownOpts extends the legacy 3-arg RenderSlackMarkdown
// signature with optional emoji-image rendering. When PlaceCtx.Fetcher
// is non-nil AND emoji.ImageModeActive() returns true, emoji are
// rendered as kitty image placements via emoji.Place; otherwise the
// legacy glyph/shortcode-text path runs (byte-identical to the
// 3-arg form).
//
// EmojiFlushes accumulates kitty image upload callbacks for the warm
// path. nil disables flush collection (cold-only callers, or callers
// that don't care about flushes — e.g., tests).
type RenderSlackMarkdownOpts struct {
	UserNames    map[string]string
	ChannelNames map[string]string
	UserGroups   map[string]string
	Self         SelfMentions // mentions reaching the user get selfMentionStyle

	// Emoji-image opts (zero values disable the image path).
	PlaceCtx     emojiutil.PlaceContext
	EmojiCells   int                      // 0 falls back to 2
	Customs      map[string]string        // workspace custom emoji map; may be nil
	EmojiFlushes *[]func(io.Writer) error // append-only; may be nil
	// EmojiImages counts emoji placed as images (kitty or sixel), so a
	// message can tell WrapRows whether it needs to locate image cells
	// for the copied text. May be nil.
	EmojiImages *int
	// InlineSixel places emoji as sixel images inside the text
	// (message bodies on a sixel terminal). nil keeps the glyph/text or
	// kitty path.
	InlineSixel *emojiutil.InlineSixel
	// InlineText maps a marker's image index to the emoji's text form,
	// for the copy text. The renderer fills it; may be nil.
	InlineText map[int]string

	// Width is the content width the result will be wrapped to. A
	// fenced code block is hard-wrapped and padded to exactly this width
	// so every one of its lines carries the surface background edge to
	// edge, the way Slack draws one. A quoted line is word-wrapped to the
	// width left after its bar, so every wrapped row gets a bar. 0 leaves
	// both unwrapped (the code block as wide as its longest line, the
	// quote as one row).
	Width int
}

// RenderSlackMarkdown converts Slack-flavored markdown and emoji shortcodes
// into lipgloss-styled terminal output. If userNames is provided, user mentions
// like <@U1234> are resolved to display names. If channelNames is provided,
// bare <#C1234> channel mentions (without an embedded name) are resolved
// to #channel-name; mentions that already carry the embedded |name form
// don't need the map.
//
// RenderSlackMarkdown is the legacy 3-arg entry point preserved for all
// callers that don't need emoji-image rendering (tests, threads view
// preview, etc.). New code should use RenderSlackMarkdownWith to get the
// image-path branch.
func RenderSlackMarkdown(text string, userNames map[string]string, channelNames map[string]string) string {
	return RenderSlackMarkdownWith(text, RenderSlackMarkdownOpts{
		UserNames:    userNames,
		ChannelNames: channelNames,
	})
}

// renderCodeBlock styles code as a code block. A width above 2 makes
// the block exactly width columns wide: the code is hard-wrapped before
// styling so WordWrap never reflows it as prose (breaking at word
// boundaries would move code tokens), and the width, which includes one
// padding column on each side, extends the surface background across
// the line. Width 0 sizes the block to its longest line.
func renderCodeBlock(code string, width int) string {
	if width > 2 {
		code = ansi.Hardwrap(code, width-2, false)
		return codeBlockStyle().Width(width).Render(code)
	}
	return codeBlockStyle().Render(code)
}

// RenderSlackMarkdownWith is the full-featured entry point. See
// RenderSlackMarkdownOpts for the per-call configuration. With a zero
// opts struct it is byte-identical to RenderSlackMarkdown.
func RenderSlackMarkdownWith(text string, opts RenderSlackMarkdownOpts) string {
	// Handle code blocks first (before other formatting to avoid conflicts)
	code := newCodeStash(text)
	text = codeBlockRe.ReplaceAllStringFunc(text, func(match string) string {
		inner := codeBlockRe.FindStringSubmatch(match)[1]
		// Remove the line break that separates a fenced block from its
		// content, not the content's whitespace. strings.TrimSpace would
		// erase indentation from the first and last code lines.
		if trimmed, ok := strings.CutPrefix(inner, "\r\n"); ok {
			inner = trimmed
		} else {
			inner = strings.TrimPrefix(inner, "\n")
		}
		if trimmed, ok := strings.CutSuffix(inner, "\r\n"); ok {
			inner = trimmed
		} else {
			inner = strings.TrimSuffix(inner, "\n")
		}
		block := strings.Split(renderCodeBlock(inner, opts.Width), "\n")
		for i := range block {
			block[i] = code.put(block[i])
		}
		return "\n" + strings.Join(block, "\n") + "\n"
	})

	// Process line by line for lists and blockquotes
	lines := strings.Split(text, "\n")
	var result []string
	for _, line := range lines {
		quoteLevel := 0
		for strings.HasPrefix(line, "> ") {
			quoteLevel += 1
			line = strings.TrimPrefix(line, "> ")
		}

		noIndent := line
		var indent strings.Builder
		for strings.HasPrefix(noIndent, "  ") {
			noIndent = strings.TrimPrefix(noIndent, "  ")
			indent.WriteString("  ")
		}
		if strings.HasPrefix(noIndent, "- ") || strings.HasPrefix(noIndent, "* ") {
			// Rebuild the list item, but with a properly rendered list indicator
			line = indent.String() + "• " + noIndent[2:]
		}

		line = renderInlineFormattingWith(line, opts, code)
		if quoteLevel > 0 {
			// Inline spans end in a reset that would drop the rest of
			// the quote out of its muted color.
			line = ReapplyBgAfterResets(line, fgANSIFor(styles.TextMuted))
			// Wrap before drawing the bar so every wrapped row gets one;
			// the body wrap that runs later would continue the quote
			// without it. The bar and its padding take two columns.
			if w := opts.Width; w > quoteLevel*2 {
				line = WordWrap(line, w-quoteLevel*2)
			}
			for range quoteLevel {
				line = blockquoteStyle().Render(line)
			}
		}
		// Decode Slack-escaped entities after markup regexes have
		// consumed legitimate <...> markers, so escaped user input
		// (e.g. literal "<@U1>") doesn't become a fake mention.
		line = slackEntityDecoder.Replace(line)
		result = append(result, line)
	}

	output := strings.Join(result, "\n")

	// Post-process: re-apply theme background AND foreground after every
	// ANSI reset so that inline styled text (bold, link, mention) doesn't
	// leave dark patches (where the terminal's default bg shows through)
	// or revert plain text following the styled span to the terminal's
	// default fg (most noticeable on light-bg themes like Slack Default,
	// where text after a mention would otherwise render in a light gray).
	output = ReapplyBgAfterResets(output, BgANSI()+FgANSI())

	return output
}

// codeStash holds rendered code while the bold, italic and strikethrough
// passes run over the text around it: *, _ and ~ inside code are not
// formatting. Each piece is a single private-use rune in the text
// meanwhile, counted up from first.
type codeStash struct {
	first  rune
	pieces []string
}

const (
	codeStashFirst = '\U00100000'
	codeStashLast  = '\U0010FFFD'
)

// newCodeStash returns a stash whose runes do not occur in text.
func newCodeStash(text string) *codeStash {
	c := &codeStash{first: codeStashFirst}
	for _, r := range text {
		if r >= c.first && r <= codeStashLast {
			c.first = r + 1
		}
	}
	return c
}

// put stashes rendered and returns what stands in for it. When the runes
// have run out it returns rendered itself.
func (c *codeStash) put(rendered string) string {
	r := c.first + rune(len(c.pieces))
	if r > codeStashLast {
		return rendered
	}
	c.pieces = append(c.pieces, rendered)
	return string(r)
}

// piece returns the code r stands in for.
func (c *codeStash) piece(r rune) (string, bool) {
	i := int(r - c.first)
	if i < 0 || i >= len(c.pieces) {
		return "", false
	}
	return c.pieces[i], true
}

// render styles text around the code in it. The code is left out of the
// styled spans because its own reset would end them.
func (c *codeStash) render(style lipgloss.Style, text string) string {
	var b strings.Builder
	from := 0
	for i, r := range text {
		if _, ok := c.piece(r); !ok {
			continue
		}
		if i > from {
			b.WriteString(style.Render(text[from:i]))
		}
		b.WriteRune(r)
		from = i + utf8.RuneLen(r)
	}
	if from < len(text) {
		b.WriteString(style.Render(text[from:]))
	}
	return b.String()
}

// restore puts the stashed code back into text.
func (c *codeStash) restore(text string) string {
	if len(c.pieces) == 0 {
		return text
	}
	var b strings.Builder
	for _, r := range text {
		if piece, ok := c.piece(r); ok {
			b.WriteString(piece)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func renderInlineFormattingWith(text string, opts RenderSlackMarkdownOpts, code *codeStash) string {
	userNames := opts.UserNames
	channelNames := opts.ChannelNames
	// Inline code, set aside until the style passes are done
	text = inlineCodeRe.ReplaceAllStringFunc(text, func(match string) string {
		inner := inlineCodeRe.FindStringSubmatch(match)[1]
		return code.put(codeStyle().Render(inner))
	})

	// Bold
	text = boldRe.ReplaceAllStringFunc(text, func(match string) string {
		inner := boldRe.FindStringSubmatch(match)[1]
		return code.render(boldStyle(), inner)
	})

	// Italic — manual scan so intra-word underscores (e.g.,
	// `is_unpaid_yes`, `hello_world_foo`) stay literal, per
	// CommonMark's intraword-underscore rule. The previous regex
	// `_X_` matched any pair of underscores, italicizing identifiers
	// that contain a `_` and stripping the underscores from the
	// visible output.
	text = renderItalics(text, code)

	// Strikethrough
	text = strikethroughRe.ReplaceAllStringFunc(text, func(match string) string {
		inner := strikethroughRe.FindStringSubmatch(match)[1]
		return code.render(strikethroughStyle(), inner)
	})

	// The passes below resolve what Slack marks up inside code too.
	text = code.restore(text)

	// Links with labels: <url|label> -> just the label, wrapped in an OSC 8
	// hyperlink escape so it's clickable in modern terminals. We don't
	// append the raw URL: every terminal slk targets supports OSC 8 (or its
	// own URL auto-detection / shift-click), and the trailing "(url)"
	// duplicated noise on every labeled link.
	text = linkWithLabelRe.ReplaceAllStringFunc(text, func(match string) string {
		parts := linkWithLabelRe.FindStringSubmatch(match)
		// Decode the label's entities here: linkStyle underlines each
		// rune separately, so the line-level slackEntityDecoder pass
		// below can no longer see "&amp;" once it is styled.
		url, label := parts[1], slackEntityDecoder.Replace(parts[2])
		return osc8Hyperlink(url, linkStyle().Render(label))
	})

	// slack:// deep links (Jira's <slack://user?team=T&amp;id=U|@Name>,
	// an incident bot's <slack://channel?…|#name>): the label, linked
	// to an address the App opens in-app (deepLinkTarget). Not in
	// linkscheme, so the passes above and below leave them alone.
	// Runs before the mention passes, which cannot match inside the
	// label: it is still escaped (&lt;@U…&gt;) or drawn per rune.
	text = slackurl.DeepLinkTokenRe.ReplaceAllStringFunc(text, func(match string) string {
		parts := slackurl.DeepLinkTokenRe.FindStringSubmatch(match)
		dl := deepLinkTarget(parts[1], parts[2], userNames, channelNames)
		if dl.kind == "user" || dl.kind == "channel" {
			// One span: the line-level decode below still sees its
			// entities, and decodes them once.
			return osc8Hyperlink(dl.url, mentionStyle().Render(dl.text))
		}
		// Decoded here, as for <url|label>: linkStyle underlines each
		// rune separately, so the line-level pass can no longer see an
		// entity once it is styled. The decoded text is drawn per rune
		// too, so no later markup pass can match inside it.
		return osc8Hyperlink(dl.url, linkStyle().Render(slackEntityDecoder.Replace(dl.text)))
	})

	// Bare links: <url> -> url, wrapped in OSC 8 so it's clickable.
	// For mailto: URLs the visible text drops the scheme prefix so the
	// user sees just the email address; the OSC 8 target keeps the
	// mailto: scheme so terminal click-handlers can open a mail client.
	text = linkBareRe.ReplaceAllStringFunc(text, func(match string) string {
		url := linkBareRe.FindStringSubmatch(match)[1]
		visible := strings.TrimPrefix(url, "mailto:")
		return osc8Hyperlink(url, linkStyle().Render(visible))
	})

	// Date tokens: <!date^TS^FORMAT|FALLBACK> -> local-formatted date.
	// Done before channel/user mentions; the token never contains
	// <#/<@ forms.
	text = dateTokenRe.ReplaceAllStringFunc(text, renderDateToken)

	// Usergroup mentions: <!subteam^SID|@label> -> @label, or bare
	// <!subteam^SID> -> @handle via the workspace-scoped usergroup map
	// (fallback "@group"). Shares usergroupMentionRe / usergroupDisplay
	// with FlattenMrkdwn (flatten.go).
	text = usergroupMentionRe.ReplaceAllStringFunc(text, func(match string) string {
		groups := usergroupMentionRe.FindStringSubmatch(match)
		style := mentionStyle()
		if opts.Self.UserID != "" && opts.Self.Groups[groups[1]] {
			style = selfMentionStyle()
		}
		return style.Render(usergroupDisplay(opts.UserGroups, groups[1], groups[2]))
	})

	// Broadcast mentions: <!here> / <!channel> / <!everyone> (labels,
	// when present, duplicate the keyword and are dropped) -> styled
	// @here / @channel / @everyone. Shares specialMentionRe with
	// FlattenMrkdwn (flatten.go). Runs after the date and subteam
	// passes so their `<!...>` forms are already consumed.
	text = specialMentionRe.ReplaceAllStringFunc(text, func(match string) string {
		style := mentionStyle()
		if opts.Self.UserID != "" {
			style = selfMentionStyle()
		}
		return style.Render("@" + specialMentionRe.FindStringSubmatch(match)[1])
	})

	// Channel mentions: <#C1234|channel-name> -> #channel-name, or
	// <#C1234> -> #resolved-name (via channelNames map). When the
	// channel can't be resolved we render "#unknown" so the user sees
	// something readable rather than the raw <#CID> token.
	//
	// The label is also an OSC 8 hyperlink to an internal slack://
	// address: clicking a channel name opens the conversation (or
	// offers to join it), rather than doing nothing. The App owns that
	// scheme; it never reaches the OS launcher.
	text = channelMentionRe.ReplaceAllStringFunc(text, func(match string) string {
		groups := channelMentionRe.FindStringSubmatch(match)
		channelID := groups[1]
		name := ""
		if len(groups) > 2 {
			name = groups[2]
		}
		if name == "" && channelNames != nil {
			if resolved, ok := channelNames[channelID]; ok {
				name = resolved
			}
		}
		if name == "" {
			name = "unknown"
		}
		return osc8Hyperlink(channelLinkURL(channelID, name), mentionStyle().Render("#"+name))
	})

	// User mentions: <@U1234> -> @DisplayName (or @U1234 if not resolved)
	text = userMentionRe.ReplaceAllStringFunc(text, func(match string) string {
		userID := userMentionRe.FindStringSubmatch(match)[1]
		name := userID
		if userNames != nil {
			if resolved, ok := userNames[userID]; ok {
				name = resolved
			}
		}
		if userID == opts.Self.UserID {
			return selfMentionStyle().Render("@" + name)
		}
		return mentionStyle().Render("@" + name)
	})

	// Emoji resolution.
	//
	// Image path (kitty + emoji_images=on): tokenize the text and
	// render emoji as kitty image placements via emoji.Place. The
	// width math (set up by Phase 4) already reports the configured
	// cell footprint for every image-renderable cluster, so layout
	// is deterministic regardless of font.
	//
	// Legacy path: the glyph/shortcode-text substitution that
	// retained ":name:" for multi-codepoint sequences. See
	// internal/emoji/shouldrender.go. StripSkinToneFromText runs
	// first because skin-toned shortcodes (e.g. :wave_tone3:)
	// should resolve as their base name (:wave:) rather than be
	// left as literal text.
	//
	// Image path: preserve skin-tone suffixes — the URL builder
	// routes them to the correct per-tone Slack CDN asset. The
	// old StripSkinToneFromText call was a glyph-rendering width
	// workaround that doesn't apply to kitty-image placements.
	return renderEmojiWith(text, opts)
}

// emojiTokenText is the text a copied selection shows for a placed emoji
// token: the glyph for a standard Slack emoji, the typed :shortcode: for
// a custom one (whose name can shadow a standard name, so the URL
// decides, not the name).
func emojiTokenText(tok emojiutil.Token, customs map[string]string) string {
	if !strings.HasPrefix(tok.Text, ":") || !strings.HasSuffix(tok.Text, ":") {
		return tok.Text
	}
	name := strings.Trim(tok.Text, ":")
	// An alias and its target are one image, so they must copy the same
	// way whichever spelling was placed last.
	canonical := emojiutil.CanonicalShortcode(name, customs)
	if _, custom := customs[canonical]; custom {
		return ":" + canonical + ":"
	}
	if strings.Contains(tok.URL, "a.slack-edge.com/") {
		if g, ok := emojiutil.ShortcodeGlyph(canonical); ok {
			return g
		}
	}
	if canonical != name {
		return ":" + canonical + ":"
	}
	return tok.Text
}

// renderEmojiWith shares emoji placement between mrkdwn and plain-text labels.
func renderEmojiWith(text string, opts RenderSlackMarkdownOpts) string {
	render := func(s string) string {
		if opts.InlineSixel != nil {
			return renderEmojiTokensSixel(emojiutil.ResolveEmojiToTokens(s, opts.Customs), opts.InlineSixel, opts.Customs, opts.EmojiImages, opts.InlineText)
		}
		if emojiutil.ImageModeActive() && opts.PlaceCtx.Fetcher != nil {
			tokens := emojiutil.ResolveEmojiToTokens(s, opts.Customs)
			return renderEmojiTokensInline(tokens, opts.PlaceCtx, opts.EmojiCells, opts.EmojiFlushes, opts.EmojiImages, opts.Customs)
		}
		return emojiutil.ResolveShortcodesInText(emojiutil.StripSkinToneFromText(s))
	}
	// OSC 8 targets are machine text: a shortcode-looking path segment
	// there must not become an emoji (or, worse, an image marker).
	// Resolve only the visible text between the escape sequences.
	return mapOutsideOsc8(text, render)
}

// mapOutsideOsc8 applies fn to the visible text of s, copying every OSC
// 8 control sequence (the opener carrying its URL and the closer)
// verbatim. A link's label is visible text and is mapped.
func mapOutsideOsc8(s string, fn func(string) string) string {
	var b strings.Builder
	for {
		i := strings.Index(s, osc8Open)
		if i < 0 {
			b.WriteString(fn(s))
			return b.String()
		}
		b.WriteString(fn(s[:i]))
		rest := s[i+len(osc8Open):]
		st := strings.Index(rest, "\x1b\\")
		bel := strings.IndexByte(rest, '\a')
		end, termLen := -1, 0
		switch {
		case st >= 0 && (bel < 0 || st < bel):
			end, termLen = st, 2
		case bel >= 0:
			end, termLen = bel, 1
		}
		if end < 0 {
			// Unterminated sequence: leave the rest untouched rather
			// than risk rewriting a target.
			b.WriteString(s[i:])
			return b.String()
		}
		b.WriteString(s[i : i+len(osc8Open)+end+termLen])
		s = rest[end+termLen:]
	}
}

// renderEmojiTokensSixel writes a marker for each custom emoji the sink
// can place as a sixel image. Everything else keeps its glyph or text:
// standard emoji have Unicode glyphs and read better as glyphs, and an
// unresolved name or failed image must stay readable.
func renderEmojiTokensSixel(tokens []emojiutil.Token, sink *emojiutil.InlineSixel, customs map[string]string, placed *int, inlineText map[int]string) string {
	var b strings.Builder
	for _, tok := range tokens {
		if tok.Kind == emojiutil.TokenEmoji && isCustomEmojiToken(tok.Text, customs) {
			if marker, ok := sink.Place(tok.URL); ok {
				r, _ := utf8.DecodeLastRuneInString(marker)
				if idx, ok := emojiutil.InlineMarkerIndex(r); ok && inlineText != nil {
					inlineText[idx] = emojiTokenText(tok, customs)
				}
				if placed != nil {
					*placed++
				}
				b.WriteString(marker)
				continue
			}
		}
		b.WriteString(emojiutil.ResolveShortcodesInText(emojiutil.StripSkinToneFromText(tok.Text)))
	}
	return b.String()
}

// isCustomEmojiToken reports whether a token's source text is a
// workspace custom-emoji shortcode. A toned spelling keeps its
// "::skin-tone-N" suffix, so the base name is what the customs map
// holds.
func isCustomEmojiToken(text string, customs map[string]string) bool {
	if len(customs) == 0 || len(text) < 2 || text[0] != ':' || text[len(text)-1] != ':' {
		return false
	}
	name := strings.Trim(text, ":")
	if i := strings.Index(name, "::"); i >= 0 {
		name = name[:i]
	}
	_, ok := customs[name]
	return ok
}

// renderEmojiTokensInline walks a Token stream and returns the
// rendered inline string. Emoji tokens are placed via emoji.Place
// when the image path is active (emoji.ImageModeActive() AND
// placeCtx.Fetcher != nil); otherwise they render as their plain-text
// representation (the source-form text already captured on the
// Token).
//
// Kitty image upload callbacks collected on the warm path are
// appended to *flushes when non-nil. flushes left nil disables
// collection (caller doesn't care; cold-path callers).
func renderEmojiTokensInline(
	tokens []emojiutil.Token,
	placeCtx emojiutil.PlaceContext,
	cells int,
	flushes *[]func(io.Writer) error,
	placed *int,
	customs map[string]string,
) string {
	if cells <= 0 {
		cells = 2
	}
	imageOK := emojiutil.ImageModeActive() && placeCtx.Fetcher != nil

	var b strings.Builder
	for _, tok := range tokens {
		switch tok.Kind {
		case emojiutil.TokenText:
			b.WriteString(tok.Text)
		case emojiutil.TokenEmoji:
			if imageOK && tok.URL != "" {
				placement, flush, id, ok := emojiutil.PlaceWithID(placeCtx, tok.URL, cells)
				if ok {
					// Remember the emoji's text form for the image, so a
					// copied selection shows the glyph or :shortcode:
					// instead of the image's blank cells.
					emojiutil.RegisterImageText(id, emojiTokenText(tok, customs))
					if placed != nil {
						*placed++
					}
					b.WriteString(placement)
					// The image ends in "default foreground", not a reset.
					if strings.HasSuffix(placement, "\x1b[39m") {
						b.WriteString(FgANSI())
					}
					if flush != nil && flushes != nil {
						*flushes = append(*flushes, flush)
					}
					continue
				}
			}
			// Fallback: plain-text form (":name:" for unresolved
			// shortcodes / image-mode off, or the source-form glyph
			// for raw-codepoint emoji that bypassed Place).
			b.WriteString(tok.Text)
		}
	}
	return b.String()
}

// SlackMrkdwnToCommonMark converts Slack-flavored mrkdwn into CommonMark
// markdown. It is the plain-text sibling of RenderSlackMarkdown: same input
// format, but the output is CommonMark rather than lipgloss-styled ANSI.
func SlackMrkdwnToCommonMark(text string, userNames map[string]string, channelNames map[string]string) string {
	return SlackMrkdwnToCommonMarkWithUserGroups(text, userNames, channelNames, nil)
}

// SlackMrkdwnToCommonMarkWithUserGroups is SlackMrkdwnToCommonMark with
// a workspace-scoped Slack usergroup map for resolving bare subteam IDs.
func SlackMrkdwnToCommonMarkWithUserGroups(text string, userNames map[string]string, channelNames map[string]string, userGroups map[string]string) string {
	return slackMrkdwnToCommonMark(text, userNames, channelNames, userGroups, true)
}

// slackMrkdwnToCommonMark is SlackMrkdwnToCommonMarkWithUserGroups for
// text whose code may already be literal: escapedCode says whether
// entities in code are Slack's escapes, to decode, or part of the code.
func slackMrkdwnToCommonMark(text string, userNames map[string]string, channelNames map[string]string, userGroups map[string]string, escapedCode bool) string {
	decodeCode := func(code string) string {
		if escapedCode {
			return slackEntityDecoder.Replace(code)
		}
		return code
	}

	// Protect code blocks: extract, convert, and replace with placeholders.
	// Fences longer than three backticks go first, kept whole with their
	// own length, so a ``` inside one (MessageTextSource fences a table
	// cell holding ``` this way) neither closes it nor opens a block.
	// Entities in code are decoded here: the pass over the lines below
	// sees only the placeholders.
	var codeBlocks []string
	text = protectLongFences(text, &codeBlocks)
	text = codeBlockRe.ReplaceAllStringFunc(text, func(match string) string {
		inner := trimCodeBlock(codeBlockRe.FindStringSubmatch(match)[1])
		placeholder := fmt.Sprintf("\x00CB%d\x00", len(codeBlocks))
		codeBlocks = append(codeBlocks, "```\n"+decodeCode(inner)+"\n```")
		return placeholder
	})

	// Protect inline code.
	var inlineCodes []string
	text = inlineCodeRe.ReplaceAllStringFunc(text, func(match string) string {
		inner := inlineCodeRe.FindStringSubmatch(match)[1]
		placeholder := fmt.Sprintf("\x00IC%d\x00", len(inlineCodes))
		inlineCodes = append(inlineCodes, "`"+decodeCode(inner)+"`")
		return placeholder
	})

	lines := strings.Split(text, "\n")
	var result []string
	for _, line := range lines {
		if strings.HasPrefix(line, "> ") {
			quoted := strings.TrimPrefix(line, "> ")
			quoted = slackMrkdwnToCommonMarkInline(quoted, userNames, channelNames, userGroups)
			quoted = slackEntityDecoder.Replace(quoted)
			line = "> " + quoted
		} else {
			line = slackMrkdwnToCommonMarkInline(line, userNames, channelNames, userGroups)
			line = slackEntityDecoder.Replace(line)
		}
		result = append(result, line)
	}

	output := strings.Join(result, "\n")

	// Restore inline code placeholders.
	for i, code := range inlineCodes {
		output = strings.Replace(output, fmt.Sprintf("\x00IC%d\x00", i), code, 1)
	}
	// Restore code block placeholders.
	for i, block := range codeBlocks {
		output = strings.Replace(output, fmt.Sprintf("\x00CB%d\x00", i), block, 1)
	}

	return output
}

// trimCodeBlock drops the blank lines around a code block's content and
// any spaces after the opening fence, but keeps the indentation of its
// first line when that line starts after a newline: a table's
// right-aligned header row begins with spaces.
func trimCodeBlock(inner string) string {
	inner = strings.TrimRight(inner, " \t\r\n")
	dropped := false
	for {
		line, rest, ok := strings.Cut(inner, "\n")
		if !ok || strings.TrimSpace(line) != "" {
			break
		}
		inner, dropped = rest, true
	}
	if !dropped {
		inner = strings.TrimLeft(inner, " \t")
	}
	return inner
}

// protectLongFences replaces each code block fenced by four or more
// backticks, up to the next backtick run at least as long (the CommonMark
// rule), with a \x00CBn\x00 placeholder whose block it appends to
// blocks. An unclosed fence is left as text.
func protectLongFences(text string, blocks *[]string) string {
	var b strings.Builder
	for {
		open := longFenceRe.FindStringIndex(text)
		if open == nil {
			break
		}
		n := open[1] - open[0]
		rest := text[open[1]:]
		closeAt, closeEnd := -1, -1
		for _, m := range longFenceRe.FindAllStringIndex(rest, -1) {
			if m[1]-m[0] >= n {
				closeAt, closeEnd = m[0], m[1]
				break
			}
		}
		if closeAt < 0 {
			break
		}
		fence := strings.Repeat("`", n)
		inner := trimCodeBlock(rest[:closeAt])
		b.WriteString(text[:open[0]])
		fmt.Fprintf(&b, "\x00CB%d\x00", len(*blocks))
		*blocks = append(*blocks, fence+"\n"+inner+"\n"+fence)
		text = rest[closeEnd:]
	}
	b.WriteString(text)
	return b.String()
}

// slackMrkdwnToCommonMarkInline converts inline Slack formatting tokens
// to their CommonMark equivalents without any ANSI styling.
func slackMrkdwnToCommonMarkInline(text string, userNames map[string]string, channelNames map[string]string, userGroups map[string]string) string {
	text = boldRe.ReplaceAllString(text, "**$1**")

	text = strikethroughRe.ReplaceAllString(text, "~~$1~~")

	text = linkWithLabelRe.ReplaceAllStringFunc(text, func(match string) string {
		parts := linkWithLabelRe.FindStringSubmatch(match)
		url, label := parts[1], parts[2]
		return "[" + label + "](" + url + ")"
	})

	text = linkBareRe.ReplaceAllStringFunc(text, func(match string) string {
		url := linkBareRe.FindStringSubmatch(match)[1]
		return strings.TrimPrefix(url, "mailto:")
	})

	// A slack:// deep link means nothing outside a Slack client: keep
	// only what it reads as.
	text = slackurl.DeepLinkTokenRe.ReplaceAllStringFunc(text, func(match string) string {
		parts := slackurl.DeepLinkTokenRe.FindStringSubmatch(match)
		return slackurl.DeepLinkLabel(parts[1], parts[2], slackurl.MapLookup(userNames), slackurl.MapLookup(channelNames))
	})

	text = channelMentionRe.ReplaceAllStringFunc(text, func(match string) string {
		groups := channelMentionRe.FindStringSubmatch(match)
		channelID := groups[1]
		name := ""
		if len(groups) > 2 {
			name = groups[2]
		}
		if name == "" && channelNames != nil {
			if resolved, ok := channelNames[channelID]; ok {
				name = resolved
			}
		}
		if name == "" {
			name = "unknown"
		}
		return "#" + name
	})

	text = userMentionRe.ReplaceAllStringFunc(text, func(match string) string {
		userID := userMentionRe.FindStringSubmatch(match)[1]
		name := userID
		if userNames != nil {
			if resolved, ok := userNames[userID]; ok {
				name = resolved
			}
		}
		return "@" + name
	})

	text = usergroupMentionRe.ReplaceAllStringFunc(text, func(match string) string {
		groups := usergroupMentionRe.FindStringSubmatch(match)
		return usergroupDisplay(userGroups, groups[1], groups[2])
	})

	text = specialMentionRe.ReplaceAllStringFunc(text, func(match string) string {
		return "@" + specialMentionRe.FindStringSubmatch(match)[1]
	})

	text = resolveShortcodesCommonMark(emojiutil.StripSkinToneFromText(text))

	return text
}

var commonMarkShortcodeRe = regexp.MustCompile(`:[A-Za-z0-9_+\-]+:`)

func resolveShortcodesCommonMark(s string) string {
	return commonMarkShortcodeRe.ReplaceAllStringFunc(s, func(match string) string {
		resolved := emojiutil.Sprint(match)
		if resolved == match {
			return match
		}
		return strings.TrimRight(resolved, " ")
	})
}

// renderItalics wraps `_X_` runs in italicStyle when the surrounding
// `_` characters sit at word boundaries — start/end of text, or
// adjacent to a non-word rune (whitespace, punctuation, ANSI escape
// bytes, …). Intra-word `_` (alphanumeric on BOTH sides) is left
// literal, matching CommonMark's underscore-emphasis rule and the
// behavior of Slack's own web/mobile clients.
//
// We scan rune-by-rune so multi-byte UTF-8 (e.g. accented letters as
// word chars) is handled correctly. The body of an italic run may
// contain any rune except `_` and `\n`, matching the legacy regex.
func renderItalics(text string, code *codeStash) string {
	if !strings.ContainsRune(text, '_') {
		return text
	}
	runes := []rune(text)
	var b strings.Builder
	b.Grow(len(text))
	i := 0
	for i < len(runes) {
		if runes[i] != '_' {
			b.WriteRune(runes[i])
			i++
			continue
		}
		// Candidate opener at position i. The `_` opens emphasis only
		// when the preceding rune is start-of-text or a non-word rune.
		if i > 0 && isItalicWordRune(runes[i-1]) {
			b.WriteRune(runes[i])
			i++
			continue
		}
		// Find a candidate closing `_` within the same logical line.
		j := i + 1
		for j < len(runes) && runes[j] != '_' && runes[j] != '\n' {
			j++
		}
		if j >= len(runes) || runes[j] != '_' || j == i+1 {
			// No close, or empty body (`__`): not italic, emit `_` literally.
			b.WriteRune(runes[i])
			i++
			continue
		}
		// The closing `_` only counts when the FOLLOWING rune is
		// end-of-text or a non-word rune.
		if j+1 < len(runes) && isItalicWordRune(runes[j+1]) {
			b.WriteRune(runes[i])
			i++
			continue
		}
		inner := string(runes[i+1 : j])
		b.WriteString(code.render(italicStyle(), inner))
		i = j + 1
	}
	return b.String()
}

// isItalicWordRune reports whether r counts as a "word" rune for
// CommonMark's intra-word underscore rule: letters, digits, and `_`
// itself. Anything else (whitespace, punctuation, ANSI control bytes,
// emoji glyphs) acts as a boundary.
func isItalicWordRune(r rune) bool {
	if r == '_' {
		return true
	}
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

// plainLine is the ANSI-stripped, column-aligned mirror of one rendered
// row. It lives in internal/bubbles/entrylist since Phase 3; these names
// remain for the messages package's existing callers.
type plainLine = entrylist.PlainLine

// blankImageMarkers removes the kitty placeholder graphemes (avatars
// and emoji drawn as kitty images) from text headed for the plain
// mirror: they are meaningless outside slk's frame, and copying a
// selection would otherwise paste them. Inline sixel markers never
// reach here; the renderer resolves them into spaces and image
// placements first, and blanking private-use ranges by sight would eat
// literal Nerd Font or Powerline glyphs.
func blankImageMarkers(s string) string {
	return imgpkg.BlankPlaceholders(s)
}

func plainLines(s string) []plainLine               { return entrylist.PlainLines(blankImageMarkers(s)) }
func displayWidthOfPlain(p plainLine) int           { return entrylist.DisplayWidth(p) }
func sliceColumns(p plainLine, from, to int) string { return entrylist.SliceColumns(p, from, to) }

// PlainLine is the exported alias for sibling UI packages (thread).
type PlainLine = entrylist.PlainLine

// PlainLines is the exported form of plainLines.
func PlainLines(s string) []PlainLine { return plainLines(s) }

// DisplayWidthOfPlain is the exported form of displayWidthOfPlain.
func DisplayWidthOfPlain(p PlainLine) int { return entrylist.DisplayWidth(p) }

// SliceColumns is the exported form of sliceColumns.
func SliceColumns(p PlainLine, from, to int) string { return entrylist.SliceColumns(p, from, to) }

// WithBackground makes each line self-sufficient about its background:
// the line is prefixed with bg, and bg is re-applied after every reset
// inside it. Joined with newlines, ready to compose.
//
// Block Kit lines need both halves. The prefix covers the run at the
// start of a line — the background-clearing reset there belongs to the
// avatar gutter prepended later, so there is nothing in the line itself
// to patch after. ReapplyBgAfterResets covers the runs that follow the
// line's own inline spans, whose closing resets clear it again.
//
// bg should be a background escape only. The foreground is deliberately
// left alone: kitty image placeholders encode their image ID in the
// cell foreground (image.PlaceholderRune) and repainting it would point
// the terminal at a different image.
//
// An empty bg returns the lines joined and otherwise untouched.
func WithBackground(lines []string, bg string) string {
	if bg == "" {
		return strings.Join(lines, "\n")
	}
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = bg + ReapplyBgAfterResets(l, bg)
	}
	return strings.Join(out, "\n")
}
