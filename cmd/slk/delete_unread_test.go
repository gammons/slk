package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gammons/slk/internal/cache"
	slackclient "github.com/gammons/slk/internal/slack"
	"github.com/gammons/slk/internal/ui"
	"github.com/slack-go/slack"
)

type countsFunc func() ([]slackclient.UnreadInfo, error)

func (f countsFunc) GetUnreadCounts() ([]slackclient.UnreadInfo, slackclient.ThreadsAggregate, int, error) {
	unreads, err := f()
	return unreads, slackclient.ThreadsAggregate{}, 0, err
}

type acceptMark struct{}

func (acceptMark) MarkChannel(context.Context, string, string) error { return nil }

func TestOnMessageDeleted_RechecksUnreadWithSlack(t *testing.T) {
	const deletedTS = "1700000005.000000"
	before := cache.ReadState{LastReadTS: "1700000001.000000", HasUnread: true, MentionCount: 2}
	read := []slackclient.UnreadInfo{{ChannelID: "C1"}}
	stillUnread := []slackclient.UnreadInfo{{ChannelID: "C1", HasUnread: true, MentionCount: 1}}

	for _, tc := range []struct {
		name      string
		deletedTS string // default deletedTS
		owner     string // the channel row's workspace, default T1
		wasRead   bool
		counts    []slackclient.UnreadInfo
		err       error
		// midFlight changes the read state while the first request runs.
		midFlight    func(t *testing.T, h *rtmEventHandler)
		wantUnread   bool
		wantMentions int
		wantCalls    int
	}{
		{name: "nothing left", counts: read, wantCalls: 1},
		{name: "other messages still unread", counts: stillUnread, wantUnread: true, wantMentions: 1, wantCalls: 1},
		{name: "channel not named", counts: []slackclient.UnreadInfo{{ChannelID: "C2"}}, wantCalls: 1},
		{name: "no channel named", wantCalls: 1},
		{name: "sibling workspace's channel not named", owner: "T2", wantUnread: true, wantMentions: 2, wantCalls: 1},
		{name: "request failed", err: errors.New("ratelimited"), wantUnread: true, wantMentions: 2, wantCalls: 1},
		{name: "channel already read", wasRead: true, counts: read},
		{name: "deleted message already read", deletedTS: "1700000000.000000", counts: read, wantUnread: true, wantMentions: 2},
		{
			name: "message arrives mid-flight", counts: read, wantCalls: 2,
			midFlight: func(_ *testing.T, h *rtmEventHandler) {
				h.OnMessage("C1", "U2", "1700000009.000000", "hi", "", "", false, false, nil, slack.Blocks{}, nil, "", "")
			},
		},
		{
			name: "marked unread elsewhere mid-flight", counts: read, wantCalls: 2,
			midFlight: func(_ *testing.T, h *rtmEventHandler) {
				h.OnChannelMarked("C1", "1700000000.000000", 1, 1)
			},
		},
		{
			// The two writes MarkUnread makes in main.go.
			name: "marked unread here mid-flight", counts: read, wantCalls: 2,
			midFlight: func(t *testing.T, h *rtmEventHandler) {
				if err := h.db.UpdateChannelReadState("C1", "1700000000.000000", true); err != nil {
					t.Error(err)
				}
				if err := h.db.SetChannelMentionCount("C1", 3); err != nil {
					t.Error(err)
				}
			},
		},
		{
			name: "read here mid-flight", counts: stillUnread, wantCalls: 1,
			midFlight: func(t *testing.T, h *rtmEventHandler) {
				if err := markChannelRead(context.Background(), acceptMark{}, h.db, "C1", deletedTS); err != nil {
					t.Error(err)
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := newTestDB(t)
			if err := db.UpsertWorkspace(cache.Workspace{ID: "T2", Name: "T2"}); err != nil {
				t.Fatal(err)
			}
			owner := tc.owner
			if owner == "" {
				owner = "T1"
			}
			if err := db.UpsertChannel(cache.Channel{ID: "C1", WorkspaceID: owner, Name: "a", Type: "channel"}); err != nil {
				t.Fatal(err)
			}
			if !tc.wasRead {
				if err := db.BatchUpdateChannelReadState([]cache.ChannelReadStateUpdate{{
					ChannelID: "C1", LastReadTS: before.LastReadTS, HasUnread: true, MentionCount: before.MentionCount,
				}}); err != nil {
					t.Fatal(err)
				}
			}
			sent := &captureSender{}
			h := &rtmEventHandler{
				db:          db,
				workspaceID: "T1",
				program:     sent,
				isActive:    func() bool { return false },
			}
			calls := 0 // only the recheck goroutine writes it
			h.recheck.delay = 100 * time.Millisecond
			h.recheck.counts = countsFunc(func() ([]slackclient.UnreadInfo, error) {
				calls++
				if tc.midFlight != nil {
					if calls == 1 {
						tc.midFlight(t, h)
					} else if state, err := db.GetChannelReadState("C1"); err != nil || !state.HasUnread {
						t.Errorf("the overtaken answer was applied: %+v, err %v", state, err)
					}
				}
				return tc.counts, tc.err
			})

			// Two deletes in a row share one request.
			ts := tc.deletedTS
			if ts == "" {
				ts = deletedTS
			}
			h.OnMessageDeleted("C1", ts)
			h.OnMessageDeleted("C1", ts)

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
			if state.HasUnread != tc.wantUnread || state.MentionCount != tc.wantMentions {
				t.Errorf("unread=%v mentions=%d, want %v %d", state.HasUnread, state.MentionCount, tc.wantUnread, tc.wantMentions)
			}
			if calls != tc.wantCalls {
				t.Errorf("client.counts calls = %d, want %d", calls, tc.wantCalls)
			}
			if tc.name == "nothing left" {
				if len(sent.sent) != 1 {
					t.Fatalf("sent %v, want one ReadStateChangedMsg", sent.sent)
				}
				if _, ok := sent.sent[0].(ui.ReadStateChangedMsg); !ok {
					t.Errorf("sent %T, want ReadStateChangedMsg", sent.sent[0])
				}
			}
		})
	}
}
