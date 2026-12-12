package main

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/core/blocks"
	"github.com/gammons/slk/internal/ids"
	"github.com/gammons/slk/internal/ui"
)

// An engine is one connected account (a Matrix account; later a Slack
// workspace) behind the App's service ports. It owns one or more
// workspace rail entries.
type engine struct {
	// services is what the engine offers; nil fields are filled with
	// no-op adapters by newEngineRouter.
	services core.Services
	// owns reports whether a workspace ID is one of the engine's.
	owns func(teamID string) bool
	// background puts the engine in the background (true) while another
	// engine's workspace is on screen, or brings it back (false).
	background func(on bool)
}

// engineRouter puts several engines behind one set of service ports, the
// way workspaceRouter puts several Slack workspaces behind one: a call
// that names a workspace goes to the engine owning it, any other call to
// the engine whose workspace is on screen, and the rail's unread dots
// are every engine's. Switching to a workspace of another engine moves
// the active engine and backgrounds the one before it.
//
// See gammons/slk#606.
type engineRouter struct {
	engines []*engine // fixed at construction
	// offered says which ports some engine offers: the routed bundle
	// leaves the others nil, so the App keeps its own default (a nil
	// DraftService, for one, turns draft sync off).
	offered core.Services
	active  atomic.Pointer[engine]
	// switchMu serialises switches, so two cannot interleave their
	// background changes, and the end of an account's startup with them
	// (finishStartup).
	switchMu sync.Mutex
	// switched is the workspace the user last switched to, "" before the
	// first switch. Guarded by switchMu.
	switched string
}

// newEngineRouter routes between engines, the first one active and the
// rest in the background. It needs at least one engine.
func newEngineRouter(engines ...*engine) *engineRouter {
	r := &engineRouter{engines: engines}
	for _, e := range engines {
		r.offered = offeredUnion(r.offered, e.services)
		e.services = fillServices(e.services)
	}
	r.active.Store(engines[0])
	for _, e := range engines[1:] {
		e.background(true)
	}
	return r
}

// activeIndex is the position of the active engine in the list given to
// newEngineRouter.
func (r *engineRouter) activeIndex() int {
	return slices.Index(r.engines, r.active.Load())
}

func (r *engineRouter) activeServices() core.Services { return r.active.Load().services }

// owner is the engine owning teamID, or nil.
func (r *engineRouter) owner(teamID string) *engine {
	for _, e := range r.engines {
		if e.owns(teamID) {
			return e
		}
	}
	return nil
}

// engineView is the router as the routes see it. A call that names a
// workspace goes to the engine owning it; any other goes to home, or to
// whichever engine is active when the call runs if home is nil.
type engineView struct {
	*engineRouter
	home *engine
}

// homeServices answers the calls that name no workspace.
func (v engineView) homeServices() core.Services {
	if v.home != nil {
		return v.home.services
	}
	return v.activeServices()
}

// forTeam is the services of the engine owning teamID, else
// homeServices.
func (v engineView) forTeam(teamID string) core.Services {
	if e := v.owner(teamID); e != nil {
		return e.services
	}
	return v.homeServices()
}

// switchTo switches to workspace teamID through the engine owning it and,
// when that engine was not the active one, makes it active and
// backgrounds the one before. An unknown workspace changes nothing.
func (r *engineRouter) switchTo(teamID string) core.Msg {
	r.switchMu.Lock()
	defer r.switchMu.Unlock()
	e := r.owner(teamID)
	if e == nil {
		return nil
	}
	msg := e.services.Workspace.Switch(teamID)
	if msg == nil {
		return nil
	}
	if prev := r.active.Load(); prev != e {
		prev.background(true)
		e.background(false)
		r.active.Store(e)
	}
	r.switched = teamID
	return msg
}

// finishStartup sends what e's startup leaves to show: ready, when e is
// the account that opens (nil for the others). A switch the user made
// while e was loading wins: ready then opens nothing, and a workspace of
// e they chose is sent again, now that its rooms are known. Switches
// wait meanwhile, so neither message can overtake a newer switch's.
func (r *engineRouter) finishStartup(e *engine, ready *ui.WorkspaceReadyMsg, send func(tea.Msg)) {
	r.switchMu.Lock()
	defer r.switchMu.Unlock()
	if ready != nil {
		msg := *ready
		msg.InitialActive = r.switched == ""
		send(msg)
	}
	if r.switched != "" && e.owns(r.switched) {
		if msg := e.services.Workspace.Switch(r.switched); msg != nil {
			send(msg)
		}
	}
}

// unreadWorkspaces is every engine's workspaces with something unread.
func (r *engineRouter) unreadWorkspaces() []string {
	var out []string
	for _, e := range r.engines {
		out = append(out, e.services.Unread.UnreadWorkspaces()...)
	}
	return out
}

// Services is the bundle the App starts with: each port some engine
// offers, routed.
func (r *engineRouter) Services() core.Services { return r.routed(engineView{r, nil}) }

// ServicesFor is the bundle for an App showing workspace teamID: calls
// that name no workspace stay with the engine owning it. The active
// engine will not do for them, because it changes as soon as a switch
// runs, while a send queued before the switch, or one typed before the
// App shows the new workspace, belongs to the old one.
func (r *engineRouter) ServicesFor(teamID string) core.Services {
	return r.routed(engineView{r, r.owner(teamID)})
}

func (r *engineRouter) routed(v engineView) core.Services {
	var s core.Services
	if r.offered.Channel != nil {
		s.Channel = channelRoute{v}
	}
	if r.offered.Message != nil {
		s.Message = messageRoute{v}
	}
	if r.offered.Thread != nil {
		s.Thread = threadRoute{v}
	}
	if r.offered.Activity != nil {
		s.Activity = activityRoute{v}
	}
	if r.offered.Reaction != nil {
		s.Reaction = reactionRoute{v}
	}
	if r.offered.Presence != nil {
		s.Presence = presenceRoute{v}
	}
	if r.offered.Unread != nil {
		s.Unread = core.NewUnreadService(
			func() map[string]core.ReadState { return v.homeServices().Unread.ChannelReadStates() },
			r.unreadWorkspaces)
	}
	if r.offered.Workspace != nil {
		s.Workspace = core.NewWorkspaceService(r.switchTo)
	}
	if r.offered.Search != nil {
		s.Search = searchRoute{v}
	}
	if r.offered.File != nil {
		s.File = fileRoute{v}
	}
	if r.offered.Interaction != nil {
		s.Interaction = interactionRoute{v}
	}
	if r.offered.Command != nil {
		s.Command = commandRoute{v}
	}
	if r.offered.Draft != nil {
		s.Draft = draftRoute{v}
	}
	if r.offered.Profile != nil {
		s.Profile = profileRoute{v}
	}
	if r.offered.AppHome != nil {
		s.AppHome = appHomeRoute{v}
	}
	if r.offered.AppView != nil {
		s.AppView = appViewRoute{v}
	}
	return s
}

// offeredUnion is a with every port b offers and a does not.
func offeredUnion(a, b core.Services) core.Services {
	a.Channel = firstSet(a.Channel, b.Channel)
	a.Message = firstSet(a.Message, b.Message)
	a.Thread = firstSet(a.Thread, b.Thread)
	a.Activity = firstSet(a.Activity, b.Activity)
	a.Reaction = firstSet(a.Reaction, b.Reaction)
	a.Presence = firstSet(a.Presence, b.Presence)
	a.Unread = firstSet(a.Unread, b.Unread)
	a.Workspace = firstSet(a.Workspace, b.Workspace)
	a.Search = firstSet(a.Search, b.Search)
	a.File = firstSet(a.File, b.File)
	a.Interaction = firstSet(a.Interaction, b.Interaction)
	a.Command = firstSet(a.Command, b.Command)
	a.Draft = firstSet(a.Draft, b.Draft)
	a.Profile = firstSet(a.Profile, b.Profile)
	a.AppHome = firstSet(a.AppHome, b.AppHome)
	a.AppView = firstSet(a.AppView, b.AppView)
	return a
}

// firstSet is the first of a and b that is not nil.
func firstSet[T comparable](a, b T) T {
	var zero T
	if a != zero {
		return a
	}
	return b
}

// fillServices replaces s's nil ports with no-op adapters, for an engine
// that does not offer a port another engine does: a call routed to it
// does nothing (or reports errors.ErrUnsupported) instead of panicking.
func fillServices(s core.Services) core.Services {
	return offeredUnion(s, core.Services{
		Channel:     core.NewChannelService(core.ChannelServiceFuncs{}),
		Message:     core.NewMessageService(core.MessageServiceFuncs{}),
		Thread:      core.NewThreadService(core.ThreadServiceFuncs{}),
		Activity:    core.NewActivityService(core.ActivityServiceFuncs{}),
		Reaction:    core.NewReactionService(nil, nil, nil, nil),
		Presence:    core.NewPresenceService(nil, nil, nil, nil),
		Unread:      core.NewUnreadService(nil, nil),
		Workspace:   core.NewWorkspaceService(nil),
		Search:      core.NewSearchService(core.SearchServiceFuncs{}),
		File:        core.NewFileService(nil, nil),
		Interaction: core.NewInteractionService(core.InteractionServiceFuncs{}),
		Command:     core.NewCommandService(core.CommandServiceFuncs{}),
		Draft:       core.NewDraftService(core.DraftServiceFuncs{}),
		Profile:     core.NewProfileService(core.ProfileServiceFuncs{}),
		AppHome:     core.NewAppHomeService(core.AppHomeServiceFuncs{}),
		AppView:     core.NewAppViewService(core.AppViewServiceFuncs{}),
	})
}

// The routes below forward each port's methods: to the engine owning the
// workspace a method names, else to the view's home. The assertions
// keep them complete.
var (
	_ core.ChannelService     = channelRoute{}
	_ core.MessageService     = messageRoute{}
	_ core.ThreadService      = threadRoute{}
	_ core.ActivityService    = activityRoute{}
	_ core.ReactionService    = reactionRoute{}
	_ core.PresenceService    = presenceRoute{}
	_ core.SearchService      = searchRoute{}
	_ core.FileService        = fileRoute{}
	_ core.InteractionService = interactionRoute{}
	_ core.CommandService     = commandRoute{}
	_ core.DraftService       = draftRoute{}
	_ core.ProfileService     = profileRoute{}
	_ core.AppHomeService     = appHomeRoute{}
	_ core.AppViewService     = appViewRoute{}
)

type channelRoute struct{ r engineView }

func (c channelRoute) svc() core.ChannelService { return c.r.homeServices().Channel }

func (c channelRoute) Fetch(channelID ids.ChannelID, channelName string) core.Msg {
	return c.svc().Fetch(channelID, channelName)
}
func (c channelRoute) FetchOlder(channelID ids.ChannelID, oldestTS ids.MessageTS) core.Msg {
	return c.svc().FetchOlder(channelID, oldestTS)
}
func (c channelRoute) FetchAround(channelID ids.ChannelID, ts ids.MessageTS) core.Msg {
	return c.svc().FetchAround(channelID, ts)
}
func (c channelRoute) ReadCache(channelID ids.ChannelID) []core.MessageItem {
	return c.svc().ReadCache(channelID)
}
func (c channelRoute) ReadCacheRange(channelID ids.ChannelID, oldestTS, newestTS ids.MessageTS) []core.MessageItem {
	return c.svc().ReadCacheRange(channelID, oldestTS, newestTS)
}
func (c channelRoute) SyncedAt(channelID ids.ChannelID) int64 { return c.svc().SyncedAt(channelID) }
func (c channelRoute) MarkRead(channelID ids.ChannelID, ts ids.MessageTS) core.Msg {
	return c.svc().MarkRead(channelID, ts)
}
func (c channelRoute) Lookup(channelID ids.ChannelID) (string, string, bool) {
	return c.svc().Lookup(channelID)
}
func (c channelRoute) Join(teamID ids.TeamID, channelID ids.ChannelID, channelName string) core.Msg {
	return c.r.forTeam(string(teamID)).Channel.Join(teamID, channelID, channelName)
}
func (c channelRoute) RecordVisit(channelID ids.ChannelID)     { c.svc().RecordVisit(channelID) }
func (c channelRoute) MembershipFetch(channelID ids.ChannelID) { c.svc().MembershipFetch(channelID) }
func (c channelRoute) OpenConversation(userIDs []string, requestID uint64) core.Cmd {
	return c.svc().OpenConversation(userIDs, requestID)
}
func (c channelRoute) SearchRemote(query string) []core.ChannelFinderItem {
	return c.svc().SearchRemote(query)
}
func (c channelRoute) SearchUsers(query, currentChannel string, topUsers []string) []core.UserMatch {
	return c.svc().SearchUsers(query, currentChannel, topUsers)
}
func (c channelRoute) MessagingCapability(channelID ids.ChannelID) core.Cmd {
	return c.svc().MessagingCapability(channelID)
}
func (c channelRoute) SetStarred(teamID ids.TeamID, channelID ids.ChannelID, starred bool) core.Cmd {
	return c.r.forTeam(string(teamID)).Channel.SetStarred(teamID, channelID, starred)
}
func (c channelRoute) Info(ctx context.Context, teamID ids.TeamID, channelID ids.ChannelID) (core.ChannelInfo, error) {
	return c.r.forTeam(string(teamID)).Channel.Info(ctx, teamID, channelID)
}
func (c channelRoute) Leave(teamID ids.TeamID, channelID ids.ChannelID) error {
	return c.r.forTeam(string(teamID)).Channel.Leave(teamID, channelID)
}

type messageRoute struct{ r engineView }

func (m messageRoute) svc() core.MessageService { return m.r.homeServices().Message }

func (m messageRoute) Send(channelID ids.ChannelID, text string) core.Msg {
	return m.svc().Send(channelID, text)
}
func (m messageRoute) Forward(ctx context.Context, teamID string, sourceChannelID ids.ChannelID, ts ids.MessageTS, threadTS ids.ThreadTS, destinationChannelID ids.ChannelID) (core.ForwardResult, error) {
	return m.r.forTeam(teamID).Message.Forward(ctx, teamID, sourceChannelID, ts, threadTS, destinationChannelID)
}
func (m messageRoute) Edit(channelID ids.ChannelID, ts ids.MessageTS, newText string) core.Msg {
	return m.svc().Edit(channelID, ts, newText)
}
func (m messageRoute) Delete(channelID ids.ChannelID, ts ids.MessageTS) core.Msg {
	return m.svc().Delete(channelID, ts)
}
func (m messageRoute) RemoveAttachment(teamID string, channelID ids.ChannelID, ts ids.MessageTS, attachmentID int) core.Msg {
	return m.r.forTeam(teamID).Message.RemoveAttachment(teamID, channelID, ts, attachmentID)
}
func (m messageRoute) MarkUnread(channelID ids.ChannelID, threadTS ids.ThreadTS, boundaryTS ids.MessageTS, unreadCount int) core.Msg {
	return m.svc().MarkUnread(channelID, threadTS, boundaryTS, unreadCount)
}
func (m messageRoute) Permalink(ctx context.Context, channelID ids.ChannelID, ts ids.MessageTS, threadTS ids.ThreadTS) (string, error) {
	return m.svc().Permalink(ctx, channelID, ts, threadTS)
}

type threadRoute struct{ r engineView }

func (t threadRoute) svc() core.ThreadService { return t.r.homeServices().Thread }

func (t threadRoute) Fetch(channelID ids.ChannelID, threadTS ids.ThreadTS) core.Msg {
	return t.svc().Fetch(channelID, threadTS)
}
func (t threadRoute) CacheRead(channelID ids.ChannelID, threadTS ids.ThreadTS) []core.MessageItem {
	return t.svc().CacheRead(channelID, threadTS)
}
func (t threadRoute) Mark(channelID ids.ChannelID, threadTS ids.ThreadTS, ts ids.MessageTS) core.Cmd {
	return t.svc().Mark(channelID, threadTS, ts)
}
func (t threadRoute) SendReply(channelID ids.ChannelID, threadTS ids.ThreadTS, text string, broadcast bool) core.Msg {
	return t.svc().SendReply(channelID, threadTS, text, broadcast)
}
func (t threadRoute) ListFetch(teamID ids.TeamID) core.Msg {
	return t.r.forTeam(string(teamID)).Thread.ListFetch(teamID)
}
func (t threadRoute) EnsureSubscriptions(teamID ids.TeamID) {
	t.r.forTeam(string(teamID)).Thread.EnsureSubscriptions(teamID)
}
func (t threadRoute) SetFollowed(teamID ids.TeamID, channelID ids.ChannelID, threadTS ids.ThreadTS, follow bool) core.Cmd {
	return t.r.forTeam(string(teamID)).Thread.SetFollowed(teamID, channelID, threadTS, follow)
}
func (t threadRoute) ThreadLastRead(channelID ids.ChannelID, threadTS ids.ThreadTS) string {
	return t.svc().ThreadLastRead(channelID, threadTS)
}

type activityRoute struct{ r engineView }

func (a activityRoute) Fetch(teamID ids.TeamID, limit int, unreadOnly bool) core.Msg {
	return a.r.forTeam(string(teamID)).Activity.Fetch(teamID, limit, unreadOnly)
}
func (a activityRoute) Hydrate(teamID ids.TeamID, refs map[string][]string) core.Msg {
	return a.r.forTeam(string(teamID)).Activity.Hydrate(teamID, refs)
}
func (a activityRoute) SetRead(teamID ids.TeamID, item core.ActivityItem, read bool) core.Msg {
	return a.r.forTeam(string(teamID)).Activity.SetRead(teamID, item, read)
}
func (a activityRoute) Clear(teamID ids.TeamID, item core.ActivityItem) core.Cmd {
	return a.r.forTeam(string(teamID)).Activity.Clear(teamID, item)
}

type reactionRoute struct{ r engineView }

func (x reactionRoute) svc() core.ReactionService { return x.r.homeServices().Reaction }

func (x reactionRoute) Add(channelID ids.ChannelID, messageTS ids.MessageTS, emoji string) error {
	return x.svc().Add(channelID, messageTS, emoji)
}
func (x reactionRoute) Remove(channelID ids.ChannelID, messageTS ids.MessageTS, emoji string) error {
	return x.svc().Remove(channelID, messageTS, emoji)
}
func (x reactionRoute) LoadFrecent(limit int) []core.EmojiEntry { return x.svc().LoadFrecent(limit) }
func (x reactionRoute) RecordFrecent(emoji string)              { x.svc().RecordFrecent(emoji) }

type presenceRoute struct{ r engineView }

func (p presenceRoute) svc() core.PresenceService { return p.r.homeServices().Presence }

func (p presenceRoute) SetStatus(action core.PresenceAction, snoozeMinutes int) {
	p.svc().SetStatus(action, snoozeMinutes)
}
func (p presenceRoute) SetCustomStatus(text, emoji string, expiration int64) {
	p.svc().SetCustomStatus(text, emoji, expiration)
}
func (p presenceRoute) RecentStatuses(teamID string) ([]core.RecentStatus, error) {
	return p.r.forTeam(teamID).Presence.RecentStatuses(teamID)
}
func (p presenceRoute) SendTyping(channelID string) { p.svc().SendTyping(channelID) }

type searchRoute struct{ r engineView }

func (s searchRoute) SearchChannel(channelID ids.ChannelID, query string) core.Msg {
	return s.r.homeServices().Search.SearchChannel(channelID, query)
}
func (s searchRoute) SearchWorkspace(query string) core.Msg {
	return s.r.homeServices().Search.SearchWorkspace(query)
}

type fileRoute struct{ r engineView }

func (f fileRoute) Upload(channelID, threadTS, caption string, attachments []core.PendingAttachment) core.Cmd {
	return f.r.homeServices().File.Upload(channelID, threadTS, caption, attachments)
}
func (f fileRoute) Download(ctx context.Context, url, name string) (string, error) {
	return f.r.homeServices().File.Download(ctx, url, name)
}

type interactionRoute struct{ r engineView }

func (i interactionRoute) PressAttachmentAction(channelID ids.ChannelID, messageTS ids.MessageTS,
	attachmentID int, callbackID, serviceID string, action blocks.LegacyAction, ephemeral bool) error {
	return i.r.homeServices().Interaction.PressAttachmentAction(channelID, messageTS, attachmentID, callbackID, serviceID, action, ephemeral)
}
func (i interactionRoute) PressBlockAction(teamID string, channelID ids.ChannelID, messageTS ids.MessageTS, serviceID, blockID string, action blocks.ActionElement) error {
	return i.r.forTeam(teamID).Interaction.PressBlockAction(teamID, channelID, messageTS, serviceID, blockID, action)
}

type commandRoute struct{ r engineView }

func (c commandRoute) Run(teamID string, channelID ids.ChannelID, threadTS ids.ThreadTS, command, args string) error {
	return c.r.forTeam(teamID).Command.Run(teamID, channelID, threadTS, command, args)
}
func (c commandRoute) List() []core.SlashCommand { return c.r.homeServices().Command.List() }

type draftRoute struct{ r engineView }

func (d draftRoute) Load(teamID string) ([]core.Draft, error) {
	return d.r.forTeam(teamID).Draft.Load(teamID)
}
func (d draftRoute) Save(key core.DraftKey, text string, edited time.Time, current func() bool) (core.DraftSaveResult, error) {
	return d.r.forTeam(key.TeamID).Draft.Save(key, text, edited, current)
}
func (d draftRoute) Discard(key core.DraftKey) error {
	return d.r.forTeam(key.TeamID).Draft.Discard(key)
}
func (d draftRoute) Delete(teamID, draftID string) error {
	return d.r.forTeam(teamID).Draft.Delete(teamID, draftID)
}
func (d draftRoute) Schedule(key core.DraftKey, text string, at time.Time, broadcast bool) (core.Draft, error) {
	return d.r.forTeam(key.TeamID).Draft.Schedule(key, text, at, broadcast)
}
func (d draftRoute) CleanScheduledDraft(key core.DraftKey, cleanup core.DraftCleanup) (core.Draft, error) {
	return d.r.forTeam(key.TeamID).Draft.CleanScheduledDraft(key, cleanup)
}

type profileRoute struct{ r engineView }

func (p profileRoute) Profile(ctx context.Context, teamID, userID string) (core.UserProfile, error) {
	return p.r.forTeam(teamID).Profile.Profile(ctx, teamID, userID)
}
func (p profileRoute) Cached(teamID, userID string) (core.UserProfile, bool) {
	return p.r.forTeam(teamID).Profile.Cached(teamID, userID)
}

type appHomeRoute struct{ r engineView }

func (a appHomeRoute) Fetch(teamID string, channelID ids.ChannelID) core.Msg {
	return a.r.forTeam(teamID).AppHome.Fetch(teamID, channelID)
}
func (a appHomeRoute) Press(teamID string, channelID ids.ChannelID, viewID, serviceID string, action core.AppHomeAction) error {
	return a.r.forTeam(teamID).AppHome.Press(teamID, channelID, viewID, serviceID, action)
}

type appViewRoute struct{ r engineView }

func (a appViewRoute) Fetch(teamID, viewID string) core.Msg {
	return a.r.forTeam(teamID).AppView.Fetch(teamID, viewID)
}
func (a appViewRoute) Press(teamID, viewID, serviceID string, action core.AppHomeAction) error {
	return a.r.forTeam(teamID).AppView.Press(teamID, viewID, serviceID, action)
}
