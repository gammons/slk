// internal/ui/messages/model_test.go
package messages

import (
	"bytes"
	"context"
	"fmt"
	stdimage "image"
	imgcolor "image/color"
	imgpng "image/png"
	"io"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/gammons/slk/internal/bubbles/entrylist"
	"github.com/gammons/slk/internal/config"
	emojiutil "github.com/gammons/slk/internal/emoji"
	imgpkg "github.com/gammons/slk/internal/image"
	"github.com/gammons/slk/internal/ui/imgrender"
	"github.com/gammons/slk/internal/ui/messages/blockkit"
	"github.com/gammons/slk/internal/ui/peerstatus"
	"github.com/gammons/slk/internal/ui/styles"
	"github.com/slack-go/slack"
)

func TestMessagePaneView(t *testing.T) {
	msgs := []MessageItem{
		{UserName: "alice", Text: "Hello world", Timestamp: "10:30 AM"},
		{UserName: "bob", Text: "Hey there!", Timestamp: "10:31 AM"},
	}

	m := New(msgs, "general")
	view := m.View(20, 60) // height=20, width=60

	if !strings.Contains(view, "alice") {
		t.Error("expected 'alice' in view")
	}
	if !strings.Contains(view, "Hello world") {
		t.Error("expected 'Hello world' in view")
	}
	if !strings.Contains(view, "general") {
		t.Error("expected channel name in header")
	}
}

// A forwarded message carries its shared content in a legacy
// attachment's Text, not msg.Text -- that's what actually renders on
// screen (renderMessagePlain's LegacyAttachments branch). MessageCopyText
// must fall back to it instead of reporting the message as textless.
func TestMessageCopyText_FallsBackToLegacyAttachmentText(t *testing.T) {
	msg := MessageItem{
		UserName: "alice",
		LegacyAttachments: []blockkit.LegacyAttachment{
			{Text: "shared: check this out"},
		},
	}
	if got := MessageCopyText(msg); got != "shared: check this out" {
		t.Errorf("MessageCopyText = %q, want the legacy attachment's text", got)
	}
}

// A message with real text must never be overridden by an unrelated
// attachment (e.g. a link unfurl alongside genuine typed text).
func TestMessageCopyText_PrefersOwnTextOverAttachment(t *testing.T) {
	msg := MessageItem{
		UserName: "alice",
		Text:     "check this out",
		LegacyAttachments: []blockkit.LegacyAttachment{
			{Text: "Example Site - a page about things"},
		},
	}
	if got := MessageCopyText(msg); got != "check this out" {
		t.Errorf("MessageCopyText = %q, want the message's own text", got)
	}
}

// A forward sent with a comment has top-level text plus an attachment
// whose from_url is a Slack permalink; both must be copied.
func TestMessageCopyText_CommentPlusForwardIncludesSharedText(t *testing.T) {
	msg := MessageItem{
		UserName: "alice",
		Text:     "fyi",
		LegacyAttachments: []blockkit.LegacyAttachment{{
			Text:    "the shared message",
			FromURL: "https://acme.slack.com/archives/C123ABC/p1700000000123456",
		}},
	}
	want := "fyi\n\nthe shared message"
	if got := MessageCopyText(msg); got != want {
		t.Errorf("MessageCopyText = %q, want %q", got, want)
	}
}

// A rich_text message's links come from its own text, unchanged by
// MessageLinks reading its body row through MessageTextSource.
func TestMessageLinks_RichTextLinksUnchanged(t *testing.T) {
	msg := MessageItem{
		Text: "see the docs",
		Blocks: []blockkit.Block{
			blockkit.RichTextBlock{
				Elements: []slack.RichTextElement{
					&slack.RichTextSection{
						Type: slack.RTESection,
						Elements: []slack.RichTextSectionElement{
							&slack.RichTextSectionLinkElement{Type: slack.RTSELink, URL: "https://example.com/a", Text: "see"},
						},
					},
				},
			},
		},
	}
	links := MessageLinks(msg)
	if len(links) != 1 || links[0].URL != "https://example.com/a" {
		t.Errorf("MessageLinks = %+v, want the single rich_text link", links)
	}
}

// A genuinely empty message (no text, no attachments) stays empty.
func TestMessageCopyText_GenuinelyEmptyStaysEmpty(t *testing.T) {
	msg := MessageItem{UserName: "alice"}
	if got := MessageCopyText(msg); got != "" {
		t.Errorf("MessageCopyText = %q, want empty", got)
	}
}

// Slack's newer link-unfurl shape carries its content in the
// attachment's Blocks (a rich_text block), with Text/Title empty --
// the same reconstruction MessageTextSource already does for a
// top-level rich_text block, just one level down.
func TestMessageCopyText_FallsBackToLegacyAttachmentBlocks(t *testing.T) {
	msg := MessageItem{
		UserName: "alice",
		LegacyAttachments: []blockkit.LegacyAttachment{{
			Blocks: []blockkit.Block{
				blockkit.RichTextBlock{
					Elements: []slack.RichTextElement{
						&slack.RichTextSection{
							Type: slack.RTESection,
							Elements: []slack.RichTextSectionElement{
								&slack.RichTextSectionTextElement{Type: slack.RTSEText, Text: "unfurled content"},
							},
						},
					},
				},
			},
		}},
	}
	if got := MessageCopyText(msg); got != "unfurled content" {
		t.Errorf("MessageCopyText = %q, want the reconstructed rich_text block", got)
	}
}

// With neither Text nor a usable rich_text block, Title is the last
// resort rather than reporting the message as textless.
func TestMessageCopyText_FallsBackToLegacyAttachmentTitle(t *testing.T) {
	msg := MessageItem{
		UserName: "alice",
		LegacyAttachments: []blockkit.LegacyAttachment{
			{Title: "Example Site"},
		},
	}
	if got := MessageCopyText(msg); got != "Example Site" {
		t.Errorf("MessageCopyText = %q, want the attachment's Title", got)
	}
}

// With multiple attachments, the first one carrying any extractable
// text wins -- there's no field distinguishing "the forward" from an
// unrelated unfurl to prefer instead.
func TestMessageCopyText_MultipleAttachmentsFirstWins(t *testing.T) {
	msg := MessageItem{
		UserName: "alice",
		LegacyAttachments: []blockkit.LegacyAttachment{
			{Text: "first attachment"},
			{Text: "second attachment"},
		},
	}
	if got := MessageCopyText(msg); got != "first attachment" {
		t.Errorf("MessageCopyText = %q, want the first attachment's text", got)
	}
}

// A table the message shows in an attachment is copied with it: alone,
// after a bot card's or a forward's text, fenced as a message's own
// tables are. A link preview still adds nothing to typed text.
func TestMessageCopyText_AttachmentTables(t *testing.T) {
	table := blockkit.TableBlock{Rows: [][]string{{"k", "v"}, {"a", "1"}}}
	const fenced = "```\nk │ v\n──┼──\na │ 1\n```"
	for name, c := range map[string]struct {
		msg  MessageItem
		want string
	}{
		"attachment holding only a table": {
			MessageItem{LegacyAttachments: []blockkit.LegacyAttachment{{Blocks: []blockkit.Block{table}}}},
			fenced,
		},
		"attachment's rich_text and table in block order": {
			MessageItem{LegacyAttachments: []blockkit.LegacyAttachment{{Blocks: []blockkit.Block{
				blockkit.RichTextBlock{Elements: []slack.RichTextElement{
					slack.NewRichTextSection(slack.NewRichTextSectionTextElement("Nightly report", nil)),
				}},
				table,
				blockkit.RichTextBlock{Elements: []slack.RichTextElement{
					slack.NewRichTextSection(slack.NewRichTextSectionTextElement("All hosts up", nil)),
				}},
			}}}},
			"Nightly report\n" + fenced + "\nAll hosts up",
		},
		"bot card's table after the message's text": {
			MessageItem{Text: "Results:", LegacyAttachments: []blockkit.LegacyAttachment{{Blocks: []blockkit.Block{table}}}},
			"Results:\n\n" + fenced,
		},
		// A shared message's attachment repeats its text as rich_text;
		// only the table is added after Text, which loses its trailing
		// newline as text before a message's own table does.
		"forward's table after its shared text": {
			MessageItem{Text: "fyi", LegacyAttachments: []blockkit.LegacyAttachment{{
				Text:    "the shared message\n",
				FromURL: "https://acme.slack.com/archives/C123ABC/p1700000000123456",
				Blocks: []blockkit.Block{
					blockkit.RichTextBlock{Elements: []slack.RichTextElement{
						slack.NewRichTextSection(slack.NewRichTextSectionTextElement("the shared message", nil)),
					}},
					table,
				},
			}}},
			"fyi\n\nthe shared message\n" + fenced,
		},
		"link preview's table not added to typed text": {
			MessageItem{Text: "see this", LegacyAttachments: []blockkit.LegacyAttachment{{
				FromURL: "https://example.com/report",
				Blocks:  []blockkit.Block{table},
			}}},
			"see this",
		},
		"link preview with only original_url, table not added either": {
			MessageItem{Text: "see this", LegacyAttachments: []blockkit.LegacyAttachment{{
				OriginalURL: "https://example.com/report",
				Blocks:      []blockkit.Block{table},
			}}},
			"see this",
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := MessageCopyText(c.msg); got != c.want {
				t.Errorf("MessageCopyText =\n%q\nwant\n%q", got, c.want)
			}
		})
	}
}

func TestMessagePaneViewUpdatesAuthorStatus(t *testing.T) {
	m := New([]MessageItem{{
		UserID: "U1", UserName: "alice", Text: "Hello", Timestamp: "10:30 AM",
	}}, "general")

	m.PatchUserStatus("U1", peerstatus.Status{Emoji: ":calendar:"})
	if got := ansi.Strip(m.View(20, 60)); !strings.Contains(got, "alice "+emojiutil.CodeMap()[":calendar:"]) {
		t.Fatalf("message header does not show the author's status:\n%s", got)
	}

	m.PatchUserStatus("U1", peerstatus.Status{Huddle: peerstatus.HuddleActive})
	if got := ansi.Strip(m.View(20, 60)); !strings.Contains(got, "alice "+peerstatus.HuddleGlyph) {
		t.Fatalf("message header does not replace the status with the huddle glyph:\n%s", got)
	}
}

// channel_join must render as a muted notice, not a normal chat
// bubble under the system bot's name, and the @mention in its text
// must still resolve.
func TestChannelJoinRendersAsSystemNotice(t *testing.T) {
	m := New([]MessageItem{{
		UserID:    "USLACKBOT",
		UserName:  "Slackbot",
		Text:      "<@U2> has joined the channel",
		Timestamp: "10:30 AM",
		Subtype:   "channel_join",
	}}, "general")
	m.SetUserNames(map[string]string{"U2": "alice"})

	got := ansi.Strip(m.View(20, 60))
	if strings.Contains(got, "Slackbot") {
		t.Errorf("channel_join message shows the system bot's display name instead of a muted notice:\n%s", got)
	}
	if !strings.Contains(got, "alice") {
		t.Errorf("channel_join message text should still resolve the @mention to a display name:\n%s", got)
	}
	if !strings.Contains(got, "has joined the channel") {
		t.Errorf("channel_join message body missing from render:\n%s", got)
	}
}

// The notice's mention/link handling re-applies TextPrimary after its
// own color, which -- unstripped -- would un-mute everything past the
// first @mention. Every channel_join/leave message starts with one.
func TestChannelJoinNoticeStaysMutedThroughMention(t *testing.T) {
	m := New(nil, "general")
	m.SetUserNames(map[string]string{"U2": "alice"})
	msg := MessageItem{
		UserID:    "USLACKBOT",
		UserName:  "Slackbot",
		Text:      "<@U2> has joined the channel",
		Timestamp: "10:30 AM",
		Subtype:   "channel_join",
	}

	content := RenderMessage(msg, 60, &RenderContext{UserNames: m.userNames, ChannelNames: m.channelNames}, RenderOptions{}).Content
	plain := ansi.Strip(content)
	if want := DividerStyle(59).Render(strings.TrimSpace(plain)); content != want {
		t.Errorf("notice is not uniformly muted-styled:\nraw:  %q\nwant: %q", content, want)
	}
}

func TestCanOpenThread(t *testing.T) {
	cases := []struct {
		name string
		msg  MessageItem
		want bool
	}{
		{"normal", MessageItem{TS: "1.0"}, true},
		{"notice no replies", MessageItem{Subtype: "channel_join"}, false},
		{"huddle no replies", MessageItem{Subtype: "huddle_thread"}, false},
		{"huddle with replies", MessageItem{Subtype: "huddle_thread", ReplyCount: 1}, true},
	}
	for _, c := range cases {
		if got := CanOpenThread(c.msg); got != c.want {
			t.Errorf("%s: CanOpenThread = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestMessagePaneNavigation(t *testing.T) {
	msgs := []MessageItem{
		{TS: "1.0", UserName: "alice", Text: "msg 1"},
		{TS: "2.0", UserName: "bob", Text: "msg 2"},
		{TS: "3.0", UserName: "carol", Text: "msg 3"},
	}

	m := New(msgs, "general")
	// Should start at bottom (newest message)
	if m.SelectedIndex() != 2 {
		t.Errorf("expected selected index 2, got %d", m.SelectedIndex())
	}

	m.MoveUp()
	if m.SelectedIndex() != 1 {
		t.Errorf("expected index 1 after move up, got %d", m.SelectedIndex())
	}
}

func TestMessagePaneAppend(t *testing.T) {
	m := New(nil, "general")

	m.AppendMessage(MessageItem{TS: "1.0", UserName: "alice", Text: "new message"})
	if len(m.Messages()) != 1 {
		t.Errorf("expected 1 message, got %d", len(m.Messages()))
	}
}

// TestHeaderGlyph_ByChannelType asserts that the message-pane header
// uses a type-aware glyph: # for public channels (default), \u25c6
// for private, \u25cf for dm/group_dm. The channel name itself
// follows the glyph verbatim.
func TestHeaderGlyph_ByChannelType(t *testing.T) {
	cases := []struct {
		chType    string
		wantGlyph string
	}{
		{"channel", "#"},
		{"", "#"}, // unspecified defaults to #
		{"private", "\u25c6"},
		{"dm", "\u25cf"},
		{"group_dm", "\u25cf"},
	}
	for _, tc := range cases {
		t.Run(tc.chType, func(t *testing.T) {
			m := New(nil, "general")
			m.SetChannel("Grant, Myles, Ray", "")
			m.SetChannelType(tc.chType)
			out := m.View(20, 60)
			// View output is ANSI-styled; just look for the glyph + space + name.
			want := tc.wantGlyph + " Grant, Myles, Ray"
			if !strings.Contains(out, want) {
				t.Errorf("type=%q: expected %q in header, got:\n%s", tc.chType, want, out)
			}
		})
	}
}

// GoToBottom must snap a wheel-scrolled-up viewport back to the newest
// message even when the selection cursor was already on the last row.
func TestGoToBottom_ForcesWheelScrolledViewportToBottom(t *testing.T) {
	m := p3Messages(t, 40, 0)
	_ = m.View(20, 80)
	m.ScrollUp(30)
	if _, ok := m.SelectedMessage(); !ok {
		t.Fatal("test setup: pane has no selection")
	}
	before := p3MsgRows(m.View(20, 80))
	if strings.Contains(strings.Join(before, "\n"), "mark039") {
		t.Fatal("test setup: newest message already visible after scrolling up")
	}

	m.GoToBottom()
	assertAtBottom(t, m.View(20, 80), "mark039")
}

// TestAppendMessage_AtBottomFollows asserts that an incoming message
// follows to the bottom when the user was already there.
func TestAppendMessage_AtBottomFollows(t *testing.T) {
	msgs := make([]MessageItem, 5)
	for i := range msgs {
		msgs[i] = MessageItem{
			TS:        "1.0",
			UserName:  "alice",
			Text:      "old",
			Timestamp: "10:00 AM",
		}
	}
	m := New(msgs, "general")
	_ = m.View(10, 60)

	m.AppendMessage(MessageItem{TS: "2.0", UserName: "bob", Text: "incoming", Timestamp: "10:01 AM"})

	wantIdx := len(m.Messages()) - 1
	if got := m.SelectedIndex(); got != wantIdx {
		t.Errorf("AppendMessage at bottom should follow: SelectedIndex=%d want=%d", got, wantIdx)
	}
	if !m.IsAtBottom() {
		t.Error("AppendMessage at bottom should leave model IsAtBottom() == true")
	}
}

// TestAppendMessage_ScrolledUpKeepsSelectionAndViewport asserts that an
// incoming message does not pull a user reading history back to the
// newest message, whether they moved the cursor up or wheel-scrolled.

func TestNewestRealMessageTS_SkipsLocalAndEphemeral(t *testing.T) {
	m := New([]MessageItem{
		{TS: "1.0", UserName: "a", Text: "real"},
		{TS: "local:1", UserName: "me", Text: "pending"},
		{TS: "2.0", UserName: "b", Text: "ephemeral", Ephemeral: true},
	}, "general")
	if got := m.NewestRealMessageTS(); got != "1.0" {
		t.Fatalf("got %q want 1.0", got)
	}
}

func TestAppendMessage_TallLastMessageKeepsFollowing(t *testing.T) {
	long := strings.Repeat("word ", 400)
	m := New([]MessageItem{{TS: "1.0", UserName: "alice", Text: "first", Timestamp: "10:00 AM"}}, "general")
	_ = m.View(10, 60) // layout once so the pane is at bottom

	m.AppendMessage(MessageItem{TS: "2.0", UserName: "bob", Text: long, Timestamp: "10:01 AM"})
	_ = m.View(10, 60) // lays out the tall message

	m.AppendMessage(MessageItem{TS: "3.0", UserName: "carol", Text: "third", Timestamp: "10:02 AM"})

	if got := m.SelectedIndex(); got != 2 {
		t.Fatalf("tall last message broke following: selected=%d want 2", got)
	}
	if !m.IsAtBottom() {
		t.Fatal("expected IsAtBottom after following a tall last message")
	}
}
func TestAppendMessage_ScrolledUpKeepsSelectionAndViewport(t *testing.T) {
	t.Run("selection above bottom", func(t *testing.T) {
		m := New([]MessageItem{
			{TS: "1.0", UserName: "alice", Text: "one", Timestamp: "10:00 AM"},
			{TS: "2.0", UserName: "alice", Text: "two", Timestamp: "10:01 AM"},
			{TS: "3.0", UserName: "alice", Text: "three", Timestamp: "10:02 AM"},
			{TS: "4.0", UserName: "alice", Text: "four", Timestamp: "10:03 AM"},
			{TS: "5.0", UserName: "alice", Text: "five", Timestamp: "10:04 AM"},
		}, "general")
		_ = m.View(10, 60)
		m.MoveUp()
		m.MoveUp()
		sel := m.SelectedIndex()
		if sel == len(m.Messages())-1 {
			t.Fatalf("test setup: expected selection above bottom, got %d", sel)
		}

		m.AppendMessage(MessageItem{TS: "6.0", UserName: "bob", Text: "incoming", Timestamp: "10:05 AM"})

		if got := m.SelectedIndex(); got != sel {
			t.Errorf("AppendMessage moved selection: got %d want %d", got, sel)
		}
		if m.IsAtBottom() {
			t.Error("AppendMessage should not report at bottom while scrolled up")
		}
	})

	t.Run("wheel scrolled up with cursor at newest", func(t *testing.T) {
		m := p3Messages(t, 40, 0)
		_ = m.View(20, 80)
		m.ScrollUp(30)
		before := p3MsgRows(m.View(20, 80))
		sel := m.SelectedIndex()
		y := m.YOffset()
		if m.IsAtBottom() && m.YOffset()+m.list.Height() >= m.list.Total() {
			t.Fatal("test setup: viewport is still at the bottom")
		}

		m.AppendMessage(MessageItem{TS: "1800000000.000000", UserName: "carol", Text: "fresh", Timestamp: "11:00 AM"})

		after := p3MsgRows(m.View(20, 80))
		if got := m.SelectedIndex(); got != sel {
			t.Errorf("selection moved: got %d want %d", got, sel)
		}
		if got := m.YOffset(); got != y {
			t.Errorf("YOffset moved: got %d want %d", got, y)
		}
		if before[m.ChromeHeight()] != after[m.ChromeHeight()] {
			t.Errorf("top visible row changed:\n before %q\n after  %q",
				before[m.ChromeHeight()], after[m.ChromeHeight()])
		}
	})
}

// TestScrollPreservedAcrossRenders asserts that mouse-wheel-style scrolling
// (ScrollUp / ScrollDown) is not undone by the next View() call. Without the
// snap-decoupling logic, every render would pull yOffset back to the line
// containing the selected message.
func TestScrollPreservedAcrossRenders(t *testing.T) {
	msgs := make([]MessageItem, 60)
	for i := range msgs {
		msgs[i] = MessageItem{
			TS:        "1.0",
			UserName:  "alice",
			Text:      "msg body",
			Timestamp: "10:00 AM",
		}
	}
	m := New(msgs, "general")
	// Render once so selection is snapped to bottom, then scroll up.
	_ = m.View(20, 80)
	startOffset := m.list.YOffset()
	m.ScrollUp(10)
	scrolled := m.list.YOffset()
	if scrolled >= startOffset {
		t.Fatalf("ScrollUp did not decrease yOffset: before=%d after=%d", startOffset, scrolled)
	}

	// Render again. The viewport scroll position (yOffset) must NOT snap back.
	// The cursor follows the scroll and clamps to the bottommost visible
	// message, but the scroll position itself is preserved.
	_ = m.View(20, 80)
	if m.list.YOffset() != scrolled {
		t.Errorf("yOffset snapped back after render: want %d, got %d", scrolled, m.list.YOffset())
	}

	// Moving selection DOWN past the bottom edge of the (scrolled) viewport
	// should re-snap the viewport down to keep the new selection visible.
	m.MoveDown()
	_ = m.View(20, 80)
	if m.list.YOffset() <= scrolled {
		t.Errorf("expected yOffset to re-snap down after moving selection below the fold: scrolled=%d got=%d", scrolled, m.list.YOffset())
	}
}

// markedMessages builds n messages with distinct TSes and a unique
// "markNNN" token per body, so a test can identify which message rendered
// at a given screen position from the rendered text alone.
func markedMessages(n int) []MessageItem {
	msgs := make([]MessageItem, n)
	for i := range msgs {
		msgs[i] = MessageItem{
			TS:        fmt.Sprintf("%d.000000", 1700000000+i),
			UserName:  "alice",
			Text:      fmt.Sprintf("mark%03d %s", i, strings.Repeat("word ", 30)),
			Timestamp: "10:00 AM",
		}
	}
	return msgs
}

var markRE = regexp.MustCompile(`mark(\d{3})`)

// topMarkedMessage returns the index embedded in the first "markNNN" token
// found in the rendered view, i.e. the message at the top of the viewport.
func topMarkedMessage(t *testing.T, view string) int {
	t.Helper()
	m := markRE.FindStringSubmatch(view)
	if m == nil {
		t.Fatalf("no marked message found in view:\n%s", view)
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		t.Fatalf("bad mark token %q: %v", m[1], err)
	}
	return n
}

// TestScrollAnchorPreservedAcrossWidthResize asserts that narrowing the
// pane keeps the same message anchored at the top of the viewport.
func TestScrollAnchorPreservedAcrossWidthResize(t *testing.T) {
	m := New(markedMessages(40), "general")
	_ = m.View(20, 80)
	m.ScrollUp(20) // leave the bottom-anchored state for a mid-scroll position
	before := m.View(20, 80)
	beforeTop := topMarkedMessage(t, before)

	after := m.View(20, 40) // narrower pane: every entry rewraps to more lines
	afterTop := topMarkedMessage(t, after)

	if afterTop != beforeTop {
		t.Errorf("narrowing jumped the viewport: was showing message %d at top, now showing %d", beforeTop, afterTop)
	}
}

// TestScrollAnchorPreservedAcrossWidening mirrors the test above in the
// other direction: widening shrinks the anchored entry's height, so the
// within-entry offset must be clamped or the restored yOffset overshoots
// into a later entry and skips messages.
func TestScrollAnchorPreservedAcrossWidening(t *testing.T) {
	m := New(markedMessages(300), "general")
	_ = m.View(20, 30) // narrow pane: entries wrap across many lines

	// Anchor on the last line of a mid-list entry, away from either end
	// so the final maxOffset clamp doesn't mask the bug.
	midIdx := 150
	m.list.SetYOffset(m.list.Offsets()[midIdx] + len(m.list.Entries()[midIdx].Lines) - 1)
	before := m.View(20, 30)
	beforeTop := topMarkedMessage(t, before)

	after := m.View(20, 160) // much wider: entries shrink to a couple of lines
	afterTop := topMarkedMessage(t, after)

	if afterTop != beforeTop {
		t.Errorf("widening jumped the viewport: was showing message %d at top, now showing %d", beforeTop, afterTop)
	}
}

// TestScrollAnchorBottomPreservedAcrossWidthResize asserts that a
// bottom-pinned viewport stays pinned to the bottom across a resize.
func TestScrollAnchorBottomPreservedAcrossWidthResize(t *testing.T) {
	m := New(markedMessages(40), "general")
	_ = m.View(20, 80) // default state is bottom-anchored

	_ = m.View(20, 40) // narrower pane: content grows taller

	// IsAtBottom reflects the selection cursor, not scroll position, so
	// check yOffset directly.
	if m.list.YOffset()+m.list.Height() < m.list.Total() {
		t.Errorf("resize un-pinned a bottom-anchored viewport: yOffset=%d lastViewHeight=%d totalLines=%d",
			m.list.YOffset(), m.list.Height(), m.list.Total())
	}
}

// selectionVisible reports whether the currently selected message's line range
// (as computed by the most recent View()) has at least one line inside the
// visible viewport window.
func selectionVisible(m *Model) bool {
	top := m.list.YOffset()
	bottom := m.list.YOffset() + m.list.Height()
	start, end := m.list.CursorSpan()
	return start < bottom && end > top
}

// TestCursorFollowsScrollUp asserts that scrolling the viewport up far enough
// to push the selected message off the bottom edge drags the cursor with it,
// clamping selection to the bottommost still-visible message.
func TestCursorFollowsScrollUp(t *testing.T) {
	msgs := make([]MessageItem, 60)
	for i := range msgs {
		msgs[i] = MessageItem{TS: "1.0", UserName: "alice", Text: "msg body", Timestamp: "10:00 AM"}
	}
	m := New(msgs, "general")
	_ = m.View(20, 80)
	startSel := m.SelectedIndex() // bottom
	if startSel != len(msgs)-1 {
		t.Fatalf("setup: expected selection at bottom %d, got %d", len(msgs)-1, startSel)
	}

	m.ScrollUp(10)
	_ = m.View(20, 80)

	if m.SelectedIndex() >= startSel {
		t.Errorf("cursor did not follow scroll up: before=%d after=%d", startSel, m.SelectedIndex())
	}
	if !selectionVisible(m) {
		t.Errorf("selection not visible after scroll up: sel=[%d,%d) window=[%d,%d)",
			cursorStart(m), cursorEnd(m), m.list.YOffset(), m.list.YOffset()+m.list.Height())
	}
}

// TestCursorFollowsScrollDown asserts that scrolling the viewport down far
// enough to push the selected message off the top edge drags the cursor with
// it, clamping selection to the topmost still-visible message.
func TestCursorFollowsScrollDown(t *testing.T) {
	msgs := make([]MessageItem, 60)
	for i := range msgs {
		msgs[i] = MessageItem{TS: "1.0", UserName: "alice", Text: "msg body", Timestamp: "10:00 AM"}
	}
	m := New(msgs, "general")
	m.GoToTop()
	_ = m.View(20, 80)
	startSel := m.SelectedIndex() // top
	if startSel != 0 {
		t.Fatalf("setup: expected selection at top 0, got %d", startSel)
	}

	m.ScrollDown(20)
	_ = m.View(20, 80)

	if m.SelectedIndex() <= startSel {
		t.Errorf("cursor did not follow scroll down: before=%d after=%d", startSel, m.SelectedIndex())
	}
	if !selectionVisible(m) {
		t.Errorf("selection not visible after scroll down: sel=[%d,%d) window=[%d,%d)",
			cursorStart(m), cursorEnd(m), m.list.YOffset(), m.list.YOffset()+m.list.Height())
	}
}

// TestCursorUnchangedWhenScrollKeepsSelectionVisible asserts that a small
// scroll that leaves the selected message on-screen does not move the cursor.
func TestCursorUnchangedWhenScrollKeepsSelectionVisible(t *testing.T) {
	msgs := make([]MessageItem, 60)
	for i := range msgs {
		msgs[i] = MessageItem{TS: "1.0", UserName: "alice", Text: "msg body", Timestamp: "10:00 AM"}
	}
	m := New(msgs, "general")
	_ = m.View(20, 80)
	startSel := m.SelectedIndex()

	// Scroll up by a single line; the selected (bottom) message should still
	// have lines on-screen, so the cursor must not move.
	m.ScrollUp(1)
	_ = m.View(20, 80)

	if m.SelectedIndex() != startSel {
		t.Errorf("cursor moved on a scroll that kept selection visible: before=%d after=%d",
			startSel, m.SelectedIndex())
	}
	if !selectionVisible(m) {
		t.Errorf("selection unexpectedly off-screen after 1-line scroll")
	}
}

func TestUpdateMessageInPlace_Found(t *testing.T) {
	msgs := []MessageItem{
		{TS: "1.0", UserName: "alice", Text: "old"},
		{TS: "2.0", UserName: "bob", Text: "hello"},
	}
	m := New(msgs, "general")
	got := m.UpdateMessageInPlace(MessageItem{TS: "2.0", Text: "hello edited", IsEdited: true})
	if !got {
		t.Fatalf("expected UpdateMessageInPlace to return true for existing TS")
	}
	all := m.messages
	if all[1].Text != "hello edited" {
		t.Errorf("text not updated: %q", all[1].Text)
	}
	if !all[1].IsEdited {
		t.Error("IsEdited not set")
	}
	if all[0].Text != "old" {
		t.Error("other messages should be untouched")
	}
}

func TestUpdateMessageInPlace_NotFound(t *testing.T) {
	m := New([]MessageItem{{TS: "1.0", Text: "a"}}, "general")
	got := m.UpdateMessageInPlace(MessageItem{TS: "does-not-exist", Text: "x"})
	if got {
		t.Error("expected false when TS missing")
	}
}

func TestRemoveMessageByTS_Middle(t *testing.T) {
	m := New([]MessageItem{
		{TS: "1.0", Text: "a"},
		{TS: "2.0", Text: "b"},
		{TS: "3.0", Text: "c"},
	}, "general")
	// Selection starts at bottom (index 2 = "c").
	got := m.RemoveMessageByTS("2.0")
	if !got {
		t.Fatal("expected true")
	}
	all := m.messages
	if len(all) != 2 || all[0].TS != "1.0" || all[1].TS != "3.0" {
		t.Errorf("unexpected messages after remove: %+v", all)
	}
	// Removed index 1 was <= selected (2) → selected decrements to 1.
	if m.SelectedIndex() != 1 {
		t.Errorf("expected selected=1 after removing earlier message, got %d", m.SelectedIndex())
	}
}

func TestRemoveMessageByTS_RemovesSelected(t *testing.T) {
	m := New([]MessageItem{
		{TS: "1.0", Text: "a"},
		{TS: "2.0", Text: "b"},
		{TS: "3.0", Text: "c"},
	}, "general")
	// Selection starts at index 2; remove TS "3.0" (the selected one).
	got := m.RemoveMessageByTS("3.0")
	if !got {
		t.Fatal("expected true")
	}
	if m.SelectedIndex() != 1 {
		t.Errorf("expected selected clamped to 1, got %d", m.SelectedIndex())
	}
}

func TestRemoveMessageByTS_NotFound(t *testing.T) {
	m := New([]MessageItem{{TS: "1.0", Text: "a"}}, "general")
	if m.RemoveMessageByTS("nope") {
		t.Error("expected false when TS missing")
	}
	if len(m.messages) != 1 {
		t.Error("messages should be unchanged when TS missing")
	}
}

func TestRemoveMessageByTS_LastBecomesEmpty(t *testing.T) {
	m := New([]MessageItem{{TS: "1.0", Text: "a"}}, "general")
	if !m.RemoveMessageByTS("1.0") {
		t.Fatal("expected true")
	}
	if len(m.messages) != 0 {
		t.Error("expected empty after removing last")
	}
	if _, ok := m.SelectedMessage(); ok {
		t.Error("SelectedMessage should be (_, false) when empty")
	}
}

// makeTestPNG synthesizes a w×h RGBA PNG. Used as fixture bytes
// for the inline-image cache so tests don't need network access.
func makeTestPNG(w, h int) []byte {
	src := stdimage.NewRGBA(stdimage.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			src.Set(x, y, imgcolor.RGBA{R: uint8(x), G: uint8(y), B: 128, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := imgpng.Encode(&buf, src); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

// TestImageReady_DoesNotChangeMessageHeight is the headline behavioral
// guarantee of the inline-image pipeline: the user's scroll position
// must not jump when an image transitions from the loading placeholder
// to the rendered bytes. The placeholder block reserves exactly the
// same number of rows as the eventual image, so the cached entry
// height for the message must be identical across the two renders.
//
// The test injects the image bytes directly into the on-disk cache (no
// HTTP), then simulates the goroutine completion via HandleImageReady
// (which is what App.Update wires to ImageReadyMsg in Phase 5.6).
func TestImageReady_DoesNotChangeMessageHeight(t *testing.T) {
	cache, err := imgpkg.NewCache(t.TempDir(), 10)
	if err != nil {
		t.Fatalf("NewCache: %v", err)
	}
	fetcher := imgpkg.NewFetcher(cache, nil)

	const channel = "C123"
	const ts = "1700000000.000100"
	const fileID = "F0123ABCD"

	msg := MessageItem{
		TS:        ts,
		UserID:    "U1",
		UserName:  "alice",
		Text:      "look at this",
		Timestamp: "10:30 AM",
		Attachments: []Attachment{{
			Kind:   "image",
			Name:   "screenshot.png",
			URL:    "https://example.com/perma",
			FileID: fileID,
			Mime:   "image/png",
			Thumbs: []ThumbSpec{{URL: "https://example.com/720.png", W: 720, H: 720}},
		}},
	}

	m := New([]MessageItem{msg}, channel)
	m.SetImageContext(imgrender.ImageContext{
		Protocol:   imgpkg.ProtoHalfBlock,
		Fetcher:    fetcher,
		CellPixels: stdimage.Pt(8, 16),
		MaxRows:    20,
		// SendMsg deliberately nil: we drive the "image arrived"
		// transition synchronously via HandleImageReady below
		// rather than relying on the prefetcher goroutine.
		SendMsg: nil,
	})

	const width = 80
	const height = 30

	// First render: cache is empty → placeholder is emitted at the
	// reserved size. (A fetch goroutine is spawned but its result
	// races with the second render; we don't depend on it.)
	_ = m.View(height, width)

	heightBefore := -1
	for _, e := range m.list.Entries() {
		if e.Ref == 0 {
			heightBefore = len(e.Lines)
			break
		}
	}
	if heightBefore < 0 {
		t.Fatal("could not find message entry in cache after first render")
	}

	// Inject the image bytes directly. Key format from
	// renderAttachmentBlock is "<FileID>-<suffix>" where suffix is
	// max(thumb.W, thumb.H) of the picked thumb. PickThumb chooses
	// the smallest thumb satisfying the pixel target; for a single
	// 720×720 thumb that's always the one picked, with suffix "720".
	pngBytes := makeTestPNG(720, 720)
	if _, err := cache.Put(fileID+"-720", "png", pngBytes); err != nil {
		t.Fatalf("cache.Put: %v", err)
	}

	// Simulate the prefetcher goroutine completion. This is what
	// App.Update calls when ImageReadyMsg lands.
	m.HandleImageReady(channel, ts, "")

	// Second render: bytes are now cached → real image render.
	_ = m.View(height, width)

	heightAfter := -1
	for _, e := range m.list.Entries() {
		if e.Ref == 0 {
			heightAfter = len(e.Lines)
			break
		}
	}
	if heightAfter < 0 {
		t.Fatal("could not find message entry in cache after second render")
	}

	if heightAfter != heightBefore {
		t.Errorf("message height changed across image load: before=%d after=%d (placeholder must reserve exactly the rendered image's height)", heightBefore, heightAfter)
	}
}

// setupImageMessageModel builds a Model with a single image-bearing
// message whose bytes are pre-staged in the on-disk cache AND the
// in-memory decoded memo. The memo prime is required because
// Fetcher.Cached is now memo-only (it no longer falls back to disk
// decode -- see fetcher.go:Cached docstring); without priming the
// memo, the first View() would render the loading placeholder
// instead of the actual image and the byte-presence assertions
// downstream would fail.
//
// Memo prime is done via a synchronous Fetch call: Fetch's
// disk-cache check (fetcher.go:226) sees the byte we just put,
// skips the HTTP semaphore, decodes + downscales + memoizes. The
// URL is unused on the disk-hit path so any placeholder URL works.
//
// pixelTarget is derived from the same computation the renderer
// will use at View(60, 80) given the test's static parameters
// (CellPixels=(8,16), MaxRows=20, no MaxCols, single 720x720 thumb,
// contentWidth = 80 - 4 = 76). computeImageTarget yields
// (40, 20) cells -> (320, 320) pixels for a square thumb.
func setupImageMessageModel(t *testing.T, protocol imgpkg.Protocol) *Model {
	t.Helper()
	cache, err := imgpkg.NewCache(t.TempDir(), 10)
	if err != nil {
		t.Fatalf("NewCache: %v", err)
	}
	fetcher := imgpkg.NewFetcher(cache, nil)
	const fileID = "F0123ABCD"
	const key = fileID + "-720"
	pngBytes := makeTestPNG(720, 720)
	if _, err := cache.Put(key, "png", pngBytes); err != nil {
		t.Fatalf("cache.Put: %v", err)
	}
	// Prime the in-memory decoded memo via Fetch. Fetch's singleflight
	// + disk-cache check skips the network when the bytes are already
	// on disk; we just need the decoded image to live in fetcher.decoded
	// so the renderer's Cached() lookup hits.
	if _, err := fetcher.Fetch(context.Background(), imgpkg.FetchRequest{
		Key:    key,
		URL:    "unused://disk-cache-hits-skip-network",
		Target: stdimage.Pt(320, 320),
	}); err != nil {
		t.Fatalf("Fetch (memo prime): %v", err)
	}
	msg := MessageItem{
		TS:        "1700000000.000100",
		UserID:    "U1",
		UserName:  "alice",
		Text:      "look at this",
		Timestamp: "10:30 AM",
		Attachments: []Attachment{{
			Kind:   "image",
			Name:   "screenshot.png",
			URL:    "https://example.com/perma",
			FileID: fileID,
			Mime:   "image/png",
			Thumbs: []ThumbSpec{{URL: "https://example.com/720.png", W: 720, H: 720}},
		}},
	}
	m := New([]MessageItem{msg}, "C123")
	ctx := imgrender.ImageContext{
		Protocol:   protocol,
		Fetcher:    fetcher,
		CellPixels: stdimage.Pt(8, 16),
		MaxRows:    20,
	}
	if protocol == imgpkg.ProtoKitty {
		ctx.KittyRender = imgpkg.NewKittyRenderer(imgpkg.NewRegistry())
	}
	m.SetImageContext(ctx)
	return m
}

// TestView_SixelFullVisibility_PublishesPlacement asserts that a fully
// visible sixel image is published as a placement rather than embedded in
// the frame string. Bytes in the frame would have to be re-emitted every
// render (bubbletea rewrites a line whenever its content changes) and
// could never be erased; the App paints placements out-of-band instead.
func TestView_SixelFullVisibility_PublishesPlacement(t *testing.T) {
	m := setupImageMessageModel(t, imgpkg.ProtoSixel)
	// A tall viewport ensures the entire image (~20 rows + chrome + body)
	// fits without clipping.
	out := m.View(60, 80)
	if strings.Contains(out, "\x1bP") {
		t.Error("sixel bytes leaked into the frame string; they must be painted out-of-band")
	}
	placements := m.SixelPlacements()
	if len(placements) != 1 {
		t.Fatalf("SixelPlacements() = %d, want 1 for a fully visible image", len(placements))
	}
	p := placements[0]
	if len(p.Bytes) == 0 || !strings.HasPrefix(string(p.Bytes), "\x1bP") {
		t.Error("placement carries no sixel DCS payload")
	}
	if p.Rows <= 0 || p.Cols <= 0 {
		t.Errorf("placement footprint = %dx%d, want a positive erase region", p.Cols, p.Rows)
	}
	if p.Key == "" {
		t.Error("placement has no identity key; the painter cannot detect changes")
	}
	if p.MarginSGR != "" {
		t.Errorf("inline image MarginSGR = %q, want empty: its margin cells are not blank gutter", p.MarginSGR)
	}
}

// The published placement's Col must be the message content column
// (contentColBase), not 0: with Col 0 the painter places the image at
// the pane's content-left edge, shifting it left under the message
// border / avatar and away from its placeholder.
func TestView_SixelPlacementColumnMatchesContentColBase(t *testing.T) {
	m := setupImageMessageModel(t, imgpkg.ProtoSixel)
	_ = m.View(80, 60)
	placements := m.SixelPlacements()
	if len(placements) != 1 {
		t.Fatalf("SixelPlacements() = %d, want 1", len(placements))
	}
	if placements[0].Col != 1 {
		t.Fatalf("placement Col = %d, want 1 (contentColBase without avatar)", placements[0].Col)
	}
}

// With an avatar the message content moves 5 columns right, so the
// placement column must shift with it.
func TestView_SixelPlacementColumnWithAvatar(t *testing.T) {
	m := setupImageMessageModel(t, imgpkg.ProtoSixel)
	m.SetAvatarFunc(func(string) string { return "▀▀▀▀\n▄▄▄▄" })
	_ = m.View(80, 60)
	placements := m.SixelPlacements()
	if len(placements) != 1 {
		t.Fatalf("SixelPlacements() = %d, want 1", len(placements))
	}
	if placements[0].Col != 6 {
		t.Fatalf("placement Col = %d, want 6 (contentColBase with avatar)", placements[0].Col)
	}
}

// TestView_SixelPartialVisibility_UsesFallback asserts that when the
// sixel image straddles the bottom edge of the viewport (some rows
// clipped), View() does NOT emit the sixel byte stream — it must
// substitute the per-row halfblock fallback for the visible rows of
// the image. Sixel terminals can't render a partial image; emitting
// the bytes anyway would push pixels below the pane.
func TestView_SixelPartialVisibility_UsesFallback(t *testing.T) {
	m := setupImageMessageModel(t, imgpkg.ProtoSixel)
	// First, render with enough room to know how tall the entry is and
	// where the image starts. Then choose a viewport height that cuts
	// the image in the middle.
	_ = m.View(60, 80)
	var entryHeight int
	for _, e := range m.list.Entries() {
		if e.Ref == 0 {
			entryHeight = len(e.Lines)
			break
		}
	}
	if entryHeight == 0 {
		t.Fatal("could not measure entry height")
	}
	// Halve the height so the image is clipped at the bottom.
	clipped := m.View(entryHeight/2+m.chromeHeight, 80)
	if strings.Contains(clipped, "\x1bP") {
		t.Errorf("expected View() output to OMIT the sixel DCS escape under partial visibility; bytes leaked anyway")
	}
	if n := len(m.SixelPlacements()); n != 0 {
		t.Errorf("SixelPlacements() = %d under partial visibility, want 0 (halfblock fallback covers it)", n)
	}
}

// A spliced fallback row replaces a fully composed pane row, so it
// must keep that row's left border and background fill: a bare
// halfblock row shifts the image one column left under the border and
// leaves the row short.
func TestView_SixelPartialVisibility_FallbackKeepsBorderAndWidth(t *testing.T) {
	m := setupImageMessageModel(t, imgpkg.ProtoSixel)
	_ = m.View(60, 80)
	var entryHeight int
	for _, e := range m.list.Entries() {
		if e.Ref == 0 {
			entryHeight = len(e.Lines)
			break
		}
	}
	if entryHeight == 0 {
		t.Fatal("could not measure entry height")
	}
	clipped := m.View(entryHeight/2+m.chromeHeight, 80)

	for _, line := range strings.Split(clipped, "\n") {
		plain := ansi.Strip(line)
		if !strings.ContainsAny(plain, "▀▄") {
			continue // not a fallback row
		}
		if !strings.HasPrefix(plain, "▌") {
			t.Errorf("fallback row lost its left border: %q", plain[:min(12, len(plain))])
		}
		// The halfblock glyphs must sit right of the border column, and
		// the row must fill the pane width so no stale pixels show
		// right of the image.
		if w := ansi.StringWidth(line); w != 80 {
			t.Errorf("fallback row width = %d, want 80 (full pane width)", w)
		}
	}
}

// TestView_KittyEmitsUploadEscape asserts that when a kitty-rendered
// image is in the visible window, View() emits the kitty
// transmit-and-display escape (begins with "\x1b_G") via the captured
// per-frame flushes. The kitty registry's first-render-of-id contract
// guarantees this happens exactly once per image per frame.
func TestView_KittyEmitsUploadEscape(t *testing.T) {
	m := setupImageMessageModel(t, imgpkg.ProtoKitty)
	// Capture the kitty side-channel output. The upload escape is
	// written directly to imgpkg.KittyOutput (not embedded in View()'s
	// return string) because bubbletea/lipgloss strip APC sequences.
	saved := imgpkg.KittyOutput
	defer func() { imgpkg.KittyOutput = saved }()
	var buf bytes.Buffer
	imgpkg.KittyOutput = &buf

	_ = m.View(60, 80)
	if !strings.Contains(buf.String(), "\x1b_G") {
		t.Errorf("expected kitty side-channel to receive a graphics escape (\\x1b_G) for the visible image's upload; got %d bytes without it", buf.Len())
	}
}

// TestHitTest_OnImageRegion asserts that View() captures a click-
// detection hit rect for each inline image attachment and that the
// public HitTest method returns the correct (msgIdx, attIdx, fileID)
// triple for coordinates inside the rect — and ok=false elsewhere.
//
// We pre-stage the image bytes via setupImageMessageModel so the
// FIRST View() takes the rendered (non-placeholder) path. The
// expected fileID is the same fixture ID setupImageMessageModel
// hard-codes ("F0123ABCD").
func TestHitTest_OnImageRegion(t *testing.T) {
	m := setupImageMessageModel(t, imgpkg.ProtoHalfBlock)

	// Drive a render to populate m.lastHits.
	_ = m.View(60, 80)

	if len(frameHits(m.list, entrylist.HitImage)) == 0 {
		t.Fatal("expected at least one hit rect after View() with a cached image attachment")
	}

	h := frameHits(m.list, entrylist.HitImage)[0]

	// Sanity: the rect must be non-empty in both dimensions.
	if h.RowEnd <= h.RowStart || h.ColEnd <= h.ColStart {
		t.Fatalf("hit rect is degenerate: rows=[%d,%d) cols=[%d,%d)", h.RowStart, h.RowEnd, h.ColStart, h.ColEnd)
	}

	// Hit-test the center of the image footprint. We expect the
	// fixture's fileID and (msgIdx=0, attIdx=0) since the test
	// model has exactly one message with exactly one attachment.
	rowMid := (h.RowStart + h.RowEnd) / 2
	colMid := (h.ColStart + h.ColEnd) / 2
	msgIdx, attIdx, fileID, ok := m.HitTest(rowMid, colMid)
	if !ok {
		t.Fatalf("HitTest(%d,%d) returned ok=false for a coordinate inside the recorded hit rect", rowMid, colMid)
	}
	if fileID != "F0123ABCD" {
		t.Errorf("HitTest fileID got %q want %q", fileID, "F0123ABCD")
	}
	if msgIdx != 0 || attIdx != 0 {
		t.Errorf("HitTest got (msgIdx=%d, attIdx=%d), want (0, 0)", msgIdx, attIdx)
	}

	// A coordinate to the LEFT of the image (column 0 — landing on
	// the thick left border) must not register as a hit: the border
	// is chrome, not part of the image footprint.
	if _, _, _, ok := m.HitTest(rowMid, 0); ok {
		t.Error("HitTest(_, 0) should not hit (column 0 is the thick-left-border)")
	}

	// A coordinate ABOVE the image (row 0 — username/timestamp row,
	// which precedes the image inside the message body) must not
	// register either.
	if _, _, _, ok := m.HitTest(0, colMid); ok {
		t.Error("HitTest(0, _) should not hit (row 0 is above the image footprint)")
	}

	// A coordinate just past the right edge must not register.
	if _, _, _, ok := m.HitTest(rowMid, h.ColEnd); ok {
		t.Errorf("HitTest at colEnd=%d (exclusive boundary) should not hit", h.ColEnd)
	}
}

// TestHitTest_NoHitsBeforeView guards against the trivial bug of a
// stale hit slice surviving across a model with no rendered images.
// A fresh Model that has never been View()'d must return ok=false
// for any coordinate.
func TestHitTest_NoHitsBeforeView(t *testing.T) {
	m := New(nil, "C123")
	if _, _, _, ok := m.HitTest(0, 0); ok {
		t.Error("HitTest on a never-rendered Model should return ok=false")
	}
}

// TestModel_HandleImageReady_PerEntryInvalidation asserts that when
// an ImageReadyMsg lands for a single message, the model invalidates
// only that message's cached row -- sibling entries must survive
// untouched. This is the perf invariant that prevents N back-to-back
// full-cache walks when N images arrive in a burst (channel switch
// into unseen history; scroll-up to a region with many attachments).
//
// Today's HandleImageReady sets m.cache = nil and forces buildCache
// to walk every message in the channel on the next View(). The test
// captures a sibling entry's rendered lines BEFORE the call and
// asserts they are still present (and identical) AFTER.
func TestModel_HandleImageReady_PerEntryInvalidation(t *testing.T) {
	const channel = "C-perf"
	msgs := []MessageItem{
		{TS: "1700000001.000000", UserID: "U1", UserName: "alice", Text: "first", Timestamp: "10:30 AM"},
		{TS: "1700000002.000000", UserID: "U2", UserName: "bob", Text: "second (target)", Timestamp: "10:31 AM"},
		{TS: "1700000003.000000", UserID: "U3", UserName: "carol", Text: "third", Timestamp: "10:32 AM"},
	}
	m := New(msgs, channel)

	// Drive a render to populate the cache.
	_ = m.View(20, 60)
	if m.cache == nil {
		t.Fatal("expected cache populated after View()")
	}

	// Snapshot the sibling entries (indices for the first and third
	// messages) so we can compare them after the invalidation.
	firstIdx := m.entryIdx("1700000001.000000")
	if firstIdx < 0 {
		t.Fatal("could not find first message entry index")
	}
	thirdIdx := m.entryIdx("1700000003.000000")
	if thirdIdx < 0 {
		t.Fatal("could not find third message entry index")
	}
	firstBefore := append([]string(nil), m.list.Entries()[firstIdx].Lines...)
	thirdBefore := append([]string(nil), m.list.Entries()[thirdIdx].Lines...)
	firstHeightBefore := len(m.list.Entries()[firstIdx].Lines)
	thirdHeightBefore := len(m.list.Entries()[thirdIdx].Lines)

	// Simulate an image arriving for the SECOND message only. The
	// non-empty key is what the prefetcher dispatches in production
	// (legacy "" key still nils the whole cache for safety; this
	// test exercises the fast path).
	m.HandleImageReady(channel, "1700000002.000000", "F222-720")

	if m.cache == nil {
		t.Fatal("HandleImageReady with non-empty key should not nil the entire cache; sibling rebuilds defeat the perf optimization")
	}

	// Drive a second render so any pending partial rebuild lands.
	// Sibling entries must be present and identical after the render.
	_ = m.View(20, 60)

	firstIdxAfter := m.entryIdx("1700000001.000000")
	if firstIdxAfter < 0 {
		t.Fatal("first message entry missing from index after HandleImageReady")
	}
	thirdIdxAfter := m.entryIdx("1700000003.000000")
	if thirdIdxAfter < 0 {
		t.Fatal("third message entry missing from index after HandleImageReady")
	}

	if got := len(m.list.Entries()[firstIdxAfter].Lines); got != firstHeightBefore {
		t.Errorf("sibling (first) entry height changed: before=%d after=%d", firstHeightBefore, got)
	}
	if got := len(m.list.Entries()[thirdIdxAfter].Lines); got != thirdHeightBefore {
		t.Errorf("sibling (third) entry height changed: before=%d after=%d", thirdHeightBefore, got)
	}

	if !equalLines(firstBefore, m.list.Entries()[firstIdxAfter].Lines) {
		t.Errorf("sibling (first) entry linesNormal changed across HandleImageReady -- sibling was rebuilt unnecessarily")
	}
	if !equalLines(thirdBefore, m.list.Entries()[thirdIdxAfter].Lines) {
		t.Errorf("sibling (third) entry linesNormal changed across HandleImageReady -- sibling was rebuilt unnecessarily")
	}
}

func TestModel_HandleImageReady_IgnoresUnloadedMessage(t *testing.T) {
	m := New([]MessageItem{{TS: "1700000000.000100", Text: "current"}}, "general")
	m.View(20, 80)
	before := m.Version()

	m.HandleImageReady("general", "1700000001.000100", "image-from-old-history")

	if m.Version() != before || len(m.staleEntries) != 0 {
		t.Fatal("late image completion dirtied the pane for a message that is no longer loaded")
	}
}

// TestModel_HandleAvatarReady_PerUserStaleInvalidation asserts that
// when an AvatarReadyMsg lands for a userID, the model marks ONLY the
// cache slots authored by that user as stale -- siblings (entries from
// other users) must survive untouched. This is the perf invariant that
// prevents N back-to-back full-cache rebuilds when a busy channel's
// scrollback brings in N unique authors and their avatars arrive in a
// burst over many bubbletea ticks.
//
// Before the fix HandleAvatarReady did m.cache = nil, forcing
// buildCache to walk every message and re-run the markdown / wordwrap
// / blockkit pipeline. Now it mirrors HandleImageReady's per-TS stale
// path: only the affected messages rebuild on the next View(), via
// partialRebuild.
func TestModel_HandleAvatarReady_PerUserStaleInvalidation(t *testing.T) {
	const channel = "C-avatar-perf"
	msgs := []MessageItem{
		{TS: "1700000001.000000", UserID: "U1", UserName: "alice", Text: "first by alice", Timestamp: "10:30 AM"},
		{TS: "1700000002.000000", UserID: "U2", UserName: "bob", Text: "by bob (target)", Timestamp: "10:31 AM"},
		{TS: "1700000003.000000", UserID: "U3", UserName: "carol", Text: "by carol", Timestamp: "10:32 AM"},
		{TS: "1700000004.000000", UserID: "U2", UserName: "bob", Text: "second by bob (target)", Timestamp: "10:33 AM"},
	}
	m := New(msgs, channel)
	_ = m.View(20, 60)
	if m.cache == nil {
		t.Fatal("expected cache populated after View()")
	}

	aliceIdx := m.entryIdx("1700000001.000000")
	carolIdx := m.entryIdx("1700000003.000000")
	aliceBefore := append([]string(nil), m.list.Entries()[aliceIdx].Lines...)
	carolBefore := append([]string(nil), m.list.Entries()[carolIdx].Lines...)

	m.HandleAvatarReady("U2")

	if m.cache == nil {
		t.Fatal("HandleAvatarReady must not nil the entire cache; siblings get rebuilt unnecessarily")
	}
	if _, ok := m.staleEntries["1700000002.000000"]; !ok {
		t.Error("expected bob's first message marked stale")
	}
	if _, ok := m.staleEntries["1700000004.000000"]; !ok {
		t.Error("expected bob's second message marked stale")
	}
	if _, ok := m.staleEntries["1700000001.000000"]; ok {
		t.Error("alice's message must NOT be marked stale (different author)")
	}
	if _, ok := m.staleEntries["1700000003.000000"]; ok {
		t.Error("carol's message must NOT be marked stale (different author)")
	}

	// Drive the partial rebuild and confirm siblings are byte-identical.
	_ = m.View(20, 60)

	if !equalLines(aliceBefore, m.list.Entries()[m.entryIdx("1700000001.000000")].Lines) {
		t.Error("alice's cached lines changed across HandleAvatarReady -- sibling rebuilt unnecessarily")
	}
	if !equalLines(carolBefore, m.list.Entries()[m.entryIdx("1700000003.000000")].Lines) {
		t.Error("carol's cached lines changed across HandleAvatarReady -- sibling rebuilt unnecessarily")
	}
}

// TestModel_HandleAvatarReady_UnknownUserIDNoOp covers the case where
// AvatarReadyMsg arrives for a user whose messages aren't loaded in
// the active channel (e.g. they're in another channel's history that
// happens to share the workspace). Must not dirty the cache.
func TestModel_HandleAvatarReady_UnknownUserIDNoOp(t *testing.T) {
	msgs := []MessageItem{
		{TS: "1700000001.000000", UserID: "U1", UserName: "alice", Text: "hi", Timestamp: "10:30 AM"},
	}
	m := New(msgs, "C")
	_ = m.View(20, 60)

	beforeVersion := m.Version()
	m.HandleAvatarReady("U_NOT_IN_CHANNEL")

	if len(m.staleEntries) != 0 {
		t.Errorf("staleEntries should remain empty; got %d", len(m.staleEntries))
	}
	if m.Version() != beforeVersion {
		t.Error("AvatarReady for non-present user should not dirty the version")
	}
}

// TestModel_HandleAvatarReady_EmptyUserIDNoOp guards the no-op path so
// a stray empty event from the host wiring doesn't pointlessly dirty
// the cache.
func TestModel_HandleAvatarReady_EmptyUserIDNoOp(t *testing.T) {
	m := New([]MessageItem{{TS: "1", UserID: "U1", UserName: "a", Text: "hi"}}, "C")
	_ = m.View(20, 60)
	beforeVersion := m.Version()
	m.HandleAvatarReady("")
	if m.Version() != beforeVersion {
		t.Error("HandleAvatarReady(\"\") should not dirty the version")
	}
}

// A huddle with replies is drawn as its starter's message, so the starter's
// avatar arriving must repaint it even though the stored author is Slackbot.
func TestModel_HandleAvatarReady_MarksHuddleStarterEntry(t *testing.T) {
	msgs := []MessageItem{
		{TS: "1700000001.000000", UserID: "USLACKBOT", UserName: "Slackbot", Subtype: "huddle_thread", ReplyCount: 1,
			HuddleRoom: &HuddleRoom{CreatedBy: "UFAKE0002"}, Timestamp: "10:30 AM"},
		{TS: "1700000002.000000", UserID: "UFAKE0003", UserName: "carol", Text: "other", Timestamp: "10:31 AM"},
	}
	m := New(msgs, "C")
	_ = m.View(20, 60)
	m.HandleAvatarReady("UFAKE0002")
	if _, ok := m.staleEntries["1700000001.000000"]; !ok {
		t.Error("huddle starter's avatar must mark the huddle entry stale")
	}
	if _, ok := m.staleEntries["1700000002.000000"]; ok {
		t.Error("an unrelated entry must not be marked stale")
	}
}

func equalLines(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestUpsertSelfSent_ReplacesRacingWSEcho asserts that when the WS
// echo of our own message races ahead of the HTTP response and
// AppendMessage stores the WS-echo MessageItem first, calling
// UpsertSelfSent with the optimistic version replaces the existing
// entry's content. This ensures the converted-mrkdwn text from
// internal/slack/mrkdwn always wins for self-sent messages.
func TestUpsertSelfSent_ReplacesRacingWSEcho(t *testing.T) {
	m := New(nil, "general")

	// Simulate WS echo arriving first with text Slack normalized.
	wsEcho := MessageItem{
		TS:        "1.0",
		UserID:    "U1",
		UserName:  "grant",
		Text:      "Hello World",
		Timestamp: "12:21 PM",
	}
	m.AppendMessage(wsEcho)
	if got := m.Messages()[0].Text; got != "Hello World" {
		t.Fatalf("setup: WS-echo text not stored, got %q", got)
	}

	// Now the optimistic MessageSentMsg arrives with our converted mrkdwn.
	optimistic := MessageItem{
		TS:        "1.0",
		UserID:    "U1",
		UserName:  "grant",
		Text:      "Hello\nWorld",
		Timestamp: "12:21 PM",
	}
	m.UpsertSelfSent(optimistic)

	if n := len(m.Messages()); n != 1 {
		t.Fatalf("got %d messages, want 1 (upsert should not duplicate)", n)
	}
	if got := m.Messages()[0].Text; got != "Hello\nWorld" {
		t.Errorf("Text = %q, want %q (optimistic should replace WS-echo)", got, "Hello\nWorld")
	}
}

// TestUpsertSelfSent_AppendsWhenNoExisting asserts that when no
// message with the given TS exists yet (the common case where the
// HTTP response arrives before the WS echo), UpsertSelfSent simply
// appends the message.
func TestUpsertSelfSent_AppendsWhenNoExisting(t *testing.T) {
	m := New(nil, "general")
	msg := MessageItem{
		TS:        "1.0",
		UserID:    "U1",
		UserName:  "grant",
		Text:      "Hello\nWorld",
		Timestamp: "12:21 PM",
	}
	m.UpsertSelfSent(msg)

	if n := len(m.Messages()); n != 1 {
		t.Fatalf("got %d messages, want 1", n)
	}
	if got := m.Messages()[0].Text; got != "Hello\nWorld" {
		t.Errorf("Text = %q", got)
	}
	// Selection should follow the new message.
	if got := m.SelectedIndex(); got != 0 {
		t.Errorf("SelectedIndex = %d, want 0", got)
	}
}

// TestUpsertSelfSent_ReplaceTriggersResnap asserts that replacing an
// existing message via UpsertSelfSent invalidates the snap-to-selected
// anchor so View() re-pins yOffset to the now-larger entry. Without
// this, the optimistic version's expanded body (e.g. multi-line list)
// extends below the fold and the user has to scroll manually.
func TestUpsertSelfSent_ReplaceTriggersResnap(t *testing.T) {
	m := New(nil, "general")

	// First call: append a 1-line WS-echo placeholder.
	m.AppendMessage(MessageItem{TS: "1.0", UserName: "grant", Text: "Hello World", Timestamp: "12:21 PM"})

	// Render once to establish snap state.
	_ = m.View(20, 80)
	if !m.list.HasSnapped() {
		t.Fatal("setup: expected hasSnapped=true after first View")
	}

	// Now upsert with the optimistic, taller body. The snap anchor
	// should be invalidated so the next View re-pins to the bottom.
	m.UpsertSelfSent(MessageItem{TS: "1.0", UserName: "grant", Text: "Hello\nWorld\nMore\nLines", Timestamp: "12:21 PM"})
	if m.list.HasSnapped() {
		t.Errorf("UpsertSelfSent replace should clear hasSnapped; got hasSnapped=true")
	}
}

// itoaU8 / fmtRGBBg are local helpers used by the tint-background tests.
// They build the SGR fragment lipgloss/v2 emits for an RGB background
// ("48;2;R;G;B"), so the test can substring-match against rendered
// output without depending on terminal dimensions or layout.
func itoaU8(v uint8) string {
	if v == 0 {
		return "0"
	}
	var buf [3]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}

func fmtRGBBg(r, g, b uint8) string {
	return "48;2;" + itoaU8(r) + ";" + itoaU8(g) + ";" + itoaU8(b)
}

// TestSelectedRowContainsTintBackground asserts that the rendered output
// for the selected message includes the SelectionTintColor as an ANSI
// background, while a non-selected row does not. Guards against
// regressions in WrapStyles' selected-border construction.
func TestSelectedRowContainsTintBackground(t *testing.T) {
	styles.Apply("dark", config.Theme{})
	t.Cleanup(func() { styles.Apply("dark", config.Theme{}) })

	msgs := []MessageItem{
		{TS: "1.0", UserID: "U1", UserName: "alice", Text: "first message"},
		{TS: "2.0", UserID: "U2", UserName: "bob", Text: "second message"},
	}
	m := New(msgs, "general")
	m.SetFocused(true)
	// Selection starts at the newest message (index 1) so we don't
	// even need MoveDown — but call it explicitly to be deterministic.
	if m.SelectedIndex() != 1 {
		t.Fatalf("expected initial selection at last message, got %d", m.SelectedIndex())
	}

	out := m.View(20 /*height*/, 60 /*width*/)

	r, g, b, _ := styles.SelectionTintColor(true).RGBA()
	want := fmtRGBBg(uint8(r>>8), uint8(g>>8), uint8(b>>8))
	if !strings.Contains(out, want) {
		t.Fatalf("expected selected row to contain tint bg %q\nout=%q", want, out)
	}
}

// TestEmptyStateRendersSpinnerWhenLoading asserts the empty-state
// branch in View() prefixes the "Loading messages..." text with the
// current braille spinner glyph (frame 0 = "⠋"), matching the
// workspace overlay spinner for visual consistency.
func TestEmptyStateRendersSpinnerWhenLoading(t *testing.T) {
	m := New(nil, "general")
	m.SetLoading(true)
	m.SetSpinnerFrame(0)
	out := m.View(20 /*height*/, 80 /*width*/)
	want := string(styles.SpinnerChars[0]) + " Loading messages..."
	if !strings.Contains(out, want) {
		t.Errorf("expected %q in empty-state output:\n%s", want, out)
	}
}

// TestEmptyStateRendersPlainTextWhenNotLoading asserts the empty-state
// branch falls back to the plain "No messages yet" string when the
// pane is not in loading state.
func TestEmptyStateRendersPlainTextWhenNotLoading(t *testing.T) {
	m := New(nil, "general")
	m.SetLoading(false)
	out := m.View(20 /*height*/, 80 /*width*/)
	if !strings.Contains(out, "No messages yet") {
		t.Errorf("expected 'No messages yet' fallback in output:\n%s", out)
	}
}

// TestLoadingOlderMessagesHintAnimatesAcrossFrames asserts that the
// "Loading older messages..." hint glyph reflects the CURRENT
// m.spinnerFrame on every View() call, not whatever frame was set
// when the cache was last built. Regression for: spinner glyph
// computed inside buildCache and stored on m.cacheLoadingHint, which
// only changes on cache-invalidating events (width/messages), so
// SetSpinnerFrame's m.dirty() call had no visible effect on the
// hint between cache rebuilds.
func TestLoadingOlderMessagesHintAnimatesAcrossFrames(t *testing.T) {
	msgs := []MessageItem{
		{TS: "1.0", UserName: "alice", UserID: "U1", Text: "hello", Timestamp: "1:00 PM"},
		{TS: "2.0", UserName: "bob", UserID: "U2", Text: "world", Timestamp: "1:01 PM"},
	}
	m := New(msgs, "general")
	m.SetLoading(true)
	// Build cache at frame 0 -- this would bake "⠋" into m.cacheLoadingHint
	// under the old behaviour.
	m.SetSpinnerFrame(0)
	_ = m.View(20 /*height*/, 60 /*width*/)
	// Now advance the spinner. Cache stays valid (width and message
	// count unchanged), so the next View() must compute the hint
	// glyph fresh from the current spinnerFrame, not reuse a cached
	// frame-0 glyph.
	m.SetSpinnerFrame(3)
	out := m.View(20, 60)
	wantGlyph := string(styles.SpinnerChars[3])
	want := wantGlyph + " Loading older messages..."
	if !strings.Contains(out, want) {
		t.Errorf("expected hint with frame-3 glyph %q in output; got:\n%s", want, out)
	}
	// Belt-and-suspenders: the frame-0 glyph must NOT be present in
	// a "Loading older messages..." hint. (It can legitimately appear
	// elsewhere in styled output, so we check the full hint string.)
	frame0Hint := string(styles.SpinnerChars[0]) + " Loading older messages..."
	if strings.Contains(out, frame0Hint) {
		t.Errorf("output still contains stale frame-0 hint %q:\n%s", frame0Hint, out)
	}
}

func TestPatchUserName_UpdatesMatchingRowsAndUserNamesMap(t *testing.T) {
	m := New([]MessageItem{
		{TS: "1.0", UserID: "U1", UserName: "U1", Text: "hi"},
		{TS: "2.0", UserID: "U2", UserName: "alice", Text: "hey"},
		{TS: "3.0", UserID: "U1", UserName: "U1", Text: "again"},
	}, "general")

	verBefore := m.Version()

	m.PatchUserName("U1", "bob")

	if m.messages[0].UserName != "bob" {
		t.Errorf("msg[0].UserName = %q, want bob", m.messages[0].UserName)
	}
	if m.messages[1].UserName != "alice" {
		t.Errorf("msg[1].UserName should not have changed; got %q", m.messages[1].UserName)
	}
	if m.messages[2].UserName != "bob" {
		t.Errorf("msg[2].UserName = %q, want bob", m.messages[2].UserName)
	}
	if got := m.ResolveUserName("U1"); got != "bob" {
		t.Errorf("ResolveUserName(U1) = %q, want bob", got)
	}
	if m.Version() <= verBefore {
		t.Error("Version should bump after PatchUserName")
	}
}

// The App hands one name map to every pane and writes a resolved name
// into it before fanning PatchUserName out, so a pane must apply the
// patch even when its map already holds the name. Deduplicating repeat
// resolutions is the App's job (TestUserResolved_UnchangedNameIsNoOp).
func TestPatchUserName_AppliesWhenSharedMapAlreadyHasName(t *testing.T) {
	shared := map[string]string{}
	m := New([]MessageItem{
		{TS: "1.0", UserID: "U1", UserName: "U1", Text: "hi"},
		{TS: "2.0", UserID: "U2", UserName: "alice", Text: "hey <@U1>"},
	}, "general")
	m.SetUserNames(shared)
	_ = m.View(80, 10)
	verBefore := m.Version()

	shared["U1"] = "bob" // another pane (or the App) got there first
	m.PatchUserName("U1", "bob")

	if m.messages[0].UserName != "bob" {
		t.Errorf("msg[0].UserName = %q, want bob", m.messages[0].UserName)
	}
	if m.cache == nil {
		t.Fatal("PatchUserName dropped the whole cache; only rows that show U1 should rebuild")
	}
	if _, ok := m.staleEntries["1.0"]; !ok {
		t.Error("author row was not marked stale")
	}
	if _, ok := m.staleEntries["2.0"]; !ok {
		t.Error("mention row was not marked stale")
	}
	if m.Version() == verBefore {
		t.Error("Version should bump after PatchUserName")
	}
}

func TestPatchUserName_NoMatchingMessagesStillUpdatesMap(t *testing.T) {
	m := New([]MessageItem{{TS: "1.0", UserID: "U1", UserName: "alice"}}, "general")

	m.PatchUserName("U99", "carol")

	if got := m.ResolveUserName("U99"); got != "carol" {
		t.Errorf("ResolveUserName(U99) = %q, want carol (mention map should update even with no message match)", got)
	}
}

func TestPatchUserName_InvalidatesCacheEvenWithNoMatchingMessages(t *testing.T) {
	// Renders happen with userNames consulted at render time; mention
	// text in other-authored messages goes stale when userNames
	// changes. PatchUserName must invalidate the cache even if no
	// MessageItem.UserID == userID.
	m := New([]MessageItem{
		{TS: "1.0", UserID: "alice", UserName: "alice", Text: "hello <@U99>"},
	}, "general")
	// Prime the render cache by calling View.
	_ = m.View(80, 10)
	if m.cache == nil {
		t.Fatal("expected cache populated after View(); harness assumption failed")
	}
	m.PatchUserName("U99", "carol")
	if m.cache == nil {
		t.Fatal("PatchUserName dropped the whole cache; only the mentioning row should rebuild")
	}
	if _, ok := m.staleEntries["1.0"]; !ok {
		t.Error("the <@U99> mention was not marked stale")
	}
}

// TestHitTestReaction_OnPill asserts that View() captures a hit
// rect for each reaction pill on the rendered message and that
// HitTestReaction returns the correct (msgIdx, emoji) pair when a
// click lands inside the pill, and ok=false elsewhere.
//
// Reaction pills are rendered on a line below the message body (see
// RenderMessage). The exact column extents depend on
// emojiutil.Width() for the emoji glyph, so we don't assert specific
// coordinates — we just confirm the rect is non-empty and the center
// of the rect maps back to the expected emoji name.
func TestHitTestReaction_OnPill(t *testing.T) {
	msgs := []MessageItem{
		{
			TS:        "1700000001.000000",
			UserID:    "U1",
			UserName:  "alice",
			Text:      "hello",
			Timestamp: "10:30 AM",
			Reactions: []ReactionItem{
				{Emoji: "thumbsup", Count: 1, HasReacted: false},
				{Emoji: "tada", Count: 2, HasReacted: true},
			},
		},
	}
	m := New(msgs, "general")

	// Drive a render to populate hit rects.
	_ = m.View(30, 60)

	if len(frameHits(m.list, entrylist.HitReaction)) != 2 {
		t.Fatalf("expected 2 reaction hit rects, got %d", len(frameHits(m.list, entrylist.HitReaction)))
	}

	// First pill is :thumbsup:.
	h := frameHits(m.list, entrylist.HitReaction)[0]
	if h.RowEnd <= h.RowStart || h.ColEnd <= h.ColStart {
		t.Fatalf("reaction hit rect is degenerate: rows=[%d,%d) cols=[%d,%d)", h.RowStart, h.RowEnd, h.ColStart, h.ColEnd)
	}
	rowMid := (h.RowStart + h.RowEnd) / 2
	colMid := (h.ColStart + h.ColEnd) / 2
	msgIdx, emoji, ok := m.HitTestReaction(rowMid, colMid)
	if !ok {
		t.Fatalf("HitTestReaction(%d,%d) returned ok=false for a coordinate inside the recorded rect", rowMid, colMid)
	}
	if emoji != "thumbsup" {
		t.Errorf("HitTestReaction emoji got %q want %q", emoji, "thumbsup")
	}
	if msgIdx != 0 {
		t.Errorf("HitTestReaction msgIdx got %d want 0", msgIdx)
	}

	// Second pill is :tada:.
	h2 := frameHits(m.list, entrylist.HitReaction)[1]
	row2 := (h2.RowStart + h2.RowEnd) / 2
	col2 := (h2.ColStart + h2.ColEnd) / 2
	_, emoji2, ok := m.HitTestReaction(row2, col2)
	if !ok {
		t.Fatalf("HitTestReaction did not register inside second pill")
	}
	if emoji2 != "tada" {
		t.Errorf("second pill emoji got %q want %q", emoji2, "tada")
	}

	// A row clearly above the reaction line (row 0 is the username
	// row) must not register as a hit.
	if _, _, ok := m.HitTestReaction(0, colMid); ok {
		t.Error("HitTestReaction at username row should return ok=false")
	}
}

// TestHitTestReaction_NoHitsWithoutReactions asserts that a model
// rendering a message with NO reactions records zero reaction hits.
func TestHitTestReaction_NoHitsWithoutReactions(t *testing.T) {
	msgs := []MessageItem{
		{TS: "1.0", UserID: "U1", UserName: "alice", Text: "no reactions", Timestamp: "10:30 AM"},
	}
	m := New(msgs, "general")
	_ = m.View(20, 60)
	if len(frameHits(m.list, entrylist.HitReaction)) != 0 {
		t.Errorf("expected 0 reaction hits, got %d", len(frameHits(m.list, entrylist.HitReaction)))
	}
	if _, _, ok := m.HitTestReaction(0, 0); ok {
		t.Error("HitTestReaction with no reactions should always return ok=false")
	}
}

func TestModel_SetEmojiContext_InvalidatesCache(t *testing.T) {
	msgs := []MessageItem{
		{TS: "1.0", UserID: "U1", UserName: "alice", Text: "hello", Timestamp: "10:30 AM"},
	}
	m := New(msgs, "general")
	// Force a render to populate m.cache.
	_ = m.View(20, 60)
	if m.cache == nil {
		t.Fatalf("cache should be populated after View()")
	}

	m.SetEmojiContext(EmojiContext{
		PlaceCtx: emojiutil.PlaceContext{},
		Cells:    2,
		Customs:  nil,
	})
	if m.cache != nil {
		t.Errorf("cache should be nil after SetEmojiContext (forces re-render)")
	}
}

func TestModel_RenderMessageWithImageEmoji_WarmCache(t *testing.T) {
	emojiutil.SetImageMode(true, 2)
	t.Cleanup(func() { emojiutil.SetImageMode(false, 2) })

	thumbURL := emojiutil.CDNBaseURL + "1f44d.png"
	heartURL := emojiutil.CDNBaseURL + "2764-fe0f.png"

	ff := newFakePlaceFetcher() // defined in render_test.go
	ff.setPrerendered(emojiutil.EmojiCacheKey(thumbURL), stdimage.Pt(2, 1), imgpkg.Render{
		Cells: stdimage.Pt(2, 1),
		Lines: []string{"\U0010EEEE\U0010EEEE"},
	})
	ff.setPrerendered(emojiutil.EmojiCacheKey(heartURL), stdimage.Pt(2, 1), imgpkg.Render{
		Cells: stdimage.Pt(2, 1),
		Lines: []string{"\U0010EEEE\U0010EEEE"},
	})

	msgs := []MessageItem{{
		TS:        "1.0",
		UserName:  "alice",
		UserID:    "U1",
		Text:      "hi :thumbsup: and \u2764\uFE0F",
		Timestamp: "10:30 AM",
		Reactions: []ReactionItem{
			{Emoji: "thumbsup", Count: 3, HasReacted: false},
		},
	}}
	m := New(msgs, "general")
	m.SetEmojiContext(EmojiContext{
		PlaceCtx: emojiutil.PlaceContext{Fetcher: ff},
		Cells:    2,
		Customs:  nil,
	})

	out := m.View(24, 80)

	// The rendered output should contain kitty placeholder runes
	// (from the warm-path Place calls), NOT the literal ":thumbsup:"
	// text or the bare unicode glyph.
	if !strings.Contains(out, "\U0010EEEE") {
		t.Errorf("rendered view does not contain kitty placeholder runes; image mode appears inactive\noutput=%q", out)
	}
	if strings.Contains(out, ":thumbsup:") {
		t.Errorf("rendered view contains literal :thumbsup: text; image mode did not replace it\noutput=%q", out)
	}
}

// TestModel_RenderMessageWithImageEmoji_FlushesThreaded guards against a
// regression where RenderMessage dropped the named-return `flushes`
// slice (carrying body-text + reaction-pill emoji kitty upload callbacks)
// in favor of returning only `allFlushes` (carrying blockkit/attachment
// callbacks). When that happens kitty placeholder runes appear in the
// rendered output but the image bytes are never transmitted, producing
// blank cells in the terminal.
//
// Asserts: after a View() with image mode + a reaction emoji, at least one
// cached entry's payload must carry a non-empty flushes slice.
func TestModel_RenderMessageWithImageEmoji_FlushesThreaded(t *testing.T) {
	emojiutil.SetImageMode(true, 2)
	t.Cleanup(func() { emojiutil.SetImageMode(false, 2) })

	thumbURL := emojiutil.CDNBaseURL + "1f44d.png"

	// Sentinel OnFlush makes the produced flush callback observable.
	// The fake fetcher's prerender memo carries the same callback that
	// Place returns to the caller; if RenderMessage drops the
	// named-return `flushes` slice, len(e.Flushes) will be 0 across the
	// cache and the assertion below will fire.
	flushCalled := false
	ff := newFakePlaceFetcher()
	ff.setPrerendered(emojiutil.EmojiCacheKey(thumbURL), stdimage.Pt(2, 1), imgpkg.Render{
		Cells: stdimage.Pt(2, 1),
		Lines: []string{"\U0010EEEE\U0010EEEE"},
		OnFlush: func(_ io.Writer) error {
			flushCalled = true
			return nil
		},
	})

	msgs := []MessageItem{{
		TS:        "1.0",
		UserName:  "alice",
		UserID:    "U1",
		Text:      "hi :thumbsup:",
		Timestamp: "10:30 AM",
		Reactions: []ReactionItem{
			{Emoji: "thumbsup", Count: 3, HasReacted: false},
		},
	}}
	m := New(msgs, "general")
	m.SetEmojiContext(EmojiContext{
		PlaceCtx: emojiutil.PlaceContext{Fetcher: ff},
		Cells:    2,
		Customs:  nil,
	})

	_ = m.View(24, 80)

	var totalFlushes int
	for _, e := range m.cache {
		totalFlushes += len(e.Flushes)
	}
	if totalFlushes == 0 {
		t.Errorf("expected at least one flush callback in cached entries, got 0 — emoji upload not threaded through RenderMessage return")
	}

	// Invoking the gathered flushes should reach the sentinel OnFlush.
	// (Defends against a future "we accumulate but never invoke" regression.)
	for _, e := range m.cache {
		for _, f := range e.Flushes {
			_ = f(io.Discard)
		}
	}
	if totalFlushes > 0 && !flushCalled {
		t.Errorf("flush callback present but OnFlush sentinel never fired; the slice may hold the wrong callback")
	}
}

func TestUpdateReactionMaintainsUserIDs(t *testing.T) {
	m := New([]MessageItem{{TS: "100.0", Text: "hi"}}, "general")

	// Add a reaction by user U1 -> creates the group with U1.
	m.UpdateReaction("100.0", "thumbsup", "U1", false)
	msg, _ := m.SelectedMessage()
	if len(msg.Reactions) != 1 {
		t.Fatalf("want 1 reaction, got %d", len(msg.Reactions))
	}
	if got := msg.Reactions[0].UserIDs; len(got) != 1 || got[0] != "U1" {
		t.Fatalf("want UserIDs [U1], got %v", got)
	}

	// Add same emoji by U2 -> appends to the same group.
	m.UpdateReaction("100.0", "thumbsup", "U2", false)
	msg, _ = m.SelectedMessage()
	if got := msg.Reactions[0].UserIDs; len(got) != 2 || got[1] != "U2" {
		t.Fatalf("want UserIDs [U1 U2], got %v", got)
	}

	// Remove U1 -> group remains with U2.
	m.UpdateReaction("100.0", "thumbsup", "U1", true)
	msg, _ = m.SelectedMessage()
	if got := msg.Reactions[0].UserIDs; len(got) != 1 || got[0] != "U2" {
		t.Fatalf("want UserIDs [U2] after remove, got %v", got)
	}

	// Remove U2 -> group disappears (count hits 0).
	m.UpdateReaction("100.0", "thumbsup", "U2", true)
	msg, _ = m.SelectedMessage()
	if len(msg.Reactions) != 0 {
		t.Fatalf("want 0 reactions after all removed, got %d", len(msg.Reactions))
	}
}

// TestUpdateReactionTruncatedRemoval covers the PR #68 review follow-up:
// Slack truncates reactions[].users for popular reactions, so a removal of a
// user absent from the (truncated) list must still decrement when Count >
// len(UserIDs) — while a duplicate echo on a non-truncated list must not.
func TestUpdateReactionTruncatedRemoval(t *testing.T) {
	// Truncated reactor list: Count(5) > len(UserIDs)(2).
	m := New([]MessageItem{{TS: "100.0", Reactions: []ReactionItem{
		{Emoji: "tada", Count: 5, UserIDs: []string{"A", "B"}},
	}}}, "general")
	m.UpdateReaction("100.0", "tada", "Z", true) // Z not listed, but list is truncated
	msg, _ := m.SelectedMessage()
	if got := msg.Reactions[0].Count; got != 4 {
		t.Errorf("truncated removal must decrement: Count=%d, want 4", got)
	}

	// Non-truncated list: Count(2) == len(UserIDs)(2). A removal of an
	// un-listed user is a duplicate echo — must NOT under-count.
	m2 := New([]MessageItem{{TS: "200.0", Reactions: []ReactionItem{
		{Emoji: "tada", Count: 2, UserIDs: []string{"A", "B"}},
	}}}, "general")
	m2.UpdateReaction("200.0", "tada", "Z", true)
	msg2, _ := m2.SelectedMessage()
	if got := msg2.Reactions[0].Count; got != 2 {
		t.Errorf("duplicate-echo removal must not under-count: Count=%d, want 2", got)
	}
}

// TestUpdateReactionIdempotentAndHasReacted covers the live-reaction fix:
// an optimistic self-update plus its WS echo must collapse to one count,
// reactions made by the current user from another device still apply, and
// HasReacted reflects only the current user.
func TestUpdateReactionIdempotentAndHasReacted(t *testing.T) {
	m := New([]MessageItem{{TS: "100.0", Text: "hi"}}, "general")
	m.SetCurrentUser("ME")

	// Self reaction (optimistic) then the WS echo of the same reaction:
	// must NOT double-count.
	m.UpdateReaction("100.0", "tada", "ME", false)
	m.UpdateReaction("100.0", "tada", "ME", false)
	msg, _ := m.SelectedMessage()
	if len(msg.Reactions) != 1 || msg.Reactions[0].Count != 1 {
		t.Fatalf("self add + echo: want one reaction count 1, got %+v", msg.Reactions)
	}
	if !msg.Reactions[0].HasReacted {
		t.Errorf("want HasReacted=true for current user's reaction")
	}

	// Another user adds the same emoji: count 2, HasReacted stays true.
	m.UpdateReaction("100.0", "tada", "OTHER", false)
	msg, _ = m.SelectedMessage()
	if msg.Reactions[0].Count != 2 {
		t.Errorf("want count 2 after other user adds, got %d", msg.Reactions[0].Count)
	}
	if !msg.Reactions[0].HasReacted {
		t.Errorf("HasReacted should remain true (current user still reacted)")
	}

	// Reaction by another user only: must not be flagged HasReacted.
	m.UpdateReaction("100.0", "eyes", "OTHER", false)
	msg, _ = m.SelectedMessage()
	for _, r := range msg.Reactions {
		if r.Emoji == "eyes" {
			if r.HasReacted {
				t.Errorf("other-user-only reaction must have HasReacted=false")
			}
			// Absent-user remove must not under-count.
			m.UpdateReaction("100.0", "eyes", "ME", true)
			msg2, _ := m.SelectedMessage()
			for _, r2 := range msg2.Reactions {
				if r2.Emoji == "eyes" && r2.Count != 1 {
					t.Errorf("absent-user remove changed count to %d, want 1", r2.Count)
				}
			}
		}
	}
}

// TestAppendRemoveUserIDDoNotMutateInput proves the helpers are pure: the
// UserIDs slices are aliased across the message pane and thread panel, so the
// helpers must never write into the input's backing array.
func TestAppendRemoveUserIDDoNotMutateInput(t *testing.T) {
	orig := []string{"U1", "U2", "U3"}
	shared := orig[:3:3] // same backing array, capped

	got := RemoveUserID(shared, "U1")
	if len(got) != 2 || got[0] != "U2" || got[1] != "U3" {
		t.Fatalf("RemoveUserID result wrong: %v", got)
	}
	if orig[0] != "U1" || orig[1] != "U2" || orig[2] != "U3" {
		t.Fatalf("RemoveUserID mutated input backing array: %v", orig)
	}

	base := []string{"U1"}
	base2 := base[:1:1] // force append to allocate
	got2 := AppendUserID(base2, "U2")
	if len(got2) != 2 || got2[0] != "U1" || got2[1] != "U2" {
		t.Fatalf("AppendUserID result wrong: %v", got2)
	}
	if len(base) != 1 || base[0] != "U1" {
		t.Fatalf("AppendUserID mutated input: %v", base)
	}
}

func TestSetSearchTerms_ClonesInput(t *testing.T) {
	m := New(nil, "general")
	terms := []string{"deploy"}
	m.SetSearchTerms(terms)
	terms[0] = "mutated"
	if len(m.searchTerms) != 1 || m.searchTerms[0] != "deploy" {
		t.Fatalf("SetSearchTerms aliased caller slice: %v", m.searchTerms)
	}
}

func TestSetSearchTerms_RedundantCallKeepsCache(t *testing.T) {
	m := New(nil, "general")
	m.SetSearchTerms([]string{"deploy"})
	m.cache = []EntryPayload{{}} // sentinel: a populated render cache
	m.SetSearchTerms([]string{"deploy"})
	if m.cache == nil {
		t.Fatal("redundant SetSearchTerms invalidated the render cache")
	}
}

// TestSixelIdentity_DifferentStableKeysNeverCollide pins the collision
// regression: two different images whose payloads encode to the same
// byte length must not share an identity when their stable cache keys
// differ. The old length-based key made red and blue 80x64 images both
// "128/80x64", so a slot swap between them was treated as unchanged and
// never repainted.
func TestSixelIdentity_DifferentStableKeysNeverCollide(t *testing.T) {
	a := SixelImage{key: "FRED-720", bytes: []byte("same-size-a"), width: 10, height: 5}
	b := SixelImage{key: "FBLUE-720", bytes: []byte("same-size-b"), width: 10, height: 5}
	if len(a.bytes) != len(b.bytes) {
		t.Fatal("precondition: payload lengths must match")
	}
	if imgpkg.PlacementKey(a.key, a.bytes, a.width, a.height) == imgpkg.PlacementKey(b.key, b.bytes, b.width, b.height) {
		t.Fatalf("different stable keys collided: %q", imgpkg.PlacementKey(a.key, a.bytes, a.width, a.height))
	}
}

// TestSixelIdentity_EmptyKeysHashPayload asserts the digest fallback:
// when no stable key exists, equal-length different payloads still get
// different identities (payload hashed once at construction time).
func TestSixelIdentity_EmptyKeysHashPayload(t *testing.T) {
	a := SixelImage{bytes: []byte("same-size-a"), width: 10, height: 5}
	b := SixelImage{bytes: []byte("same-size-b"), width: 10, height: 5}
	if len(a.bytes) != len(b.bytes) {
		t.Fatal("precondition: payload lengths must match")
	}
	if imgpkg.PlacementKey(a.key, a.bytes, a.width, a.height) == imgpkg.PlacementKey(b.key, b.bytes, b.width, b.height) {
		t.Fatalf("equal-length different payloads with empty keys collided: %q", imgpkg.PlacementKey(a.key, a.bytes, a.width, a.height))
	}
}

// TestSixelIdentity_GeometryParticipates asserts that a key collision is
// still broken by a footprint difference.
func TestSixelIdentity_GeometryParticipates(t *testing.T) {
	a := SixelImage{key: "F1-720", bytes: []byte("payload"), width: 10, height: 5}
	b := SixelImage{key: "F1-720", bytes: []byte("payload"), width: 11, height: 5}
	if imgpkg.PlacementKey(a.key, a.bytes, a.width, a.height) == imgpkg.PlacementKey(b.key, b.bytes, b.width, b.height) {
		t.Fatalf("different target geometry collided: %q", imgpkg.PlacementKey(a.key, a.bytes, a.width, a.height))
	}
}

// TestView_SixelIntersectingMoreBelowUsesFallbackAndPublishesNoPlacement
// asserts that an image whose footprint includes the row later replaced
// by the "-- more below --" indicator is treated as not fully paintable:
// no sixel placement is published, the visible rows use half-block
// fallback, and the indicator stays visible.
func TestView_SixelIntersectingMoreBelowUsesFallbackAndPublishesNoPlacement(t *testing.T) {
	m := setupImageMessageModel(t, imgpkg.ProtoSixel)
	// First render at the same height pins lastViewHeight and marks the
	// selection as snapped; ScrollUp then moves the viewport to the top
	// (yOffset 0) so the image is fully visible.
	_ = m.View(23, 60)
	m.ScrollUp(1)

	// msgAreaHeight = 22; the image spans window rows 2..21, and the
	// more-below indicator replaces row 21 — the image's last row.
	out := m.View(23, 60)
	if strings.Contains(out, "\x1bP") {
		t.Errorf("sixel DCS leaked under an indicator-intersecting frame")
	}
	if n := len(m.SixelPlacements()); n != 0 {
		t.Errorf("SixelPlacements() = %d, want 0 when the image intersects the more-below indicator", n)
	}
	if !strings.Contains(out, "▀") {
		t.Errorf("expected half-block fallback rows for the non-indicator rows")
	}
	if !strings.Contains(out, "more below") {
		t.Errorf("more-below indicator missing from output")
	}
}

// TestView_SixelIntersectingLoadingRowUsesFallbackAndPublishesNoPlacement
// is the loading-hint twin: with m.loading true, the loading row replaces
// window row 0, and an image starting on that row must fall back to
// half-block rather than publish a placement that would sit under the
// authoritative hint.
func TestView_SixelIntersectingLoadingRowUsesFallbackAndPublishesNoPlacement(t *testing.T) {
	m := setupImageMessageModel(t, imgpkg.ProtoSixel)
	// First render pins the geometry at this height; the selection snap
	// bottoms the viewport at yOffset=3 (maxOffset). ScrollUp moves the
	// image's first row onto window row 0 (yOffset=2).
	_ = m.View(21, 60)
	m.SetLoading(true)
	m.ScrollUp(1)

	out := m.View(21, 60)
	if strings.Contains(out, "\x1bP") {
		t.Errorf("sixel DCS leaked under a loading-indicator-intersecting frame")
	}
	if n := len(m.SixelPlacements()); n != 0 {
		t.Errorf("SixelPlacements() = %d, want 0 when the image intersects the loading row", n)
	}
	if !strings.Contains(out, "▀") {
		t.Errorf("expected half-block fallback rows for the non-indicator rows")
	}
	if !strings.Contains(out, "Loading older messages") {
		t.Errorf("loading indicator missing from output")
	}
}

// entryIdx is the list index of the entry for ts (-1 when absent), for
// tests that used to read messageIDToEntryIdx directly.
func (m *Model) entryIdx(ts string) int {
	i, ok := m.list.IndexOf(ts)
	if !ok {
		return -1
	}
	return i
}

// frameHits is the last frame's hits of kind, for tests that used to read
// lastHits / lastReactionHits.
func frameHits(l *entrylist.Model, kind entrylist.HitKind) []entrylist.FrameHit {
	var out []entrylist.FrameHit
	for _, h := range l.Hits() {
		if h.Kind == kind {
			out = append(out, h)
		}
	}
	return out
}

// reactionHitsOf is an entry's reaction hits.
func reactionHitsOf(e entrylist.Entry) []entrylist.Hit {
	var out []entrylist.Hit
	for _, h := range e.Hits {
		if h.Kind == entrylist.HitReaction {
			out = append(out, h)
		}
	}
	return out
}

func cursorStart(m *Model) int { s, _ := m.list.CursorSpan(); return s }
func cursorEnd(m *Model) int   { _, e := m.list.CursorSpan(); return e }

// composeFallbackRow is unit-tested directly because the View-level
// width assertion cannot see a missing tail fill: clipping a message
// makes its content overflow, so scrollbar.Overlay pads short rows
// before View returns. The direct test checks the composed row before
// any scrollbar runs, and that the tail keeps the placeholder's own
// background - the selection tint, not the unselected spacer.
func TestComposeFallbackRow(t *testing.T) {
	// 20-cell placeholder: border, one gutter cell, then 18 fill cells.
	// The fill carries a tinted background to stand in for a selected
	// row's tail, distinct from everything in the prefix.
	const tint = "\x1b[48;2;90;90;120m"
	plain := "\x1b[38;2;46;52;64;48;2;46;52;64m"
	ph := plain + "▌ " + tint + strings.Repeat(" ", 18) + "\x1b[m"
	fb := strings.Repeat("▀", 10)

	row := composeFallbackRow(ph, fb, 2)

	if w := ansi.StringWidth(row); w != 20 {
		t.Errorf("composed row width = %d, want 20 (full placeholder width)", w)
	}
	plainRow := ansi.Strip(row)
	if want := "▌ " + fb + strings.Repeat(" ", 8); plainRow != want {
		t.Errorf("composed row = %q, want %q", plainRow, want)
	}
	// The tail right of the image must carry the placeholder's tint,
	// not a plain-background fill: a selected row keeps its selection
	// background past the clipped image.
	tail := row[strings.LastIndex(row, fb)+len(fb):]
	if !strings.Contains(tail, tint) {
		t.Errorf("tail after the fallback lost the placeholder's background: %q", tail)
	}

	// A fallback wider than the remaining row simply extends it; no
	// negative-width tail, no panic.
	wide := composeFallbackRow(ph, strings.Repeat("▀", 30), 2)
	if w := ansi.StringWidth(wide); w != 32 {
		t.Errorf("wide fallback row width = %d, want 32", w)
	}
}

// A row built before its author resolved carries the raw user ID as its
// name. The roster knows the user by draw time, so the header must draw
// the roster's name, not the ID.
func TestRenderFallsBackToRosterName(t *testing.T) {
	m := New([]MessageItem{{TS: "1.0", UserID: "U1", UserName: "U1", Text: "hello"}}, "general")
	m.SetUserNames(map[string]string{"U1": "Alice Chen"})

	view := ansi.Strip(m.View(10, 80))
	if !strings.Contains(view, "Alice Chen") {
		t.Fatalf("header does not use the roster's name:\n%s", view)
	}
	if strings.Contains(view, "U1") {
		t.Fatalf("header still shows the raw user ID:\n%s", view)
	}
}
