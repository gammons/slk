package main

import (
	"cmp"
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/gammons/slk/internal/avatar"
	"github.com/gammons/slk/internal/cache"
	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/debuglog"
	slackclient "github.com/gammons/slk/internal/slack"
	"github.com/gammons/slk/internal/slack/edge"
	"github.com/gammons/slk/internal/ui"
	"github.com/slack-go/slack"
	"golang.org/x/sync/singleflight"
)

// userResolverConcurrency caps how many users.info round trips the
// resolver has open at once.
//
// The number is a rate bound, not a throughput target. Before it,
// Request spawned one goroutine per unresolved user with nothing
// between it and the transport, and a cold cache turned that into a
// 40,000-request burst -- one per distinct channel member -- all
// entering RoundTrip within moments of each other. The membership
// fan-out that produced that particular burst is gone, but Request is
// still reachable from the render path, the unresolved-DM sweep and
// inbound messages, so the bound stays. Eight is well under what a
// browser opens to one host and far more than a person generates.
const userResolverConcurrency = 8

// userResolverBatchWindow is how long Request waits for more misses
// to coalesce before flushing them as one edge users/info call. The
// render path resolves a channel's unknown authors in a single
// burst, so a short window turns a channel open from N requests into
// one; 200 ms is below what a person perceives as resolution lag.
const userResolverBatchWindow = 200 * time.Millisecond

// userBatcher is the edge.UsersInfo subset the resolver batches
// misses through. *edge.Client satisfies it structurally; nil means
// no batching and every miss takes the per-user users.info path.
type userBatcher interface {
	UsersInfo(ctx context.Context, updatedIDs map[string]int64) ([]edge.User, error)
}

// userResolver resolves unknown message authors and mentioned users in the background.
// Misses coalesce into batched edge users/info calls (see flush); ids
// edge cannot resolve, a failed batch, and degraded workspaces fall
// back to the per-user Web API users.info path (see resolveOne).
// Deduplicates concurrent requests for the same userID; failures are
// silent (the row stays rendered as its user ID). Bound to a single
// workspace because notifications and external classification are scoped to it;
// cached profiles can be shared across workspaces by user ID.
type userResolver struct {
	teamID   string
	client   *slackclient.Client
	db       *cache.DB
	avatars  *avatar.Cache
	send     func(tea.Msg)
	inflight sync.Map // userID -> struct{}
	// bots shares one bots.info call between the senders of one webhook,
	// which RequestBot keys apart (core.BotAuthorID) but which have one
	// bot_id. botInfo holds the answers: botID -> *slack.Bot.
	bots    singleflight.Group
	botInfo sync.Map
	// botIcon returns the icon a bot author's messages carried
	// ((*slackclient.Client).BotIcon), or "" when none was seen.
	botIcon func(authorID string) string
	// Successful lookups queue peer IDs for the serialized event owner.
	// Coalesce repeat resolutions without blocking background or synchronous
	// callers; neither may mutate conversation slices here.
	resolvedPeers sync.Map // userID -> struct{}
	resolvedWake  chan struct{}
	// sem bounds concurrent round trips on the per-user users.info
	// path (resolveOne). Buffered, so acquiring it happens inside the
	// request goroutine and Request itself never blocks -- it is
	// called from the render path and from WS event handlers, neither
	// of which may wait on the network. The batch path needs no
	// semaphore: it is bounded by the window itself, at one edge
	// users/info call per userResolverBatchWindow (plus that call's
	// internal 80-id splitting, sequential within the call).
	sem chan struct{}

	batcher  userBatcher
	degraded func() bool // nil: never degraded

	pendingMu  sync.Mutex
	pending    map[string]struct{}
	flushTimer *time.Timer

	// names is the workspace's name store (wctx.UserNames). Every name
	// the resolver fetches is Set here as well as in SQLite: the store
	// is what the UI is handed on a workspace switch, and its notifier
	// is how a name reaches an already-showing UI. Nil (tests) skips it.
	names *userNameStore

	// avatarTried is RequestAvatar's once-per-session set: userID ->
	// struct{}. Entries are never removed.
	avatarTried sync.Map

	// identityTTL is how long a cached identity is trusted before the
	// next sighting refetches it; <= 0 never refreshes. now is the
	// clock for that check (nil: time.Now).
	identityTTL time.Duration
	now         func() time.Time

	// freshUntil memoizes, per user CheckFresh found fresh, when that
	// row's TTL runs out, so every author and mention shown can be
	// checked without a users-row read each. The row's stamp only moves
	// forward, so the memo never outlives it.
	freshUntil sync.Map // userID -> time.Time
}

func (r *userResolver) clock() time.Time {
	if r.now != nil {
		return r.now()
	}
	return time.Now()
}

// identityFresh reports whether u needs no refetch. A row without a
// stamp predates TTL tracking: it counts as fresh and is stamped now,
// so it expires one TTL after upgrade instead of every legacy row
// refetching on first launch.
func (r *userResolver) identityFresh(u cache.User) bool {
	if r.identityTTL <= 0 {
		return true
	}
	now := r.clock()
	if u.UpdatedAt == 0 {
		_ = r.db.StampUserUpdatedAt(u.ID, now.Unix())
		return true
	}
	return now.Sub(time.Unix(u.UpdatedAt, 0)) < r.identityTTL
}

// preloadAvatar loads userID's avatar, reloading it when the row being
// replaced held a different URL (a refresh found a new picture).
func (r *userResolver) preloadAvatar(userID, oldURL, newURL string) {
	if oldURL != "" && newURL != "" && oldURL != newURL {
		r.avatars.Refresh(userID, newURL)
		return
	}
	r.avatars.Preload(userID, newURL)
}

func newUserResolver(
	teamID string,
	client *slackclient.Client,
	db *cache.DB,
	avatars *avatar.Cache,
	send func(tea.Msg),
	batcher userBatcher,
	degraded func() bool,
) *userResolver {
	return &userResolver{
		teamID:       teamID,
		client:       client,
		botIcon:      client.BotIcon,
		db:           db,
		avatars:      avatars,
		send:         send,
		sem:          make(chan struct{}, userResolverConcurrency),
		resolvedWake: make(chan struct{}, 1),
		batcher:      batcher,
		degraded:     degraded,
		pending:      map[string]struct{}{},
	}
}

// CheckFresh is Request for a user the caller already shows by name:
// it refetches only a cached users row past the identity TTL, and the
// cached name keeps showing meanwhile. Cheap enough for every author
// and mention rendered (see freshUntil). A user with no row is
// Request's.
func (r *userResolver) CheckFresh(userID string) {
	if r == nil || userID == "" || r.identityTTL <= 0 {
		return
	}
	if until, ok := r.freshUntil.Load(userID); ok && r.clock().Before(until.(time.Time)) {
		return
	}
	u, err := r.db.GetUser(userID)
	if err != nil || (u.DisplayName == "" && u.Name == "") {
		return
	}
	if r.identityFresh(u) {
		// identityFresh stamps a legacy row with now.
		stamp := r.clock()
		if u.UpdatedAt != 0 {
			stamp = time.Unix(u.UpdatedAt, 0)
		}
		r.freshUntil.Store(userID, stamp.Add(r.identityTTL))
		return
	}
	r.Request(userID)
}

// Request enqueues a users.info fetch for userID. Returns immediately.
// On success, emits a ui.UserResolvedMsg via the resolver's send
// callback so the App can patch in-history display names live.
func (r *userResolver) Request(userID string) {
	if r == nil || userID == "" {
		return
	}
	if _, exists := r.inflight.LoadOrStore(userID, struct{}{}); exists {
		return
	}
	// Skip if already named (in cache.User) and still within the identity
	// TTL; unnamed placeholder rows still need a first successful lookup. This is the hot path
	// for membership.Manager which calls Request for every channel
	// member returned by conversations.members; without this, every
	// channel-switch refetches users.info for each member, which is
	// O(channel-size) API calls per switch (a 1000-member shared
	// channel = 1000 calls). Past the TTL (identityFresh) the next
	// sighting refetches, picking up renames and new avatars.
	//
	// Order matters: inflight.LoadOrStore first (claim the slot),
	// THEN the cache check (bail if cached), with inflight.Delete on
	// the bail path. This avoids a race where two concurrent Requests
	// both miss the cache, both then LoadOrStore (one wins, the loser
	// silently returns). Store-first + check-second means at most one
	// goroutine ever passes the cache check.
	if u, err := r.db.GetUser(userID); err == nil && (u.DisplayName != "" || u.Name != "") && r.identityFresh(u) {
		r.inflight.Delete(userID)
		return
	}
	if r.batcher == nil || (r.degraded != nil && r.degraded()) {
		go r.resolveOne(userID)
		return
	}
	r.pendingMu.Lock()
	r.pending[userID] = struct{}{}
	if r.flushTimer == nil {
		r.flushTimer = time.AfterFunc(userResolverBatchWindow, r.flush)
	}
	r.pendingMu.Unlock()
}

// userResolverAttempts is how many times a failed users.info lookup is
// tried. A live message from a user the cache has never seen is shown
// with the raw U… until the lookup lands; one transient failure used to
// leave it that way for the rest of the session.
const userResolverAttempts = 3

// userResolverRetryBase is the first retry delay; it doubles per attempt.
const userResolverRetryBase = 2 * time.Second

// userResolveRetrySleep waits out a retry delay. A test can replace it.
var userResolveRetrySleep = func(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// resolveOne resolves a single user through the Web API users.info
// path: the pre-batch behaviour, now the fallback for ids edge did
// not return, for a failed edge call, and for workspaces whose edge
// is degraded. Callers run it on its own goroutine.
func (r *userResolver) resolveOne(userID string) {
	defer r.inflight.Delete(userID)
	ctx := context.Background()
	for attempt := 1; ; attempt++ {
		err := r.resolveOneContext(ctx, userID)
		if err == nil || attempt >= userResolverAttempts || !retryableUserResolveError(err) {
			return
		}
		// A rate limit says how long to wait; other transport failures
		// get a short backoff.
		if waited, werr := slackclient.WaitOutRateLimit(ctx, err); waited {
			if werr != nil {
				return
			}
			continue
		}
		if !userResolveRetrySleep(ctx, userResolverRetryBase<<(attempt-1)) {
			return
		}
	}
}

// retryableUserResolveError says whether another users.info try can
// help. Slack answering {"ok":false,...} is final (the user is unknown,
// not visible to this token, and so on); a transport failure or a rate
// limit is not.
func retryableUserResolveError(err error) bool {
	var api *slackclient.APIError
	return !errors.As(err, &api)
}

// resolveOneContext is the synchronous, context-bounded variant of resolveOne.
// Reconnect hydration uses it before publishing a DM row so peer names and bot
// classification also survive inactive-workspace switches. It uses the same
// cache writes and notifications as background resolution, without touching
// workspace conversation slices. Cancellation also bounds the semaphore wait.
// This direct path does not own a Request inflight slot; background callers
// release their own claim in resolveOne rather than clearing a racing request.
// The returned error is nil once the profile is applied; callers that do not
// retry can ignore it.
func (r *userResolver) resolveOneContext(ctx context.Context, userID string) error {
	if r.sem != nil {
		select {
		case r.sem <- struct{}{}:
			defer func() { <-r.sem }()
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	u, err := r.client.GetUserProfileContext(ctx, userID)
	if err != nil {
		debuglog.Cache("userResolver: GetUserProfile team=%s user=%s err=%v",
			r.teamID, userID, err)
		return err
	}
	name := u.Profile.DisplayName
	if name == "" {
		name = u.RealName
	}
	if name == "" {
		name = u.Name
	}
	isBot := u.IsBot || u.IsAppUser
	// r.teamID is the workspace's home TeamID; u.TeamID is the
	// user's home TeamID. If they differ (and u.TeamID is set),
	// the user is a Slack Connect / shared-channel guest. Treat
	// an empty u.TeamID as internal — better to under-detect than
	// to falsely flag.
	isExternal := u.TeamID != "" && u.TeamID != r.teamID
	// Persist to the cache DB (its own goroutine-safe SQLite
	// connection), the avatar cache (internal RWMutex) and the name
	// store (r.names; see the Set below). The UserResolvedMsg below
	// is applied on the UI goroutine via Model.PatchUserName.
	// Subsequent resolveUserCached misses fall back to the DB row we
	// just upserted, so we don't re-fetch on every miss in the small
	// window before UserResolvedMsg lands.
	var oldURL string
	if prev, err := r.db.GetUser(userID); err == nil {
		oldURL = prev.AvatarURL
	}
	r.preloadAvatar(userID, oldURL, u.Profile.Image32)
	wasDeleted := knownDeleted(r.db, userID)
	_ = r.db.UpsertUser(cache.User{
		ID:               userID,
		WorkspaceID:      r.teamID,
		HomeTeamID:       u.TeamID,
		Name:             u.Name,
		DisplayName:      name,
		AvatarURL:        u.Profile.Image32,
		Presence:         "away",
		IsBot:            isBot,
		Deleted:          u.Deleted,
		IsExternal:       isExternal,
		StatusEmoji:      u.Profile.StatusEmoji,
		StatusText:       u.Profile.StatusText,
		StatusExpiration: int64(u.Profile.StatusExpiration),
		HuddleState:      u.Profile.HuddleState,
		HuddleExpiration: int64(u.Profile.HuddleStateExpirationTS),
	})
	announceUserDeleted(r.send, userID, wasDeleted, u.Deleted)
	// UpsertUser intentionally preserves existing status for placeholder
	// callers. This is a full profile: persist changes and clears before
	// UserResolvedMsg can trigger a row repair that re-reads the cache.
	applyProfileStatus(r.teamID, userID, u, r.db, r.send)
	// In the store too, so the name survives for this workspace's next
	// switch snapshot even if the UserResolvedMsg below is dropped
	// because the workspace is not the active one.
	r.names.Set(userID, name)
	r.queueResolvedPeer(userID)
	if r.send != nil {
		// Status has already been persisted and sent by applyProfileStatus.
		r.send(ui.UserResolvedMsg{
			TeamID:      r.teamID,
			UserID:      userID,
			DisplayName: name,
			Username:    u.Name,
			IsBot:       isBot,
		})
	}
	if isExternal && r.send != nil {
		r.send(ui.UserExternalMsg{TeamID: r.teamID, UserID: userID, IsExternal: true})
	}
	return nil
}

// wantsAvatarBackfill reports whether userID is a human user users.info
// can describe: U… IDs, and W… on Enterprise Grid. Bot authors are
// keyed by their B… bot ID and get their icon from bots.info instead
// (RequestBot).
func wantsAvatarBackfill(userID string) bool {
	return strings.HasPrefix(userID, "U") || strings.HasPrefix(userID, "W")
}

// RequestAvatar backfills the avatar of a user the workspace has no
// avatar URL for. Called by the render path (lazyAvatar) on a miss, so
// it returns immediately; the work runs on its own goroutine.
//
// The gap it fills: edge users/info, boot and conversations.view carry
// only image_original, which Slack omits for users who never uploaded
// an avatar, so those users arrive with no URL at all. users.info does
// carry their sized image_NN (a Gravatar URL falling back to Slack's
// default avatar), but Request never reaches it once a row exists.
//
// At most once per user per session, whatever the outcome: a user
// users.info cannot help would otherwise cost a call per frame.
func (r *userResolver) RequestAvatar(userID string) {
	if r == nil || !wantsAvatarBackfill(userID) {
		return
	}
	if _, tried := r.avatarTried.LoadOrStore(userID, struct{}{}); tried {
		return
	}
	go r.backfillAvatar(userID)
}

// backfillAvatar is RequestAvatar's synchronous worker: a URL already
// in SQLite is used as is; otherwise one users.info call, then the URL
// is stored (only where avatar_url is still empty)
// so the next launch has it at connect time, and preloaded, so this
// session's AvatarReadyMsg redraws the row.
func (r *userResolver) backfillAvatar(userID string) {
	// Users the edge batch resolved this session have their URL in
	// SQLite but not in wctx.AvatarURLs, so their first render lands
	// here. Their avatar needs no users.info call: edge batching exists
	// to avoid exactly one call per newly seen author.
	stored, err := r.db.GetUser(userID)
	if err != nil {
		// No row: the user is unresolved, and resolving them (edge
		// batch or users.info) is Request's job. Calling users.info
		// here would cost a call per newly seen author, and with no
		// row FillUserAvatarURL could not save the URL. Release the
		// token: the resolver's UserResolvedMsg re-renders the row, and
		// that render's RequestAvatar finds it.
		r.avatarTried.Delete(userID)
		return
	}
	if stored.AvatarURL != "" {
		r.avatars.Preload(userID, stored.AvatarURL)
		return
	}
	if r.sem != nil {
		r.sem <- struct{}{}
		defer func() { <-r.sem }()
	}
	u, err := r.client.GetUserProfile(userID)
	if err != nil {
		debuglog.Cache("userResolver: avatar backfill team=%s user=%s err=%v", r.teamID, userID, err)
		return
	}
	// This profile bypasses the full-profile writers, so the flag is
	// recorded here even when it has no image to backfill.
	recordUserDeleted(r.db, r.send, userID, u.Deleted)
	var url string
	for _, candidate := range []string{u.Profile.Image72, u.Profile.Image48, u.Profile.Image32} {
		if candidate != "" {
			url = candidate
			break
		}
	}
	if url == "" {
		debuglog.Cache("userResolver: avatar backfill team=%s user=%s: users.info has no image", r.teamID, userID)
		return
	}
	if err := r.db.FillUserAvatarURL(userID, url); err != nil {
		debuglog.Cache("userResolver: avatar backfill team=%s user=%s store: %v", r.teamID, userID, err)
	}
	r.avatars.Preload(userID, url)
}

// flush resolves everything queued since the window opened, as one
// edge users/info batch. Anything the batch does not return falls
// back to the per-user path: absence from the batch means "could not
// resolve", and an errored batch resolves nothing at all.
func (r *userResolver) flush() {
	r.pendingMu.Lock()
	ids := make([]string, 0, len(r.pending))
	for id := range r.pending {
		ids = append(ids, id)
	}
	clear(r.pending)
	r.flushTimer = nil
	r.pendingMu.Unlock()
	if len(ids) == 0 {
		return
	}
	// Re-check at flush time: boot may have marked the workspace
	// degraded while the window was open.
	if r.degraded != nil && r.degraded() {
		for _, id := range ids {
			go r.resolveOne(id)
		}
		return
	}
	updated := make(map[string]int64, len(ids))
	for _, id := range ids {
		// 0 is the conditional protocol's "never seen, send the full
		// record" — queued users are missing or unnamed placeholders.
		updated[id] = 0
	}
	users, err := r.batcher.UsersInfo(context.Background(), updated)
	if err != nil {
		debuglog.Cache("userResolver: edge users/info for %d users team=%s: %v (falling back to per-user users.info)", len(ids), r.teamID, err)
		for _, id := range ids {
			go r.resolveOne(id)
		}
		return
	}
	returned := make(map[string]struct{}, len(users))
	for _, u := range users {
		name := u.Profile.DisplayName
		if name == "" {
			name = u.Profile.RealName
		}
		if name == "" {
			name = u.Name
		}
		if name == "" {
			// Unobserved, but an empty record would otherwise cache
			// an empty name and blank a rendered one.
			continue
		}
		returned[u.ID] = struct{}{}
		r.applyEdgeUser(u)
	}
	for _, id := range ids {
		if _, ok := returned[id]; !ok {
			go r.resolveOne(id)
		}
	}
}

// ResolveNow resolves ids immediately through one edge users/info
// batch and returns the records edge resolved. Unlike Request it
// blocks the caller, so it is for background goroutines that need the
// results — the unresolved-DM sweep maps them to channel ids and
// cannot use the fire-and-forget queue. Ids edge does not resolve are
// simply absent from the result; the caller falls back per-user.
// Nil means "resolve everything per-user": no edge client, a degraded
// workspace, a failed call, or nothing worth sending.
//
// Note applyEdgeUser's deferred inflight.Delete is NOT always a
// no-op here: a Request(id) racing a ResolveNow for the same id can
// claim the inflight slot after ResolveNow's batch returned but
// before its applyEdgeUser runs, and the deferred Delete then drops
// that claim. The duplicate work this enables is bounded: the Delete
// runs after the cache upsert, so any Request arriving later bails
// on the cache check; the realistic duplicate is a Request that
// already queued a pending entry before the upsert landed, which
// flush then re-fetches once. The upserts are idempotent, so no
// guard is taken.
func (r *userResolver) ResolveNow(ids []string) []edge.User {
	return r.ResolveNowContext(context.Background(), ids)
}

// ResolveNowContext is ResolveNow with a caller-owned deadline/cancellation.
// Reconnect hydration batches unknown peers without exceeding its shared HTTP
// budget. Returned records have already reached the normal cache/name/notice
// path; absent or empty-name records still require the per-user fallback.
func (r *userResolver) ResolveNowContext(ctx context.Context, ids []string) []edge.User {
	if r == nil || r.batcher == nil || len(ids) == 0 {
		return nil
	}
	if r.degraded != nil && r.degraded() {
		return nil
	}
	updated := make(map[string]int64, len(ids))
	for _, id := range ids {
		if id != "" {
			updated[id] = 0
		}
	}
	if len(updated) == 0 {
		return nil
	}
	users, err := r.batcher.UsersInfo(ctx, updated)
	if err != nil {
		debuglog.Cache("userResolver: ResolveNow edge users/info for %d users team=%s: %v (caller falls back per-user)", len(updated), r.teamID, err)
		return nil
	}
	for _, u := range users {
		r.applyEdgeUser(u)
	}
	return users
}

// edgeUserName is the name slk shows for an edge user: display name,
// else real name, else handle.
func edgeUserName(u edge.User) string {
	if u.Profile.DisplayName != "" {
		return u.Profile.DisplayName
	}
	if u.Profile.RealName != "" {
		return u.Profile.RealName
	}
	return u.Name
}

// applyEdgeUser records one user the edge batch returned: cache row
// (created — these are misses), avatar preload, and the same resolved,
// status and external messages the per-user path emits.
func (r *userResolver) applyEdgeUser(u edge.User) {
	r.recordEdgeUser(u, true)
}

// recordEdgeUser is applyEdgeUser with the avatar preload optional,
// for a caller that records users nobody is about to draw (the
// new-message picker's search results). A user the avatar cache
// already holds is not skipped: this call stores the new URL, so no
// later lookup would see that the picture changed.
func (r *userResolver) recordEdgeUser(u edge.User, preloadAvatar bool) {
	// Results from this workspace's own edge session come from the
	// workspace's directory: another team is a Slack Connect guest.
	r.recordEdgeUserAs(u, preloadAvatar, u.TeamID != "" && u.TeamID != r.teamID)
}

// recordEdgeUserAs is recordEdgeUser with the external classification
// supplied by the caller. The grid people search runs on the org
// session and returns colleagues whose home is another member
// workspace: they are internal, and the single-team rule above would
// cache them as guests — the flag reaches the picker's next seed, so
// it has to be right here too, not only on the returned rows.
func (r *userResolver) recordEdgeUserAs(u edge.User, preloadAvatar, isExternal bool) {
	defer r.inflight.Delete(u.ID)
	name := edgeUserName(u)
	if preloadAvatar || r.avatars.URL(u.ID) != "" {
		var oldURL string
		if prev, err := r.db.GetUser(u.ID); err == nil {
			oldURL = prev.AvatarURL
		}
		r.preloadAvatar(u.ID, oldURL, u.Profile.ImageOriginal)
	}
	wasDeleted := knownDeleted(r.db, u.ID)
	_ = r.db.UpsertUserFromEdge(r.teamID, cache.EdgeUserUpdate{
		ID:               u.ID,
		HomeTeamID:       u.TeamID,
		Name:             u.Name,
		DisplayName:      name,
		AvatarURL:        u.Profile.ImageOriginal,
		IsBot:            u.IsBot,
		Deleted:          u.Deleted,
		IsExternal:       isExternal,
		StatusEmoji:      u.Profile.StatusEmoji,
		StatusText:       u.Profile.StatusText,
		StatusExpiration: u.Profile.StatusExpiration,
		HuddleState:      u.Profile.HuddleState,
		HuddleExpiration: u.Profile.HuddleStateExpirationTS,
		Version:          u.Version,
	})
	announceUserDeleted(r.send, u.ID, wasDeleted, u.Deleted)
	r.names.Set(u.ID, name) // see resolveOne
	r.queueResolvedPeer(u.ID)
	if r.send != nil {
		// Status before UserResolvedMsg, as in resolveOne.
		r.send(ui.UserStatusChangeMsg{
			TeamID:        r.teamID,
			UserID:        u.ID,
			Emoji:         u.Profile.StatusEmoji,
			Text:          u.Profile.StatusText,
			Expires:       statusExpiry(u.Profile.StatusExpiration),
			Huddle:        u.Profile.HuddleState,
			HuddleExpires: statusExpiry(u.Profile.HuddleStateExpirationTS),
		})
		r.send(ui.UserResolvedMsg{
			TeamID:      r.teamID,
			UserID:      u.ID,
			DisplayName: name,
			Username:    u.Name,
			IsBot:       u.IsBot,
		})
	}
	if isExternal && r.send != nil {
		r.send(ui.UserExternalMsg{TeamID: r.teamID, UserID: u.ID, IsExternal: true})
	}
}

// RequestBot enqueues a bots.info fetch for a bot author (bot_message has
// no `user`, only a `bot_id`). Keyed by core.BotAuthorID(botID, username)
// so the resolved name + avatar attach to messages whose UserID was set
// to that author ID, and two senders of one webhook stay apart. username
// is the name carried on the message (used as a fallback / immediate
// value). The icon is the one the author's messages carried (botIcon),
// else the bots.info icon, and bots.info also supplies a name if the
// message had none. A cached row is kept unless the messages now carry
// another icon, which then replaces the loaded avatar too. Mirrors Request: inflight dedup, cache-skip, async fetch,
// Preload + UpsertUser + UserResolvedMsg (which AvatarReadyMsg follows).
func (r *userResolver) RequestBot(botID, username string) {
	if r == nil || botID == "" {
		return
	}
	authorID := core.BotAuthorID(botID, username)
	if _, exists := r.inflight.LoadOrStore(authorID, struct{}{}); exists {
		return
	}
	iconURL := ""
	if r.botIcon != nil {
		iconURL = r.botIcon(authorID)
	}
	u, err := r.db.GetUser(authorID)
	cached := err == nil
	fresh := cached && r.identityFresh(u)
	if fresh && (iconURL == "" || u.AvatarURL == iconURL) {
		r.inflight.Delete(authorID)
		return
	}
	if cached && !fresh {
		// Past the TTL: ask bots.info again rather than reuse its
		// answer from earlier in this session.
		r.botInfo.Delete(botID)
	}
	go func() {
		defer r.inflight.Delete(authorID)
		name := username
		if name == "" || iconURL == "" {
			bot, err := r.botInfoFor(botID)
			if err != nil {
				debuglog.Cache("userResolver: GetBotInfo team=%s bot=%s err=%v", r.teamID, botID, err)
				if iconURL == "" {
					return
				}
			} else {
				name = cmp.Or(name, bot.Name)
				iconURL = cmp.Or(iconURL, bestBotIcon(bot.Icons))
			}
		}
		name = cmp.Or(name, botID)
		if cached {
			// Preload keeps the first URL it saw for an author all
			// session, so a changed icon is loaded past it.
			r.avatars.PreloadSync(authorID, iconURL)
		} else {
			r.avatars.Preload(authorID, iconURL)
		}
		_ = r.db.UpsertUser(cache.User{
			ID:          authorID,
			WorkspaceID: r.teamID,
			Name:        name,
			DisplayName: name,
			AvatarURL:   iconURL,
			Presence:    "away",
			IsBot:       true,
		})
		r.names.Set(authorID, name) // see resolveOne
		if r.send != nil {
			r.send(ui.UserResolvedMsg{
				TeamID:      r.teamID,
				UserID:      authorID,
				DisplayName: name,
				IsBot:       true,
			})
		}
	}()
}

// botInfoFor returns the bots.info answer for botID. Concurrent calls for
// one bot share a request, and a successful answer is kept for the
// resolver's life.
func (r *userResolver) botInfoFor(botID string) (*slack.Bot, error) {
	if bot, ok := r.botInfo.Load(botID); ok {
		return bot.(*slack.Bot), nil
	}
	v, err, _ := r.bots.Do(botID, func() (any, error) {
		bot, err := r.client.GetBotInfo(context.Background(), botID)
		if err != nil {
			return nil, err
		}
		r.botInfo.Store(botID, bot)
		return bot, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(*slack.Bot), nil
}

// bestBotIcon returns the best bot icon URL for the avatar grid. The
// avatar fetcher downscales to the avatar cell size, so we prefer the
// 72px icon — large enough to render sharp yet almost always present —
// then fall back through the other sizes by availability rather than
// strictly by pixel size.
func bestBotIcon(ic slack.Icons) string {
	for _, u := range []string{ic.Image72, ic.Image48, ic.Image132, ic.Image36, ic.Image230} {
		if u != "" {
			return u
		}
	}
	return ""
}
