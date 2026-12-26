// internal/ui/messages/links.go
//
// ExtractLinks pulls links out of a message's mrkdwn text with the
// renderer's regexes (render.go), so `o` sees the links the user sees.
package messages

import (
	"sort"
	"strings"

	"github.com/gammons/slk/internal/core/blocks"
	"github.com/gammons/slk/internal/slackurl"
	"github.com/gammons/slk/internal/ui/messages/blockkit"
)

// Link is one link found in a message's text.
type Link struct {
	URL   string
	Label string // empty for bare <url> links
}

// ExtractLinks returns the links in text in order of appearance,
// deduplicated by URL (first occurrence wins). Returns nil when text
// has no links. Labels are entity-decoded (&amp; &lt; &gt;) the way the
// renderer shows them, so the link picker matches the message.
func ExtractLinks(text string) []Link {
	type posLink struct {
		start int
		link  Link
	}
	var found []posLink
	for _, m := range linkWithLabelRe.FindAllStringSubmatchIndex(text, -1) {
		found = append(found, posLink{
			start: m[0],
			link:  Link{URL: text[m[2]:m[3]], Label: slackEntityDecoder.Replace(text[m[4]:m[5]])},
		})
	}
	// A #channel mention is a link too: the renderer makes it clickable
	// with an internal slack:// address, and the "open link" picker
	// must offer the same target for messages whose mention is the only
	// link (or wraps too far for a click).
	for _, m := range channelMentionRe.FindAllStringSubmatchIndex(text, -1) {
		id := text[m[2]:m[3]]
		name := ""
		if m[4] >= 0 {
			name = slackEntityDecoder.Replace(text[m[4]:m[5]])
		}
		label := ""
		if name != "" {
			label = "#" + name
		}
		found = append(found, posLink{
			start: m[0],
			link:  Link{URL: channelLinkURL(id, name), Label: label},
		})
	}
	// An @user mention is offered as the DM with that person.
	for _, m := range anyUserMentionRe.FindAllStringSubmatchIndex(text, -1) {
		label := ""
		if m[4] >= 0 {
			label = "@" + slackEntityDecoder.Replace(text[m[4]:m[5]])
		}
		found = append(found, posLink{
			start: m[0],
			link:  Link{URL: DMLinkURL(text[m[2]:m[3]]), Label: label},
		})
	}
	// A slack:// deep link is offered with the address its click opens
	// (deepLinkTarget, shared with the renderer).
	for _, m := range slackurl.DeepLinkTokenRe.FindAllStringSubmatchIndex(text, -1) {
		label := ""
		if m[4] >= 0 {
			label = text[m[4]:m[5]]
		}
		dl := deepLinkTarget(text[m[2]:m[3]], label, nil, nil)
		found = append(found, posLink{start: m[0], link: Link{URL: dl.url, Label: dl.label}})
	}
	for _, m := range linkBareRe.FindAllStringSubmatchIndex(text, -1) {
		url := text[m[2]:m[3]]
		// linkBareRe also matches the labeled form (its [^>]+ spans
		// the "|label" part); those were already captured above.
		if strings.Contains(url, "|") {
			continue
		}
		found = append(found, posLink{start: m[0], link: Link{URL: url}})
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].start < found[j].start })
	var out []Link
	seen := make(map[string]bool, len(found))
	for _, f := range found {
		if seen[f.link.URL] {
			continue
		}
		seen[f.link.URL] = true
		out = append(out, f.link)
	}
	return out
}

// MessageLinks returns the links the "open link" keybinding offers
// for msg, in the order they are drawn: ExtractLinks of the rendered
// body row when one exists, then links in the remaining top-level
// Block Kit blocks (sections and contexts), then the links inside
// each legacy attachment (mrkdwn text, pretext, title_link, fields,
// and nested blocks — Jira-style link-unfurl notifications carry the
// whole visible body in attachment blocks while Title/Text/Fields are
// empty), then the permalink of each message it shares. The body row
// is drawn only when the blocks do not already carry the body
// (render_message.go: hasBody := !BlocksCarryBody(msg)); its content
// is the leading rich_text blocks (blockkit.BodyBlocks), else msg.Text;
// rich_text after another block is drawn in place and its links come
// in block order with the sections. When the blocks carry the body,
// msg.Text is not drawn at all, so its links stay out of the picker
// (a hidden fallback label must not shadow a visible block link's
// label in the dedup). A message shared via Slack's "Share message" /
// forward action shows as an embedded preview whose permalink exists
// only in the attachment's from_url, never in the text. A non-Slack
// from_url is offered only as the fallback link of a title with no
// TitleLink (how the renderer draws it); otherwise it is skipped as
// an ordinary unfurl, whose URL is already in the text or the block
// body. Deduplicated by URL, first occurrence wins.
func MessageLinks(msg MessageItem) []Link {
	var out []Link
	inBody := blockkit.BodyBlocks(msg.Blocks)
	if !BlocksCarryBody(msg) {
		out = ExtractLinks(partsSource(msg, bodyParts(msg, inBody)))
	}
	out = append(out, linksFromBlocks(msg.Blocks, inBody)...)
	for _, att := range msg.LegacyAttachments {
		if att.Pretext != "" {
			out = append(out, ExtractLinks(att.Pretext)...)
		}
		// The renderer only draws a title (and its OSC-8 link) when
		// Title is set (blockkit attachments.go), so a TitleLink
		// without a Title is a link the user never sees; skip it.
		if att.Title != "" && att.TitleLink != "" {
			out = append(out, Link{URL: att.TitleLink, Label: att.Title})
		}
		// The renderer falls back to FromURL for a title with no
		// TitleLink (a link unfurl stores the original URL there);
		// the picker offers the same link, so a mouse user can click
		// what the o picker shows.
		if att.Title != "" && att.TitleLink == "" && att.FromURL != "" {
			out = append(out, Link{URL: att.FromURL, Label: att.Title})
		}
		if att.Text != "" {
			out = append(out, ExtractLinks(att.Text)...)
		}
		for _, f := range att.Fields {
			if f.Value != "" {
				out = append(out, ExtractLinks(f.Value)...)
			}
		}
		out = append(out, linksFromBlocks(att.Blocks, nil)...)
		if att.FromURL == "" {
			continue
		}
		if _, ok := slackurl.Parse(att.FromURL); !ok {
			continue
		}
		dup := false
		for _, l := range out {
			if l.URL == att.FromURL {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		label := "Shared message"
		if att.AuthorName != "" {
			label = "Message from " + att.AuthorName
		}
		out = append(out, Link{URL: att.FromURL, Label: label})
	}
	return dedupeLinks(out)
}

// linksFromBlocks collects the links in a Block Kit block slice, in
// render order, by walking the text-bearing blocks: section text and
// fields, context elements, and the top-level rich_text that inBody
// (blockkit.BodyBlocks) leaves to Block Kit to draw in place. The
// rich_text the body draws arrives through the body (its links are
// collected before this walk). Rich text nested inside an attachment
// (inBody nil) renders no lines at all (a pre-existing gap), so its
// links stay out of the picker until that rendering exists. Header
// text is plain, image URLs are images, actions elements carry no
// URL, and unknown blocks render as placeholders, so none of them
// contribute.
func linksFromBlocks(bs []blocks.Block, inBody []bool) []Link {
	var out []Link
	for i, b := range bs {
		switch v := b.(type) {
		case blocks.RichTextBlock:
			// nil inBody: nested in a legacy attachment, whose text
			// carries its rich_text.
			if inBody != nil && !inBody[i] {
				out = append(out, ExtractLinks(blockkit.RichTextToMrkdwn(v))...)
			}
		case blocks.SectionBlock:
			if v.Text != "" {
				out = append(out, ExtractLinks(v.Text)...)
			}
			for _, f := range v.Fields {
				if f != "" {
					out = append(out, ExtractLinks(f)...)
				}
			}
		case blocks.ContextBlock:
			for _, e := range v.Elements {
				if e.Text != "" {
					out = append(out, ExtractLinks(e.Text)...)
				}
			}
		case blocks.TaskCardBlock:
			// The card's details and output are rich text; a card can
			// carry its source links only there.
			// The card's details and output are rich text; a card can
			// carry its source links only there. The extraction lives in
			// blockkit so this file stays free of slack-go.
			if text := blockkit.TaskCardText(v); text != "" {
				out = append(out, ExtractLinks(text)...)
			}
		}

	}
	return out
}

// dedupeLinks drops entries whose URL was already seen, keeping the
// first occurrence.
func dedupeLinks(in []Link) []Link {
	var out []Link
	seen := make(map[string]bool, len(in))
	for _, l := range in {
		if seen[l.URL] {
			continue
		}
		seen[l.URL] = true
		out = append(out, l)
	}
	return out
}
