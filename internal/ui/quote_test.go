package ui

import (
	"strings"
	"testing"

	"github.com/slack-go/slack"

	"github.com/gammons/slk/internal/core/blocks"
	"github.com/gammons/slk/internal/ui/messages/blockkit"

	"github.com/gammons/slk/internal/ui/messages"
)

func TestQuoteSelected_PrependsAboveDraftAndEntersInsert(t *testing.T) {
	a := newTestApp(t, withMessages(testMessageItems(1)...))
	focusMessages(t, a)
	msg, _ := a.messagepane.SelectedMessage()
	a.compose.SetValue("draft")

	a.handleNormalMode(keyPress('>'))

	want := "> " + msg.Text + "\n\ndraft"
	if got := a.compose.Value(); got != want {
		t.Errorf("compose = %q, want %q", got, want)
	}
	if a.mode != ModeInsert {
		t.Errorf("mode = %v, want insert", a.mode)
	}
}

func TestQuoteSelected_EmptyComposerMultiline(t *testing.T) {
	a := newTestApp(t, withMessages(testMessageItems(1)...))
	focusMessages(t, a)
	a.messagepane.UpdateMessageInPlace(messages.MessageItem{TS: mustSelectedTS(a), Text: "a\nb"})

	a.handleNormalMode(keyPress('>'))

	if got, want := a.compose.Value(), "> a\n> b\n\n"; got != want {
		t.Errorf("compose = %q, want %q", got, want)
	}
}

func TestQuoteSelected_ComposeDisabledLeavesDraftAlone(t *testing.T) {
	a := newTestApp(t, withMessages(testMessageItems(1)...))
	focusMessages(t, a)
	a.composeDisabled = true
	a.compose.SetValue("draft")

	a.handleNormalMode(keyPress('>'))

	if got := a.compose.Value(); got != "draft" {
		t.Errorf("compose = %q, want draft untouched", got)
	}
	if a.mode == ModeInsert {
		t.Error("entered insert mode on a disabled composer")
	}
}

func mustSelectedTS(a *App) string {
	m, _ := a.messagepane.SelectedMessage()
	return m.TS
}

func TestQuoteSelected_ThreadReplyGoesToThreadComposer(t *testing.T) {
	a := newTestApp(t)
	focusThreadPanel(t, a)
	a.compose.SetValue("main")

	a.handleNormalMode(keyPress('>'))

	reply, _ := a.threadPanel.SelectedMessage()
	if got, want := a.threadCompose.Value(), "> "+reply.Text+"\n\n"; got != want {
		t.Errorf("thread composer = %q, want %q", got, want)
	}
	if got := a.compose.Value(); got != "main" {
		t.Errorf("channel composer = %q, want untouched", got)
	}
}

// In the Activity, Threads and Drafts views the channel pane is hidden
// behind a list; its selection must not be quoted into a hidden composer.
func TestQuoteSelected_ListViewDoesNothing(t *testing.T) {
	for _, v := range []View{ViewActivity, ViewThreads, ViewDrafts} {
		a := newTestApp(t, withMessages(testMessageItems(1)...))
		focusMessages(t, a)
		a.view = v
		a.compose.SetValue("draft")

		a.handleNormalMode(keyPress('>'))

		if got := a.compose.Value(); got != "draft" {
			t.Errorf("view %v: compose = %q, want draft untouched", v, got)
		}
		if a.mode == ModeInsert {
			t.Errorf("view %v: entered insert mode", v)
		}
	}
}

// A quote that would push the draft past the composer's limit is refused
// instead of letting the textarea cut off the end of the draft.
func TestQuoteSelected_TooLongLeavesDraftAlone(t *testing.T) {
	a := newTestApp(t, withMessages(testMessageItems(1)...))
	focusMessages(t, a)
	draft := strings.Repeat("x", 40000-3)
	a.compose.SetValue(draft)

	a.handleNormalMode(keyPress('>'))

	if got := a.compose.Value(); got != draft {
		t.Errorf("draft changed: len %d, want %d", len(got), len(draft))
	}
	if a.mode == ModeInsert {
		t.Error("entered insert mode for a refused quote")
	}
}

// A forward's shared text is decoded like the message's own text.
func TestQuoteSelected_ForwardDecodesEscapes(t *testing.T) {
	a := newTestApp(t, withMessages(messages.MessageItem{
		TS: "1.0", UserID: "U1", UserName: "alice",
		LegacyAttachments: []blocks.LegacyAttachment{{Text: "a &amp; b &lt;c&gt;"}},
	}))
	focusMessages(t, a)

	a.handleNormalMode(keyPress('>'))

	if got, want := a.compose.Value(), "> a & b <c>\n\n"; got != want {
		t.Errorf("compose = %q, want %q", got, want)
	}
}

// A forward in Slack's newer shape keeps its content in rich text blocks,
// whose text is not escaped: a literal "&amp;" must not be decoded to "&".
func TestQuoteSelected_ForwardRichTextAsMarkdown(t *testing.T) {
	a := newTestApp(t, withMessages(messages.MessageItem{
		TS: "1.0", UserID: "U1", UserName: "alice",
		LegacyAttachments: []blocks.LegacyAttachment{{Blocks: []blocks.Block{
			blockkit.RichTextBlock{Elements: []slack.RichTextElement{
				&slack.RichTextSection{Type: slack.RTESection, Elements: []slack.RichTextSectionElement{
					&slack.RichTextSectionTextElement{Type: slack.RTSEText, Text: "hi "},
					&slack.RichTextSectionTextElement{Type: slack.RTSEText, Text: "bold", Style: &slack.RichTextSectionTextStyle{Bold: true}},
					&slack.RichTextSectionTextElement{Type: slack.RTSEText, Text: " &amp;"},
				}},
			}},
		}}},
	}))
	focusMessages(t, a)

	a.handleNormalMode(keyPress('>'))

	if got, want := a.compose.Value(), "> hi *bold* &amp;\n\n"; got != want {
		t.Errorf("compose = %q, want %q", got, want)
	}
}
