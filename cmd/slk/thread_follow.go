package main

import (
	"context"

	"github.com/gammons/slk/internal/cache"
	"github.com/gammons/slk/internal/debuglog"
)

// threadFollower is the single Slack operation following a thread needs,
// narrowed for the same reason as threadMarker.
type threadFollower interface {
	SetThreadFollowed(ctx context.Context, channelID, threadTS string, follow bool) error
}

// setThreadFollowed follows or unfollows a thread and, only if Slack
// accepts it, records that locally. The local write does not wait for
// Slack's thread_unsubscribed event, which has not been observed. A
// failed write is logged, not returned: the thread's state did change,
// and the next getView reconcile repairs the row.
func setThreadFollowed(ctx context.Context, client threadFollower, db *cache.DB, teamID, channelID, threadTS string, follow bool) error {
	if err := client.SetThreadFollowed(ctx, channelID, threadTS, follow); err != nil {
		return err
	}
	if err := db.SetThreadSubscriptionActive(teamID, channelID, threadTS, follow); err != nil {
		debuglog.Cache("setThreadFollowed: %s/%s: %v", channelID, threadTS, err)
	}
	return nil
}
