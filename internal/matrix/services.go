//go:build goolm && sqlite_fts5

package matrix

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.mau.fi/gomuks/pkg/hicli/database"
	"go.mau.fi/gomuks/pkg/hicli/jsoncmd"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/emoji"
	"github.com/gammons/slk/internal/ids"
	"github.com/gammons/slk/internal/ui"
	"github.com/gammons/slk/internal/ui/messages"
	"github.com/gammons/slk/internal/ui/presencemenu"
)

// pageSize is how many timeline events one history page asks for. Many
// events (reactions, edits, state) aren't rows, so a page is retried until
// it yields enough rows or history runs out.
const (
	pageSize    = 60
	minPageRows = 25
	maxPageTry  = 6
)

// Services returns the backend's implementations of the App's ports. The
// caller installs them; the backend never touches the App.
func (b *Backend) Services() core.Services {
	recent := newRecentEmoji(b.RecentEmojiPath)
	return core.Services{
		Channel: core.NewChannelService(core.ChannelServiceFuncs{
			Fetch:            b.fetchChannel,
			FetchOlder:       b.fetchOlder,
			FetchAround:      b.fetchAround,
			ReadCache:        b.readCache,
			MarkRead:         b.markRead,
			Lookup:           b.lookup,
			SetStarred:       b.setStarred,
			Join:             b.join,
			RecordVisit:      b.recordVisit,
			OpenConversation: b.openConversation,
			SearchRemote:     b.pendingInvites,
			Info:             b.roomInfo,
		}),
		Message: core.NewMessageService(core.MessageServiceFuncs{
			Send:      b.sendMessage,
			Edit:      b.editMessage,
			Delete:    b.deleteMessage,
			Forward:   b.forwardMessage,
			Permalink: b.permalink,
		}),
		Thread: core.NewThreadService(core.ThreadServiceFuncs{
			Fetch:     b.fetchThread,
			CacheRead: b.threadCache,
			SendReply: b.sendReply,
			ListFetch: b.fetchThreads,
		}),
		Activity:  core.NewActivityService(core.ActivityServiceFuncs{Fetch: b.fetchActivity, Hydrate: b.hydrateActivity}),
		Reaction:  core.NewReactionService(b.addReaction, b.removeReaction, recent.load, recent.record),
		Presence:  core.NewPresenceService(b.setPresence, b.sendTyping, b.setCustomStatus, nil),
		Unread:    core.NewUnreadService(b.ReadStates, b.UnreadWorkspaces),
		Workspace: core.NewWorkspaceService(b.switchWorkspace),
		Search: core.NewSearchService(core.SearchServiceFuncs{
			SearchChannel:   b.searchChannel,
			SearchWorkspace: b.searchWorkspace,
		}),
		File: core.NewFileService(b.upload, b.download),
		Command: core.NewCommandService(core.CommandServiceFuncs{
			// Matrix has no remote slash-command catalog. A non-nil empty
			// list says the catalog is loaded with nothing in it, so the
			// picker still offers slk's built-ins.
			List: func() []core.SlashCommand { return []core.SlashCommand{} },
		}),
		Profile: core.NewProfileService(core.ProfileServiceFuncs{
			Profile: b.profile,
		}),
	}
}

// ---------------------------------------------------------------------------
// history

// page collects up to minPageRows channel rows (thread replies excluded)
// older than before (0 = newest), oldest first.
func (b *Backend) page(ctx context.Context, roomID id.RoomID, before database.TimelineRowID) ([]*database.Event, error) {
	var collected []*database.Event
	rows := 0
	for try := 0; try < maxPageTry && rows < minPageRows; try++ {
		resp, err := b.cli.Paginate(ctx, roomID, before, pageSize, false)
		if err != nil {
			return nil, err
		}
		if len(resp.Events) == 0 {
			break
		}
		// resp.Events is newest first.
		for _, evt := range resp.Events {
			if evt.TimelineRowID != 0 && (before == 0 || evt.TimelineRowID < before) {
				before = evt.TimelineRowID
			}
			collected = append(collected, evt)
			if isTimelineMessage(evt) && threadRoot(evt) == "" {
				rows++
			}
		}
		if !resp.HasMore {
			break
		}
	}
	slices.Reverse(collected)
	var out []*database.Event
	for _, evt := range collected {
		if threadRoot(evt) == "" {
			out = append(out, evt)
		}
	}
	return out, nil
}

func (b *Backend) fetchChannel(channelID ids.ChannelID, _ string) core.Msg {
	ctx := b.ctx()
	roomID := id.RoomID(channelID)
	b.mu.Lock()
	b.activeRoom = roomID
	b.mu.Unlock()
	evts, err := b.page(ctx, roomID, 0)
	if err != nil {
		return ui.ToastMsg{Text: "Loading messages failed: " + err.Error()}
	}
	items := b.convert(ctx, roomID, evts)
	if items == nil {
		items = []messages.MessageItem{}
	}
	b.recheckUndecrypted(roomID, evts)
	lastRead := b.lastReadTS(ctx, roomID)
	// Having sent a message implies having read up to it, even when the
	// read receipt lags behind (e.g. sent from another client).
	me := string(b.UserID())
	for _, item := range items {
		if item.UserID == me && item.TS > lastRead {
			lastRead = item.TS
		}
	}
	var marked string
	if n := len(items); n > 0 {
		marked = items[n-1].TS
		go b.markRead(channelID, ids.MessageTS(marked))
	}
	return ui.MessagesLoadedMsg{ChannelID: string(channelID), Messages: items, LastReadTS: lastRead, MarkedTS: marked}
}

func (b *Backend) fetchAround(channelID ids.ChannelID, ts ids.MessageTS) core.Msg {
	ctx := b.ctx()
	roomID := id.RoomID(channelID)
	row, err := b.timelineRowForTS(ctx, roomID, string(ts))
	if err != nil {
		return ui.MessagesAroundLoadedMsg{ChannelID: string(channelID), TargetTS: string(ts), Err: err}
	}
	before, err := b.timelineEventsBefore(ctx, roomID, row, 25)
	if err != nil {
		return ui.MessagesAroundLoadedMsg{ChannelID: string(channelID), TargetTS: string(ts), Err: err}
	}
	after, err := b.timelineEventsAfter(ctx, roomID, row, 26)
	if err != nil {
		return ui.MessagesAroundLoadedMsg{ChannelID: string(channelID), TargetTS: string(ts), Err: err}
	}
	window := append(before, after...)
	var rows []*database.Event
	for _, evt := range window {
		if threadRoot(evt) == "" {
			rows = append(rows, evt)
		}
	}
	msgs := b.convert(ctx, roomID, rows)
	b.recheckUndecrypted(roomID, rows)
	if msgs == nil {
		msgs = []messages.MessageItem{}
	}
	return ui.MessagesAroundLoadedMsg{ChannelID: string(channelID), TargetTS: string(ts), Messages: msgs}
}

func (b *Backend) timelineRowForTS(ctx context.Context, roomID id.RoomID, ts string) (database.TimelineRowID, error) {
	if row, ok := b.idx.timelineRow(roomID, ts); ok {
		return row, nil
	}
	evt, err := b.eventForTS(ctx, roomID, ts)
	if err != nil {
		return 0, err
	}
	var row database.TimelineRowID
	err = b.cli.DB.QueryRow(ctx, `SELECT rowid FROM timeline WHERE room_id = $1 AND event_rowid = $2`, roomID, evt.RowID).Scan(&row)
	return row, err
}

func (b *Backend) timelineEventsBefore(ctx context.Context, roomID id.RoomID, row database.TimelineRowID, n int) ([]*database.Event, error) {
	evts, err := b.cli.DB.Timeline.Get(ctx, roomID, n, row)
	if err != nil {
		return nil, err
	}
	slices.Reverse(evts)
	return evts, nil
}

func (b *Backend) timelineEventsAfter(ctx context.Context, roomID id.RoomID, row database.TimelineRowID, n int) ([]*database.Event, error) {
	qrows, err := b.cli.DB.Query(ctx, `SELECT event_rowid FROM timeline WHERE room_id = $1 AND rowid >= $2 ORDER BY rowid ASC LIMIT $3`, roomID, row, n)
	if err != nil {
		return nil, err
	}
	defer qrows.Close()
	var ids []database.EventRowID
	for qrows.Next() {
		var rowID database.EventRowID
		if err := qrows.Scan(&rowID); err != nil {
			return nil, err
		}
		ids = append(ids, rowID)
	}
	if err := qrows.Err(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, nil
	}
	evts, err := b.cli.DB.Event.GetByRowIDs(ctx, ids...)
	if err != nil {
		return nil, err
	}
	byRow := make(map[database.EventRowID]*database.Event, len(evts))
	for _, evt := range evts {
		byRow[evt.RowID] = evt
	}
	out := make([]*database.Event, 0, len(ids))
	for _, id := range ids {
		if evt := byRow[id]; evt != nil {
			out = append(out, evt)
		}
	}
	return out, nil
}
func (b *Backend) fetchOlder(channelID ids.ChannelID, oldestTS ids.MessageTS) core.Msg {
	ctx := b.ctx()
	roomID := id.RoomID(channelID)
	row, ok := b.idx.timelineRow(roomID, string(oldestTS))
	if !ok {
		evt, err := b.eventForTS(ctx, roomID, string(oldestTS))
		if err != nil {
			return ui.OlderMessagesLoadedMsg{ChannelID: string(channelID), AnchorTS: string(oldestTS)}
		}
		err = b.cli.DB.QueryRow(ctx, `SELECT rowid FROM timeline WHERE room_id = $1 AND event_rowid = $2`, roomID, evt.RowID).Scan(&row)
		if err != nil {
			return ui.OlderMessagesLoadedMsg{ChannelID: string(channelID), AnchorTS: string(oldestTS)}
		}
	}
	evts, err := b.page(ctx, roomID, row)
	if err != nil {
		return ui.ToastMsg{Text: "Loading history failed: " + err.Error()}
	}
	b.recheckUndecrypted(roomID, evts)
	return ui.OlderMessagesLoadedMsg{
		ChannelID: string(channelID),
		AnchorTS:  string(oldestTS),
		Messages:  b.convert(ctx, roomID, evts),
	}
}

// recheckUndecrypted closes a race between history loads and background
// decryption (keys arriving from key backup or another device): an
// EventsDecrypted update that lands before the TUI has applied the page
// is overwritten by the page's stale placeholder. A short while after the
// page is handed over, re-read its undecryptable rows and push any that
// have since been decrypted.
func (b *Backend) recheckUndecrypted(roomID id.RoomID, evts []*database.Event) {
	var pending []database.EventRowID
	for _, evt := range evts {
		if effectiveType(evt) == event.EventEncrypted.Type {
			pending = append(pending, evt.RowID)
		}
	}
	if len(pending) == 0 {
		return
	}
	go func() {
		for _, delay := range []time.Duration{time.Second, 4 * time.Second} {
			time.Sleep(delay)
			ctx := b.ctx()
			fresh, err := b.cli.DB.Event.GetByRowIDs(ctx, pending...)
			if err != nil {
				return
			}
			var decrypted []*database.Event
			pending = pending[:0]
			for _, evt := range fresh {
				if effectiveType(evt) == event.EventEncrypted.Type {
					pending = append(pending, evt.RowID)
				} else {
					decrypted = append(decrypted, evt)
				}
			}
			if len(decrypted) > 0 {
				b.handleDecrypted(&jsoncmd.EventsDecrypted{RoomID: roomID, Events: decrypted})
			}
			if len(pending) == 0 {
				return
			}
		}
	}()
}

// readCache serves the latest page straight from the local database so a
// channel switch paints before Fetch returns.
func (b *Backend) readCache(channelID ids.ChannelID) []core.MessageItem {
	ctx := b.ctx()
	roomID := id.RoomID(channelID)
	evts, err := b.cli.DB.Timeline.Get(ctx, roomID, pageSize, 0)
	if err != nil || len(evts) == 0 {
		return nil
	}
	slices.Reverse(evts)
	var rows []*database.Event
	for _, evt := range evts {
		if threadRoot(evt) == "" {
			rows = append(rows, evt)
		}
	}
	return b.convert(ctx, roomID, rows)
}

// lastReadTS is the TS of the event the user's own read receipt points at.
func (b *Backend) lastReadTS(ctx context.Context, roomID id.RoomID) string {
	var evtID id.EventID
	err := b.cli.DB.QueryRow(ctx, `
		SELECT event_id FROM receipt
		WHERE room_id = $1 AND user_id = $2 AND receipt_type = 'm.read' AND thread_id IN ('', 'main')
		ORDER BY timestamp DESC LIMIT 1`, roomID, b.UserID()).Scan(&evtID)
	if err != nil || evtID == "" {
		return ""
	}
	ts, _ := b.tsForEvent(ctx, roomID, evtID)
	return ts
}

func (b *Backend) markRead(channelID ids.ChannelID, ts ids.MessageTS) core.Msg {
	ctx := b.ctx()
	roomID := id.RoomID(channelID)
	evt, err := b.eventForTS(ctx, roomID, string(ts))
	if err != nil {
		return nil
	}
	if err := b.cli.MarkRead(ctx, roomID, evt.ID, event.ReceiptTypeRead); err != nil {
		b.log.Warn().Err(err).Msg("marking room read")
		return nil
	}
	b.mu.Lock()
	if r := b.rooms[roomID]; r != nil {
		cp := *r
		cp.UnreadCounts = database.UnreadCounts{}
		b.rooms[roomID] = &cp
	}
	b.mu.Unlock()
	b.emit(ui.ReadStateChangedMsg{WorkspaceID: string(b.UserID()), ChannelID: string(channelID)})
	return ui.ChannelMarkedReadMsg{ChannelID: string(channelID)}
}

func (b *Backend) lookup(channelID ids.ChannelID) (string, string, bool) {
	r := b.room(id.RoomID(channelID))
	if r == nil {
		return "", "", false
	}
	return roomName(r), roomType(r), true
}

// roomInfo answers the channel info dialog: the room's topic plus the
// joined member count and creation time when hicli's database has them.
// Spaces are rail entries, not channels, and are refused.
func (b *Backend) roomInfo(ctx context.Context, _ ids.TeamID, channelID ids.ChannelID) (core.ChannelInfo, error) {
	roomID := id.RoomID(channelID)
	r := b.room(roomID)
	if r == nil || isSpace(r) {
		return core.ChannelInfo{}, fmt.Errorf("room %s not found", channelID)
	}
	var info core.ChannelInfo
	if r.Topic != nil {
		// ChannelInfo.Topic is Slack mrkdwn; the UI decodes wire
		// escapes after flattening, so escape plain Matrix text to keep
		// literal &, < and > (and <url|label>-shaped text) unchanged.
		info.Topic = slackEscaper.Replace(*r.Topic)
	}
	if b.cli != nil {
		if b.cli.ClientStore != nil {
			if members, err := b.cli.ClientStore.GetRoomJoinedMembers(ctx, roomID); err == nil {
				info.Members = len(members)
			}
		}
		if b.cli.DB != nil && b.cli.DB.CurrentState != nil {
			if evt, err := b.cli.DB.CurrentState.Get(ctx, roomID, event.StateCreate, ""); err == nil && evt != nil {
				info.Created = evt.Timestamp.Time
			}
		}
	}
	return info, nil
}

func (b *Backend) recordVisit(channelID ids.ChannelID) {
	b.mu.Lock()
	b.activeRoom = id.RoomID(channelID)
	b.mu.Unlock()
}

// join accepts an invite (or joins a public room by ID). The account is
// one Matrix user, so teamID only names the workspace the request came
// from and does not change which session joins.
func (b *Backend) join(_ ids.TeamID, channelID ids.ChannelID, name string) core.Msg {
	ctx := b.ctx()
	inviter, direct := b.directInviter(id.RoomID(channelID))
	_, err := b.cli.Client.JoinRoomByID(ctx, id.RoomID(channelID))
	if err != nil {
		return ui.ChannelJoinFailedMsg{ID: string(channelID), Name: name, Err: err}
	}
	if direct {
		// The inviter's client records the DM in their m.direct; record
		// it in ours too so it is listed with direct messages.
		if err := b.cli.ConvertToDM(ctx, id.RoomID(channelID), inviter); err != nil {
			b.log.Warn().Err(err).Msg("marking joined room as DM")
		}
	}
	if i := strings.Index(name, " (invite from "); i >= 0 {
		name = name[:i]
	}
	// Wait for the joined room to arrive through sync so it is known
	// when the TUI opens it.
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); {
		if r := b.room(id.RoomID(channelID)); r != nil {
			name = roomName(r)
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	return ui.ChannelJoinedMsg{ID: string(channelID), Name: name}
}

// ---------------------------------------------------------------------------
// threads

func (b *Backend) threadEvents(ctx context.Context, roomID id.RoomID, threadTS string) (*database.Event, []*database.Event, error) {
	root, err := b.eventForTS(ctx, roomID, threadTS)
	if err != nil {
		return nil, nil, err
	}
	replies, err := b.cli.DB.Event.GetRelatedEvents(ctx, roomID, root.ID, event.RelThread, "")
	if err != nil {
		return nil, nil, err
	}
	slices.SortFunc(replies, func(a, c *database.Event) int {
		return a.Timestamp.Compare(c.Timestamp.Time)
	})
	return root, replies, nil
}

func (b *Backend) fetchThread(channelID ids.ChannelID, threadTS ids.ThreadTS) core.Msg {
	ctx := b.ctx()
	_, replies, err := b.threadEvents(ctx, id.RoomID(channelID), string(threadTS))
	if err != nil {
		return ui.ThreadRepliesLoadedMsg{ThreadTS: string(threadTS)}
	}
	items := b.convert(ctx, id.RoomID(channelID), replies)
	if items == nil {
		items = []messages.MessageItem{}
	}
	return ui.ThreadRepliesLoadedMsg{ThreadTS: string(threadTS), Replies: items}
}

func (b *Backend) threadCache(channelID ids.ChannelID, threadTS ids.ThreadTS) []core.MessageItem {
	ctx := b.ctx()
	root, replies, err := b.threadEvents(ctx, id.RoomID(channelID), string(threadTS))
	if err != nil {
		return nil
	}
	return b.convert(ctx, id.RoomID(channelID), append([]*database.Event{root}, replies...))
}

// ---------------------------------------------------------------------------
// sending

// slackMentionRe matches the <@USER> tokens the composer substitutes for
// picked mentions.
var slackMentionRe = regexp.MustCompile(`<@(@[^>\s]+:[^>\s]+)>`)

// prepareText converts composer markup into Markdown for hicli, returning
// the mentioned users.
func (b *Backend) prepareText(text string) (string, *event.Mentions) {
	mentions := &event.Mentions{}
	text = slackMentionRe.ReplaceAllStringFunc(text, func(m string) string {
		userID := id.UserID(slackMentionRe.FindStringSubmatch(m)[1])
		mentions.Add(userID)
		return fmt.Sprintf("[%s](%s)", b.displayName(userID), userID.URI().MatrixToURL())
	})
	for _, special := range []string{"<!here>", "<!channel>", "<!everyone>"} {
		if strings.Contains(text, special) {
			mentions.Room = true
			text = strings.ReplaceAll(text, special, "@room")
		}
	}
	// A leading slash is a command to hicli; sending text that merely
	// starts with one needs the escape.
	if strings.HasPrefix(text, "/") && !strings.HasPrefix(text, "/me ") && !strings.HasPrefix(text, "/notice ") {
		text = "/" + text
	}
	return text, mentions
}

func (b *Backend) sendText(ctx context.Context, roomID id.RoomID, text string, rel *event.RelatesTo) (messages.MessageItem, error) {
	body, mentions := b.prepareText(text)
	return b.sendBody(ctx, roomID, body, rel, mentions)
}

func (b *Backend) sendBody(ctx context.Context, roomID id.RoomID, body string, rel *event.RelatesTo, mentions *event.Mentions) (messages.MessageItem, error) {
	evt, err := b.sendAndWait(func() (*database.Event, error) {
		return b.cli.SendMessage(ctx, roomID, nil, nil, body, rel, mentions, nil)
	})
	if err != nil {
		return messages.MessageItem{}, err
	}
	items := b.convert(ctx, roomID, []*database.Event{evt})
	if len(items) == 0 {
		return messages.MessageItem{}, fmt.Errorf("sent event is not displayable")
	}
	return items[0], nil
}

func (b *Backend) sendMessage(channelID ids.ChannelID, text string) core.Msg {
	item, err := b.sendText(b.ctx(), id.RoomID(channelID), text, nil)
	if err != nil {
		return ui.MessageSendFailedMsg{ChannelID: string(channelID), Reason: err.Error()}
	}
	// Sending implies having read the room up to the sent message (the
	// server counts it so); move the TUI's read cursor there too, the way
	// Slack's channel_marked echo did, so the "new" divider doesn't sit
	// above your own message.
	b.emit(ui.ChannelMarkedRemoteMsg{ChannelID: string(channelID), TS: item.TS})
	return ui.MessageSentMsg{ChannelID: string(channelID), Message: item}
}

func (b *Backend) sendReply(channelID ids.ChannelID, threadTS ids.ThreadTS, text string, _ bool) core.Msg {
	ctx := b.ctx()
	roomID := id.RoomID(channelID)
	root, replies, err := b.threadEvents(ctx, roomID, string(threadTS))
	if err != nil {
		return ui.ThreadReplySendFailedMsg{ChannelID: string(channelID), ThreadTS: string(threadTS), Reason: err.Error()}
	}
	// Thread replies carry a fallback reply to the latest event in the
	// thread for clients without thread support.
	latest := root.ID
	if n := len(replies); n > 0 {
		latest = replies[n-1].ID
	}
	rel := (&event.RelatesTo{}).SetThread(root.ID, latest)
	item, err := b.sendText(ctx, roomID, text, rel)
	if err != nil {
		return ui.ThreadReplySendFailedMsg{ChannelID: string(channelID), ThreadTS: string(threadTS), Reason: err.Error()}
	}
	return ui.ThreadReplySentMsg{ChannelID: string(channelID), ThreadTS: string(threadTS), Message: item}
}

func (b *Backend) editMessage(channelID ids.ChannelID, ts ids.MessageTS, text string) core.Msg {
	ctx := b.ctx()
	roomID := id.RoomID(channelID)
	target, err := b.eventForTS(ctx, roomID, string(ts))
	if err == nil {
		body, mentions := b.prepareText(text)
		_, err = b.cli.SendMessage(ctx, roomID, nil, nil, body, (&event.RelatesTo{}).SetReplace(target.ID), mentions, nil)
	}
	return ui.MessageEditedMsg{ChannelID: string(channelID), TS: string(ts), Err: err}
}

func (b *Backend) deleteMessage(channelID ids.ChannelID, ts ids.MessageTS) core.Msg {
	ctx := b.ctx()
	roomID := id.RoomID(channelID)
	target, err := b.eventForTS(ctx, roomID, string(ts))
	if err == nil {
		_, err = b.cli.Client.RedactEvent(ctx, roomID, target.ID)
	}
	return ui.MessageDeletedMsg{ChannelID: string(channelID), TS: string(ts), Err: err}
}

func (b *Backend) addReaction(channelID ids.ChannelID, ts ids.MessageTS, emojiName string) error {
	ctx := b.ctx()
	roomID := id.RoomID(channelID)
	target, err := b.eventForTS(ctx, roomID, string(ts))
	if err != nil {
		return err
	}
	content := &event.ReactionEventContent{RelatesTo: event.RelatesTo{
		Type:    event.RelAnnotation,
		EventID: target.ID,
		Key:     reactionKey(emojiName),
	}}
	_, err = b.cli.Send(ctx, roomID, event.EventReaction, content, false, true)
	return err
}

func (b *Backend) removeReaction(channelID ids.ChannelID, ts ids.MessageTS, emojiName string) error {
	ctx := b.ctx()
	roomID := id.RoomID(channelID)
	target, err := b.eventForTS(ctx, roomID, string(ts))
	if err != nil {
		return err
	}
	res, err := b.cli.DB.Event.GetReactions(ctx, roomID, target.ID)
	if err != nil {
		return err
	}
	me := b.UserID()
	for _, evt := range res[target.ID].Events {
		if evt.Sender == me && evt.RedactedBy == "" && reactionName(reactionKeyOf(evt)) == emojiName {
			_, err = b.cli.Client.RedactEvent(ctx, roomID, evt.ID)
			return err
		}
	}
	return fmt.Errorf("no reaction to remove")
}

// typingSent throttles typing notifications to one per few seconds per room.
func (b *Backend) sendTyping(channelID string) {
	b.mu.Lock()
	if b.typingSent == nil {
		b.typingSent = map[id.RoomID]time.Time{}
	}
	roomID := id.RoomID(channelID)
	if time.Since(b.typingSent[roomID]) < 4*time.Second {
		b.mu.Unlock()
		return
	}
	b.typingSent[roomID] = time.Now()
	b.mu.Unlock()
	go func() {
		_ = b.cli.SetTyping(b.ctx(), roomID, 6*time.Second)
	}()
}

// openConversation opens (or creates) an encrypted DM with userIDs.
// Several users get an encrypted group DM.
func (b *Backend) profile(ctx context.Context, teamID, userID string) (core.UserProfile, error) {
	p := core.UserProfile{
		UserID:      userID,
		TeamID:      teamID,
		DisplayName: b.displayName(id.UserID(userID)),
	}
	if strings.HasPrefix(userID, "@") {
		if i := strings.IndexByte(userID, ':'); i > 1 {
			p.Handle = userID[1:i]
		} else {
			p.Handle = strings.TrimPrefix(userID, "@")
		}
	} else {
		p.Handle = userID
	}
	if p.DisplayName == "" {
		p.DisplayName = p.Handle
	}
	b.emitProfileStatus(ctx, userID)
	return p, nil
}

// emitProfileStatus fetches Matrix custom status (MSC profile field /
// presence status_msg) for userID and publishes it so the profile dialog
// shows it. A successful "no status" result clears a previously shown
// status; fetch errors leave the old value alone.
func (b *Backend) emitProfileStatus(ctx context.Context, userID string) {
	if b.cli == nil || b.cli.Client == nil || !strings.HasPrefix(userID, "@") {
		return
	}
	mxID := id.UserID(userID)
	var text, emojiShortcode string
	profileEmpty, profileOK := false, false

	// MSC4426-style profile field used by this client.
	var statusField struct {
		Text  string `json:"text"`
		Emoji string `json:"emoji"`
	}
	err := b.cli.Client.GetProfileField(ctx, mxID, "m.status", &statusField)
	if err == nil {
		profileOK = true
		text = strings.TrimSpace(statusField.Text)
		emojiShortcode = statusEmojiShortcode(statusField.Emoji)
		profileEmpty = text == "" && emojiShortcode == ""
	} else if isHTTPNotFound(err) {
		profileOK = true
		profileEmpty = true
	}

	if text != "" || emojiShortcode != "" {
		b.emit(ui.UserStatusChangeMsg{UserID: userID, Emoji: emojiShortcode, Text: text})
		return
	}

	presence, pErr := b.cli.Client.GetPresence(ctx, mxID)
	if pErr == nil {
		presenceText := strings.TrimSpace(presence.StatusMsg)
		if presenceText != "" {
			b.emit(ui.UserStatusChangeMsg{UserID: userID, Text: presenceText})
			return
		}
		if profileOK && profileEmpty {
			b.emit(ui.UserStatusChangeMsg{UserID: userID})
		}
		return
	}
	if isHTTPNotFound(pErr) {
		if profileOK && profileEmpty {
			b.emit(ui.UserStatusChangeMsg{UserID: userID})
		}
		return
	}
	// Neither source gave a usable result; keep the old value.
}

func statusEmojiShortcode(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if strings.HasPrefix(v, ":") && strings.HasSuffix(v, ":") {
		return v
	}
	// Glyph -> shortcode name.
	name := reactionName(v)
	if name != "" && name != v {
		return ":" + name + ":"
	}
	return ""
}

func isHTTPNotFound(err error) bool {
	var httpErr mautrix.HTTPError
	if errors.As(err, &httpErr) {
		return httpErr.IsStatus(404)
	}
	return false
}

func (b *Backend) openConversation(userIDs []string, requestID uint64) core.Cmd {
	return func() core.Msg {
		ctx := b.ctx()
		if len(userIDs) == 0 {
			return ui.NewMessageFailedMsg{RequestID: requestID, Err: fmt.Errorf("no recipients")}
		}
		invite := make([]id.UserID, len(userIDs))
		for i, u := range userIDs {
			invite[i] = id.UserID(u)
		}
		if len(invite) == 1 {
			b.mu.Lock()
			var existing id.RoomID
			for _, r := range b.rooms {
				if r.DMUserID != nil && *r.DMUserID == invite[0] && r.Tombstone == nil {
					existing = r.ID
					break
				}
			}
			b.mu.Unlock()
			if existing != "" {
				return ui.NewMessageOpenedMsg{ChannelID: string(existing), AlreadyOpen: true, UserIDs: userIDs, RequestID: requestID}
			}
		}
		resp, err := b.cli.Client.CreateRoom(ctx, &mautrix.ReqCreateRoom{
			Preset:   "trusted_private_chat",
			IsDirect: true,
			Invite:   invite,
			InitialState: []*event.Event{{
				Type:    event.StateEncryption,
				Content: event.Content{Parsed: &event.EncryptionEventContent{Algorithm: id.AlgorithmMegolmV1}},
			}},
		})
		if err != nil {
			return ui.NewMessageFailedMsg{RequestID: requestID, Err: err}
		}
		if len(invite) == 1 {
			if err := b.cli.ConvertToDM(ctx, resp.RoomID, invite[0]); err != nil {
				b.log.Warn().Err(err).Msg("marking new room as DM")
			}
		}
		// Wait for the room to arrive through sync so lookups (header
		// name, type) and the first send find it.
		for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); {
			if b.room(resp.RoomID) != nil {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		return ui.NewMessageOpenedMsg{ChannelID: string(resp.RoomID), UserIDs: userIDs, RequestID: requestID}
	}
}

func (b *Backend) permalink(ctx context.Context, channelID ids.ChannelID, ts ids.MessageTS, _ ids.ThreadTS) (string, error) {
	roomID := id.RoomID(string(channelID))
	if roomID == "" || ts == "" {
		return "", nil
	}
	evt, err := b.eventForTS(ctx, roomID, string(ts))
	if err != nil {
		return "", err
	}
	if evt == nil || evt.ID == "" {
		return "", nil
	}
	return "https://matrix.to/#/" + url.PathEscape(roomID.String()) + "/" + url.PathEscape(evt.ID.String()), nil
}

// setStarred implements the channel star port with Matrix room tags.
// The UI stamps the sequence number on the returned message.
func (b *Backend) setStarred(teamID ids.TeamID, channelID ids.ChannelID, starred bool) core.Cmd {
	roomID := id.RoomID(string(channelID))
	tid, cid := string(teamID), string(channelID)
	return func() core.Msg {
		err := b.setStarredRoom(b.ctx(), roomID, starred)
		return ui.ChannelStarSetMsg{
			TeamID:    tid,
			ChannelID: cid,
			Starred:   starred,
			Err:       err,
		}
	}
}

func (b *Backend) forwardMessage(ctx context.Context, _ string, sourceChannelID ids.ChannelID, ts ids.MessageTS, _ ids.ThreadTS, destinationChannelID ids.ChannelID) (core.ForwardResult, error) {
	sourceRoomID := id.RoomID(string(sourceChannelID))
	evt, err := b.eventForTS(ctx, sourceRoomID, string(ts))
	if err != nil {
		return core.ForwardResult{}, err
	}
	if evt == nil {
		return core.ForwardResult{}, fmt.Errorf("message not found")
	}
	content := parseMessage(evt)
	if content == nil || effectiveType(evt) != event.EventMessage.Type {
		return core.ForwardResult{}, fmt.Errorf("message has no forwardable content")
	}
	shown := content
	if evt.LastEditRowID != nil {
		if edit, err := b.cli.DB.Event.GetByRowID(ctx, *evt.LastEditRowID); err == nil && edit != nil && edit.Sender == evt.Sender {
			if ec := parseMessage(edit); ec != nil && ec.NewContent != nil {
				shown = ec.NewContent
			}
		}
	}
	c := *shown
	c.RemoveReplyFallback()
	body := c.Body
	if body == "" {
		body = c.FormattedBody
	}
	if body == "" {
		return core.ForwardResult{}, fmt.Errorf("message has no forwardable content")
	}
	// Send copied text as-is (no composer mention substitutions) so literal
	// <!here>/<!channel>/<!everyone> in the source do not notify the room.
	if strings.HasPrefix(body, "/") && !strings.HasPrefix(body, "/me ") && !strings.HasPrefix(body, "/notice ") {
		body = "/" + body
	}
	item, err := b.sendBody(ctx, id.RoomID(string(destinationChannelID)), body, nil, nil)
	if err != nil {
		return core.ForwardResult{}, err
	}
	return core.ForwardResult{TS: ids.MessageTS(item.TS)}, nil
}

// matrixPresence maps a slk presence action onto a Matrix presence
// state. Actions with no Matrix equivalent return false so callers make
// no request.
func matrixPresence(action core.PresenceAction) (event.Presence, bool) {
	switch action {
	case core.PresenceSetActive, core.PresenceEndDND:
		return event.PresenceOnline, true
	case core.PresenceSetAway, core.PresenceSnooze, core.PresenceCustomSnooze:
		return event.PresenceUnavailable, true
	case core.PresenceSetOffline:
		return event.PresenceOffline, true
	default:
		return "", false
	}
}

// setPresence mirrors the presence menu on the Matrix homeserver. It
// never blocks the UI thread: the request runs with its own deadline in
// a goroutine. Custom-status presets go through setCustomStatus, which
// is where Matrix carries status text.
func (b *Backend) setPresence(action core.PresenceAction, snoozeMinutes int) {
	if b.cli == nil || b.cli.Client == nil {
		return
	}
	switch action {
	case core.PresenceSetWFH:
		b.setCustomStatus("Working from home", ":house:", presencemenu.EndOfDay(time.Now()))
		return
	case core.PresenceSetVacation:
		b.setCustomStatus("On vacation", ":palm_tree:", 0)
		return
	}

	if action == core.PresenceClearStatus {
		status := ui.UserStatusChangeMsg{UserID: string(b.UserID())}
		b.setSelfStatus(status)
		b.statusMu.Lock()
		b.statusSeq++
		seq := b.statusSeq
		b.statusMu.Unlock()
		go func() {
			b.statusWriteMu.Lock()
			defer b.statusWriteMu.Unlock()
			b.statusMu.Lock()
			current := b.statusSeq
			presence := b.selfPresence
			b.statusMu.Unlock()
			if seq != current {
				return
			}
			b.emit(status)
			if presence == "" {
				presence = event.PresenceOnline
			}
			ctx, cancel := context.WithTimeout(b.ctx(), 10*time.Second)
			err := b.cli.Client.SetPresence(ctx, mautrix.ReqPresence{Presence: presence, StatusMsg: ""})
			cancel()
			if err != nil {
				b.log.Warn().Err(err).Msg("clearing Matrix status message")
			}
			ctx, cancel = context.WithTimeout(b.ctx(), 10*time.Second)
			err = b.cli.Client.DeleteProfileField(ctx, "m.status")
			cancel()
			if err != nil {
				b.log.Warn().Err(err).Msg("clearing Matrix profile status")
			}
		}()
		return
	}

	presence, ok := matrixPresence(action)
	if !ok {
		return
	}
	isSnooze := (action == core.PresenceSnooze || action == core.PresenceCustomSnooze) && snoozeMinutes > 0
	b.statusMu.Lock()
	if isSnooze {
		if !b.snoozing {
			b.preSnoozePresence = b.selfPresence
			b.snoozing = true
		}
	} else {
		if b.snoozing && action == core.PresenceEndDND && b.preSnoozePresence != "" {
			presence = b.preSnoozePresence
		}
		b.snoozing = false
		b.preSnoozePresence = ""
	}
	b.selfPresence = presence
	b.presenceSeq++
	seq := b.presenceSeq
	b.statusMu.Unlock()
	go func() {
		b.statusWriteMu.Lock()
		defer b.statusWriteMu.Unlock()
		b.statusMu.Lock()
		current := b.presenceSeq
		if seq != current {
			b.statusMu.Unlock()
			return
		}
		statusMsg, _ := matrixStatus(strings.TrimSpace(b.selfStatus.Text), statusGlyph(b.selfStatus.Emoji))
		b.statusMu.Unlock()
		ctx, cancel := context.WithTimeout(b.ctx(), 10*time.Second)
		defer cancel()
		if err := b.cli.Client.SetPresence(ctx, mautrix.ReqPresence{Presence: presence, StatusMsg: statusMsg}); err != nil {
			b.log.Warn().Err(err).Str("presence", string(presence)).Msg("setting Matrix presence")
		}
	}()

	if isSnooze {
		go func() {
			timer := time.NewTimer(time.Duration(snoozeMinutes) * time.Minute)
			defer timer.Stop()
			select {
			case <-timer.C:
			case <-b.ctx().Done():
				return
			}
			b.statusMu.Lock()
			if b.presenceSeq != seq {
				b.statusMu.Unlock()
				return
			}
			restore := b.preSnoozePresence
			if restore == "" {
				restore = event.PresenceOnline
			}
			b.selfPresence = restore
			b.snoozing = false
			b.preSnoozePresence = ""
			b.statusMu.Unlock()

			b.statusWriteMu.Lock()
			defer b.statusWriteMu.Unlock()
			b.statusMu.Lock()
			if b.presenceSeq != seq {
				b.statusMu.Unlock()
				return
			}
			statusMsg, _ := matrixStatus(strings.TrimSpace(b.selfStatus.Text), statusGlyph(b.selfStatus.Emoji))
			b.statusMu.Unlock()
			ctx, cancel := context.WithTimeout(b.ctx(), 10*time.Second)
			defer cancel()
			if err := b.cli.Client.SetPresence(ctx, mautrix.ReqPresence{Presence: restore, StatusMsg: statusMsg}); err != nil {
				b.log.Warn().Err(err).Msg("restoring Matrix presence after snooze")
			}
		}()
	}
}

// statusGlyph resolves a Slack-style shortcode with slk's existing
// emoji table. An unknown name is left out rather than drawn as literal
// :name: text in the status bar.
func statusGlyph(shortcode string) string {
	name := strings.Trim(strings.TrimSpace(shortcode), ":")
	if name == "" {
		return ""
	}
	if glyph, ok := emoji.ShortcodeGlyph(name); ok {
		return glyph
	}
	glyph := strings.TrimSpace(emoji.Sprint(":" + name + ":"))
	if glyph == ":"+name+":" {
		return ""
	}
	return glyph
}

// matrixStatus composes the legacy status_msg and the MSC4426
// m.status profile field. The field requires both text and emoji;
// a partial status stays only in status_msg.
func matrixStatus(text, glyph string) (string, map[string]string) {
	switch {
	case text == "" && glyph == "":
		return "", nil
	case text == "":
		return glyph, nil
	case glyph == "":
		return text, nil
	default:
		return glyph + " " + text, map[string]string{"text": text, "emoji": glyph}
	}
}

func (b *Backend) setSelfStatus(msg ui.UserStatusChangeMsg) {
	b.statusMu.Lock()
	b.selfStatus = msg
	b.statusMu.Unlock()
}

func (b *Backend) selfStatusSnapshot() (ui.UserStatusChangeMsg, bool) {
	b.statusMu.Lock()
	msg := b.selfStatus
	b.statusMu.Unlock()
	if msg.UserID == "" {
		return ui.UserStatusChangeMsg{}, false
	}
	return msg, true
}

// setCustomStatus publishes a Matrix status. The local echo is
// immediate, as in the Slack engine; homeserver writes run in the
// background and are serialized so an older write cannot win.
func (b *Backend) setCustomStatus(text, shortcode string, expiration int64) {
	if b.cli == nil || b.cli.Client == nil {
		return
	}
	text = strings.TrimSpace(text)
	glyph := statusGlyph(shortcode)
	msg, fields := matrixStatus(text, glyph)

	var expires time.Time
	if expiration > 0 {
		expires = time.Unix(expiration, 0)
	}
	status := ui.UserStatusChangeMsg{
		UserID:  string(b.UserID()),
		Emoji:   shortcode,
		Text:    text,
		Expires: expires,
	}
	b.setSelfStatus(status)

	b.statusMu.Lock()
	b.statusSeq++
	seq := b.statusSeq
	b.statusMu.Unlock()
	go func() {
		b.statusWriteMu.Lock()
		defer b.statusWriteMu.Unlock()
		b.statusMu.Lock()
		current := b.statusSeq
		if seq != current {
			b.statusMu.Unlock()
			return
		}
		presence := b.selfPresence
		b.statusMu.Unlock()
		if presence == "" {
			presence = event.PresenceOnline
		}
		b.emit(status)
		ctx, cancel := context.WithTimeout(b.ctx(), 10*time.Second)
		err := b.cli.Client.SetPresence(ctx, mautrix.ReqPresence{Presence: presence, StatusMsg: msg})
		cancel()
		if err != nil {
			b.log.Warn().Err(err).Msg("setting Matrix status message")
		}
		ctx, cancel = context.WithTimeout(b.ctx(), 10*time.Second)
		if fields == nil {
			err = b.cli.Client.DeleteProfileField(ctx, "m.status")
		} else {
			err = b.cli.Client.SetProfileField(ctx, "m.status", fields)
		}
		cancel()
		if err != nil {
			b.log.Warn().Err(err).Msg("setting Matrix profile status")
		}
	}()

	if expiration > 0 {
		go func() {
			delay := time.Until(expires)
			if delay < 0 {
				delay = 0
			}
			timer := time.NewTimer(delay)
			defer timer.Stop()
			select {
			case <-timer.C:
			case <-b.ctx().Done():
				return
			}
			b.statusMu.Lock()
			if b.statusSeq != seq {
				b.statusMu.Unlock()
				return
			}
			b.statusSeq++
			clearSeq := b.statusSeq
			b.selfStatus = ui.UserStatusChangeMsg{UserID: string(b.UserID())}
			b.statusMu.Unlock()
			b.emit(ui.UserStatusChangeMsg{UserID: string(b.UserID())})

			b.statusWriteMu.Lock()
			defer b.statusWriteMu.Unlock()
			b.statusMu.Lock()
			current := b.statusSeq
			if clearSeq != current {
				b.statusMu.Unlock()
				return
			}
			presence := b.selfPresence
			b.statusMu.Unlock()
			if presence == "" {
				presence = event.PresenceOnline
			}
			ctx, cancel := context.WithTimeout(b.ctx(), 10*time.Second)
			err := b.cli.Client.SetPresence(ctx, mautrix.ReqPresence{Presence: presence, StatusMsg: ""})
			cancel()
			if err != nil {
				b.log.Warn().Err(err).Msg("clearing expired Matrix status message")
			}
			ctx, cancel = context.WithTimeout(b.ctx(), 10*time.Second)
			err = b.cli.Client.DeleteProfileField(ctx, "m.status")
			cancel()
			if err != nil {
				b.log.Warn().Err(err).Msg("clearing expired Matrix profile status")
			}
		}()
	}
}
