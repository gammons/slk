// Package membership manages per-channel member sets: SQLite-backed
// persistence, eager fetch on channel switch, live event deltas, and
// external (Slack Connect) user resolution.
package membership

import (
	"context"
	"sync"
	"time"

	"github.com/gammons/slk/internal/cache"
	"github.com/gammons/slk/internal/debuglog"
	"github.com/gammons/slk/internal/memcache"
)

// TTL bounds how stale cached membership can be before EnsureFresh
// triggers a background re-fetch. Spec: 24h.
const TTL = 24 * time.Hour

// FailureBackoff bounds how soon a FAILED fetch may be retried. A
// failed fetch never bumps last_full_fetch_at, so without this every
// EnsureFresh re-issues conversations.members — and OnConnect's
// ForceStale+EnsureFresh pair fires on every websocket reconnect.
// Measured live: the on-screen channel was one the workspace's token
// could not see (channel_not_found), the socket flapped, and a
// 25-second session started 42 conversations.members requests. 5
// minutes throttles that loop without wedging a transiently failing
// channel for the full TTL.
const FailureBackoff = 5 * time.Minute

const maxCachedChannels = 20

// ConversationMemberAPI is the slack-client subset Manager needs.
// Decoupled from *slackclient.Client for testability.
type ConversationMemberAPI interface {
	GetUsersInConversation(ctx context.Context, channelID string) ([]string, error)
}

// UserResolver is the userResolver subset Manager invokes to trigger
// external-user resolution for unknown IDs. nil-safe in early tasks;
// wired in Task 12.
type UserResolver interface {
	Request(userID string)
}

// PushFunc is invoked by Manager whenever a channel's membership has
// new data to surface to the UI. Wired in main.go to program.Send
// with a ui.ChannelMembershipMsg.
type PushFunc func(channelID string, memberIDs []string)

type channelMembership struct {
	members   map[string]struct{} // nil until the first full fetch
	fetchedAt int64
}

// Manager owns per-channel member state for one workspace.
type Manager struct {
	workspaceID string
	api         ConversationMemberAPI
	db          *cache.DB
	push        PushFunc
	resolver    UserResolver

	// Serialize SQLite operations with cache updates and snapshot copies.
	mu               sync.Mutex
	members          *memcache.Cache[string, channelMembership]
	fetching         map[string]map[string]bool // in-flight channels and latest deltas by user (true = join)
	lastFailed       map[string]time.Time
	lastFailureSweep time.Time

	// now is the clock for TTL and FailureBackoff; time.Now outside tests.
	now func() time.Time
}

// New constructs a Manager bound to one workspace.
func New(workspaceID string, api ConversationMemberAPI, db *cache.DB, push PushFunc, resolver UserResolver) *Manager {
	return &Manager{
		workspaceID: workspaceID,
		api:         api,
		db:          db,
		push:        push,
		resolver:    resolver,
		members:     memcache.New[string, channelMembership](maxCachedChannels),
		fetching:    make(map[string]map[string]bool),
		now:         time.Now,
	}
}

// EnsureFresh loads (if needed) cached membership for a channel,
// pushes it to the UI if known, and triggers a background full-fetch
// if the cache is missing or older than TTL. The background fetch is
// asynchronous, but the initial cache load and PushFunc invocation
// run synchronously on the caller's goroutine.
//
// IMPORTANT: EnsureFresh calls PushFunc synchronously via pushSnapshot.
// If PushFunc invokes bubbletea's Program.Send (which uses an unbuffered
// channel in bubbletea v2), DO NOT call EnsureFresh from inside a
// bubbletea Update handler — Send would deadlock waiting for the
// Update goroutine to receive. Call EnsureFresh from a separate
// goroutine in that case. Calling from a WebSocket-reader goroutine
// or any background goroutine is safe.
func (m *Manager) EnsureFresh(ctx context.Context, channelID string) {
	m.mu.Lock()
	entry, resident := m.members.Get(channelID)
	if entry.members == nil {
		ids, fetchedAt, known := m.readMembersLocked(channelID)
		if known {
			entry = channelMembership{members: memberSet(ids), fetchedAt: fetchedAt}
		}
		if !resident || known {
			m.members.Set(channelID, entry, 1)
		}
	}
	snapshot := m.snapshot(entry.members)
	fresh := m.isFresh(entry.fetchedAt)
	m.mu.Unlock()
	m.pushSnapshot(channelID, snapshot)
	if !fresh {
		go m.backgroundFetch(ctx, channelID)
	}
}

// readMembersLocked loads a known full list without admitting it to the
// memory cache. Without a meta row, cached rows are join deltas only.
func (m *Manager) readMembersLocked(channelID string) ([]string, int64, bool) {
	fetchedAt, known, err := m.db.GetChannelMembershipMeta(m.workspaceID, channelID)
	if err != nil || !known {
		return nil, 0, false
	}
	ids, err := m.db.ListChannelMembers(m.workspaceID, channelID)
	if err != nil {
		return nil, 0, false
	}
	return ids, fetchedAt, true
}

func memberSet(ids []string) map[string]struct{} {
	set := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		set[id] = struct{}{}
	}
	return set
}

func memberIDs(set map[string]struct{}) []string {
	ids := make([]string, 0, len(set))
	for id := range set {
		ids = append(ids, id)
	}
	return ids
}

// snapshot copies a known set while it is still protected by mu.
// The slice can be sent even if the set is evicted before the push.
func (m *Manager) snapshot(set map[string]struct{}) []string {
	if m.push == nil || set == nil {
		return nil
	}
	return memberIDs(set)
}

func (m *Manager) pushSnapshot(channelID string, ids []string) {
	if m.push != nil && ids != nil {
		m.push(channelID, ids)
	}
}

func (m *Manager) isFresh(fetchedAt int64) bool {
	return fetchedAt != 0 && m.now().Sub(time.Unix(fetchedAt, 0)) < TTL
}

// Keep retry suppression independent of member-set eviction. Sweep
// opportunistically so failures do not accumulate for the whole session.
func (m *Manager) pruneFailuresLocked(now time.Time) {
	if now.Sub(m.lastFailureSweep) < FailureBackoff {
		return
	}
	for channelID, failedAt := range m.lastFailed {
		if now.Sub(failedAt) >= FailureBackoff {
			delete(m.lastFailed, channelID)
		}
	}
	if len(m.lastFailed) == 0 {
		m.lastFailed = nil
	}
	m.lastFailureSweep = now
}

func (m *Manager) recordFailureLocked(channelID string) {
	now := m.now()
	m.pruneFailuresLocked(now)
	if m.lastFailed == nil {
		m.lastFailed = make(map[string]time.Time)
	}
	m.lastFailed[channelID] = now
}

// backgroundFetch performs a single GetUsersInConversation call,
// persists the result via cache.ReplaceChannelMembers (which bumps
// last_full_fetch_at), updates in-memory state, and pushes to UI.
// Deduped by per-channel in-flight sentinel.
func (m *Manager) backgroundFetch(ctx context.Context, channelID string) {
	m.mu.Lock()
	if _, busy := m.fetching[channelID]; busy {
		m.mu.Unlock()
		return
	}
	now := m.now()
	m.pruneFailuresLocked(now)
	// A recent failure still suppresses retries after ForceStale.
	if last, ok := m.lastFailed[channelID]; ok && now.Sub(last) < FailureBackoff {
		m.mu.Unlock()
		return
	}
	// Another fetch may have completed since EnsureFresh decided to
	// refresh. SQLite remains authoritative even after memory eviction.
	if fetchedAt, ok, err := m.db.GetChannelMembershipMeta(m.workspaceID, channelID); err == nil && ok && m.isFresh(fetchedAt) {
		m.mu.Unlock()
		return
	}
	m.fetching[channelID] = nil
	m.mu.Unlock()

	ids, err := m.api.GetUsersInConversation(ctx, channelID)
	if err != nil {
		m.mu.Lock()
		delete(m.fetching, channelID)
		m.recordFailureLocked(channelID)
		m.mu.Unlock()
		return
	}
	// Deliberately no resolution pass over ids.
	//
	// This used to call m.resolver.Request for every member, which is
	// one users.info request per member on any id the cache has not
	// seen. Measured on a cold cache: a 35-second boot started 40,523
	// of them, one per distinct row in channel_members. The resolver
	// short-circuits on a cache hit, so the users.list sweep used to
	// hide it by filling the cache first; deleting that sweep exposed
	// it.
	//
	// It is also a question the official client never asks — zero
	// /api/users.info and zero /api/conversations.members across all 8
	// captures. It fetches one channel's first page of members through
	// edgeapi's users/list (count 30, present first), which returns
	// full user records with no resolution step at all. Moving to that
	// is the next step; removing the fan-out does not have to wait for
	// it.
	//
	// The ids themselves are still fetched and cached below: that is
	// one bounded call per channel, and it is what the mention
	// picker's in-channel ordering reads. Names for members slk has
	// not met come from the cache, the boot response, and on-demand
	// resolution when a row is actually rendered.
	m.mu.Lock()
	changes := m.fetching[channelID]
	delete(m.fetching, channelID)
	var set map[string]struct{}
	var snapshot []string
	if len(changes) > 0 {
		// The API response can predate live events received in flight.
		// Apply those events before replacing the SQLite rows.
		set = memberSet(ids)
		for userID, joined := range changes {
			if joined {
				set[userID] = struct{}{}
			} else {
				delete(set, userID)
			}
		}
		ids = memberIDs(set)
		snapshot = ids
	}
	fetchedAt := m.now().Unix()
	if err := m.db.ReplaceChannelMembers(m.workspaceID, channelID, ids, fetchedAt); err != nil {
		// A write failure uses the same backoff as an API failure (#191).
		m.recordFailureLocked(channelID)
		m.mu.Unlock()
		debuglog.Cache("ReplaceChannelMembers: channel=%s ERR=%v", channelID, err)
		return
	}
	// If newer visits evicted this channel, send the result without
	// displacing one of those newer entries.
	if _, resident := m.members.Get(channelID); resident {
		if set == nil {
			set = memberSet(ids)
		}
		m.members.Set(channelID, channelMembership{members: set, fetchedAt: fetchedAt}, 1)
	}
	delete(m.lastFailed, channelID)
	if m.push != nil && snapshot == nil {
		snapshot = append(make([]string, 0, len(ids)), ids...)
	}
	m.mu.Unlock()
	m.pushSnapshot(channelID, snapshot)
}

// ApplyJoin records a single membership addition (from a
// member_joined_channel event). Single-row upsert; does NOT bump
// last_full_fetch_at — that timestamp tracks full-fetch freshness only.
// If a UserResolver is configured, ApplyJoin invokes it for the user
// (resolver dedupes via its inflight map; redundant calls are cheap).
func (m *Manager) ApplyJoin(channelID, userID string) {
	m.applyDelta(channelID, userID, true)
}

// ApplyLeave records a single membership removal.
func (m *Manager) ApplyLeave(channelID, userID string) {
	m.applyDelta(channelID, userID, false)
}

func (m *Manager) applyDelta(channelID, userID string, joined bool) {
	m.mu.Lock()
	var err error
	if joined {
		err = m.db.UpsertChannelMember(m.workspaceID, channelID, userID, m.now().Unix())
	} else {
		err = m.db.DeleteChannelMember(m.workspaceID, channelID, userID)
	}
	if err != nil {
		m.mu.Unlock()
		return
	}

	if changes, fetching := m.fetching[channelID]; fetching {
		if changes == nil {
			changes = make(map[string]bool)
			m.fetching[channelID] = changes
		}
		changes[userID] = joined
	}
	var snapshot []string
	if entry, resident := m.members.Get(channelID); resident && entry.members != nil {
		if joined {
			entry.members[userID] = struct{}{}
		} else {
			delete(entry.members, userID)
		}
		snapshot = m.snapshot(entry.members)
	} else if joined && m.push != nil {
		// A join on a previously fetched channel still publishes the
		// full list, but a live event is not a visit to a cold room.
		snapshot, _, _ = m.readMembersLocked(channelID)
	}
	m.mu.Unlock()

	if joined && m.resolver != nil {
		m.resolver.Request(userID)
	}
	m.pushSnapshot(channelID, snapshot)
}

// ForceStale invalidates the freshness timestamp for a channel so the
// next EnsureFresh will trigger a re-fetch. Called from the websocket
// reconnect hook for the currently active channel. Preserves both the
// in-memory and persisted member list — only the meta timestamp is
// zeroed.
func (m *Manager) ForceStale(channelID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.db.ZeroChannelMembershipMeta(m.workspaceID, channelID); err != nil {
		return
	}
	if entry, resident := m.members.Get(channelID); resident {
		entry.fetchedAt = 0
		m.members.Set(channelID, entry, 1)
	}
}
