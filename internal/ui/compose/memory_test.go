package compose

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ui/mentionpicker"
)

func TestRemovedClipboardAttachmentDoesNotFollowSavedDraft(t *testing.T) {
	m := New("general")
	m.SetDraftContext("T1", "C1", "")
	keep := core.PendingAttachment{Filename: "keep.png", Bytes: []byte{1}, Mime: "image/png", Size: 1}
	removed := core.PendingAttachment{Filename: "removed.png", Bytes: []byte{2, 3}, Mime: "image/png", Size: 2}
	m.AddAttachment(keep)
	m.AddAttachment(removed)
	if got, ok := m.RemoveLastAttachment(); !ok || !reflect.DeepEqual(got, removed) {
		t.Fatalf("removed attachment = (%+v, %v), want %+v", got, ok, removed)
	}

	m.SetValue("draft with one attachment")
	m.SetDraftContext("T1", "C2", "")
	stored := m.drafts[draftKey{teamID: "T1", channelID: "C1"}]
	if backing := stored.attachments[:cap(stored.attachments)]; len(backing) > 1 && !reflect.DeepEqual(backing[1], core.PendingAttachment{}) {
		t.Error("draft backing still holds the removed clipboard attachment")
	}

	m.SetDraftContext("T1", "C1", "")
	if got := m.Attachments(); !reflect.DeepEqual(got, []core.PendingAttachment{keep}) {
		t.Fatalf("restored attachments = %+v, want only %+v", got, keep)
	}
	backing := m.pending
	if got, ok := m.RemoveLastAttachment(); !ok || !reflect.DeepEqual(got, keep) {
		t.Fatalf("removed last attachment = (%+v, %v), want %+v", got, ok, keep)
	}
	if !reflect.DeepEqual(backing[0], core.PendingAttachment{}) {
		t.Error("removing the last attachment left its reference in the backing slice")
	}

	m.SetValue("text only")
	m.SetDraftContext("T1", "C2", "")
	stored = m.drafts[draftKey{teamID: "T1", channelID: "C1"}]
	if stored.text != "text only" || stored.attachments != nil {
		t.Errorf("saved draft = %+v, want text without attachment backing", stored)
	}
}

func TestDraftViewEvictionKeepsUnsentTextAndAttachment(t *testing.T) {
	m := New("general")
	m.SetDraftContext("T1", "C0", "")
	m.SetValue("unsent draft")
	attachment := core.PendingAttachment{Filename: "keep.png", Bytes: []byte{1}, Size: 1}
	m.AddAttachment(attachment)
	m.SetDraftContext("T1", "C1", "")
	m.DraftView("T1", "C0", "", "general", 60)
	for i := 1; i <= 20; i++ {
		m.DraftView("T1", fmt.Sprintf("C%d", i), "", "general", 60)
	}
	if got := m.draftViews.Len(); got != 20 {
		t.Errorf("memo holds %d split renders, want 20", got)
	}
	if _, ok := m.draftViews.Get(draftKey{teamID: "T1", channelID: "C0"}); ok {
		t.Error("memo kept the least recently used render")
	}
	view := ansi.Strip(m.DraftView("T1", "C0", "", "general", 60))
	if !strings.Contains(view, "unsent draft") || !strings.Contains(view, "keep.png") {
		t.Errorf("rerendered split draft lost content: %q", view)
	}
	m.SetDraftContext("T1", "C0", "")
	if got := m.Value(); got != "unsent draft" {
		t.Errorf("restored text = %q, want unsent draft", got)
	}
	if got := m.Attachments(); !reflect.DeepEqual(got, []core.PendingAttachment{attachment}) {
		t.Errorf("restored attachments = %+v, want %+v", got, attachment)
	}
}

func TestStandaloneMentionPickerRanksCachedMembersFirst(t *testing.T) {
	m := New("general")
	m.SetUsers([]mentionpicker.User{
		{ID: "U1", DisplayName: "alice"},
		{ID: "U2", DisplayName: "alina"},
	})
	m.SetActiveChannel("other")
	m.SetChannelMembership("C1", []string{"U2"})
	m.SetActiveChannel("C1")
	m.SetWidth(80)
	m.Focus()
	m = typeText(m, "@al")
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := m.Value(); got != "@alina " {
		t.Errorf("selected mention = %q, want in-channel user @alina", got)
	}
}
