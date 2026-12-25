package messages

import (
	"strings"
	"testing"

	"github.com/gammons/slk/internal/bubbles/entrylist"
)

func TestEmptyPaneReleasesRenderedMessages(t *testing.T) {
	for _, tc := range []struct {
		name  string
		clear func(*Model, string)
		want  string
	}{
		{"replace", func(m *Model, _ string) { m.SetMessages(nil) }, "No messages yet"},
		{"loading", func(m *Model, _ string) { m.SetLoading(true); m.SetMessages(nil) }, "Loading messages..."},
		{"delete", func(m *Model, ts string) { m.RemoveMessageByTS(ts) }, "No messages yet"},
		{"rollback", func(m *Model, ts string) { m.RemoveLocalSent(ts) }, "No messages yet"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts := "1700000000.000100"
			if tc.name == "rollback" {
				ts = "local:1"
			}
			m := New([]MessageItem{{TS: ts, UserID: "U1", UserName: "alice", Text: "outgoing <https://example.com/old|link>"}}, "general")
			m.SetAvatarFunc(func(string) string { return "AVAV\nAVAV" })
			m.SetSixelAvatarFunc(func(string) (string, []byte, bool) { return "avatar-U1", []byte("\x1bPq#0~-\x1b\\"), true })
			m.View(20, 80)
			idx := m.entryIdx(ts)
			if idx < 0 || len(m.SixelPlacements()) == 0 || len(m.LastHitsForKindForTest(entrylist.HitLink)) == 0 {
				t.Fatal("expected rendered message with sixel placement and link hit")
			}
			m.BeginSelectionAt(m.ChromeHeight()+m.list.Offsets()[idx]-m.YOffset(), 8)
			if !m.HasSelection() {
				t.Fatal("expected active text selection")
			}
			m.HandleImageReady("general", ts, "image-key")
			m.IncrementReplyCount(ts, "1700000001.000100", "U2")

			tc.clear(m, ts)
			assertPaneReleased(t, m, ts)
			if out := m.View(20, 80); !strings.Contains(out, tc.want) || strings.Contains(out, "outgoing") {
				t.Fatalf("empty view should display %q without old content:\n%s", tc.want, out)
			}
			assertPaneReleased(t, m, ts)
		})
	}
}

func assertPaneReleased(t *testing.T, m *Model, oldTS string) {
	t.Helper()
	if cap(m.list.Entries()) != 0 || cap(m.list.Offsets()) != 0 || m.entryIdx(oldTS) >= 0 || m.cache != nil || len(m.staleEntries) != 0 {
		t.Error("pane retained outgoing render rows, IDs, or invalidations")
	}
	if cap(m.SixelPlacements()) != 0 || len(m.LastHitsForKindForTest(entrylist.HitLink)) != 0 || m.HasSelection() || m.SelectionText() != "" {
		t.Error("pane still exposes outgoing placements, hits, or selection")
	}
	if cap(m.Messages()) != 0 || len(m.countedReplies) != 0 {
		t.Error("pane retained outgoing messages or reply IDs")
	}
}

func TestChannelIDChangeReleasesOutgoingPane(t *testing.T) {
	const ts = "1700000000.000100"
	const reply = "1700000001.000100"
	m := New(nil, "shared name")
	m.SetChannelID("C1")
	m.SetLastReadTS("1699999999.000100")
	m.SetMessages([]MessageItem{{TS: ts, UserName: "alice", Text: "old channel body"}})
	m.IncrementReplyCount(ts, reply, "U2")
	m.View(20, 80)

	m.SetChannelID("C1")
	m.SetChannel("renamed channel", "new topic")
	m.IncrementReplyCount(ts, reply, "U2")
	if msg, ok := m.SelectedMessage(); !ok || msg.ReplyCount != 1 {
		t.Fatalf("same-channel header change lost message or dedup state: %+v", msg)
	}
	if m.LastReadTS() != "1699999999.000100" {
		t.Fatal("same-channel header change lost the read boundary")
	}

	// Channel IDs can differ even when the displayed names are identical.
	m.SetChannelID("C2")
	assertPaneReleased(t, m, ts)
	if m.LastReadTS() != "" {
		t.Fatal("new channel inherited the old read boundary")
	}
	m.SetChannel("renamed channel", "")
	m.SetMessages([]MessageItem{{TS: ts, UserName: "bob", Text: "new channel body"}})
	m.IncrementReplyCount(ts, reply, "U2")
	m.PrependMessages([]MessageItem{{TS: "1690000000.000100", UserName: "bob", Text: "older history"}})
	m.GoToTop()
	out := m.View(20, 80)
	if !strings.Contains(out, "new channel body") || !strings.Contains(out, "older history") || strings.Contains(out, "old channel body") {
		t.Fatalf("replacement channel did not render its own messages:\n%s", out)
	}
	if got := m.Messages()[1].ReplyCount; got != 1 {
		t.Errorf("replacement parent reply count = %d, want 1", got)
	}
}

func TestReplyDedupOnlyTracksLoadedParents(t *testing.T) {
	const parent, gone, reply = "1700000000.000100", "1700000001.000100", "1700000002.000100"
	m := New([]MessageItem{{TS: parent}}, "general")
	m.IncrementReplyCount(gone, reply, "U2")
	if len(m.countedReplies) != 0 {
		t.Fatal("unloaded parent left behind a reply dedup record")
	}
	m.AppendMessage(MessageItem{TS: gone})
	m.IncrementReplyCount(gone, reply, "U2")
	if got := m.Messages()[1].ReplyCount; got != 1 {
		t.Fatalf("reply received before parent loaded prevented counting it later: got %d", got)
	}
	m.IncrementReplyCount(parent, reply, "U2")
	m.Refill([]MessageItem{{TS: parent, ReplyCount: 1}})
	m.IncrementReplyCount(parent, reply, "U2")
	if got := m.Messages()[0].ReplyCount; got != 1 {
		t.Errorf("same-channel refill lost optimistic/echo dedup: got %d, want 1", got)
	}
	if _, ok := m.countedReplies[gone]; ok {
		t.Error("refill retained an unloaded parent's reply IDs")
	}
	m.PrependMessages([]MessageItem{{TS: "1690000000.000100"}})
	m.RemoveMessageByTS(parent)
	if _, ok := m.countedReplies[parent]; ok {
		t.Fatal("removed parent retained its reply IDs while other history remained")
	}
}

func TestRefillAllHiddenReleasesEntriesAndPreservesHistoryRange(t *testing.T) {
	const older, current = "1700000000.000100", "1700000001.000100"
	m := New(nil, "general")
	m.SetHide(func(msg MessageItem) bool { return msg.UserID == "hidden" })
	m.SetMessages([]MessageItem{{TS: older, UserID: "hidden"}, {TS: current, UserID: "visible", Text: "soon hidden"}})
	m.View(20, 80)
	m.SetHide(func(msg MessageItem) bool { return msg.UserID != "active" })
	m.Refill(m.Messages())
	assertPaneReleased(t, m, current)
	if m.OldestTS() != older || m.NewestTS() != current || !m.ViewportAtTop() {
		t.Fatalf("hidden history range = [%s, %s], at top = %v", m.OldestTS(), m.NewestTS(), m.ViewportAtTop())
	}
	m.PrependMessages([]MessageItem{{TS: "1690000000.000100", UserID: "active", Text: "older visible body"}})
	if out := m.View(20, 80); !strings.Contains(out, "older visible body") {
		t.Fatalf("older history failed to appear after an all-hidden refill:\n%s", out)
	}
}
