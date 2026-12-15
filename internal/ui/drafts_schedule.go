package ui

import (
	"context"
	"errors"
	"regexp"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/core"
)

// scheduleFlight is one Schedule call whose result has not been applied.
// done is buffered so the command can publish the result and return even
// when shutdown is not waiting yet.
type scheduleFlight struct {
	text string
	done chan draftScheduledMsg
}

const (
	scheduleUsage      = "Usage: :schedule <RFC3339 time>"
	scheduleNeedsDraft = "Scheduling needs a text draft for a sendable conversation"
	schedulePending    = "Scheduling is already in progress"
	scheduleFuture     = "Choose a time in the future"
	scheduleSyncOff    = "Draft sync is off ([compose] sync_drafts)"
	scheduleChanged    = "Draft or destination changed; reopen :schedule"
)

// time.Parse alone also accepts non-RFC3339 offsets and fractions of a
// second. Slack's scheduled delivery time is a whole Unix second.
var scheduleTimestamp = regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.0+)?(Z|[+-]([01]\d|2[0-3]):[0-5]\d)$`)

type draftScheduleTarget struct {
	key       core.DraftKey
	text      string
	broadcast bool
}

func cmdSchedule(a *App, args commandArgs) tea.Cmd {
	if a.draftSvc == nil {
		return toastWithClear(a, scheduleSyncOff, 3*time.Second)
	}
	if len(args.Fields) == 0 {
		target, problem := a.scheduleTarget()
		if problem != "" {
			return toastWithClear(a, problem, 4*time.Second)
		}
		a.openSchedulePicker(target)
		return nil
	}
	if len(args.Fields) != 1 || !scheduleTimestamp.MatchString(args.Fields[0]) {
		return toastWithClear(a, scheduleUsage, 4*time.Second)
	}
	at, err := time.Parse(time.RFC3339, args.Fields[0])
	if err != nil {
		return toastWithClear(a, scheduleUsage, 4*time.Second)
	}
	cmd, problem := a.queueSchedule(at, nil)
	if problem != "" {
		if problem == scheduleFuture {
			problem = scheduleUsage
		}
		return toastWithClear(a, problem, 4*time.Second)
	}
	return cmd
}

func (a *App) scheduleTarget() (draftScheduleTarget, string) {
	if a.draftSvc == nil {
		return draftScheduleTarget{}, scheduleSyncOff
	}
	c := a.activeComposer()
	key := core.DraftKey{TeamID: a.activeTeamID}
	channelDrawn, threadDrawn := a.contentPanesDrawn()
	switch {
	case a.focusedPanel == PanelThread && threadDrawn:
		key.ChannelID, key.ThreadTS = a.threadPanel.ChannelID(), a.threadPanel.ThreadTS()
	case a.focusedPanel == PanelMessages && channelDrawn && a.view == ViewChannels && !a.composeDisabled:
		key.ChannelID = a.activeChannelID
	}
	text, visible := c.SlotText(key.TeamID, key.ChannelID, key.ThreadTS)
	if key.TeamID == "" || key.ChannelID == "" || !visible || draftText(text) == "" || a.sendBlockedReason(key.ChannelID) != "" ||
		a.editing.IsActive() || c.EditingExternally() || c.HasAttachments() || a.compose.Uploading() || a.threadCompose.Uploading() {
		return draftScheduleTarget{}, scheduleNeedsDraft
	}
	if a.drafts.scheduling[key] {
		return draftScheduleTarget{}, schedulePending
	}
	return draftScheduleTarget{key: key, text: text, broadcast: key.ThreadTS != "" && c.Broadcast()}, ""
}

// queueSchedule snapshots the validated destination and draft before returning
// the async write. The picker may only send the draft it originally showed.
func (a *App) queueSchedule(at time.Time, expected *draftScheduleTarget) (tea.Cmd, string) {
	if at.Unix() <= a.now().Unix() {
		return nil, scheduleFuture
	}
	target, problem := a.scheduleTarget()
	if problem != "" {
		return nil, problem
	}
	if expected != nil && target != *expected {
		return nil, scheduleChanged
	}
	key, text, broadcast := target.key, target.text, target.broadcast
	wire := a.composerFor(key.ThreadTS).TranslateMentionsForSend(text)
	svc := a.draftSvc
	a.drafts.scheduling[key] = true
	done := make(chan draftScheduledMsg, 1)
	a.drafts.flights[key] = scheduleFlight{text: text, done: done}
	return func() tea.Msg {
		dr, err := svc.Schedule(key, wire, at, broadcast)
		if err == nil && dr.Text == "" {
			dr.Text = wire
		}
		msg := draftScheduledMsg{key: key, text: text, draft: dr, err: err}
		done <- msg
		return msg
	}, ""
}

// FinishPendingSchedules applies schedule results that finished after the
// UI stopped, before the quit flush. A confirmed schedule then clears its
// composer text and leaves cleanup for UnsyncedDrafts, instead of the
// flush saving that text a second time.
func (a *App) FinishPendingSchedules(ctx context.Context) {
	if a == nil || a.drafts == nil {
		return
	}
	for key, flight := range a.drafts.flights {
		select {
		case msg := <-flight.done:
			delete(a.drafts.flights, key)
			a.applyDraftScheduled(msg)
		case <-ctx.Done():
			return
		}
	}
}

func (a *App) reduceDraftScheduled(m draftScheduledMsg) tea.Cmd {
	delete(a.drafts.flights, m.key)
	if !a.applyDraftScheduled(m) {
		var refused *core.DraftScheduleRefusedError
		if errors.As(m.err, &refused) {
			return toastWithClear(a, "Slack refused scheduling: "+refused.Code, 4*time.Second)
		}
		return toastWithClear(a, "Could not confirm scheduling; check Drafts before retrying", 5*time.Second)
	}
	when := m.draft.Scheduled.Local().Format("Jan 2 " + scheduleClockLayout() + " MST (UTC-07:00)")
	return tea.Batch(a.loadDraftsCmd(m.key.TeamID), toastWithClear(a, "Scheduled for "+when, 4*time.Second))
}

// applyDraftScheduled records a schedule result. It reports false when
// Slack did not confirm the schedule, leaving the composer text in place.
func (a *App) applyDraftScheduled(m draftScheduledMsg) bool {
	delete(a.drafts.scheduling, m.key)
	if m.err != nil {
		return false
	}
	k := m.key
	c := a.composerFor(k.ThreadTS)
	if text, visible := c.SlotText(k.TeamID, k.ChannelID, k.ThreadTS); text == m.text && !a.draftStashed(k.ThreadTS, visible) {
		a.drafts.beginScheduledCleanup(k, m.draft)
		c.ClearSlot(k.TeamID, k.ChannelID, k.ThreadTS)
		if visible && k.ThreadTS != "" {
			// A confirmed schedule consumes the visible reply's one-send toggle.
			c.SetBroadcast(false)
		}
	}
	a.drafts.touch(k)
	a.drafts.upsertRow(m.draft)
	if k.TeamID == a.activeTeamID {
		a.draftRowsChanged()
	}
	return true
}

func (d *draftSync) beginScheduledCleanup(key core.DraftKey, scheduled core.Draft) {
	if _, pending := d.cleanup[key]; pending && d.inflight[key] == "" {
		return
	}
	_, saving := d.inflight[key]
	_, failed := d.retry[key]
	synced := d.synced[key] != ""
	if !synced && !saving && !failed && !d.unknown[key] {
		return
	}
	target := core.DraftCleanup{ScheduledID: scheduled.ID}
	if src := d.source[key]; !src.listOnly {
		target.ObservedID, target.ObservedRevision = src.id, src.revision
	}
	d.cleanup[key] = scheduledCleanup{target: target, text: scheduled.Text}
	delete(d.synced, key)
	delete(d.source, key)
	delete(d.observed, key)
	// A save already holding the engine lock can settle. A queued one must
	// not recreate the old text after a quit flush has cleaned up the slot.
	d.genPtr(key).Add(1)
	delete(d.retry, key)
	d.removeRowsFor(key)
}
