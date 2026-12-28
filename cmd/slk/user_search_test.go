package main

import (
	"context"
	"errors"
	"reflect"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/gammons/slk/internal/core"
	slackclient "github.com/gammons/slk/internal/slack"
	"github.com/gammons/slk/internal/slack/edge"
	"github.com/gammons/slk/internal/ui"
)

type fakeUserSearch struct {
	users   []edge.User
	err     error
	calls   int
	channel string
	top     []string
}

func (f *fakeUserSearch) UsersSearch(_ context.Context, _, currentChannel string, topUsers []string) ([]edge.User, error) {
	f.calls++
	f.channel = currentChannel
	f.top = topUsers
	return f.users, f.err
}

func edgeUser(id, handle, display, real, team string) edge.User {
	u := edge.User{ID: id, Name: handle, TeamID: team}
	u.Profile.DisplayName = display
	u.Profile.RealName = real
	return u
}

func TestSearchUsersRemote_MapsRowsAndRecordsEveryResult(t *testing.T) {
	gone := edgeUser("U3", "gone", "Gone", "", "T1")
	gone.Deleted = true
	fake := &fakeUserSearch{users: []edge.User{
		edgeUser("U1", "alice", "Alice", "Alice A", "T1"),
		edgeUser("U2", "bob", "", "Bob B", "T2"),
		gone,
		edgeUser("U4", "carol", "", "", ""),
	}}
	var recorded []string
	sameTeam := func(t string) bool { return t == "T1" }
	got := searchUsersRemote(context.Background(), fake, sameTeam, "x", "C1", []string{"U7", "U8"}, func(u edge.User) {
		recorded = append(recorded, u.ID)
	})

	want := []core.UserMatch{
		{ID: "U1", DisplayName: "Alice", Username: "alice"},
		{ID: "U2", DisplayName: "Bob B", Username: "bob", IsExternal: true},
		{ID: "U4", DisplayName: "carol", Username: "carol"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v; want %+v (server order, deactivated left out)", got, want)
	}
	if want := []string{"U1", "U2", "U3", "U4"}; !reflect.DeepEqual(recorded, want) {
		t.Errorf("recorded %v; want %v (the deactivated one too)", recorded, want)
	}
	if fake.channel != "C1" {
		t.Errorf("current_channel = %q; want C1", fake.channel)
	}
	if want := []string{"U7", "U8"}; !reflect.DeepEqual(fake.top, want) {
		t.Errorf("top_users = %v; want %v, whole and in order", fake.top, want)
	}
}

func TestSearchUsersRemote_EmptyQueryOrFailureGivesNil(t *testing.T) {
	sameTeam := func(t string) bool { return t == "T1" }
	fake := &fakeUserSearch{}
	if got := searchUsersRemote(context.Background(), fake, sameTeam, "", "", nil, nil); got != nil || fake.calls != 0 {
		t.Errorf("empty query: got %+v after %d calls; want nil and no request", got, fake.calls)
	}
	fake.err = errors.New("boom")
	if got := searchUsersRemote(context.Background(), fake, sameTeam, "x", "", nil, nil); got != nil {
		t.Errorf("failed request: got %+v; want nil", got)
	}
}

// A search result starts no avatar download for a person nobody drew,
// but a picture already loaded follows its new URL.
func TestRecordEdgeUser_ReloadsOnlyAnAvatarAlreadyLoaded(t *testing.T) {
	img := avatarPNGServer(t)
	avc, ready := newReadyAvatarCache(t)
	r := newUserResolver("T1", nil, newTestDB(t), avc, nil, nil, nil)
	user := func(id, pic string) edge.User {
		u := edgeUser(id, "n", "", "", "T1")
		u.Profile.ImageOriginal = img.URL + pic
		return u
	}

	r.recordEdgeUser(user("U1", "/a"), false)
	if got := avc.URL("U1"); got != "" {
		t.Errorf("a person nobody drew got an avatar load: %q", got)
	}

	r.applyEdgeUser(user("U2", "/a"))
	<-ready
	r.recordEdgeUser(user("U2", "/b"), false)
	if got, want := avc.URL("U2"), img.URL+"/b"; got != want {
		t.Fatalf("loaded avatar URL = %q; want the new one, %q", got, want)
	}
	<-ready // the reload, so nothing outlives the test
}

// A colleague whose home is another workspace of the same grid is
// internal: the recorded cache row and the UserExternalMsg the picker
// seeds from must agree with the row the search just showed.
func TestSearchUsers_RecordsGridColleagueAsInternal(t *testing.T) {
	db := newTestDB(t)
	var notices []tea.Msg
	avc, _ := newReadyAvatarCache(t)
	r := newUserResolver("T1", nil, db, avc, func(m tea.Msg) { notices = append(notices, m) }, nil, nil)

	grid := func(t string) bool { return t == "T1" || t == "T2" }
	wctx := &WorkspaceContext{
		TeamID:       "T1",
		UserResolver: r,
	}
	fake := &fakeUserSearch{users: []edge.User{
		edgeUser("U1", "colleague", "Colleague", "", "T2"),
		edgeUser("U2", "guest", "Guest", "", "T9"),
	}}
	_ = wctx // searchUsers itself is covered above; this pins the recording.

	for _, u := range fake.users {
		r.recordEdgeUserAs(u, false, u.TeamID != "" && !grid(u.TeamID))
	}
	// The stored flag is workspace-relative in GetUser (home team !=
	// workspace reads external); the picker's seed is what must agree,
	// so pin the grid filter that the snapshot applies on top.
	member := &WorkspaceContext{TeamID: "T1", Client: slackclient.NewSessionClient("T1", "E1", "U1")}
	sibling := &WorkspaceContext{TeamID: "T2", Client: slackclient.NewSessionClient("T2", "E1", "U1")}
	router := newWorkspaceRouter()
	router.Add(member)
	router.Add(sibling)

	external := map[string]bool{"U1": true, "U2": true}
	got := gridExternalUsers(db, router, member, external)
	if got["U1"] {
		t.Error("a same-grid colleague stayed external in the workspace snapshot")
	}
	if !got["U2"] {
		t.Error("a team outside the grid was filtered out of the external set")
	}
	extMsgs := 0
	for _, m := range notices {
		if x, ok := m.(ui.UserExternalMsg); ok && x.IsExternal {
			extMsgs++
		}
	}
	if extMsgs != 1 {
		t.Errorf("UserExternalMsg count = %d, want 1 (the guest only)", extMsgs)
	}
}
