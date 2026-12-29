package main

import (
	"context"
	"time"

	"github.com/gammons/slk/internal/cache"
	"github.com/gammons/slk/internal/debuglog"
	slackclient "github.com/gammons/slk/internal/slack"
	"github.com/gammons/slk/internal/slackhttp"
)

// shouldReloadTimeout bounds the background _x_version_ts refresh.
// Matches slackclient.MintToken's 15s — the only other bounded Slack
// HTTP call in slk — rather than inventing a second number for the
// same job. Nothing waits on this refresh, so a generous bound costs
// nothing, while a tight one would turn a merely slow proxy into a
// lost refresh and a stale build timestamp.
const shouldReloadTimeout = 15 * time.Second

// seedVersionTS primes env with the build timestamp cached for teamID
// on a previous run, so the very first request of this session carries
// a current _x_version_ts instead of the compiled-in fallback. A nil
// envelope, an unreadable cache, or no cached value all leave the
// fallback in place (Envelope.SetVersionTS ignores "").
func seedVersionTS(env *slackhttp.Envelope, db *cache.DB, teamID string) {
	if env == nil {
		return
	}
	ts, err := db.ClientBuild(teamID)
	if err != nil {
		debuglog.General("reading version_ts: %v", err)
		return
	}
	env.SetVersionTS(ts)
}

// refreshVersionTS asks Slack for the current build timestamp, uses it
// for the rest of this session and caches it for the next one. Failure
// is non-fatal: the seeded or compiled-in value stays in use. It is kept
// in the cache, not config.toml, which must not change on its own: people
// keep that file in dotfiles repos.
func refreshVersionTS(ctx context.Context, client *slackclient.Client, db *cache.DB, teamID string) {
	// The API client sets no http.Client.Timeout, and
	// http.DefaultTransport bounds only the dial and the TLS
	// handshake — not the response headers or body. A server that
	// accepts the connection and then never answers (captive
	// portal, wedged corporate proxy — see #111) would otherwise
	// pin this goroutine and its connection for the whole life of
	// the process, because ctx here is the app root context.
	rctx, cancel := context.WithTimeout(ctx, shouldReloadTimeout)
	defer cancel()
	ts, err := client.ShouldReload(rctx)
	if err != nil {
		debuglog.General("shouldReload: %v", err)
		return
	}
	if env := client.Envelope(); env != nil {
		env.SetVersionTS(ts)
	}
	if err := db.SetClientBuild(teamID, ts); err != nil {
		debuglog.General("saving version_ts: %v", err)
	}
}
