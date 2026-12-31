package compose

import (
	"slices"
	"testing"

	"github.com/gammons/slk/internal/bubbles/channelpicker"
	"github.com/gammons/slk/internal/ui/mentionpicker"
)

func editModel() Model {
	m := New("general")
	m.SetUsers([]mentionpicker.User{
		{ID: "U1", DisplayName: "Alice", Username: "alice"},
		{ID: "U2", DisplayName: "design", Username: "design"},
	})
	m.SetChannels(append(chans(), channelpicker.Channel{ID: "C555", Name: "general.old", Type: "channel"}))
	m.SetUserGroups(map[string]string{"S1": "platform-team", "S2": "design"})
	return m
}

func TestMentionsForEdit(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"bare channel", "see <#C111>", "see #general"},
		{"labeled channel", "see <#C111|general>.", "see #general."},
		{"stale label uses the known name", "see <#C111|old-name>", "see #general"},
		{"longer name sharing a prefix", "ping <#C222> please", "ping #general-help please"},
		{"user", "hey <@U1>, see <#C333>", "hey @Alice, see #engineering"},
		{"special", "<!here> lunch", "@here lunch"},
		{"labeled special", "<!channel|@channel> lunch", "@channel lunch"},
		{"usergroup", "cc <!subteam^S1|@platform-team>", "cc @platform-team"},
		{"plain text untouched", "a <b> &amp; c", "a <b> &amp; c"},
		// Each of these would not translate back to the same mention.
		{"unknown channel", "see <#C999>", "see <#C999>"},
		{"unknown user", "hey <@U9>", "hey <@U9>"},
		{"usergroup a user's name wins", "cc <!subteam^S2|@design>", "cc <!subteam^S2|@design>"},
		{"glued to the next word", "<#C111>-ish", "<#C111>-ish"},
		{"would become a longer name", "<#C111>.old", "<#C111>.old"},
	}
	m := editModel()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := m.MentionsForEdit(c.in); got != c.want {
				t.Errorf("MentionsForEdit(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

// Editing a message without touching it sends the same mentions back.
func TestMentionsForEditRoundTrips(t *testing.T) {
	m := editModel()
	in := "hey <@U1> <!here> see <#C111> and <#C222|general-help> cc <!subteam^S1|@platform-team>"
	want := "hey <@U1> <!here> see <#C111|general> and <#C222|general-help> cc <!subteam^S1|@platform-team>"
	if got := m.TranslateMentionsForSend(m.MentionsForEdit(in)); got != want {
		t.Errorf("round trip = %q, want %q", got, want)
	}
}

// With two users of one name, "@Sam Lee" could reach the other one after
// the next SetUsers, so the box keeps the ID.
func TestMentionsForEditKeepsIDOfSharedName(t *testing.T) {
	users := []mentionpicker.User{
		{ID: "U1", DisplayName: "Sam Lee", Username: "sam.new"},
		{ID: "U2", DisplayName: "Sam Lee", Username: "sam.old"},
		{ID: "U3", DisplayName: "Alice", Username: "alice"},
	}
	m := New("general")
	in := "hey <@U1>, <@U2> and <@U3>"
	want := "hey <@U1>, <@U2> and @Alice"
	for range 2 {
		m.SetUsers(users)
		draft := m.MentionsForEdit(in)
		if draft != want {
			t.Errorf("MentionsForEdit = %q, want %q", draft, want)
		}
		slices.Reverse(users)
		m.SetUsers(users)
		if got := m.TranslateMentionsForSend(draft); got != in {
			t.Errorf("sent = %q, want %q", got, in)
		}
	}
}

// A name that is also part of a mention token must not match in there.
func TestTranslateMentionsForSendLeavesTokensAlone(t *testing.T) {
	m := New("general")
	m.SetUsers([]mentionpicker.User{
		{ID: "U7", DisplayName: "U1"},
		{ID: "U8", DisplayName: "bob"},
		{ID: "U9", DisplayName: "design"},
	})
	cases := []struct{ in, want string }{
		{"<@U1> hi", "<@U1> hi"},
		{"<@@bob:a.org> hi", "<@@bob:a.org> hi"},
		{"<!subteam^S9|@design> hi", "<!subteam^S9|@design> hi"},
		{"<@U1> and @U1", "<@U1> and <@U7>"},
		{"a < b @bob", "a < b <@U8>"},
	}
	for _, c := range cases {
		if got := m.TranslateMentionsForSend(c.in); got != c.want {
			t.Errorf("TranslateMentionsForSend(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
