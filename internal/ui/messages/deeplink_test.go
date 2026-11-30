package messages

import (
	"reflect"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/gammons/slk/internal/core/blocks"
	"github.com/gammons/slk/internal/ui/imgrender"
)

// Apps (Jira, incident bots) link people and channels with slack://
// deep links. They used to render as the raw <slack://…|label> token.
func TestDeepLinkUserRendersAsClickableLabel(t *testing.T) {
	in := "*<slack://user?team=T1&amp;id=UFAKE0001|@Ada Lovelace> created an Epic*"
	out := RenderSlackMarkdown(in, nil, nil)
	if plain := ansi.Strip(out); plain != "@Ada Lovelace created an Epic" {
		t.Errorf("plain = %q, want the label, not the wire token", plain)
	}
	// The target is decoded: an &amp; left in would lose the id when parsed.
	want := "\x1b]8;;slack://user?team=T1&id=UFAKE0001\x1b\\"
	if !strings.Contains(out, want) {
		t.Errorf("want hyperlink %q in %q", want, out)
	}
}

func TestDeepLinkUserWithoutLabelResolvesName(t *testing.T) {
	out := ansi.Strip(RenderSlackMarkdown("hi <slack://user?id=UFAKE0001>", map[string]string{"UFAKE0001": "ada"}, nil))
	if out != "hi @ada" {
		t.Errorf("plain = %q, want hi @ada", out)
	}
}

// A channel deep link becomes the same internal link a <#C|name>
// mention draws, carrying the name so an unjoined channel can be joined.
func TestDeepLinkChannelRendersAsChannelLink(t *testing.T) {
	out := RenderSlackMarkdown("join <slack://channel?team=E1&amp;id=CFAKE0001|#sev4-incident>", nil, nil)
	if plain := ansi.Strip(out); plain != "join #sev4-incident" {
		t.Errorf("plain = %q", plain)
	}
	want := "\x1b]8;;" + channelLinkURL("CFAKE0001", "sev4-incident") + "\x1b\\"
	if !strings.Contains(out, want) {
		t.Errorf("want hyperlink %q in %q", want, out)
	}
}

func TestDeepLinkOtherKindKeepsLabel(t *testing.T) {
	out := RenderSlackMarkdown("<slack://app?id=AFAKE0001&amp;team=T1|Open the app>", nil, nil)
	if plain := ansi.Strip(out); plain != "Open the app" {
		t.Errorf("plain = %q", plain)
	}
	if !strings.Contains(out, "\x1b]8;;slack://app?id=AFAKE0001&team=T1\x1b\\") {
		t.Errorf("app deep link lost its target: %q", out)
	}
}

// The way the bug was seen: a Jira notification's section block.
func TestDeepLinkInSectionBlock(t *testing.T) {
	msg := MessageItem{
		UserID: "UFAKE0002", TS: "1700000000.000100",
		Blocks: []blocks.Block{blocks.SectionBlock{
			Text: "*<slack://user?team=T1&amp;id=UFAKE0001|@Ada Lovelace> created an Epic*",
		}},
	}
	got := RenderMessage(msg, 80, &RenderContext{Images: imgrender.NewRenderer()}, RenderOptions{}).Content
	plain := ansi.Strip(got)
	if strings.Contains(plain, "slack://") || !strings.Contains(plain, "@Ada Lovelace created an Epic") {
		t.Errorf("section block drew %q", plain)
	}
}

func TestExtractLinksDeepLinks(t *testing.T) {
	text := "<slack://user?team=T1&amp;id=UFAKE0001|@Ada> in <slack://channel?team=T1&amp;id=CFAKE0001|#ops> via <slack://app?id=AFAKE0001>"
	want := []Link{
		{URL: "slack://user?team=T1&id=UFAKE0001", Label: "@Ada"},
		{URL: channelLinkURL("CFAKE0001", "ops"), Label: "#ops"},
		{URL: "slack://app?id=AFAKE0001"},
	}
	if got := ExtractLinks(text); !reflect.DeepEqual(got, want) {
		t.Errorf("ExtractLinks = %#v, want %#v", got, want)
	}
}

func TestPlainTextDeepLinks(t *testing.T) {
	in := "<slack://user?team=T1&amp;id=UFAKE0001|@Ada> joined <slack://channel?id=CFAKE0001>"
	chans := map[string]string{"CFAKE0001": "ops"}
	if got := FlattenMrkdwn(in, nil, func(id string) (string, bool) { n, ok := chans[id]; return n, ok }); got != "@Ada joined #ops" {
		t.Errorf("FlattenMrkdwn = %q", got)
	}
	if got := SlackMrkdwnToCommonMark(in, nil, chans); got != "@Ada joined #ops" {
		t.Errorf("SlackMrkdwnToCommonMark = %q", got)
	}
}
