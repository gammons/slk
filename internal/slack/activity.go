package slackclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/debuglog"
	"github.com/gammons/slk/internal/ids"
)

// activityFeedTypes is the full set of activity item types slk requests
// from the internal activity.feed endpoint — the same list the official
// web client sends when bootstrapping its 🔔 Activity view.
const activityFeedTypes = "at_user,at_user_group,at_channel,at_everyone,keyword,thread_v2,message_reaction,bot_dm_bundle,dm,unjoined_channel_mention,channel,saved_reminder,list_user_mentioned"

// ActivityItem is one flattened activity.feed entry. Declared in
// internal/core, which the TUI shares with this client.
type ActivityItem = core.ActivityItem

// ActivityFeedResult is one page of activity items plus the cursor for
// the next page (empty when there are no more pages).
type ActivityFeedResult struct {
	Items      []ActivityItem
	NextCursor string
}

// activityFeedResponse mirrors the activity.feed JSON envelope. Parsed
// leniently: every field is optional and unknown fields are ignored.
type activityFeedResponse struct {
	OK               bool                 `json:"ok"`
	Error            string               `json:"error"`
	Items            []json.RawMessage    `json:"items"`
	ResponseMetadata activityRespMetadata `json:"response_metadata"`
}

type activityRespMetadata struct {
	NextCursor string `json:"next_cursor"`
}

// rawActivityItem mirrors a single item. The nested `item` object's
// shape differs by `item.type`; we decode a superset and pick per type.
type rawActivityItem struct {
	IsUnread bool             `json:"is_unread"`
	IsBot    bool             `json:"is_bot"`
	FeedTS   string           `json:"feed_ts"`
	Key      string           `json:"key"`
	Item     rawActivityInner `json:"item"`
}

type rawActivityInner struct {
	Type       string               `json:"type"`
	Message    *rawActivityMessage  `json:"message"`
	Reaction   *rawActivityReaction `json:"reaction"`
	BundleInfo *rawActivityBundle   `json:"bundle_info"`

	SavedReminder *rawSavedReminder `json:"saved_reminder_payload"`
}

// rawSavedReminder is a saved_reminder item's payload: the saved item
// and its due time. No observed reminder points at a message.
type rawSavedReminder struct {
	ItemType string `json:"item_type"`
}

type rawActivityMessage struct {
	TS           string `json:"ts"`
	Channel      string `json:"channel"`
	AuthorUserID string `json:"author_user_id"`
	ThreadTS     string `json:"thread_ts"`
}

type rawActivityReaction struct {
	User string `json:"user"`
	Name string `json:"name"`
}

type rawActivityBundle struct {
	UnreadCount int                `json:"unread_count"`
	Payload     rawActivityPayload `json:"payload"`
}

type rawActivityPayload struct {
	ThreadEntry  *rawThreadEntry     `json:"thread_entry"`
	DMEntry      *rawLatestEntry     `json:"dm_entry"`
	ChannelEntry *rawLatestEntry     `json:"channel_entry"`
	Message      *rawActivityMessage `json:"message"`
}

type rawThreadEntry struct {
	ChannelID string `json:"channel_id"`
	ThreadTS  string `json:"thread_ts"`
	LatestTS  string `json:"latest_ts"`
}

// rawLatestEntry is the shape shared by the dm_entry and channel_entry
// bundle payloads: a pointer to the conversation's newest message.
type rawLatestEntry struct {
	LatestMessage *rawActivityMessage `json:"latest_message"`
}

// GetActivityFeed fetches one page of the workspace's 🔔 Activity feed
// via Slack's internal activity.feed endpoint (the same call the
// official web client makes for its Activity view). Returns the
// flattened items plus the next-page cursor. Pass the previous result's
// NextCursor to page forward; unreadOnly toggles the server-side
// read/unread filter.
//
// Parses leniently: every field is optional, unknown fields are ignored,
// and a single malformed item is skipped rather than failing the page.
//
// Returns (zero, err) on network failure or ok=false JSON, mirroring
// callListThreadSubscriptions / ListThreadSubscriptions.
func (c *Client) GetActivityFeed(ctx context.Context, limit int, cursor string, unreadOnly bool) (ActivityFeedResult, error) {
	body, err := c.callActivityFeed(ctx, limit, cursor, unreadOnly)
	if err != nil {
		return ActivityFeedResult{}, err
	}
	return parseActivityFeed(body)
}

func (c *Client) callActivityFeed(ctx context.Context, limit int, cursor string, unreadOnly bool) ([]byte, error) {
	form := url.Values{}
	form.Set("limit", strconv.Itoa(limit))
	form.Set("types", activityFeedTypes)
	form.Set("mode", "chrono_v1")
	form.Set("archive_only", "false")
	form.Set("unread_only", strconv.FormatBool(unreadOnly))
	form.Set("priority_only", "false")
	form.Set("exclude_automations", "false")
	if cursor != "" {
		form.Set("cursor", cursor)
	}
	return c.postForm(ctx, "activity.feed", form)
}

// parseActivityFeed decodes an activity.feed response body into a
// flattened result. Split out from GetActivityFeed so tests can exercise
// the raw→ActivityItem mapping against the committed fixture without a
// network round-trip.
func parseActivityFeed(body []byte) (ActivityFeedResult, error) {
	var resp activityFeedResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return ActivityFeedResult{}, fmt.Errorf("parsing activity.feed: %w (body=%s)", err, truncateForLog(body))
	}
	if !resp.OK {
		return ActivityFeedResult{}, fmt.Errorf("activity.feed: %s (body=%s)", resp.Error, truncateForLog(body))
	}

	items := make([]ActivityItem, 0, len(resp.Items))
	for _, rawJSON := range resp.Items {
		// Decode each item independently so one malformed entry can't
		// abort the whole page. Slack's internal endpoints occasionally
		// return an unexpected JSON type for a field (e.g. false where an
		// object is expected); such an item is skipped, not fatal.
		var raw rawActivityItem
		if err := json.Unmarshal(rawJSON, &raw); err != nil {
			debuglog.General("activity.feed: skipping unparseable item: %v", err)
			continue
		}
		item := flattenActivityItem(raw)
		if item.ChannelID == "" && item.Type != "saved_reminder" {
			// No conversation to open (issue #285). Saved reminders
			// never have one; anything else is an unrecognised type, or
			// a known one in a shape flattenActivityItem does not
			// expect, and is only diagnosable from the raw JSON.
			debuglog.General("activity.feed: item with no channel ref type=%q key=%q is_unread=%v raw=%s",
				raw.Item.Type, raw.Key, raw.IsUnread, rawJSON)
		}
		items = append(items, item)
	}
	return ActivityFeedResult{
		Items:      items,
		NextCursor: resp.ResponseMetadata.NextCursor,
	}, nil
}

// flattenActivityItem maps one raw item to the UI-friendly ActivityItem
// via a switch on item.type. Extraction is best-effort: an unrecognized
// or partial item still yields Key/Type/IsUnread/FeedTS so it never fails
// the page.
func flattenActivityItem(raw rawActivityItem) ActivityItem {
	out := ActivityItem{
		Key:      raw.Key,
		Type:     raw.Item.Type,
		IsUnread: raw.IsUnread,
		IsBot:    raw.IsBot,
		FeedTS:   raw.FeedTS,
	}

	switch raw.Item.Type {
	case "at_user", "at_user_group", "at_channel", "at_everyone",
		"keyword", "list_user_mentioned", "unjoined_channel_mention":
		// A mention — reference lives in item.message.
		if m := raw.Item.Message; m != nil {
			out.ChannelID = m.Channel
			out.TS = m.TS
			out.ThreadTS = m.ThreadTS
			out.AuthorID = m.AuthorUserID
		}
	case "message_reaction":
		if m := raw.Item.Message; m != nil {
			out.ChannelID = m.Channel
			out.TS = m.TS
			out.ThreadTS = m.ThreadTS
		}
		if r := raw.Item.Reaction; r != nil {
			out.Reaction = r.Name
			out.AuthorID = r.User
		}
	case "thread_v2":
		if te := payloadThreadEntry(raw.Item.BundleInfo); te != nil {
			out.ChannelID = te.ChannelID
			out.ThreadTS = te.ThreadTS
			out.TS = te.LatestTS
		}
	case "dm":
		if de := payloadDMEntry(raw.Item.BundleInfo); de != nil && de.LatestMessage != nil {
			out.ChannelID = de.LatestMessage.Channel
			out.TS = de.LatestMessage.TS
		}
	case "channel":
		if ce := payloadChannelEntry(raw.Item.BundleInfo); ce != nil && ce.LatestMessage != nil {
			out.ChannelID = ce.LatestMessage.Channel
			out.TS = ce.LatestMessage.TS
		}
	case "bot_dm_bundle":
		if m := payloadMessage(raw.Item.BundleInfo); m != nil {
			out.ChannelID = m.Channel
			out.TS = m.TS
		}
	case "saved_reminder":
		// A reminder from Slack's Later list. There is no conversation
		// to open, so ChannelID and TS stay empty.
		if r := raw.Item.SavedReminder; r != nil {
			out.Subtype = r.ItemType
		}
	default:
		// Unknown type: best-effort channel/ts if a message is present,
		// but never error the whole page on one weird item.
		if m := raw.Item.Message; m != nil {
			out.ChannelID = m.Channel
			out.TS = m.TS
			out.ThreadTS = m.ThreadTS
			out.AuthorID = m.AuthorUserID
		}
		if raw.Item.Type == "" {
			debuglog.Backfill("GetActivityFeed: item %q has empty type", raw.Key)
		}
	}
	return out
}

func payloadThreadEntry(b *rawActivityBundle) *rawThreadEntry {
	if b == nil {
		return nil
	}
	return b.Payload.ThreadEntry
}

func payloadDMEntry(b *rawActivityBundle) *rawLatestEntry {
	if b == nil {
		return nil
	}
	return b.Payload.DMEntry
}

func payloadChannelEntry(b *rawActivityBundle) *rawLatestEntry {
	if b == nil {
		return nil
	}
	return b.Payload.ChannelEntry
}

func payloadMessage(b *rawActivityBundle) *rawActivityMessage {
	if b == nil {
		return nil
	}
	return b.Payload.Message
}

// ActivityMessage is a hydrated message body for one activity ref.
// Declared in internal/core, which the TUI shares with this client.
type ActivityMessage = core.ActivityMessage

type rawChannelMessages struct {
	Messages []rawListedMessage `json:"messages"`
}

type rawListedMessage struct {
	TS       string `json:"ts"`
	User     string `json:"user"`
	Text     string `json:"text"`
	ThreadTS string `json:"thread_ts"`
	Subtype  string `json:"subtype"`
}

type messageIDsGroup struct {
	Channel    string   `json:"channel"`
	Timestamps []string `json:"timestamps"`
}

// activityMessagesBatch is the most channels one messages.list call
// names. Slack rejects larger requests with too_many_channels. The limit
// is undocumented: a live workspace accepted 9 channels and rejected 39.
// A batch that is still rejected is split in half and retried, so the
// exact figure does not have to be right.
const activityMessagesBatch = 8

var errTooManyChannels = errors.New("messages.list: too_many_channels")

// GetActivityMessages hydrates message bodies for a set of (channel, ts)
// refs via Slack's internal messages.list endpoint (the same batch call
// the web client uses to fill the Activity feed's previews). refs maps a
// channel ID to the message timestamps wanted in that channel. The result
// is keyed by core.ActivityMsgKey(channel, ts); refs the server doesn't return
// are simply absent (callers render a ref-only row until — or if — a body
// arrives). Parses leniently and never errors on a single missing message.
//
// The refs are fetched in batches of at most activityMessagesBatch
// channels. A batch that fails is skipped; an error is returned only when
// no batch succeeded.
func (c *Client) GetActivityMessages(ctx context.Context, refs map[string][]string) (map[string]ActivityMessage, error) {
	channels := make([]string, 0, len(refs))
	for ch, tss := range refs {
		if ch != "" && len(tss) > 0 {
			channels = append(channels, ch)
		}
	}
	slices.Sort(channels)

	var batches [][]messageIDsGroup
	for start := 0; start < len(channels); start += activityMessagesBatch {
		end := min(start+activityMessagesBatch, len(channels))
		batch := make([]messageIDsGroup, 0, end-start)
		for _, ch := range channels[start:end] {
			batch = append(batch, messageIDsGroup{Channel: ch, Timestamps: refs[ch]})
		}
		batches = append(batches, batch)
	}
	return c.fetchMessageBatches(ctx, batches)
}

// fetchMessageBatches fetches each batch and merges the bodies. It
// returns an error only if every batch failed.
func (c *Client) fetchMessageBatches(ctx context.Context, batches [][]messageIDsGroup) (map[string]ActivityMessage, error) {
	out := map[string]ActivityMessage{}
	var firstErr error
	succeeded := false
	for _, batch := range batches {
		bodies, err := c.fetchMessageBatch(ctx, batch)
		if err != nil {
			debuglog.General("messages.list: batch of %d channels failed: %v", len(batch), err)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		succeeded = true
		maps.Copy(out, bodies)
	}
	if !succeeded && firstErr != nil {
		return nil, firstErr
	}
	return out, nil
}

// fetchMessageBatch makes one messages.list call, splitting the batch in
// half while Slack rejects it as too_many_channels.
func (c *Client) fetchMessageBatch(ctx context.Context, groups []messageIDsGroup) (map[string]ActivityMessage, error) {
	bodies, err := c.callMessagesList(ctx, groups)
	if errors.Is(err, errTooManyChannels) && len(groups) > 1 {
		mid := len(groups) / 2
		return c.fetchMessageBatches(ctx, [][]messageIDsGroup{groups[:mid], groups[mid:]})
	}
	return bodies, err
}

func (c *Client) callMessagesList(ctx context.Context, groups []messageIDsGroup) (map[string]ActivityMessage, error) {
	idsJSON, err := json.Marshal(groups)
	if err != nil {
		return nil, fmt.Errorf("marshaling messages.list ids: %w", err)
	}
	form := url.Values{}
	form.Set("message_ids", string(idsJSON))
	form.Set("org_wide_aware", "true")
	form.Set("cached_latest_updates", "{}")

	body, err := c.postForm(ctx, "messages.list", form)
	if err != nil {
		return nil, err
	}
	return parseActivityMessages(body)
}

// parseActivityMessages decodes a messages.list response into a body map
// keyed by core.ActivityMsgKey(channel, ts). Split out from GetActivityMessages
// so tests can exercise the mapping against a fixture without a network
// call (mirrors parseActivityFeed).
//
// Parses leniently, matching the internal-endpoint convention: each
// channel and each message is decoded independently, so one entry of an
// unexpected JSON type is skipped rather than failing the whole page.
func parseActivityMessages(body []byte) (map[string]ActivityMessage, error) {
	var env struct {
		OK           bool                       `json:"ok"`
		Error        string                     `json:"error"`
		MessagesData map[string]json.RawMessage `json:"messages_data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("parsing messages.list: %w (body=%s)", err, truncateForLog(body))
	}
	if !env.OK {
		if env.Error == "too_many_channels" {
			return nil, errTooManyChannels
		}
		return nil, fmt.Errorf("messages.list: %s (body=%s)", env.Error, truncateForLog(body))
	}
	out := make(map[string]ActivityMessage)
	for ch, rawCh := range env.MessagesData {
		var cm rawChannelMessages
		if err := json.Unmarshal(rawCh, &cm); err != nil {
			debuglog.General("messages.list: skipping unparseable channel %s: %v", ch, err)
			continue
		}
		for _, msg := range cm.Messages {
			if msg.TS == "" {
				continue
			}
			out[core.ActivityMsgKey(ch, msg.TS)] = ActivityMessage{
				Text:     msg.Text,
				UserID:   msg.User,
				ThreadTS: ids.ThreadTS(msg.ThreadTS),
				Deleted:  msg.Subtype == "tombstone" || msg.Subtype == "message_deleted",
			}
		}
	}
	return out, nil
}

// activityReadEntry is one item in an activity.markRead / markUnread
// request. Slack requires all three fields.
type activityReadEntry struct {
	Type   string `json:"type"`
	Key    string `json:"key"`
	FeedTS string `json:"feed_ts"`
}

// SetActivityRead marks one Activity item read or unread via Slack's
// internal activity.markRead / activity.markUnread, the calls behind the
// web client's "Mark as read/unread". Every feed item carries the type,
// key and feed_ts they need, so this works for items slk cannot open.
// ok:false is an error carrying Slack's error string.
func (c *Client) SetActivityRead(ctx context.Context, itemType, key, feedTS string, read bool) error {
	method := "activity.markUnread"
	if read {
		method = "activity.markRead"
	}
	entries, err := json.Marshal([]activityReadEntry{{Type: itemType, Key: key, FeedTS: feedTS}})
	if err != nil {
		return fmt.Errorf("marshaling %s entries: %w", method, err)
	}
	raw, err := c.postForm(ctx, method, url.Values{"entries": {string(entries)}})
	if err != nil {
		return err
	}
	return parseOKResponse(method, raw)
}

// ClearActivity takes one item off the Activity feed via Slack's internal
// activity.archive, the call behind the official clients' "Clear". Slack
// keeps the item under its "Cleared notifications" filter. feedTS goes in
// a field Slack calls ts here, not feed_ts as in activity.markRead.
func (c *Client) ClearActivity(ctx context.Context, itemType, key, feedTS string) error {
	const method = "activity.archive"
	raw, err := c.postForm(ctx, method, url.Values{
		"type": {itemType},
		"key":  {key},
		"ts":   {feedTS},
	})
	if err != nil {
		return err
	}
	return parseOKResponse(method, raw)
}
