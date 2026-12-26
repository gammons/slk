// Package newmessagepicker is the Ctrl+N modal that lets the user
// start a DM (one recipient) or group DM / MPIM (2-8 recipients).
//
// The model is a self-contained Bubble Tea sub-model mirroring the
// channelfinder package: a fuzzy filter over a user list with a
// pill-bar multi-select layered on top. Submission returns a Result
// carrying the chosen user IDs; the caller (the App's mode handler)
// is responsible for dispatching the conversations.open call.
package newmessagepicker

import (
	"slices"
	"unicode"
	"unicode/utf8"

	"github.com/gammons/slk/internal/bubbles/chrome"
	"github.com/gammons/slk/internal/ui/messages"
)

var _ interface {
	chrome.Dialog
	chrome.Clickable
} = (*Model)(nil)

// MaxRecipients is Slack's hard cap on the number of OTHER users in
// a multi-person direct message (MPIM). Slack itself caps total
// MPIM participants at 9, so up to 8 other users plus self.
const MaxRecipients = 8

// User is one row in the picker's list. DisplayName is the
// human-friendly name shown to the user; Username is the Slack handle
// (without the leading @). Recency is the unix-second timestamp of
// the most recent activity tied to this user; higher values sort
// earlier under empty-query and break ties under a query. IsExternal
// drives the [ext] tag in the rendered row.
type User struct {
	ID          string
	DisplayName string
	Username    string
	IsExternal  bool
	// Presence is "active", "away" or "dnd" when the workspace knows the
	// person's presence. The finder row draws it; the new-message picker
	// keeps its name-only rows.
	Presence string
	Recency  int64
}

// Result is returned by HandleKey when the user submits the picker.
// UserIDs is the list of recipients to pass to conversations.open;
// it always contains at least one ID when non-nil.
type Result struct {
	UserIDs []string
}

// Model is the picker's state. Constructed with New() and held on the
// App while ModeNewMessage is active.
type Model struct {
	users         []User
	filtered      []int // indices into users matching query + not-self
	query         string
	selected      map[string]struct{} // user IDs in the pill bar
	highlight     int                 // index into filtered
	visible       bool
	currentUserID string
	// typed is the index in users of the row synthesized from a typed
	// user ID (see typedID), or -1. It is always the last element and
	// is dropped on the next filter unless it was selected as a pill.
	typed int
	// typedIDs offers a row for a complete user ID typed into the query
	// even when the picker does not know that user (SetTypedUserIDs).
	typedIDs bool
	// finder is the "Find a DM" variant: no recipient pills, a single
	// result on Enter, presence and an initial avatar on each row.
	finder bool
	// remote maps the IDs the server returned for remoteQuery to their
	// position in its answer. While the query is still remoteQuery
	// they are listed even when the local match rules reject them
	// (the server also matches email and fuzzy spellings), and keep
	// the server's order (rank). remoteUsers holds the last answer, so
	// a presence refresh that replaces the roster can put the server's
	// matches back instead of losing them.
	remote      map[string]int
	remoteQuery string
	remoteUsers []User
}

// New constructs an empty picker. SetUsers and (optionally)
// SetCurrentUserID should be called before Open.
func New() Model {
	return Model{
		selected: map[string]struct{}{},
		typed:    -1,
	}
}

// SetUsers replaces the user list the picker filters over.
// Does not trigger a re-filter; that happens on Open.
func (m *Model) SetUsers(users []User) {
	m.users = users
	m.typed = -1
}

// RefreshUsers replaces the user list while the picker is open, keeping
// the query and the person under the highlight. Presences and DND change
// while a finder is up; re-filtering can reorder the list (equal names,
// a newly resolved name), so the highlighted row is found again by user
// ID rather than assumed to keep its number. Remote search results are
// dropped with the roster they extended — except the server's matches
// for the query still typed, which a plain name map does not know
// (email addresses, alternate handles, fuzzy spellings) and are put
// back so a presence change cannot make a found person disappear.
func (m *Model) RefreshUsers(users []User) {
	highlighted := ""
	if m.visible && m.highlight >= 0 && m.highlight < len(m.filtered) {
		highlighted = m.users[m.filtered[m.highlight]].ID
	}
	// Selected rows survive: a typed user ID picked as a recipient is
	// not in the roster, and dropping it here would silently remove
	// that person from the conversation submit() opens.
	if m.visible {
		for id := range m.selected {
			if !slices.ContainsFunc(users, func(k User) bool { return k.ID == id }) {
				if cur, idx := m.userByID(id); idx >= 0 {
					users = append(users, cur)
				}
			}
		}
	}
	m.users = users
	m.typed = -1
	keepRemote := m.visible && m.remoteQuery != "" && m.remoteQuery == m.query
	if !keepRemote {
		m.remote, m.remoteQuery, m.remoteUsers = nil, "", nil
	}
	if !m.visible {
		return
	}
	if keepRemote && len(m.remoteUsers) > 0 {
		// The seed's labels come from the name map (handle = display
		// name) and its external flag can predate the search's
		// correction; the server's answer is authoritative for both,
		// so overlay it on rows it found, keeping the seed's fresh
		// presence (the search result carries none).
		byID := make(map[string]User, len(m.remoteUsers))
		for _, ru := range m.remoteUsers {
			byID[ru.ID] = ru
		}
		for i, u := range m.users {
			if ru, ok := byID[u.ID]; ok {
				u.Username = ru.Username
				u.DisplayName = ru.DisplayName
				u.IsExternal = ru.IsExternal
				m.users[i] = u
				delete(byID, u.ID)
			}
		}
		// Clip so the append never writes into the caller's array.
		m.users = slices.Clip(m.users)
		for _, u := range byID {
			m.users = append(m.users, u)
		}
	}
	m.filter()
	if highlighted != "" {
		for i, idx := range m.filtered {
			if m.users[idx].ID == highlighted {
				m.highlight = i
				return
			}
		}
	}
	if m.highlight >= len(m.filtered) {
		m.highlight = max(0, len(m.filtered)-1)
	}
}

// Query returns the text typed into the filter line.
func (m *Model) Query() string {
	return m.query
}

// AddRemote merges the users a server-side search returned for query
// into the list. A user the picker does not hold is added; one it
// holds keeps its row. A result for a query the user has typed past,
// or for a closed picker, is dropped. The highlight stays on the user
// it was on, so a late answer never changes what Enter opens.
func (m *Model) AddRemote(query string, users []User) {
	if !m.visible || query != m.query {
		return
	}
	var held string
	if m.highlight >= 0 && m.highlight < len(m.filtered) {
		held = m.users[m.filtered[m.highlight]].ID
	}
	m.dropTyped()
	m.remote = make(map[string]int, len(users))
	m.remoteQuery = query
	m.remoteUsers = users
	// Clip so the append never writes into the caller's array.
	m.users = slices.Clip(m.users)
	for i, u := range users {
		m.remote[u.ID] = i
		if idx := slices.IndexFunc(m.users, func(k User) bool { return k.ID == u.ID }); idx >= 0 {
			// The server's answer is authoritative for the row's
			// labels: a seed built before a correction (an external
			// flag the grid filter later withdrew) must not stick. The
			// presence mark stays: the search result carries none.
			u.Presence = m.users[idx].Presence
			m.users[idx] = u
			continue
		}
		m.users = append(m.users, u)
	}
	m.filter()
	m.highlight = max(0, slices.IndexFunc(m.filtered, func(i int) bool { return m.users[i].ID == held }))
}

// SetTypedUserIDs makes a complete Matrix user ID typed into the
// query ("@localpart:server") selectable even when it is not in the
// user list, so a DM can be started with someone not met yet. Off by
// default: Slack user IDs are never typed.
func (m *Model) SetTypedUserIDs(on bool) {
	m.typedIDs = on
}

// userByID finds the index of the row with the given ID, or -1.
func (m *Model) userByID(id string) (User, int) {
	for i := range m.users {
		if m.users[i].ID == id {
			return m.users[i], i
		}
	}
	return User{}, -1
}

// Users returns the user list most recently set via SetUsers. Used
// by tests; not part of the picker's input API.
func (m *Model) Users() []User {
	return m.users
}

// SetFinder selects the "Find a DM" variant. The next Open uses the
// finder title, single-result submit, presence rows and spaces in the
// query. Ctrl+N sets it back to false before opening.
func (m *Model) SetFinder(on bool) { m.finder = on }

// IsFinder reports whether the picker is in the Find a DM variant.
func (m *Model) IsFinder() bool { return m.finder }

// SetCurrentUserID configures which user ID represents "self" so the
// picker can hide it from the list (a user cannot start a DM with
// themselves via this flow). May be called once at app start.
func (m *Model) SetCurrentUserID(userID string) {
	m.currentUserID = userID
}

// Open shows the picker and resets per-session state: query, pill
// selection, highlight, and recomputes the filtered list.
func (m *Model) Open() {
	m.visible = true
	m.query = ""
	m.selected = map[string]struct{}{}
	m.highlight = 0
	m.remote, m.remoteQuery, m.remoteUsers = nil, "", nil
	m.filter()
}

// Close hides the picker. Does not clear users; Open will re-filter.
func (m *Model) Close() {
	m.visible = false
}

// IsVisible reports whether the picker is currently open.
func (m Model) IsVisible() bool {
	return m.visible
}

// listTopOffset is the box-local row of the first result row.
func listTopOffset() int { return chrome.BodyTop(messages.ChromeStyles(), true) }

// maxVisibleRows is the height of the results scroll window.
const maxVisibleRows = 10

// boxWidth returns the modal's outer width for a given terminal width.
func boxWidth(termWidth int) int {
	w := termWidth / 2
	if w < 40 {
		w = 40
	}
	if w > 80 {
		w = 80
	}
	return w
}

// ClickRow moves the highlight cursor to the result row at box-local
// localY and returns true when the click lands on a visible row. Unlike
// the single-select finders this only moves the cursor; the caller
// synthesizes a toggle (Space) so multi-select semantics are preserved.
func (m *Model) ClickRow(termWidth, termHeight, localY int) bool {
	row := localY - listTopOffset()
	if row < 0 {
		return false
	}
	start, end := chrome.Window(m.highlight, len(m.filtered), maxVisibleRows)
	if row >= end-start {
		return false
	}
	m.highlight = start + row
	return true
}

// setQuery is a test helper: replaces the query and refilters. The
// real keystroke API in Task 4 will go through HandleKey.
func (m *Model) setQuery(q string) {
	m.query = q
	m.highlight = 0
	m.filter()
}

// HandleKey processes a single key event. The string form mirrors the
// other picker packages (channelfinder, mentionpicker): "up", "down",
// "ctrl+n", "ctrl+p", "backspace", "esc", "enter", "tab", " ", or
// any single printable character.
//
// Returns a non-nil Result when the user submits the picker; the
// caller (the mode handler) closes the picker and dispatches the
// conversations.open call.
//
// This task wires the navigation arms only. Selection (Space/Tab)
// lands in this task too; submit semantics (Enter) land in Task 5.
func (m *Model) HandleKey(keyStr string) *Result {
	switch keyStr {
	case "enter":
		return m.submit()
	case "esc":
		m.Close()
		return nil
	case "down", "ctrl+n":
		if m.highlight < len(m.filtered)-1 {
			m.highlight++
		}
		return nil
	case "up", "ctrl+p":
		if m.highlight > 0 {
			m.highlight--
		}
		return nil
	case " ":
		if m.finder {
			m.query += " "
			m.highlight = 0
			m.filter()
			return nil
		}
		m.toggleHighlightedSelection()
		return nil
	case "tab":
		if m.finder {
			// The scope chip will use Tab when scopes land; for now it
			// is a no-op rather than adding a recipient pill.
			return nil
		}
		m.toggleHighlightedSelection()
		return nil
	case "backspace":
		m.handleBackspace()
		return nil
	}

	// Single printable rune -> append to query. Space never gets here:
	// the switch above takes it as toggle-selection.
	if r := []rune(keyStr); len(r) == 1 && unicode.IsPrint(r[0]) {
		m.query += keyStr
		m.highlight = 0
		m.filter()
	}
	return nil
}

// toggleHighlightedSelection adds or removes the currently-highlighted
// user from the pill bar. No-op when nothing is highlighted, when the
// pill bar is at MaxRecipients capacity, or when the highlighted user
// is already selected (in which case it removes them).
func (m *Model) toggleHighlightedSelection() {
	if m.highlight < 0 || m.highlight >= len(m.filtered) {
		return
	}
	userID := m.users[m.filtered[m.highlight]].ID
	if _, already := m.selected[userID]; already {
		delete(m.selected, userID)
		return
	}
	if len(m.selected) >= MaxRecipients {
		return
	}
	m.selected[userID] = struct{}{}
	// Clear the query on ADD so the user can immediately type the next
	// recipient. On REMOVE (handled above), keep the query — that path
	// is a course-correction, not a move to the next person.
	if m.query != "" {
		m.query = ""
		m.highlight = 0
		m.filter()
	}
}

// handleBackspace deletes the last rune of the query. If the query is
// already empty AND the pill bar is non-empty, it removes the LAST
// pill instead — letting the user erase a wrong recipient without
// reaching for the mouse.
func (m *Model) handleBackspace() {
	if len(m.query) > 0 {
		_, n := utf8.DecodeLastRuneInString(m.query)
		m.query = m.query[:len(m.query)-n]
		m.highlight = 0
		m.filter()
		return
	}
	if len(m.selected) == 0 {
		return
	}
	// No pill order is recorded; we use the last user ID inserted
	// into the selected set. Since Go map iteration is randomized, we
	// instead pop the one that appears last in m.users order — this
	// gives the user a stable, predictable "remove most recently
	// added" behavior tied to the user list order rather than a
	// hidden insertion order. (Alternative would be a slice of IDs;
	// YAGNI — a single backspace mid-flow is rare.)
	for i := len(m.users) - 1; i >= 0; i-- {
		id := m.users[i].ID
		if _, ok := m.selected[id]; ok {
			delete(m.selected, id)
			return
		}
	}
}

// submit returns a non-nil *Result when the picker has something to
// submit:
//   - If pills are present, the result carries the pill IDs.
//   - Otherwise, if a user is highlighted, the result carries that one ID.
//   - If neither is true (empty filter AND no pills), returns nil — Enter is a no-op.
//
// Pill order in the returned slice matches the user-list order so the
// caller sees a stable, predictable order across calls.
func (m *Model) submit() *Result {
	if len(m.selected) > 0 {
		ids := make([]string, 0, len(m.selected))
		for _, u := range m.users {
			if _, ok := m.selected[u.ID]; ok {
				ids = append(ids, u.ID)
			}
		}
		return &Result{UserIDs: ids}
	}
	if m.highlight < 0 || m.highlight >= len(m.filtered) {
		return nil
	}
	return &Result{UserIDs: []string{m.users[m.filtered[m.highlight]].ID}}
}
