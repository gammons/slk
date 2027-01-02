// internal_links.go
//
// Links to slk itself: the slack:// addresses rendered for #channel
// mentions, and any other Slack deep link a message carries
// (slack://user opens the profile dialog, slack://dm the DM with an
// @user mention's person). They never
// reach the OS launcher - a target slk cannot open is refused with a
// toast - so the click behaves like an in-app navigation, not like an
// external link.
package ui

import (
	"net/url"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/ids"
	"github.com/gammons/slk/internal/ui/channelfinder"
	"github.com/gammons/slk/internal/username"
)

// openInternalLink handles a slack:// link. handled is false for every
// other scheme and true for slack:// whether or not the target opened,
// so unknown or malformed Slack links are refused here rather than
// handed to the OS.
func (a *App) openInternalLink(raw string) (cmd tea.Cmd, handled bool) {
	// Recognize the scheme before parsing: url.Parse fails on some
	// Slack-shaped strings (a legacy attachment's TitleLink, say), and
	// a parse failure must still refuse in-app instead of falling
	// through to the external-link confirmation.
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(raw)), "slack:") {
		return nil, false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return toastWithClear(a, "slk can't open this Slack link", 2*time.Second), true
	}
	switch strings.ToLower(u.Host) {
	case "channel":
		q := u.Query()
		return a.openChannelLink(q.Get("id"), q.Get("name")), true
	case "user":
		// An app's link to a person (Jira: slack://user?team=T&id=U).
		// The link's team is not used: on Enterprise Grid it can name
		// the org or another member workspace, and the profile is
		// fetched through the active one.
		//
		// The dialog closes to normal mode, so it opens only over a mode
		// that is fine to come back to that way: insert mode is left
		// first (as Esc does, so no focused composer is left behind),
		// and over any other mode (an app's modal, the : prompt) the
		// link is refused rather than strand what is up.
		id := u.Query().Get("id")
		if !hasProfile(id) {
			return toastWithClear(a, noProfileLinkToast, 2*time.Second), true
		}
		switch a.mode {
		case ModeNormal:
		case ModeInsert:
			a.exitInsert()
		default:
			return toastWithClear(a, "Can't open a profile from here", 2*time.Second), true
		}
		return a.openUserProfileFor(id, noProfileLinkToast), true
	case "dm":
		// An @user mention, from the link picker: open the DM with them.
		id := u.Query().Get("id")
		if !hasProfile(id) {
			return toastWithClear(a, "slk can't open a DM with this mention", 2*time.Second), true
		}
		return a.openConversation([]string{id}, msgPrefill{stayNormal: true}), true
	default:
		return toastWithClear(a, "slk can't open this Slack link yet", 2*time.Second), true
	}
}

// internalLinkLabel names an internal link for display. A bare channel
// mention's URL carries no label (extraction has no name map), and a
// resolved name may live only in the renderer's channel-name map; a
// bare slack://user link is named from the user-name map the same way.
func (a *App) internalLinkLabel(raw, label string) string {
	if label != "" || !strings.HasPrefix(strings.ToLower(strings.TrimSpace(raw)), "slack:") {
		return label
	}
	u, err := url.Parse(raw)
	if err != nil {
		return label
	}
	if strings.EqualFold(u.Host, "user") || strings.EqualFold(u.Host, "dm") {
		// A bare slack://user link draws the person's name.
		if name := username.Known(a.userNames, u.Query().Get("id")); name != "" {
			return "@" + name
		}
		return label
	}
	if !strings.EqualFold(u.Host, "channel") {
		return label
	}
	q := u.Query()
	name := q.Get("name")
	if name == "" {
		name = a.channelNames[q.Get("id")]
	}
	if name == "" {
		return label
	}
	return "#" + name
}

// openChannelLink opens channelID in the active workspace, joining it
// when the user is not a member. name is the mention's label, used when
// the channel is not in the local store (joining needs a name to show).
func (a *App) openChannelLink(channelID, name string) tea.Cmd {
	if channelID == "" {
		return toastWithClear(a, "This channel link has no channel", 2*time.Second)
	}
	// The finder knows membership; Lookup alone does not (it also holds
	// browseable channels the user has not joined).
	if it, ok := a.findChannelByID(channelID); ok {
		if it.Name != "" {
			name = it.Name
		}
		chType := it.Type
		if chType == "" {
			chType = "channel"
		}
		return a.openChannel(channelfinder.ChannelResult{
			ID: channelID, Name: name, Type: chType, Joined: it.Joined,
		})
	}
	if local, chType, ok := a.channels.Lookup(ids.ChannelID(channelID)); ok {
		if local != "" {
			name = local
		}
		if chType == "" {
			chType = "channel"
		}
		// Known to the workspace but not in the finder: membership is
		// unknown here, so let the join path decide. conversations.join
		// succeeds for a channel the user is already in.
		return a.openChannel(channelfinder.ChannelResult{
			ID: channelID, Name: name, Type: chType,
		})
	}
	if name == "" || name == "unknown" {
		// A resolved bare mention (<#C9>) carries its name in the
		// renderer's map, not in the extracted URL; the keyboard path
		// still needs it to join.
		if resolved := a.channelNames[channelID]; resolved != "" {
			name = resolved
		}
	}
	if name == "" || name == "unknown" {
		// Without a name there is nothing to show while joining (and
		// the mention itself was never resolved).
		return toastWithClear(a, "That channel isn't in this workspace", 2*time.Second)
	}
	return a.openChannel(channelfinder.ChannelResult{
		ID: channelID, Name: name, Type: "channel",
	})
}
