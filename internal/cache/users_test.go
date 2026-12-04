package cache

import (
	"testing"
)

func TestUpsertAndGetUser(t *testing.T) {
	db := setupDBWithWorkspace(t)
	defer db.Close()

	u := User{
		ID:          "U123",
		WorkspaceID: "T1",
		Name:        "alice",
		DisplayName: "Alice Smith",
		Presence:    "active",
	}

	if err := db.UpsertUser(u); err != nil {
		t.Fatal(err)
	}

	got, err := db.GetUser("U123")
	if err != nil {
		t.Fatal(err)
	}
	if got.DisplayName != "Alice Smith" {
		t.Errorf("expected 'Alice Smith', got %q", got.DisplayName)
	}
	if got.Presence != "active" {
		t.Errorf("expected 'active', got %q", got.Presence)
	}
}

func TestUpsertUserPreservesIsExternal(t *testing.T) {
	db := setupDBWithWorkspace(t)
	defer db.Close()

	u := User{
		ID:          "U_EXT",
		WorkspaceID: "T1",
		Name:        "ext.user",
		DisplayName: "External User",
		IsExternal:  true,
	}
	if err := db.UpsertUser(u); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetUser("U_EXT")
	if err != nil {
		t.Fatal(err)
	}
	if !got.IsExternal {
		t.Errorf("IsExternal not persisted: got %+v", got)
	}
}

func TestUpsertUserDefaultsIsExternalFalse(t *testing.T) {
	db := setupDBWithWorkspace(t)
	defer db.Close()

	u := User{ID: "U_INT", WorkspaceID: "T1", Name: "int.user", DisplayName: "Internal"}
	if err := db.UpsertUser(u); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetUser("U_INT")
	if err != nil {
		t.Fatal(err)
	}
	if got.IsExternal {
		t.Errorf("IsExternal should default to false; got %+v", got)
	}
}

func TestUpdatePresence(t *testing.T) {
	db := setupDBWithWorkspace(t)
	defer db.Close()

	db.UpsertUser(User{ID: "U1", WorkspaceID: "T1", Name: "alice", Presence: "active"})

	if err := db.UpdatePresence("U1", "away"); err != nil {
		t.Fatal(err)
	}

	got, _ := db.GetUser("U1")
	if got.Presence != "away" {
		t.Errorf("expected 'away', got %q", got.Presence)
	}
}

// A profile refresh (a message from the user, an avatar fetch) re-upserts
// the row with the "away" placeholder. It must not overwrite the presence
// the WebSocket recorded: the sidebar reseeds DM dots from this column on
// every workspace switch.
func TestUpsertUserPreservesPresence(t *testing.T) {
	db := setupDBWithWorkspace(t)
	defer db.Close()

	if err := db.UpsertUser(User{ID: "U1", WorkspaceID: "T1", Name: "alice", Presence: "away"}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdatePresence("U1", "active"); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertUser(User{ID: "U1", WorkspaceID: "T1", Name: "alice", DisplayName: "Alice", Presence: "away"}); err != nil {
		t.Fatal(err)
	}

	got, err := db.GetUser("U1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Presence != "active" {
		t.Errorf("presence = %q; want the live \"active\" kept", got.Presence)
	}
	if got.DisplayName != "Alice" {
		t.Errorf("display_name = %q; profile columns should still update", got.DisplayName)
	}
}

// A user's row is stored under the workspace that first cached it, but
// their handle is the same in every workspace: the @ picker has to match
// it in whichever workspace the user is typing.
func TestUserIDHandlesAcrossWorkspaces(t *testing.T) {
	db := setupDBWithWorkspace(t)
	defer db.Close()
	db.UpsertWorkspace(Workspace{ID: "T2", Name: "Other", Domain: "other"})

	for _, u := range []User{
		{ID: "U1", WorkspaceID: "T1", Name: "alice", DisplayName: "Alice"},
		{ID: "U2", WorkspaceID: "T2", Name: "bob", DisplayName: "Bob"},
		{ID: "U3", WorkspaceID: "T1", DisplayName: "no-handle"},
	} {
		if err := db.UpsertUser(u); err != nil {
			t.Fatal(err)
		}
	}

	got, err := db.UserIDHandles()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"U1": "alice", "U2": "bob"}
	if len(got) != len(want) {
		t.Errorf("UserIDHandles() = %v, want %v", got, want)
	}
	for id, handle := range want {
		if got[id] != handle {
			t.Errorf("UserIDHandles()[%q] = %q, want %q", id, got[id], handle)
		}
	}
}

// A user's row is stored under the workspace that first cached it, but
// the handle-to-display-name mapping is the same in every workspace.
// An mpdm name built in one workspace carries handles of members whose
// rows were cached in another, so the lookup must span the table.
func TestUserHandlesAcrossWorkspaces(t *testing.T) {
	db := setupDBWithWorkspace(t)
	defer db.Close()
	db.UpsertWorkspace(Workspace{ID: "T2", Name: "Other", Domain: "other"})

	for _, u := range []User{
		{ID: "U1", WorkspaceID: "T1", Name: "alice", DisplayName: "Alice"},
		{ID: "U2", WorkspaceID: "T2", Name: "bob", DisplayName: "Bob"},
		{ID: "U3", WorkspaceID: "T1", Name: "nodisplay"},
		{ID: "U4", WorkspaceID: "T1", DisplayName: "no-handle"},
	} {
		if err := db.UpsertUser(u); err != nil {
			t.Fatal(err)
		}
	}

	got, err := db.UserHandles()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"alice":     "Alice",
		"bob":       "Bob",
		"nodisplay": "nodisplay",
	}
	if len(got) != len(want) {
		t.Errorf("UserHandles() = %v, want %v", got, want)
	}
	for handle, name := range want {
		if got[handle] != name {
			t.Errorf("UserHandles()[%q] = %q, want %q", handle, got[handle], name)
		}
	}
	if _, ok := got[""]; ok {
		t.Error("UserHandles() includes an empty handle")
	}
}
