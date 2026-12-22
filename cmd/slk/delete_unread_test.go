package main

import (
	"testing"
	"time"

	"github.com/gammons/slk/internal/cache"
	slackclient "github.com/gammons/slk/internal/slack"
)

type countsFunc func() []slackclient.UnreadInfo

func (f countsFunc) GetUnreadCounts() ([]slackclient.UnreadInfo, slackclient.ThreadsAggregate, int, error) {
	return f(), slackclient.ThreadsAggregate{}, 0, nil
}

func TestOnMessageDeleted_RechecksUnreadWithSlack(t *testing.T) {
	read := []slackclient.UnreadInfo{{ChannelID: "C1"}}
	stillUnread := []slackclient.UnreadInfo{{ChannelID: "C1", HasUnread: true}}
	for _, tc := range []struct {
		name         string
		counts       []slackclient.UnreadInfo
		newMidFlight bool // a message arrives while the first request runs
		wantUnread   bool
		wantCalls    int
	}{
		{name: "nothing left", counts: read, wantCalls: 1},
		{name: "channel not listed", counts: []slackclient.UnreadInfo{{ChannelID: "C2"}}, wantCalls: 1},
		{name: "other messages still unread", counts: stillUnread, wantUnread: true, wantCalls: 1},
		{name: "empty snapshot", wantUnread: true, wantCalls: 1},
		{name: "stale snapshot is asked again", counts: read, newMidFlight: true, wantCalls: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := newTestDB(t)
			if err := db.UpsertChannel(cache.Channel{ID: "C1", WorkspaceID: "T1", Name: "a", Type: "channel"}); err != nil {
				t.Fatal(err)
			}
			if err := db.BatchUpdateChannelReadState([]cache.ChannelReadStateUpdate{{ChannelID: "C1", HasUnread: true, MentionCount: 2}}); err != nil {
				t.Fatal(err)
			}
			h := &rtmEventHandler{
				db:           db,
				workspaceID:  "T1",
				program:      &captureSender{},
				isActive:     func() bool { return false },
				recheckDelay: 20 * time.Millisecond,
			}
			calls := 0 // only the recheck goroutine writes it
			h.counts = countsFunc(func() []slackclient.UnreadInfo {
				calls++
				if tc.newMidFlight && calls == 1 {
					h.recheck.superseded("C1")
				}
				return tc.counts
			})

			// A burst of deletes shares one request.
			h.OnMessageDeleted("C1", "1.0")
			h.OnMessageDeleted("C1", "2.0")

			deadline := time.Now().Add(5 * time.Second)
			for {
				h.recheck.mu.Lock()
				running := h.recheck.running
				h.recheck.mu.Unlock()
				if !running {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("recheck did not finish")
				}
				time.Sleep(time.Millisecond)
			}

			state, err := db.GetChannelReadState("C1")
			if err != nil {
				t.Fatal(err)
			}
			wantMentions := 0
			if tc.name == "empty snapshot" {
				wantMentions = 2
			}
			if state.HasUnread != tc.wantUnread || state.MentionCount != wantMentions {
				t.Errorf("unread=%v mentions=%d, want %v %d", state.HasUnread, state.MentionCount, tc.wantUnread, wantMentions)
			}
			if calls != tc.wantCalls {
				t.Errorf("client.counts calls = %d, want %d", calls, tc.wantCalls)
			}
		})
	}
}
