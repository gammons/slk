package core

import (
	"errors"
	"time"
)

// DraftKey names a conversation's composer: a channel or DM, or a thread
// in one when ThreadTS is set. compose.Model keys its slots the same way.
type DraftKey struct {
	TeamID    string
	ChannelID string
	ThreadTS  string
}

// Draft is one of the user's active Slack drafts.
type Draft struct {
	ID string
	// Key is the draft's conversation; ChannelID is "" when the draft
	// has no single recipient (a "New message" draft).
	Key DraftKey
	// Text is the composer markdown, mentions in wire form (<@U…>).
	Text    string
	Updated time.Time
	// Revision is Slack's full last_updated_ts, including its fractional part.
	Revision string
	// Scheduled is when Slack will send it; zero unless scheduled.
	Scheduled time.Time
	FileCount int
	// Saved is Slack's is_from_composer: a draft kept with "Save as
	// draft", or started in "New message". Never a composer's text.
	Saved bool
}

// Writable reports a draft slk restores into a composer and overwrites:
// a conversation's composer text, unscheduled, without files.
func (d Draft) Writable() bool {
	return !d.Saved && d.Key.ChannelID != "" && d.Scheduled.IsZero() && d.FileCount == 0
}

// DraftSaveResult is a save's answer. Replaced reports that a newer
// draft from another device was overwritten.
type DraftSaveResult struct {
	Draft    Draft
	Replaced bool
}

// DraftChange is a slot to flush on quit. Text is wire form. Empty text
// means discard, scoped to the scheduled autosave when Cleanup is set.
// A newer nonempty draft supersedes the pending cleanup.
type DraftChange struct {
	Key     DraftKey
	Text    string
	Edited  time.Time
	Cleanup *DraftCleanup
}

// DraftCleanup scopes post-schedule reconciliation to the attached autosave.
// The observed revision is the one restored into the composer, if any.
type DraftCleanup struct {
	ScheduledID      string
	ObservedID       string
	ObservedRevision string
	// Current is checked under the destination lock, just like Save's
	// guard. Nil for cleanup owned by the quit flush.
	Current func() bool
}

// ErrDraftHandsOff is Save's answer when the conversation's Slack draft is
// one slk won't overwrite (scheduled, with files, or a deleted draft
// still holding the slot).
var ErrDraftHandsOff = errors.New("slack already has a draft here that slk won't overwrite")

// ErrDraftStale means a queued save or cleanup lost its generation
// before taking the destination lock. No API call was made.
var ErrDraftStale = errors.New("draft save no longer current")

// DraftScheduleRefusedError means Slack rejected the scheduled delivery with Code.
// Other scheduling errors can leave it unknown whether Slack queued the draft.
type DraftScheduleRefusedError struct{ Code string }

func (e *DraftScheduleRefusedError) Error() string { return e.Code }
