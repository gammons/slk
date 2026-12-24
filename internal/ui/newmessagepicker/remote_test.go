package newmessagepicker

import (
	"reflect"
	"testing"
)

func shownIDs(m *Model) []string {
	ids := make([]string, 0, len(m.filtered))
	for _, i := range m.filtered {
		ids = append(ids, m.users[i].ID)
	}
	return ids
}

func openWithQuery(q string) Model {
	m := New()
	m.SetUsers(testUsers())
	m.Open()
	m.setQuery(q)
	return m
}

func TestAddRemote_ListsAServerMatchTheLocalRulesReject(t *testing.T) {
	// The server also matches email, so "zed@" can return somebody whose
	// names hold none of those letters.
	m := openWithQuery("zed@")
	m.AddRemote("zed@", []User{{ID: "U9", DisplayName: "Quinn", Username: "quinn"}})
	if got := shownIDs(&m); !reflect.DeepEqual(got, []string{"U9"}) {
		t.Fatalf("shown = %v; want [U9]", got)
	}
	// Typed past: the row is an ordinary user again and must match.
	m.setQuery("zed@x")
	if got := shownIDs(&m); len(got) != 0 {
		t.Errorf("after more typing shown = %v; want none", got)
	}
	m.setQuery("qui")
	if got := shownIDs(&m); !reflect.DeepEqual(got, []string{"U9"}) {
		t.Errorf("by name shown = %v; want [U9] (a found user stays searchable)", got)
	}
}

func TestAddRemote_DropsAStaleOrClosedAnswer(t *testing.T) {
	m := openWithQuery("al")
	m.AddRemote("a", []User{{ID: "U9", DisplayName: "Alan", Username: "alan"}})
	if len(m.users) != 5 {
		t.Errorf("stale answer added a user: %d users; want 5", len(m.users))
	}
	m.Close()
	m.AddRemote("al", []User{{ID: "U9", DisplayName: "Alan", Username: "alan"}})
	if len(m.users) != 5 {
		t.Errorf("closed picker took an answer: %d users; want 5", len(m.users))
	}
}

func TestAddRemote_KeepsTheHighlightedUserAndTheCallersSlice(t *testing.T) {
	seed := testUsers()
	m := New()
	m.SetUsers(seed[:4:5]) // spare capacity: an append in place would write seed[4]
	m.Open()
	m.setQuery("a") // prefix: Alice; substring: Carla, Dan
	m.HandleKey("down")
	held := m.users[m.filtered[m.highlight]].ID

	// Aaron sorts ahead of every local match; U1 comes back as a duplicate.
	m.AddRemote("a", []User{{ID: "U9", DisplayName: "Aaron", Username: "aaron", Recency: 900}, {ID: "U1"}})

	if got := m.users[m.filtered[m.highlight]].ID; got != held {
		t.Errorf("highlight moved to %s; want it kept on %s", got, held)
	}
	if got := shownIDs(&m); got[0] != "U9" || len(got) != 4 {
		t.Errorf("shown = %v; want U9 first and no duplicate of U1", got)
	}
	if seed[4].ID != "U5" {
		t.Errorf("caller's array was written: seed[4] = %+v", seed[4])
	}
}

func TestAddRemote_KeepsTheServersOrder(t *testing.T) {
	m := openWithQuery("z") // local: Carla Diaz, by substring
	m.AddRemote("z", []User{{ID: "U9", DisplayName: "Zoe"}, {ID: "U8", DisplayName: "Zach"}})
	if got := shownIDs(&m); !reflect.DeepEqual(got, []string{"U9", "U8", "U3"}) {
		t.Errorf("shown = %v; want [U9 U8 U3]: the server's order, not by name", got)
	}
}
