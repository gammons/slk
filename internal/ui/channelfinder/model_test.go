package channelfinder

import (
	"strings"
	"testing"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/emoji"
	"github.com/gammons/slk/internal/ui/peerstatus"
)

func testItems() []core.ChannelFinderItem {
	// Descending LastVisited values keep these items in their declared
	// order under the empty-query sort (LastVisited DESC, typeRank ASC,
	// Name ASC). Several legacy tests below exercise selection /
	// navigation mechanics and assume this declared order.
	return []core.ChannelFinderItem{
		{ID: "C1", Name: "marketing", Type: "channel", LastVisited: 600},
		{ID: "C2", Name: "engineering", Type: "channel", LastVisited: 500},
		{ID: "C3", Name: "ext-automote", Type: "channel", LastVisited: 400},
		{ID: "C4", Name: "grant-planning", Type: "private", LastVisited: 300},
		{ID: "D1", Name: "Alice", Type: "dm", Presence: "active", LastVisited: 200},
		{ID: "D2", Name: "Bob", Type: "dm", Presence: "away", LastVisited: 100},
	}
}

func TestViewShowsPeerStatusAndDND(t *testing.T) {
	m := New()
	m.SetItems([]core.ChannelFinderItem{{
		ID: "D1", Name: "Alice", Type: "dm", Joined: true, Presence: "active",
	}})
	m.SetStatus("D1", peerstatus.Status{Emoji: ":calendar:", DND: true})
	m.Open()

	got := m.View(80)
	if !strings.Contains(got, peerstatus.DNDGlyph) {
		t.Fatalf("finder row does not replace presence with DND:\n%s", got)
	}
	if !strings.Contains(got, "Alice "+emoji.CodeMap()[":calendar:"]) {
		t.Fatalf("finder row does not show the custom status:\n%s", got)
	}

	m.SetStatus("D1", peerstatus.Status{Huddle: peerstatus.HuddleActive})
	if got := m.View(80); !strings.Contains(got, "Alice "+peerstatus.HuddleGlyph) {
		t.Fatalf("finder row does not show the huddle glyph:\n%s", got)
	}
}

// TestRenderBoxTruncatesNameNotGlyph: a long name at a narrow width
// truncates the name, not the status glyph.
func TestRenderBoxTruncatesNameNotGlyph(t *testing.T) {
	m := New()
	longName := strings.Repeat("averylongdisplaynameforadirectmessage", 3)
	m.SetItems([]core.ChannelFinderItem{{ID: "D1", Name: longName, Type: "dm", Joined: true, Presence: "active"}})
	m.SetStatus("D1", peerstatus.Status{Emoji: ":calendar:"})
	m.Open()

	got := m.View(40) // narrow terminal, forces truncation
	glyph := emoji.CodeMap()[":calendar:"]
	if !strings.Contains(got, glyph) {
		t.Fatalf("a long name at a narrow width dropped the status glyph:\n%s", got)
	}
	if !strings.Contains(got, "…") {
		t.Fatalf("expected the long name itself to be truncated:\n%s", got)
	}
}

// TestStatusSurvivesSetItemsWithinWorkspace: a SetItems call that keeps
// the same channel IDs (e.g. a sections refresh) must not lose their
// statuses.
func TestStatusSurvivesSetItemsWithinWorkspace(t *testing.T) {
	m := New()
	m.SetItems([]core.ChannelFinderItem{{ID: "D1", Name: "Alice", Type: "dm", Joined: true}})
	m.SetStatus("D1", peerstatus.Status{Emoji: ":calendar:"})

	m.SetItems([]core.ChannelFinderItem{
		{ID: "D1", Name: "Alice", Type: "dm", Joined: true},
		{ID: "C1", Name: "general", Type: "channel", Joined: true},
	})

	if got := m.StatusFor("D1"); got.Emoji != ":calendar:" {
		t.Fatalf("status did not survive a same-workspace SetItems: %+v", got)
	}
}

// TestSetItemsDropsStatusesForRemovedRows: a SetItems call that drops a
// channel ID must also drop its status, not keep it around indefinitely.
func TestSetItemsDropsStatusesForRemovedRows(t *testing.T) {
	m := New()
	m.SetItems([]core.ChannelFinderItem{{ID: "D1", Name: "Alice", Type: "dm", Joined: true}})
	m.SetStatus("D1", peerstatus.Status{Emoji: ":calendar:"})

	m.SetItems([]core.ChannelFinderItem{{ID: "D9", Name: "Bob", Type: "dm", Joined: true}})
	if got := m.StatusFor("D1"); got != (peerstatus.Status{}) {
		t.Fatalf("status survived removal of its row: %+v", got)
	}
}

func TestView_PrefixesWorkspaceName(t *testing.T) {
	m := New()
	m.SetWorkspaceName("acme")
	m.SetItems([]core.ChannelFinderItem{{ID: "C1", Name: "general", Type: "channel", Joined: true}})
	m.Open()
	view := m.View(60)
	if !strings.Contains(view, "acme - general") {
		t.Fatalf("expected workspace-prefixed name, got:\n%s", view)
	}
}

func TestView_LongWorkspaceNameKeepsChannelName(t *testing.T) {
	m := New()
	m.SetWorkspaceName("Acme Corporation Engineering Team")
	m.SetItems([]core.ChannelFinderItem{{ID: "C1", Name: "general", Type: "channel", Joined: true}})
	m.Open()
	view := m.View(40)
	if !strings.Contains(view, "general") {
		t.Fatalf("expected channel name to remain visible, got:\n%s", view)
	}
}

func TestView_LongWorkspaceNameKeepsNonJoinedChannelName(t *testing.T) {
	m := New()
	m.SetWorkspaceName("Acme Corporation Engineering Team")
	m.SetItems([]core.ChannelFinderItem{{ID: "C1", Name: "general", Type: "channel", Joined: false}})
	m.Open()
	view := m.View(40)
	if !strings.Contains(view, "general") {
		t.Fatalf("expected non-joined channel name to remain visible, got:\n%s", view)
	}
}

func TestView_NoWorkspacePrefixForSynthetic(t *testing.T) {
	m := New()
	m.SetWorkspaceName("acme")
	m.SetSyntheticItems([]core.ChannelFinderItem{{ID: ThreadsViewID, Name: "Threads", Type: "threads", Synthetic: true}})
	m.Open()
	view := m.View(60)
	if strings.Contains(view, "acme - Threads") {
		t.Fatalf("synthetic item should not be prefixed, got:\n%s", view)
	}
	if !strings.Contains(view, "Threads") {
		t.Fatalf("expected Threads item, got:\n%s", view)
	}
}

func TestFilterEmpty(t *testing.T) {
	m := New()
	m.SetItems(testItems())
	m.Open()

	if len(m.filtered) != 6 {
		t.Errorf("expected 6 filtered items, got %d", len(m.filtered))
	}
}

func TestFilterSubstring(t *testing.T) {
	m := New()
	m.SetItems(testItems())
	m.Open()

	m.HandleKey("e")
	m.HandleKey("n")
	m.HandleKey("g")

	// "engineering" is a substring (in fact prefix) match; other items like
	// "marketing" may also subsequence-match 'e','n','g' -- but the
	// substring/prefix hit must come first.
	if len(m.filtered) == 0 {
		t.Fatal("expected at least 1 match for 'eng'")
	}
	if m.items[m.filtered[0]].Name != "engineering" {
		t.Errorf("expected first match to be 'engineering', got %q",
			m.items[m.filtered[0]].Name)
	}
}

func TestFilterCaseInsensitive(t *testing.T) {
	m := New()
	m.SetItems(testItems())
	m.Open()

	m.HandleKey("A")
	m.HandleKey("l")
	m.HandleKey("i")

	// "Alice" is a (case-insensitive) prefix match. Other names may also
	// subsequence-match a,l,i -- but the prefix hit must rank first.
	if len(m.filtered) == 0 {
		t.Fatal("expected at least 1 match for 'Ali'")
	}
	if m.items[m.filtered[0]].Name != "Alice" {
		t.Errorf("expected first match to be 'Alice', got %q",
			m.items[m.filtered[0]].Name)
	}
}

func TestFilterPrefixFirst(t *testing.T) {
	m := New()
	m.SetItems(testItems())
	m.Open()

	m.HandleKey("m")
	m.HandleKey("a")

	if len(m.filtered) == 0 {
		t.Fatal("expected at least 1 match")
	}
	idx := m.filtered[0]
	if m.items[idx].Name != "marketing" {
		t.Errorf("expected first match to be 'marketing', got %q", m.items[idx].Name)
	}
}

func TestFilterDMRanksAboveGroupDM(t *testing.T) {
	// Searching for an individual person should put their 1:1 DM ahead of
	// any group DM whose participant list contains the same name. Both
	// kinds of items can match the same query as substrings; without a
	// type-aware tiebreak the group_dm wins simply by appearing first in
	// m.items.
	items := []core.ChannelFinderItem{
		{ID: "G1", Name: "alice, bob, carol", Type: "group_dm"},
		{ID: "G2", Name: "alice, dave", Type: "group_dm"},
		{ID: "D1", Name: "alice", Type: "dm", Presence: "active"},
	}
	m := New()
	m.SetItems(items)
	m.Open()

	for _, r := range "ali" {
		m.HandleKey(string(r))
	}

	if len(m.filtered) == 0 {
		t.Fatal("expected matches for 'ali'")
	}
	first := m.items[m.filtered[0]]
	if first.Type != "dm" {
		t.Errorf("expected first match to be the individual DM, got %q (type=%s)", first.Name, first.Type)
	}
	// And the last of the matching items should be a group_dm.
	last := m.items[m.filtered[len(m.filtered)-1]]
	if last.Type != "group_dm" {
		t.Errorf("expected last match to be a group_dm, got %q (type=%s)", last.Name, last.Type)
	}
}

func TestFilterGroupDMRanksLastAcrossTiers(t *testing.T) {
	// A group_dm with a *prefix* match should still rank below a regular
	// channel/dm with a *substring* match? No — prefix tier still wins
	// over substring tier (that's the whole point of tiering). But within
	// the same tier, group_dm ranks last. Verify both invariants.
	items := []core.ChannelFinderItem{
		{ID: "G1", Name: "alice, bob", Type: "group_dm"}, // prefix match for "ali"
		{ID: "C1", Name: "talia-team", Type: "channel"},  // substring match for "ali"
		{ID: "D1", Name: "alice", Type: "dm"},            // prefix match for "ali"
	}
	m := New()
	m.SetItems(items)
	m.Open()
	for _, r := range "ali" {
		m.HandleKey(string(r))
	}

	if len(m.filtered) != 3 {
		t.Fatalf("expected 3 matches, got %d", len(m.filtered))
	}
	// Tier 1 (prefix): D1 (dm) before G1 (group_dm).
	// Tier 2 (substring): C1.
	got := []string{m.items[m.filtered[0]].ID, m.items[m.filtered[1]].ID, m.items[m.filtered[2]].ID}
	want := []string{"D1", "G1", "C1"}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("position %d: got %s, want %s (full order=%v)", i, got[i], want[i], got)
		}
	}
}

func TestSelectChannel(t *testing.T) {
	m := New()
	m.SetItems(testItems())
	m.Open()

	result := m.HandleKey("enter")
	if result == nil {
		t.Fatal("expected a result on Enter")
	}
	if result.ID != "C1" {
		t.Errorf("expected first channel (C1), got %q", result.ID)
	}
}

func TestNavigateDown(t *testing.T) {
	m := New()
	m.SetItems(testItems())
	m.Open()

	m.HandleKey("down")
	m.HandleKey("down")

	result := m.HandleKey("enter")
	if result == nil {
		t.Fatal("expected a result on Enter")
	}
	if result.ID != "C3" {
		t.Errorf("expected third channel (C3), got %q", result.ID)
	}
}

func TestEscCloses(t *testing.T) {
	m := New()
	m.SetItems(testItems())
	m.Open()

	if !m.IsVisible() {
		t.Fatal("expected visible after Open")
	}

	m.HandleKey("esc")
	if m.IsVisible() {
		t.Error("expected not visible after Esc")
	}
}

func TestBackspace(t *testing.T) {
	m := New()
	m.SetItems(testItems())
	m.Open()

	m.HandleKey("x")
	m.HandleKey("y")
	m.HandleKey("z")

	if len(m.filtered) != 0 {
		t.Errorf("expected 0 matches for 'xyz', got %d", len(m.filtered))
	}

	m.HandleKey("backspace")
	m.HandleKey("backspace")
	m.HandleKey("backspace")

	if len(m.filtered) != 6 {
		t.Errorf("expected 6 matches after clearing query, got %d", len(m.filtered))
	}
}

func TestNoMatchesNoResult(t *testing.T) {
	m := New()
	m.SetItems(testItems())
	m.Open()

	m.HandleKey("z")
	m.HandleKey("z")
	m.HandleKey("z")

	result := m.HandleKey("enter")
	if result != nil {
		t.Error("expected nil result when no matches")
	}
}

func TestSetBrowseableMergesWithJoined(t *testing.T) {
	m := New()
	m.SetItems([]core.ChannelFinderItem{
		{ID: "C1", Name: "general", Type: "channel", Joined: true},
		{ID: "C2", Name: "random", Type: "channel", Joined: true},
	})

	m.SetBrowseable([]core.ChannelFinderItem{
		// Duplicate of a joined channel: must be skipped.
		{ID: "C1", Name: "general", Type: "channel"},
		// New non-joined channels.
		{ID: "C3", Name: "announcements", Type: "channel"},
		{ID: "C4", Name: "watercooler", Type: "channel"},
	})

	if len(m.items) != 4 {
		t.Fatalf("expected 4 items after merge, got %d", len(m.items))
	}

	want := map[string]bool{"C1": true, "C2": true, "C3": false, "C4": false}
	for _, it := range m.items {
		expected, ok := want[it.ID]
		if !ok {
			t.Errorf("unexpected item %q in merged list", it.ID)
			continue
		}
		if it.Joined != expected {
			t.Errorf("item %q: Joined=%v, want %v", it.ID, it.Joined, expected)
		}
	}
}

func TestSetBrowseableReplacesPreviousBrowseable(t *testing.T) {
	m := New()
	m.SetItems([]core.ChannelFinderItem{{ID: "C1", Name: "general", Type: "channel", Joined: true}})
	m.SetBrowseable([]core.ChannelFinderItem{{ID: "C2", Name: "old", Type: "channel"}})
	if len(m.items) != 2 {
		t.Fatalf("expected 2 items after first SetBrowseable, got %d", len(m.items))
	}

	// Second call should drop C2 and add C3.
	m.SetBrowseable([]core.ChannelFinderItem{{ID: "C3", Name: "new", Type: "channel"}})
	if len(m.items) != 2 {
		t.Fatalf("expected 2 items after second SetBrowseable, got %d", len(m.items))
	}
	for _, it := range m.items {
		if it.ID == "C2" {
			t.Error("expected previous browseable item C2 to be replaced")
		}
	}
}

func TestUpsertRefiltersVisibleQuery(t *testing.T) {
	m := New()
	m.SetItems([]core.ChannelFinderItem{{ID: "C1", Name: "general", Type: "channel", Joined: true}})
	m.Open()
	m.HandleKey("z")
	m.HandleKey("e")
	m.HandleKey("d")
	if got := m.FilteredItems(); len(got) != 0 {
		t.Fatalf("setup: filtered items = %+v, want none", got)
	}

	m.Upsert(core.ChannelFinderItem{ID: "D1", Name: "zed person", Type: "dm", Joined: true})

	got := m.FilteredItems()
	if len(got) != 1 || got[0].ID != "D1" {
		t.Errorf("filtered items after Upsert = %+v, want D1", got)
	}
}

func TestUpsertReplacesByIDAndPreservesLastVisited(t *testing.T) {
	m := New()
	m.SetItems([]core.ChannelFinderItem{{
		ID: "C1", Name: "old name", Type: "channel", Joined: false, LastVisited: 123,
	}})

	m.Upsert(core.ChannelFinderItem{ID: "C1", Name: "new name", Type: "private", Joined: true})

	got := m.Items()
	if len(got) != 1 {
		t.Fatalf("items after Upsert = %+v, want one replacement", got)
	}
	if got[0].Name != "new name" || got[0].Type != "private" || !got[0].Joined {
		t.Errorf("replacement = %+v, want updated descriptive fields", got[0])
	}
	if got[0].LastVisited != 123 {
		t.Errorf("replacement LastVisited = %d, want preserved value 123", got[0].LastVisited)
	}
}

func TestUpsertKeepsNewestLastVisited(t *testing.T) {
	for _, tc := range []struct {
		name     string
		incoming int64
		want     int64
	}{
		{"omitted", 0, 500},
		{"stale workspace row", 10, 500},
		{"same visit", 500, 500},
		{"newer visit", 600, 600},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := New()
			m.SetItems([]core.ChannelFinderItem{
				{ID: "D1", Name: "U1", Type: "dm", Joined: true, LastVisited: 10},
				{ID: "D2", Name: "Bob", Type: "dm", Joined: true, LastVisited: 100},
			})
			m.UpdateLastVisited("D1", 500)
			m.Open()
			m.Upsert(core.ChannelFinderItem{ID: "D1", Name: "Alice", Type: "dm", Joined: true, LastVisited: tc.incoming})
			got := m.FilteredItems()
			if len(got) != 2 || got[0].ID != "D1" || got[0].Name != "Alice" || got[0].LastVisited != tc.want {
				t.Fatalf("finder after repair = %+v, want Alice first with LastVisited %d", got, tc.want)
			}
		})
	}
}

func TestUpsertConvertsBrowseableEntryInPlace(t *testing.T) {
	m := New()
	m.SetBrowseable([]core.ChannelFinderItem{{ID: "C9", Name: "announcements", Type: "channel", Joined: false}})

	m.Upsert(core.ChannelFinderItem{ID: "C9", Name: "announcements", Type: "channel", Joined: true})

	got := m.Items()
	if len(got) != 1 {
		t.Fatalf("items after Upsert = %+v, want one converted entry, not a duplicate", got)
	}
	if !got[0].Joined {
		t.Errorf("item %q: Joined = false, want true", got[0].ID)
	}
}

func TestEnterReturnsJoinedFlag(t *testing.T) {
	m := New()
	// LastVisited values pin the order: C1 (joined) appears first, C2
	// (browseable) second under the empty-query sort.
	m.SetItems([]core.ChannelFinderItem{
		{ID: "C1", Name: "general", Type: "channel", Joined: true, LastVisited: 200},
		{ID: "C2", Name: "browseable", Type: "channel", Joined: false, LastVisited: 100},
	})
	m.Open()

	r := m.HandleKey("enter")
	if r == nil || !r.Joined {
		t.Errorf("expected joined=true for first item, got %+v", r)
	}

	m.Open()
	m.HandleKey("down")
	r = m.HandleKey("enter")
	if r == nil || r.Joined {
		t.Errorf("expected joined=false for second item, got %+v", r)
	}
}

// TestNonJoinedVisuallyDistinct asserts that rendering a joined and a
// non-joined channel produces different ANSI byte sequences. This guards
// against a regression where embedded ANSI in the prefix would silently kill
// the outer dim styling on the name part of the row, making both look identical.
func TestNonJoinedVisuallyDistinct(t *testing.T) {
	mJoined := New()
	mJoined.SetItems([]core.ChannelFinderItem{{ID: "C1", Name: "channel-name", Type: "channel", Joined: true}})
	mJoined.Open()
	joinedView := mJoined.View(80)

	mNot := New()
	mNot.SetItems([]core.ChannelFinderItem{{ID: "C1", Name: "channel-name", Type: "channel", Joined: false}})
	mNot.Open()
	notView := mNot.View(80)

	if joinedView == notView {
		t.Error("expected joined and non-joined renders to differ")
	}
	// The dim color we use for non-joined should appear in the non-joined view.
	if !strings.Contains(notView, "5a5a5a") && !strings.Contains(notView, ";90;90;90m") {
		// Lipgloss may emit the color in either #hex form (rare) or as RGB
		// truecolor escape. Accept either; just require SOME mention.
		// Fall back to checking the output contains the channel name.
		if !strings.Contains(notView, "channel-name") {
			t.Errorf("non-joined view missing channel name: %q", notView)
		}
	}
}

// TestFilterSubsequence verifies the fuzzy subsequence tier: characters
// appearing in order anywhere in the channel name match, even across word
// separators. This is what makes "csp" find "cs-product-triage".
func TestFilterSubsequence(t *testing.T) {
	m := New()
	m.SetItems([]core.ChannelFinderItem{
		{ID: "C1", Name: "general", Type: "channel"},
		{ID: "C2", Name: "cs-product-triage", Type: "channel"},
		{ID: "C3", Name: "random", Type: "channel"},
	})
	m.Open()

	m.HandleKey("c")
	m.HandleKey("s")
	m.HandleKey("p")

	if len(m.filtered) == 0 {
		t.Fatal("expected at least 1 match for 'csp'")
	}
	idx := m.filtered[0]
	if m.items[idx].Name != "cs-product-triage" {
		t.Errorf("expected first match to be 'cs-product-triage', got %q", m.items[idx].Name)
	}
}

// TestFilterRanksPrefixOverSubsequence ensures a substring/prefix hit still
// outranks a subsequence-only hit, so familiar searches don't regress.
func TestFilterRanksPrefixOverSubsequence(t *testing.T) {
	m := New()
	m.SetItems([]core.ChannelFinderItem{
		// Subsequence match for "eng": 'e' at 0, 'n' at 4, 'g' at 6.
		{ID: "C1", Name: "ext-engage", Type: "channel"},
		// Prefix match.
		{ID: "C2", Name: "engineering", Type: "channel"},
	})
	m.Open()

	m.HandleKey("e")
	m.HandleKey("n")
	m.HandleKey("g")

	if len(m.filtered) < 1 {
		t.Fatal("expected matches for 'eng'")
	}
	if m.items[m.filtered[0]].Name != "engineering" {
		t.Errorf("expected prefix match 'engineering' first, got %q",
			m.items[m.filtered[0]].Name)
	}
}

// TestFilterSubsequenceWordBoundaryRanking verifies that subsequence matches
// hitting word boundaries rank above ones that don't.
func TestFilterSubsequenceWordBoundaryRanking(t *testing.T) {
	m := New()
	m.SetItems([]core.ChannelFinderItem{
		// 'a' and 'b' both mid-word -- no boundary bonus.
		{ID: "C1", Name: "xxaxxbxxyyy", Type: "channel"},
		// 'a' at start, 'b' at start of second word -- two boundary hits.
		{ID: "C2", Name: "alpha-beta", Type: "channel"},
	})
	m.Open()

	m.HandleKey("a")
	m.HandleKey("b")

	if len(m.filtered) < 2 {
		t.Fatalf("expected 2 subsequence matches, got %d", len(m.filtered))
	}
	if m.items[m.filtered[0]].Name != "alpha-beta" {
		t.Errorf("expected 'alpha-beta' to outrank 'xxabxx-yyy', got %q first",
			m.items[m.filtered[0]].Name)
	}
}

func TestFilterEmptyOrdersByRecency(t *testing.T) {
	m := New()
	m.SetItems([]core.ChannelFinderItem{
		{ID: "C1", Name: "alpha", Type: "channel", LastVisited: 100},
		{ID: "C2", Name: "bravo", Type: "channel", LastVisited: 300},
		{ID: "C3", Name: "charlie", Type: "channel", LastVisited: 200},
		{ID: "C4", Name: "delta", Type: "channel", LastVisited: 0}, // never visited
		{ID: "C5", Name: "echo", Type: "channel", LastVisited: 0},  // never visited
	})
	m.Open()

	if len(m.filtered) != 5 {
		t.Fatalf("want 5 filtered, got %d", len(m.filtered))
	}
	gotOrder := []string{}
	for _, idx := range m.filtered {
		gotOrder = append(gotOrder, m.items[idx].Name)
	}
	// Visited (DESC by ts): bravo(300), charlie(200), alpha(100).
	// Never visited (typeRank+name): delta, echo.
	want := []string{"bravo", "charlie", "alpha", "delta", "echo"}
	for i := range want {
		if gotOrder[i] != want[i] {
			t.Errorf("position %d: want %q, got %q (full: %v)", i, want[i], gotOrder[i], gotOrder)
		}
	}
}

func TestFilterEmptyNeverVisitedFallsBackToTypeRank(t *testing.T) {
	m := New()
	m.SetItems([]core.ChannelFinderItem{
		// All never visited; must come out in DM, channel, group_dm order.
		{ID: "C1", Name: "zulu", Type: "channel", LastVisited: 0},
		{ID: "G1", Name: "alpha-group", Type: "group_dm", LastVisited: 0},
		{ID: "D1", Name: "yankee", Type: "dm", LastVisited: 0},
	})
	m.Open()

	if len(m.filtered) != 3 {
		t.Fatalf("want 3 filtered, got %d", len(m.filtered))
	}
	gotOrder := []string{}
	for _, idx := range m.filtered {
		gotOrder = append(gotOrder, m.items[idx].Name)
	}
	// typeRank: dm(0), channel(1), group_dm(2).
	want := []string{"yankee", "zulu", "alpha-group"}
	for i := range want {
		if gotOrder[i] != want[i] {
			t.Errorf("position %d: want %q, got %q (full: %v)", i, want[i], gotOrder[i], gotOrder)
		}
	}
}

func TestMarkJoined(t *testing.T) {
	m := New()
	m.SetItems([]core.ChannelFinderItem{
		{ID: "C1", Name: "general", Type: "channel", Joined: false},
	})
	m.MarkJoined("C1")
	if !m.items[0].Joined {
		t.Error("expected MarkJoined to set Joined=true")
	}
}

func TestUpdateLastVisitedMutatesAndReorders(t *testing.T) {
	m := New()
	m.SetItems([]core.ChannelFinderItem{
		{ID: "C1", Name: "alpha", Type: "channel", LastVisited: 100},
		{ID: "C2", Name: "bravo", Type: "channel", LastVisited: 200},
		{ID: "C3", Name: "charlie", Type: "channel", LastVisited: 50},
	})
	m.Open()

	// Initial order: bravo(200), alpha(100), charlie(50)
	if m.items[m.filtered[0]].Name != "bravo" {
		t.Fatalf("setup: want bravo first, got %q", m.items[m.filtered[0]].Name)
	}

	// Visit charlie now (timestamp 999) — should jump to top.
	m.UpdateLastVisited("C3", 999)

	if m.items[m.filtered[0]].Name != "charlie" {
		t.Errorf("after update: want charlie first, got %q", m.items[m.filtered[0]].Name)
	}
}

func TestUpdateLastVisitedNoopForUnknownID(t *testing.T) {
	m := New()
	m.SetItems([]core.ChannelFinderItem{
		{ID: "C1", Name: "alpha", Type: "channel", LastVisited: 100},
	})
	m.Open()

	// Should not panic or alter anything.
	m.UpdateLastVisited("C-NONEXISTENT", 999)

	if len(m.filtered) != 1 || m.items[0].LastVisited != 100 {
		t.Errorf("unknown id should be a no-op; items=%+v filtered=%v", m.items, m.filtered)
	}
}

func TestFilterWithQueryRecencyBreaksTies(t *testing.T) {
	m := New()
	// Two prefix matches for "eng": "engineering" (older) and "engagement" (newer).
	// Recency tiebreak should put "engagement" first.
	m.SetItems([]core.ChannelFinderItem{
		{ID: "C1", Name: "engineering", Type: "channel", LastVisited: 100},
		{ID: "C2", Name: "engagement", Type: "channel", LastVisited: 200},
		{ID: "C3", Name: "marketing", Type: "channel", LastVisited: 999}, // no match
	})
	m.Open()
	m.HandleKey("e")
	m.HandleKey("n")
	m.HandleKey("g")

	if len(m.filtered) < 2 {
		t.Fatalf("want at least 2 matches, got %d", len(m.filtered))
	}
	first := m.items[m.filtered[0]].Name
	second := m.items[m.filtered[1]].Name
	if first != "engagement" {
		t.Errorf("want first match to be the more recent 'engagement', got %q", first)
	}
	if second != "engineering" {
		t.Errorf("want second match to be 'engineering', got %q", second)
	}
}

// TestFilterJoinedBeatsNonJoinedAcrossTiers verifies that a channel the
// user is a member of always sorts above a channel they are not in,
// regardless of match tier. This is the core guarantee: typing a search
// query should not surface unjoined channels above ones you actually
// participate in.
func TestFilterJoinedBeatsNonJoinedAcrossTiers(t *testing.T) {
	m := New()
	m.SetItems([]core.ChannelFinderItem{
		// Non-joined prefix match.
		{ID: "C1", Name: "eng-public", Type: "channel", Joined: false, LastVisited: 0},
		// Joined substring match.
		{ID: "C2", Name: "team-eng", Type: "channel", Joined: true, LastVisited: 0},
		// Joined subsequence-only match.
		{ID: "C3", Name: "e-news-group", Type: "channel", Joined: true, LastVisited: 0},
	})
	m.Open()
	for _, r := range "eng" {
		m.HandleKey(string(r))
	}

	if len(m.filtered) < 3 {
		t.Fatalf("want 3 matches, got %d", len(m.filtered))
	}
	// Joined items must come before non-joined regardless of tier.
	gotIDs := []string{}
	for _, idx := range m.filtered {
		gotIDs = append(gotIDs, m.items[idx].ID)
	}
	// Joined block (C2, C3 in tier order) then non-joined (C1).
	if gotIDs[2] != "C1" {
		t.Errorf("expected non-joined C1 last, got order %v", gotIDs)
	}
	if !(gotIDs[0] == "C2" && gotIDs[1] == "C3") {
		t.Errorf("expected joined items (C2 substring, C3 subseq) before non-joined, got %v", gotIDs)
	}
}

// TestFilterJoinedBeatsNonJoinedEmptyQuery verifies the same Joined-first
// invariant when no search query is entered.
func TestFilterJoinedBeatsNonJoinedEmptyQuery(t *testing.T) {
	m := New()
	m.SetItems([]core.ChannelFinderItem{
		// Non-joined, very recent.
		{ID: "C1", Name: "aaa-browseable", Type: "channel", Joined: false, LastVisited: 999},
		// Joined, never visited.
		{ID: "C2", Name: "zzz-mine", Type: "channel", Joined: true, LastVisited: 0},
	})
	m.Open()

	if len(m.filtered) != 2 {
		t.Fatalf("want 2 filtered, got %d", len(m.filtered))
	}
	if m.items[m.filtered[0]].ID != "C2" {
		t.Errorf("expected joined C2 first even though non-joined C1 has higher LastVisited, got %q first",
			m.items[m.filtered[0]].Name)
	}
}

// TestFilterDMAndChannelEqualWeight verifies that 1:1 DMs and channels
// are no longer ordered by type alone — recency wins between them. Only
// group_dm remains demoted.
func TestFilterDMAndChannelEqualWeight(t *testing.T) {
	m := New()
	m.SetItems([]core.ChannelFinderItem{
		// Channel, more recently visited.
		{ID: "C1", Name: "engineering", Type: "channel", Joined: true, LastVisited: 500},
		// DM, less recently visited.
		{ID: "D1", Name: "engineer-dan", Type: "dm", Joined: true, LastVisited: 100},
	})
	m.Open()
	for _, r := range "eng" {
		m.HandleKey(string(r))
	}

	if len(m.filtered) < 2 {
		t.Fatalf("want 2 matches, got %d", len(m.filtered))
	}
	// Both are prefix matches, both joined. Recency must decide,
	// not the DM-over-channel type bias.
	first := m.items[m.filtered[0]].ID
	if first != "C1" {
		t.Errorf("expected more-recent channel C1 before older DM D1, got %q first", first)
	}
}

func TestFilterWithQueryMatchTierStillWins(t *testing.T) {
	m := New()
	// "engagement" is a prefix match (older); "ext-engineering" is a
	// substring match (newer). Tier wins over recency: prefix first.
	m.SetItems([]core.ChannelFinderItem{
		{ID: "C1", Name: "engagement", Type: "channel", LastVisited: 100},
		{ID: "C2", Name: "ext-engineering", Type: "channel", LastVisited: 999},
	})
	m.Open()
	m.HandleKey("e")
	m.HandleKey("n")
	m.HandleKey("g")

	if len(m.filtered) < 2 {
		t.Fatalf("want 2 matches, got %d", len(m.filtered))
	}
	first := m.items[m.filtered[0]].Name
	if first != "engagement" {
		t.Errorf("prefix match should beat newer substring match, got %q first", first)
	}
}

// TestFilterAccentInsensitive proves that an ASCII query matches a
// candidate that has diacritics (issue #14). Drives m.query directly
// rather than via HandleKey, because HandleKey currently restricts input
// to single-byte printable ASCII (model.go:179) — that input-side
// limitation is a separate concern from the matching behavior under test.
func TestFilterAccentInsensitive(t *testing.T) {
	items := []core.ChannelFinderItem{
		{ID: "D1", Name: "Mélanie", Type: "dm", LastVisited: 100},
		{ID: "D2", Name: "François", Type: "dm", LastVisited: 90},
		{ID: "C1", Name: "café-discussion", Type: "channel", LastVisited: 80},
	}
	cases := []struct {
		query   string
		wantID  string
		comment string
	}{
		{"melanie", "D1", "prefix match without accents"},
		{"francois", "D2", "substring match without cedilla"},
		{"cafe", "C1", "prefix match without acute"},
		{"Mélanie", "D1", "accented query also matches accented candidate"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.query, func(t *testing.T) {
			m := New()
			m.SetItems(items)
			m.Open()
			m.query = tc.query
			m.filter()
			if len(m.filtered) == 0 {
				t.Fatalf("expected at least 1 match for %q (%s)", tc.query, tc.comment)
			}
			gotID := m.items[m.filtered[0]].ID
			if gotID != tc.wantID {
				t.Errorf("query %q: expected first match %s, got %s (%s)",
					tc.query, tc.wantID, gotID, tc.comment)
			}
		})
	}
}

// TestSyntheticItemsKeepRegistrationOrder verifies that several synthetic
// destinations stay in the order they were registered. Name order would
// put Drafts above Threads, and a recent channel would sort first if the
// synthetic pin did not win.
func TestSyntheticItemsKeepRegistrationOrder(t *testing.T) {
	m := New()
	m.SetSyntheticItems([]core.ChannelFinderItem{
		{ID: ThreadsViewID, Name: "Threads", Type: "threads", Joined: true},
		{ID: DraftsViewID, Name: "Drafts", Type: "drafts", Joined: true},
	})
	m.SetItems([]core.ChannelFinderItem{
		{ID: "C1", Name: "aaa", Type: "channel", Joined: true, LastVisited: 9999},
	})
	m.Open()

	got := m.FilteredItems()
	if len(got) != 3 || got[0].ID != ThreadsViewID || got[1].ID != DraftsViewID || got[2].ID != "C1" {
		names := make([]string, len(got))
		for i, it := range got {
			names[i] = it.Name
		}
		t.Fatalf("order = %v, want Threads, Drafts, then the channel", names)
	}
}

// TestSyntheticItemsPinnedAtTopEmptyQuery verifies that synthetic
// destinations (e.g. the Threads view) sort above all real channels under
// empty-query, regardless of LastVisited. This is what makes the entry
// discoverable when the user opens the finder and hits Enter without
// typing.
func TestSyntheticItemsPinnedAtTopEmptyQuery(t *testing.T) {
	m := New()
	m.SetSyntheticItems([]core.ChannelFinderItem{{
		ID: ThreadsViewID, Name: "Threads", Type: "threads", Joined: true,
	}})
	m.SetItems([]core.ChannelFinderItem{
		// Recent visit — would normally sort first.
		{ID: "C1", Name: "general", Type: "channel", Joined: true, LastVisited: 9999},
		{ID: "C2", Name: "random", Type: "channel", Joined: true, LastVisited: 500},
	})
	m.Open()

	if len(m.filtered) != 3 {
		t.Fatalf("want 3 filtered (1 synthetic + 2 channels), got %d", len(m.filtered))
	}
	first := m.items[m.filtered[0]]
	if first.ID != ThreadsViewID {
		t.Errorf("synthetic Threads should pin to position 0 under empty-query; got %q (LastVisited=%d)",
			first.ID, first.LastVisited)
	}
}

// TestSyntheticItemEnterReturnsThreadsType verifies that selecting the
// synthetic row returns a ChannelResult whose Type marks it as a view
// destination. Callers (app.go) use Type=="threads" to dispatch
// ThreadsViewActivatedMsg instead of switching channels.
func TestSyntheticItemEnterReturnsThreadsType(t *testing.T) {
	m := New()
	m.SetSyntheticItems([]core.ChannelFinderItem{{
		ID: ThreadsViewID, Name: "Threads", Type: "threads", Joined: true,
	}})
	m.SetItems([]core.ChannelFinderItem{
		{ID: "C1", Name: "general", Type: "channel", Joined: true, LastVisited: 9999},
	})
	m.Open()

	r := m.HandleKey("enter")
	if r == nil {
		t.Fatal("enter on pinned synthetic returned nil")
	}
	if r.Type != "threads" || r.ID != ThreadsViewID {
		t.Errorf("want Type=threads, ID=%s; got Type=%q, ID=%q",
			ThreadsViewID, r.Type, r.ID)
	}
}

// TestSyntheticItemSurvivesSetItems verifies that calling SetItems after
// SetSyntheticItems does NOT drop the synthetic row — without this
// guarantee, every workspace bootstrap (which fires SetItems) would erase
// the Threads view shortcut and force the user to click to reach it.
func TestSyntheticItemSurvivesSetItems(t *testing.T) {
	m := New()
	m.SetSyntheticItems([]core.ChannelFinderItem{{
		ID: ThreadsViewID, Name: "Threads", Type: "threads", Joined: true,
	}})
	m.SetItems([]core.ChannelFinderItem{
		{ID: "C1", Name: "general", Type: "channel", Joined: true},
	})
	// Second SetItems, simulating a workspace re-bootstrap.
	m.SetItems([]core.ChannelFinderItem{
		{ID: "C2", Name: "random", Type: "channel", Joined: true},
	})

	var found bool
	for _, it := range m.items {
		if it.ID == ThreadsViewID {
			found = true
			if !it.Synthetic {
				t.Error("synthetic flag dropped on SetItems")
			}
			break
		}
	}
	if !found {
		t.Error("synthetic Threads item dropped on SetItems")
	}
}

// TestSyntheticItemSurvivesSetBrowseable verifies the synthetic row
// survives a SetBrowseable mutation (which is how the finder learns about
// public channels the user hasn't joined yet).
func TestSyntheticItemSurvivesSetBrowseable(t *testing.T) {
	m := New()
	m.SetSyntheticItems([]core.ChannelFinderItem{{
		ID: ThreadsViewID, Name: "Threads", Type: "threads", Joined: true,
	}})
	m.SetItems([]core.ChannelFinderItem{
		{ID: "C1", Name: "general", Type: "channel", Joined: true},
	})
	m.SetBrowseable([]core.ChannelFinderItem{
		{ID: "C2", Name: "announcements", Type: "channel"},
	})

	var found bool
	for _, it := range m.items {
		if it.ID == ThreadsViewID {
			found = true
			break
		}
	}
	if !found {
		t.Error("synthetic Threads item dropped on SetBrowseable")
	}
}

// TestSyntheticItemMatchesByName verifies that with a query active, the
// synthetic row ranks by name match like any other item (so typing a few
// letters of "threads" surfaces it).
func TestSyntheticItemMatchesByName(t *testing.T) {
	m := New()
	m.SetSyntheticItems([]core.ChannelFinderItem{{
		ID: ThreadsViewID, Name: "Threads", Type: "threads", Joined: true,
	}})
	m.SetItems([]core.ChannelFinderItem{
		{ID: "C1", Name: "general", Type: "channel", Joined: true},
	})
	m.Open()

	m.HandleKey("t")
	m.HandleKey("h")
	m.HandleKey("r")

	if len(m.filtered) == 0 {
		t.Fatal("expected synthetic to match query 'thr'")
	}
	if m.items[m.filtered[0]].ID != ThreadsViewID {
		t.Errorf("want first match = synthetic Threads, got %q",
			m.items[m.filtered[0]].Name)
	}
}

// TestHandleKey_NonASCIIQuery: a multi-byte rune is typed into the
// query, and backspace removes the whole rune, not its last byte (#187).
func TestHandleKey_NonASCIIQuery(t *testing.T) {
	m := New()
	m.Open()
	m.HandleKey("中")
	m.HandleKey("文")
	if m.query != "中文" {
		t.Fatalf("query = %q, want %q", m.query, "中文")
	}
	m.HandleKey("backspace")
	if m.query != "中" {
		t.Errorf("after backspace query = %q, want %q", m.query, "中")
	}
}
