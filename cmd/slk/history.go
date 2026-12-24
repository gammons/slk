package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/gammons/slk/internal/avatar"
	"github.com/gammons/slk/internal/cache"
	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/debuglog"
	slackclient "github.com/gammons/slk/internal/slack"
	"github.com/gammons/slk/internal/ui/messages"
	"github.com/gammons/slk/internal/ui/messages/blockkit"
	"github.com/slack-go/slack"
)

func fetchOlderMessages(client *slackclient.Client, channelID, latestTS string, db *cache.DB, userNames *userNameStore, tsFormat string, router *workspaceRouter) []messages.MessageItem {
	ctx := context.Background()
	debuglog.Cache("fetchOlderMessages: channel=%s latest_ts=%s entry", channelID, latestTS)
	start := time.Now()
	history, err := client.GetOlderHistory(ctx, channelID, 50, latestTS)
	if err != nil {
		debuglog.Cache("fetchOlderMessages: GetOlderHistory %s: %v dur_ms=%d (returning nil → keep cache)",
			channelID, err, time.Since(start).Milliseconds())
		return nil
	}

	msgItems := convertAndCacheHistory(client, channelID, history, db, userNames, tsFormat, router)

	debuglog.Cache("fetchOlderMessages: channel=%s latest_ts=%s result %s dur_ms=%d (older history backfill)",
		channelID, latestTS, summarizeMessages(msgItems), time.Since(start).Milliseconds())
	return msgItems
}

// fetchMessagesAround fetches a history window centered on targetTS
// for jump-to-message navigation. Mirrors fetchOlderMessages: upserts
// into the cache, converts to MessageItems, returns ascending by TS.
// Returns nil on network failure AND when the fetch succeeds but the
// window is empty — callers cannot distinguish the two from the
// return value alone (the FetchAround closure treats both as
// failure).
func fetchMessagesAround(client *slackclient.Client, channelID, targetTS string, db *cache.DB, userNames *userNameStore, tsFormat string, router *workspaceRouter) []messages.MessageItem {
	ctx := context.Background()
	debuglog.Cache("fetchMessagesAround: channel=%s target_ts=%s entry", channelID, targetTS)
	start := time.Now()
	history, err := client.GetHistoryAround(ctx, channelID, targetTS, 25)
	if err != nil {
		debuglog.Cache("fetchMessagesAround: GetHistoryAround %s @ %s: %v dur_ms=%d (returning nil)",
			channelID, targetTS, err, time.Since(start).Milliseconds())
		return nil
	}

	msgItems := convertAndCacheHistory(client, channelID, history, db, userNames, tsFormat, router)

	debuglog.Cache("fetchMessagesAround: channel=%s target_ts=%s result %s dur_ms=%d (jump-to-message window)",
		channelID, targetTS, summarizeMessages(msgItems), time.Since(start).Milliseconds())
	return msgItems
}

// cachedThreadTS returns the thread parent of channelID/ts when the cache
// holds that message as a reply (its thread_ts names another message).
// Empty when the row is missing, the message is a thread parent, or it is
// a top-level message. A channel history fetch never returns a reply, so
// this is how a permalink to a reply without ?thread_ts= can still open
// its thread.
func cachedThreadTS(db *cache.DB, channelID, ts string) string {
	if db == nil || channelID == "" || ts == "" {
		return ""
	}
	row, err := db.GetMessage(channelID, ts)
	if err != nil {
		return ""
	}
	if row.ThreadTS != "" && row.ThreadTS != ts {
		return row.ThreadTS
	}
	return ""
}

// convertAndCacheHistory is the shared tail of fetchOlderMessages and
// fetchMessagesAround: upserts each fetched message (and its
// reactions) into the cache, resolves user names, converts to
// messages.MessageItem, and reverses the slice from Slack's
// newest-first order to the ascending-by-TS convention used
// throughout slk.
func convertAndCacheHistory(client *slackclient.Client, channelID string, history []slack.Message, db *cache.DB, userNames *userNameStore, tsFormat string, router *workspaceRouter) []messages.MessageItem {
	var msgItems []messages.MessageItem
	latestTS := ""
	resolver := messageUserResolver(router, client.TeamID())
	channels := messageChannelResolver(router, client.TeamID())
	for _, m := range history {
		if m.Timestamp > latestTS {
			latestTS = m.Timestamp
		}
		rawBytes, huddleRoom := marshalWithRoom(client, channelID, m)
		debuglog.Cache("convertAndCacheHistory: upsert channel=%s ts=%s subtype=%q reply_count=%d files=%d",
			channelID, m.Timestamp, m.SubType, m.ReplyCount, len(m.Files))
		authorID, userName := messageAuthor(m, userNames, db, resolver)
		db.UpsertMessage(cache.Message{
			TS:          m.Timestamp,
			ChannelID:   channelID,
			WorkspaceID: client.TeamID(),
			UserID:      authorID,
			Text:        m.Text,
			ThreadTS:    m.ThreadTimestamp,
			ReplyCount:  m.ReplyCount,
			Subtype:     m.SubType,
			RawJSON:     string(rawBytes),
			CreatedAt:   time.Now().Unix(),
		})

		// Convert reactions
		var reactions []messages.ReactionItem
		for _, r := range m.Reactions {
			hasReacted := false
			for _, uid := range r.Users {
				if uid == client.UserID() {
					hasReacted = true
					break
				}
			}
			reactions = append(reactions, messages.ReactionItem{
				Emoji:      r.Name,
				Count:      r.Count,
				HasReacted: hasReacted,
				UserIDs:    r.Users,
			})
			_ = db.UpsertReaction(m.Timestamp, channelID, r.Name, r.Users, r.Count)
		}

		item := messages.MessageItem{
			TS:                m.Timestamp,
			UserID:            authorID,
			UserName:          userName,
			Text:              m.Text,
			Timestamp:         formatTimestamp(m.Timestamp, tsFormat),
			ThreadTS:          m.ThreadTimestamp,
			ReplyCount:        m.ReplyCount,
			ReplyUsers:        m.ReplyUsers,
			Subtype:           m.SubType,
			Reactions:         reactions,
			Attachments:       extractAttachments(m.Files),
			Blocks:            extractBlocks(m.Blocks),
			LegacyAttachments: extractLegacyAttachments(m.Attachments),
			BotID:             m.BotID,
			HuddleRoom:        resolveHuddleUsers(huddleRoom, userNames, db, userRequesterFor(router, client.TeamID())),
		}
		resolveMessageMentions(item, userNames, db, resolver, channels)
		msgItems = append(msgItems, item)
	}

	// Reverse: Slack returns newest first
	for i, j := 0, len(msgItems)-1; i < j; i, j = i+1, j-1 {
		msgItems[i], msgItems[j] = msgItems[j], msgItems[i]
	}
	noteFetchedLatest(db, channelID, latestTS)

	return msgItems
}

// noteFetchedLatest advances channels.latest_synced_ts from a history
// fetch. OnMessage does this for live messages; a DM that received
// messages while slk was closed otherwise keeps an older timestamp and
// sorts below conversations it is newer than.
func noteFetchedLatest(db *cache.DB, channelID, latest string) {
	if db == nil || latest == "" {
		return
	}
	if _, err := db.AdvanceChannelLatestSyncedTS(channelID, latest); err != nil {
		debuglog.Cache("noteFetchedLatest: channel=%s ts=%s: %v", channelID, latest, err)
	}
}

// summarizeMessages collapses a slice of messages.MessageItem into a
// compact "count=N oldest=<ts> newest=<ts>" string for [cache] log
// lines. Empty/nil slices return "count=0" with no ts fields. Assumes
// the slice is sorted ascending by TS (the convention everywhere in
// slk's cache and fetch paths).
func summarizeMessages(items []messages.MessageItem) string {
	if len(items) == 0 {
		return "count=0"
	}
	return fmt.Sprintf("count=%d oldest=%s newest=%s",
		len(items), items[0].TS, items[len(items)-1].TS)
}

// summarizeCachedRows is summarizeMessages's twin for raw cache.Message
// rows (used by loadCachedMessages / loadCachedThreadReplies).
func summarizeCachedRows(rows []cache.Message) string {
	if len(rows) == 0 {
		return "count=0"
	}
	return fmt.Sprintf("count=%d oldest=%s newest=%s",
		len(rows), rows[0].TS, rows[len(rows)-1].TS)
}

// loadCachedMessages reads up to 50 cached messages for a channel from
// SQLite and reconstructs []messages.MessageItem with the same fidelity
// as fetchChannelMessages — including reactions and (when raw_json is
// present) files / blocks / legacy attachments.
//
// Returns nil on cache miss (no rows for the channel) or any DB error;
// callers treat nil as "fall through to the network fetch path".
//
// selfUserID is used only to compute ReactionItem.HasReacted. Names are
// hydrated locally; unknown authors and visible mentions may queue background
// resolution when a resolver is available. Cache display never waits for a
// profile RPC, and a nil router keeps the read local-only.
//
// Visible channel mentions may queue metadata resolution through the source
// workspace's channel resolver. The cache read never waits for that network work.
//
// raw_json unmarshal failures on a single row degrade gracefully: that
// row renders as text-only (no attachments / blocks / legacy
// attachments) without aborting the rest of the load.
// enrichPerfStats accumulates per-sub-call timing across one
// loadCachedMessages invocation so the [perf] log can attribute the
// channel-open hot path's cost across the three known N+1 sources.
// Allocated only when debuglog.Enabled(); enrichCachedRow checks for
// nil and skips the time.Now() / time.Since() calls otherwise.
type enrichPerfStats struct {
	getUserCalls   int
	getUserTotal   time.Duration
	getReactCalls  int
	getReactTotal  time.Duration
	unmarshalCalls int
	unmarshalTotal time.Duration
}

func loadCachedMessages(
	db *cache.DB,
	selfUserID string,
	channelID string,
	userNames *userNameStore,
	tsFormat string,
	router *workspaceRouter,
) []messages.MessageItem {
	if db == nil {
		debuglog.Cache("loadCachedMessages: channel=%s db=nil", channelID)
		return nil
	}
	debuglog.Cache("loadCachedMessages: channel=%s entry", channelID)

	// Perf instrumentation: wall-clock the whole call and attribute the
	// loop cost across GetReactions / GetUser / json.Unmarshal so we can
	// tell which N+1 dominates the channel-open hot path. Gated on
	// debuglog.Enabled() (atomic.Bool load -> zero cost when SLK_DEBUG
	// is unset). The TODO at the GetReactions callsite below predicts
	// GetReactions as the dominant cost; this trace will confirm or
	// refute it.
	var perfStart time.Time
	var stats *enrichPerfStats
	if debuglog.Enabled() {
		perfStart = time.Now()
		stats = &enrichPerfStats{}
	}

	getMsgsStart := time.Now()
	rows, err := db.GetMessages(channelID, 50, "")
	getMsgsDur := time.Since(getMsgsStart)
	if err != nil {
		debuglog.Cache("loadCachedMessages: GetMessages %s: %v", channelID, err)
		return nil
	}
	if len(rows) == 0 {
		debuglog.Cache("loadCachedMessages: channel=%s result count=0 (no cached rows)", channelID)
		return nil
	}

	out := make([]messages.MessageItem, 0, len(rows))
	for _, m := range rows {
		out = append(out, enrichCachedRow(db, selfUserID, channelID, m, userNames, tsFormat, "loadCachedMessages", router, stats))
	}
	debuglog.Cache("loadCachedMessages: channel=%s result %s", channelID, summarizeMessages(out))
	if stats != nil {
		debuglog.Perf("loadCachedMessages channel=%s N=%d total=%s GetMessages=%s GetReactions(n=%d)=%s GetUser(n=%d)=%s json.Unmarshal(n=%d)=%s",
			channelID, len(rows), time.Since(perfStart), getMsgsDur,
			stats.getReactCalls, stats.getReactTotal,
			stats.getUserCalls, stats.getUserTotal,
			stats.unmarshalCalls, stats.unmarshalTotal)
	}
	return out
}

// loadCachedMessagesRange is loadCachedMessages for the cached
// main-feed messages with oldestTS <= ts <= newestTS (empty newestTS:
// no upper bound) rather than the newest page: reloading a pane after a
// suppression rule is removed covers exactly the history it has loaded.
func loadCachedMessagesRange(
	db *cache.DB,
	selfUserID string,
	channelID string,
	oldestTS, newestTS string,
	userNames *userNameStore,
	tsFormat string,
	router *workspaceRouter,
) []messages.MessageItem {
	if db == nil || oldestTS == "" {
		return nil
	}
	rows, err := db.GetMessagesBetween(channelID, oldestTS, newestTS)
	if err != nil {
		debuglog.Cache("loadCachedMessagesRange: GetMessagesBetween %s: %v", channelID, err)
		return nil
	}
	out := make([]messages.MessageItem, 0, len(rows))
	for _, m := range rows {
		out = append(out, enrichCachedRow(db, selfUserID, channelID, m, userNames, tsFormat, "loadCachedMessagesRange", router, nil))
	}
	return out
}

// enrichCachedRow reconstructs a single messages.MessageItem from a
// cache.Message row using the same fidelity as the network fetchers:
// 3-tier username fallback, per-row reactions, and raw_json
// reconstruction of files / blocks / legacy attachments.
//
// userNames may be nil — username resolution still works via the
// cached users table or the userID fallback, but nothing is recorded.
// With a resolver available, unknown authors and visible mentions may queue
// background network lookups; enrichment never waits for those lookups.
//
// raw_json unmarshal failures degrade the row to text-only without
// failing the caller. logPrefix tags the per-row log lines so callers
// (loadCachedMessages vs loadCachedThreadReplies) remain
// distinguishable in logs.
func enrichCachedRow(
	db *cache.DB,
	selfUserID string,
	channelID string,
	m cache.Message,
	userNames *userNameStore,
	tsFormat string,
	logPrefix string,
	router *workspaceRouter,
	stats *enrichPerfStats,
) messages.MessageItem {
	// Bot rows cached before the bot-identity fix have an empty UserID, and
	// rows cached before senders were told apart have the bare bot_id. Both
	// carry bot_id + username in raw_json. Re-key them on
	// core.BotAuthorID and resolve the avatar/name via bots.info so cached
	// bot messages render like freshly-fetched ones (without this they stay
	// blank, or under another sender's name, until a live re-fetch, which
	// never reaches messages older than the latest 50).
	effUserID := m.UserID
	botUsername := ""
	if m.RawJSON != "" && (effUserID == "" || isBareBotID(effUserID)) {
		var rawBot struct {
			BotID    string `json:"bot_id"`
			Username string `json:"username"`
		}
		if json.Unmarshal([]byte(m.RawJSON), &rawBot) == nil && rawBot.BotID != "" &&
			(effUserID == "" || effUserID == rawBot.BotID) {
			effUserID = core.BotAuthorID(rawBot.BotID, rawBot.Username)
			botUsername = rawBot.Username
			if router != nil {
				if wctx := router.ByID(m.WorkspaceID); wctx != nil && wctx.UserResolver != nil {
					wctx.UserResolver.RequestBot(rawBot.BotID, rawBot.Username)
				}
			}
		}
	}
	// A row cached under a core.BotAuthorID carries the sender's name after
	// the slash, for when bots.info has not answered yet.
	cachedBotID := ""
	if botID, username, ok := strings.Cut(effUserID, "/"); ok && botUsername == "" {
		cachedBotID, botUsername = botID, username
	}

	// Resolve username from the in-memory store first; fall back to
	// the cached users table; finally fall back to the bot username /
	// user ID so the row still renders something readable.
	//
	// Runs on a bubbletea Cmd goroutine (ReadCache / CacheRead), so it
	// goes through the locked store, never a UI-held map.
	userName, _ := userNames.Get(effUserID)
	if userName == "" && effUserID != "" {
		var t0 time.Time
		if stats != nil {
			t0 = time.Now()
		}
		u, err := db.GetUser(effUserID)
		if stats != nil {
			stats.getUserCalls++
			stats.getUserTotal += time.Since(t0)
		}
		if err == nil {
			if u.DisplayName != "" {
				userName = u.DisplayName
			} else if u.Name != "" {
				userName = u.Name
			}
			if userName != "" {
				userNames.Set(effUserID, userName)
			}
		}
	}
	if userName == "" {
		if botUsername != "" {
			userName = botUsername
			// No users row for this sender: bots.info failed when the row
			// was cached, so ask again.
			if router != nil && cachedBotID != "" {
				if wctx := router.ByID(m.WorkspaceID); wctx != nil && wctx.UserResolver != nil {
					wctx.UserResolver.RequestBot(cachedBotID, botUsername)
				}
			}
		} else {
			userName = effUserID
			// Cache had no entry for this user. Enqueue an async resolver
			// fetch so the next render after UserResolvedMsg lands shows
			// the real display name instead of the raw user ID. Guarded on
			// m.UserID (the original) so bot rows — already handled via
			// RequestBot above — don't hit the users.info path.
			if router != nil && m.UserID != "" {
				if wctx := router.ByID(m.WorkspaceID); wctx != nil && wctx.UserResolver != nil {
					wctx.UserResolver.Request(m.UserID)
				}
			}
		}
	} else if router != nil {
		// A known author: refetch an identity cached past its TTL, while
		// the cached name shows. A raw_json bot row was asked about above.
		if wctx := router.ByID(m.WorkspaceID); wctx != nil && wctx.UserResolver != nil {
			switch {
			case cachedBotID != "":
				wctx.UserResolver.RequestBot(cachedBotID, botUsername)
			case m.UserID != "" && !isBareBotID(m.UserID):
				wctx.UserResolver.CheckFresh(m.UserID)
			}
		}
	}

	// Reactions for this message.
	var reactions []messages.ReactionItem
	// TODO(perf): N+1 query — for 50 messages this is 50 SQLite calls on the
	// channel-open hot path. If this becomes a bottleneck, add a batched
	// db.GetReactionsForMessages([]ts) map[ts][]ReactionRow to the cache layer.
	var reactT0 time.Time
	if stats != nil {
		reactT0 = time.Now()
	}
	rs, reactErr := db.GetReactions(m.TS, channelID)
	if stats != nil {
		stats.getReactCalls++
		stats.getReactTotal += time.Since(reactT0)
	}
	if reactErr == nil {
		for _, r := range rs {
			hasReacted := false
			for _, uid := range r.UserIDs {
				if uid == selfUserID {
					hasReacted = true
					break
				}
			}
			reactions = append(reactions, messages.ReactionItem{
				Emoji:      r.Emoji,
				Count:      r.Count,
				HasReacted: hasReacted,
				UserIDs:    r.UserIDs,
			})
		}
	} else {
		debuglog.Cache("%s: GetReactions %s/%s: %v", logPrefix, channelID, m.TS, reactErr)
	}

	// Attachments / blocks / legacy attachments come from
	// raw_json. Pre-Task-2 rows have an empty raw_json; for
	// those we render text-only.
	var attachments []messages.Attachment
	var blocks []blockkit.Block
	var legacy []blockkit.LegacyAttachment
	var replyUsers []string
	var botID string
	if m.RawJSON != "" {
		var raw slack.Message
		var unmarshalT0 time.Time
		if stats != nil {
			unmarshalT0 = time.Now()
		}
		err := json.Unmarshal([]byte(m.RawJSON), &raw)
		if stats != nil {
			stats.unmarshalCalls++
			stats.unmarshalTotal += time.Since(unmarshalT0)
		}
		if err != nil {
			debuglog.Cache("%s: raw_json unmarshal for %s/%s: %v",
				logPrefix, channelID, m.TS, err)
		} else {
			attachments = extractAttachments(raw.Files)
			blocks = extractBlocks(raw.Blocks)
			legacy = extractLegacyAttachments(raw.Attachments)
			replyUsers = raw.ReplyUsers
			botID = raw.BotID
		}
	}

	item := messages.MessageItem{
		TS:                m.TS,
		UserID:            effUserID,
		UserName:          userName,
		Text:              m.Text,
		Timestamp:         formatTimestamp(m.TS, tsFormat),
		ThreadTS:          m.ThreadTS,
		ReplyCount:        m.ReplyCount,
		ReplyUsers:        replyUsers,
		Subtype:           m.Subtype,
		Reactions:         reactions,
		Attachments:       attachments,
		Blocks:            blocks,
		LegacyAttachments: legacy,
		BotID:             botID,
		HuddleRoom:        resolveHuddleUsers(roomFromRawJSON(m.RawJSON), userNames, db, userRequesterFor(router, m.WorkspaceID)),
	}
	resolveMessageMentions(item, userNames, db, messageUserResolver(router, m.WorkspaceID), messageChannelResolver(router, m.WorkspaceID))
	return item
}

// marshalWithRoom is json.Marshal(m) for the cache's raw_json, plus the
// `room` object slack-go dropped from a huddle_thread message, as captured
// from the response by the client's tap. The decoded room is returned for
// the MessageItem. Without a captured room the raw JSON is just m's, and
// UpsertMessage keeps any room already stored.
func marshalWithRoom(client *slackclient.Client, channelID string, m slack.Message) ([]byte, *core.HuddleRoom) {
	raw, _ := json.Marshal(m)
	if m.SubType != core.SubtypeHuddleThread {
		return raw, nil
	}
	room := client.HuddleRoom(channelID, m.Timestamp)
	if room == nil {
		return raw, nil
	}
	return slackclient.MergeRoom(raw, room), core.ParseHuddleRoom(room)
}

// isBareBotID reports whether a cached row's UserID is a bot_id without
// the sender's username (rows cached before core.BotAuthorID). User IDs
// start with U or W, bot IDs with B.
func isBareBotID(id string) bool {
	return strings.HasPrefix(id, "B") && !strings.Contains(id, "/")
}

// roomFromRawJSON reads the `room` object back out of a cached raw_json.
func roomFromRawJSON(raw string) *core.HuddleRoom {
	if !strings.Contains(raw, `"room"`) {
		return nil
	}
	var r struct {
		Room json.RawMessage `json:"room"`
	}
	if json.Unmarshal([]byte(raw), &r) != nil {
		return nil
	}
	return core.ParseHuddleRoom(r.Room)
}

// loadCachedThreadReplies reads cached parent + replies for a thread
// from SQLite and reconstructs []messages.MessageItem with the same
// fidelity as fetchThreadReplies. Displays local data immediately and may queue
// background user and channel name resolution when source-workspace resolvers
// are available.
//
// The returned slice includes the parent message at index 0 followed
// by replies in chronological order, matching db.GetThreadReplies'
// ordering. Callers that pass the slice into
// ui.ThreadRepliesLoadedMsg.Replies must strip the parent
// (slice[1:]) since the reducer expects replies-only.
//
// Returns nil when no rows are cached or on DB error.
func loadCachedThreadReplies(
	db *cache.DB,
	selfUserID string,
	channelID, threadTS string,
	userNames *userNameStore,
	tsFormat string,
	router *workspaceRouter,
) []messages.MessageItem {
	if db == nil {
		debuglog.Cache("loadCachedThreadReplies: channel=%s thread_ts=%s db=nil", channelID, threadTS)
		return nil
	}
	debuglog.Cache("loadCachedThreadReplies: channel=%s thread_ts=%s entry", channelID, threadTS)
	rows, err := db.GetThreadReplies(channelID, threadTS)
	if err != nil {
		debuglog.Cache("loadCachedThreadReplies: GetThreadReplies %s/%s: %v", channelID, threadTS, err)
		return nil
	}
	if len(rows) == 0 {
		debuglog.Cache("loadCachedThreadReplies: channel=%s thread_ts=%s result count=0", channelID, threadTS)
		return nil
	}

	out := make([]messages.MessageItem, 0, len(rows))
	for _, m := range rows {
		out = append(out, enrichCachedRow(db, selfUserID, channelID, m, userNames, tsFormat, "loadCachedThreadReplies", router, nil))
	}
	debuglog.Cache("loadCachedThreadReplies: channel=%s thread_ts=%s result %s",
		channelID, threadTS, summarizeMessages(out))
	return out
}

// fetchChannelMessages returns the channel's recent messages from the
// network, with cache write-through. The return-value contract:
//
//	nil   - the network call FAILED (transient error, auth issue, etc.),
//	        or Slack returned an empty window while the cache already
//	        holds this channel's messages (see below)
//	[]    - the channel is genuinely empty
//	[...] - normal case
//
// The MessagesLoadedMsg handler distinguishes nil from empty so a
// failed background refresh doesn't wipe a successfully-rendered
// cache view. Do NOT change nil to mean "empty channel".
//
// An empty window is not proof the channel is empty: a workspace whose
// plan no longer serves old history (Slack's free plan keeps 90 days)
// answers with no messages, no error and no warning, and the cached
// messages are the only copy left. Keep them rather than blanking a
// conversation Slack itself has hidden; a channel with nothing cached
// still renders as empty. The tradeoff: a channel whose every message
// really was deleted on Slack also keeps its cached rows this way. That
// is rare enough to accept, and it is the same blind spot that makes the
// retention case impossible to tell apart.
func fetchChannelMessages(client *slackclient.Client, channelID string, db *cache.DB, userNames *userNameStore, tsFormat string, avatarCache *avatar.Cache, router *workspaceRouter) []messages.MessageItem {
	ctx := context.Background()
	debuglog.Cache("fetchChannelMessages: channel=%s entry", channelID)
	start := time.Now()
	history, err := client.GetHistory(ctx, channelID, 50, "")
	if err != nil {
		debuglog.Cache("fetchChannelMessages: GetHistory %s: %v dur_ms=%d (returning nil → keep cache)",
			channelID, err, time.Since(start).Milliseconds())
		return nil
	}
	if len(history) == 0 {
		// Slack serves no history for a channel whose messages are past
		// its retention window, and reports it as an empty success. If
		// the cache still has the channel's messages, they are all that
		// is left; keep them.
		if rows, gerr := db.GetMessages(channelID, 1, ""); gerr == nil && len(rows) > 0 {
			debuglog.Cache("fetchChannelMessages: channel=%s Slack returned no messages but %s is cached (retention?); keeping cache",
				channelID, rows[0].TS)
			// Count this as a fresh check: otherwise every reopen inside
			// the freshness window refetches a channel Slack serves
			// nothing for.
			if err := db.SetChannelSyncedAt(channelID, time.Now().Unix()); err != nil {
				debuglog.Cache("fetchChannelMessages: SetChannelSyncedAt %s: %v", channelID, err)
			}
			return nil
		}
	}

	msgItems := make([]messages.MessageItem, 0, len(history))
	latestTS := ""
	resolver := messageUserResolver(router, client.TeamID())
	channels := messageChannelResolver(router, client.TeamID())
	for _, m := range history {
		if m.Timestamp > latestTS {
			latestTS = m.Timestamp
		}
		rawBytes, huddleRoom := marshalWithRoom(client, channelID, m)
		debuglog.Cache("fetchChannelMessages: upsert channel=%s ts=%s subtype=%q reply_count=%d files=%d",
			channelID, m.Timestamp, m.SubType, m.ReplyCount, len(m.Files))
		authorID, userName := messageAuthor(m, userNames, db, resolver)
		db.UpsertMessage(cache.Message{
			TS:          m.Timestamp,
			ChannelID:   channelID,
			WorkspaceID: client.TeamID(),
			UserID:      authorID,
			Text:        m.Text,
			ThreadTS:    m.ThreadTimestamp,
			ReplyCount:  m.ReplyCount,
			Subtype:     m.SubType,
			RawJSON:     string(rawBytes),
			CreatedAt:   time.Now().Unix(),
		})

		// Convert reactions
		var reactions []messages.ReactionItem
		for _, r := range m.Reactions {
			hasReacted := false
			for _, uid := range r.Users {
				if uid == client.UserID() {
					hasReacted = true
					break
				}
			}
			reactions = append(reactions, messages.ReactionItem{
				Emoji:      r.Name,
				Count:      r.Count,
				HasReacted: hasReacted,
				UserIDs:    r.Users,
			})
			_ = db.UpsertReaction(m.Timestamp, channelID, r.Name, r.Users, r.Count)
		}

		item := messages.MessageItem{
			TS:                m.Timestamp,
			UserID:            authorID,
			UserName:          userName,
			Text:              m.Text,
			Timestamp:         formatTimestamp(m.Timestamp, tsFormat),
			ThreadTS:          m.ThreadTimestamp,
			ReplyCount:        m.ReplyCount,
			ReplyUsers:        m.ReplyUsers,
			Subtype:           m.SubType,
			Reactions:         reactions,
			Attachments:       extractAttachments(m.Files),
			Blocks:            extractBlocks(m.Blocks),
			LegacyAttachments: extractLegacyAttachments(m.Attachments),
			BotID:             m.BotID,
			HuddleRoom:        resolveHuddleUsers(huddleRoom, userNames, db, userRequesterFor(router, client.TeamID())),
		}
		resolveMessageMentions(item, userNames, db, resolver, channels)
		msgItems = append(msgItems, item)
	}

	// Reverse: Slack returns newest first
	for i, j := 0, len(msgItems)-1; i < j; i, j = i+1, j-1 {
		msgItems[i], msgItems[j] = msgItems[j], msgItems[i]
	}

	debuglog.Cache("fetchChannelMessages: channel=%s result %s dur_ms=%d (authoritative replace)",
		channelID, summarizeMessages(msgItems), time.Since(start).Milliseconds())
	if err := db.SetChannelSyncedAt(channelID, time.Now().Unix()); err != nil {
		debuglog.Cache("fetchChannelMessages: SetChannelSyncedAt %s: %v", channelID, err)
	}
	noteFetchedLatest(db, channelID, latestTS)
	return msgItems
}

// fetchThreadReplies returns network thread replies (parent stripped),
// with cache write-through. Same nil-vs-empty contract as
// fetchChannelMessages: nil signals failure, [] signals "no replies",
// so the ThreadRepliesLoadedMsg consumer can decide whether to clobber
// an already-rendered cached view.
func fetchThreadReplies(client *slackclient.Client, channelID, threadTS string, db *cache.DB, userNames *userNameStore, tsFormat string, avatarCache *avatar.Cache, router *workspaceRouter) []messages.MessageItem {
	ctx := context.Background()
	debuglog.Cache("fetchThreadReplies: channel=%s thread_ts=%s entry", channelID, threadTS)
	start := time.Now()
	history, err := client.GetReplies(ctx, channelID, threadTS)
	if err != nil {
		debuglog.Cache("fetchThreadReplies: GetReplies %s/%s: %v dur_ms=%d (returning nil → keep cache)",
			channelID, threadTS, err, time.Since(start).Milliseconds())
		return nil
	}

	// GetReplies pages to the end, so history is the whole thread: any
	// cached reply missing from it is one Slack no longer has (or never
	// had, like a Slackbot ephemeral). Cutoff is the request's start, so
	// a reply the WebSocket cached mid-request is not mistaken for one.
	returned := make([]string, 0, len(history))
	for _, m := range history {
		returned = append(returned, m.Timestamp)
	}
	if n, err := db.PruneThreadReplies(channelID, threadTS, returned, start.Unix()); err != nil {
		debuglog.Cache("fetchThreadReplies: PruneThreadReplies %s/%s: %v", channelID, threadTS, err)
	} else if n > 0 {
		debuglog.Cache("fetchThreadReplies: channel=%s thread_ts=%s pruned=%d cached replies Slack did not return",
			channelID, threadTS, n)
	}

	msgItems := make([]messages.MessageItem, 0, len(history))
	latestTS := ""
	resolver := messageUserResolver(router, client.TeamID())
	channels := messageChannelResolver(router, client.TeamID())
	for _, m := range history {
		if m.Timestamp > latestTS {
			latestTS = m.Timestamp
		}
		rawBytes, huddleRoom := marshalWithRoom(client, channelID, m)
		debuglog.Cache("fetchThreadReplies: upsert channel=%s ts=%s subtype=%q reply_count=%d files=%d",
			channelID, m.Timestamp, m.SubType, m.ReplyCount, len(m.Files))
		authorID, userName := messageAuthor(m, userNames, db, resolver)
		db.UpsertMessage(cache.Message{
			TS:          m.Timestamp,
			ChannelID:   channelID,
			WorkspaceID: client.TeamID(),
			UserID:      authorID,
			Text:        m.Text,
			ThreadTS:    m.ThreadTimestamp,
			ReplyCount:  m.ReplyCount,
			Subtype:     m.SubType,
			RawJSON:     string(rawBytes),
			CreatedAt:   time.Now().Unix(),
		})

		// Convert reactions
		var reactions []messages.ReactionItem
		for _, r := range m.Reactions {
			hasReacted := false
			for _, uid := range r.Users {
				if uid == client.UserID() {
					hasReacted = true
					break
				}
			}
			reactions = append(reactions, messages.ReactionItem{
				Emoji:      r.Name,
				Count:      r.Count,
				HasReacted: hasReacted,
				UserIDs:    r.Users,
			})
			_ = db.UpsertReaction(m.Timestamp, channelID, r.Name, r.Users, r.Count)
		}

		item := messages.MessageItem{
			TS:                m.Timestamp,
			UserID:            authorID,
			UserName:          userName,
			Text:              m.Text,
			Timestamp:         formatTimestamp(m.Timestamp, tsFormat),
			ThreadTS:          m.ThreadTimestamp,
			ReplyCount:        m.ReplyCount,
			ReplyUsers:        m.ReplyUsers,
			Subtype:           m.SubType,
			Reactions:         reactions,
			Attachments:       extractAttachments(m.Files),
			Blocks:            extractBlocks(m.Blocks),
			LegacyAttachments: extractLegacyAttachments(m.Attachments),
			BotID:             m.BotID,
			HuddleRoom:        resolveHuddleUsers(huddleRoom, userNames, db, userRequesterFor(router, client.TeamID())),
		}
		resolveMessageMentions(item, userNames, db, resolver, channels)
		msgItems = append(msgItems, item)
	}

	// First message from GetConversationReplies is the parent -- skip it for the replies list.
	// Return non-nil empty on success-no-replies so the consumer can distinguish from the
	// error path (which returns nil above).
	var out []messages.MessageItem
	if len(msgItems) > 1 {
		out = msgItems[1:]
	} else {
		out = []messages.MessageItem{}
	}
	debuglog.Cache("fetchThreadReplies: channel=%s thread_ts=%s result %s dur_ms=%d (authoritative replace)",
		channelID, threadTS, summarizeMessages(out), time.Since(start).Milliseconds())
	noteFetchedLatest(db, channelID, latestTS)
	return out
}

func formatTimestamp(ts, format string) string {
	// Slack ts is like "1700000001.000000" -- split on "." and parse the seconds
	parts := strings.SplitN(ts, ".", 2)
	if len(parts) == 0 {
		return ts
	}
	sec, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return ts
	}
	t := time.Unix(sec, 0)
	return t.Format(format)
}
