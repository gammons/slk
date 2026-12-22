// internal/ui/folded_sections_test.go
//
// Which sidebar sections are folded outlives the session.
package ui

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/ui/sidebar"
)

const dmSection = "Direct Messages"

// foldedSectionsApp returns an App with the cursor on the Direct Messages
// header, saved as the state of the last session, and what it saves.
func foldedSectionsApp(t *testing.T, saved map[string]bool) (*App, map[string]bool) {
	t.Helper()
	a := newTestApp(t, withChannels(sidebar.ChannelItem{ID: "D1", Name: "alice", Type: "dm"}))
	written := map[string]bool{}
	a.SetFoldedSections(saved, func(section string, folded bool) { written[section] = folded })
	a.focusedPanel = PanelSidebar
	for range 10 {
		if name, ok := a.sidebar.IsSectionHeaderSelected(); ok && name == dmSection {
			return a, written
		}
		a.sidebar.MoveDown()
	}
	t.Fatalf("precondition: no %s header to select", dmSection)
	return nil, nil
}

func TestFoldedSections_TogglingAHeaderSavesIt(t *testing.T) {
	for name, key := range map[string]tea.KeyMsg{"space": keyCode(tea.KeySpace), "enter": keyCode(tea.KeyEnter)} {
		t.Run(name, func(t *testing.T) {
			a, written := foldedSectionsApp(t, nil)

			a.Update(key)
			if folded, ok := written[dmSection]; !ok || !folded {
				t.Fatalf("saved = %v after folding, want %s folded", written, dmSection)
			}

			a.Update(key)
			if written[dmSection] {
				t.Errorf("saved = %v after unfolding, want %s unfolded", written, dmSection)
			}
		})
	}
}

func TestFoldedSections_SavedStateIsRestored(t *testing.T) {
	a, _ := foldedSectionsApp(t, map[string]bool{dmSection: true})

	if !a.sidebar.IsCollapsed(dmSection) {
		t.Errorf("%s is unfolded, want it folded as saved", dmSection)
	}
}
