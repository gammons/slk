package ui

import (
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ids"
	"github.com/gammons/slk/internal/slackurl"
	"github.com/gammons/slk/internal/ui/itemlist"
)

const (
	todoUnavailable = "Slack to-dos are unavailable here"
	todoEmpty       = "No message to-dos"
	todoFooter      = "Enter Open · c Complete · d Cancel · Esc Close"
)

type todoDialog struct {
	list            itemlist.Model
	items           []core.TodoItem
	rows            []itemlist.Row
	seq             uint64
	loadSeq         uint64
	loading         bool
	removePromptSeq uint64
	pending         map[todoTarget]bool
	// A confirmed write from an earlier opening blocks new writes to its
	// row until a server read reconciles it, even if the read fails.
	stale map[core.TodoRef]bool
	// A completion in this opening is applied immediately. A load already
	// in flight when it completed must not undo it.
	completedWhileLoading map[core.TodoRef]bool
}

func newTodoDialog() todoDialog {
	return todoDialog{list: itemlist.New("Slack to-dos", todoEmpty, todoFooter)}
}

func (d *todoDialog) close() {
	d.list.Close()
	d.list.SetRows(nil)
	d.items, d.rows = nil, nil
	d.loading = false
	d.stale, d.completedWhileLoading = nil, nil
}

func (a *App) ownsTodoRemovePrompt() bool {
	seq := a.todos.removePromptSeq
	return seq != 0 && seq == a.confirmPromptSeq
}

// invalidateTodos also covers a confirmed removal whose confirmation message
// is still queued: switching away and back never restores its old scope.
func (a *App) invalidateTodos() {
	a.todos.seq++
	if p := a.pendingLinkNav; p != nil && p.fromTodo {
		a.pendingLinkNav = nil
	}
	if a.mode == ModeTodos || (a.mode == ModeConfirm && a.ownsTodoRemovePrompt()) {
		a.SetMode(ModeNormal)
	}
}

func cmdTodo(a *App, _ commandArgs) tea.Cmd {
	svc := a.todoSvc
	if svc == nil || a.activeTeamID == "" {
		return toastWithClear(a, todoUnavailable, 3*time.Second)
	}
	const selectMessage = "Select a message to add to Slack to-dos"
	channelDrawn, threadDrawn := a.contentPanesDrawn()
	if (a.focusedPanel == PanelMessages && !channelDrawn) || (a.focusedPanel == PanelThread && !threadDrawn) {
		return toastWithClear(a, selectMessage, 3*time.Second)
	}
	msg, source, ok := a.selectedMessageInFocus()
	if cmd, blocked := ephemeralGuard(msg); blocked {
		return cmd
	}
	ref := core.TodoRef{ChannelID: ids.ChannelID(source.channelID), MessageTS: ids.MessageTS(source.ts)}
	if !ok || !ref.Valid() || (core.IsSystemNoticeSubtype(msg.Subtype) && msg.UserID == "" && msg.BotID == "") {
		return toastWithClear(a, selectMessage, 3*time.Second)
	}
	return a.mutateTodo(a.todoScope(), ref, todoAdd, svc.Add)
}

func cmdTodos(a *App, _ commandArgs) tea.Cmd {
	svc := a.todoSvc
	if svc == nil || a.activeTeamID == "" {
		return toastWithClear(a, todoUnavailable, 3*time.Second)
	}
	a.invalidateTodos()
	a.todos.list.SetEmpty("Loading to-dos…")
	a.todos.list.Open()
	a.SetMode(ModeTodos)
	return a.loadTodos(a.todoScope())
}

func handleTodosMode(a *App, msg tea.KeyMsg) tea.Cmd {
	d := &a.todos
	key := normalizeFinderKey(msg)
	if key == "c" {
		if i, ok := d.list.Selected(); ok && !d.items[i].Completed {
			return a.mutateTodo(a.todoScope(), d.items[i].Ref, todoComplete, a.todoSvc.Complete)
		}
		return nil
	}
	act, i := d.list.HandleKey(key)
	switch act {
	case itemlist.Jump:
		return a.openTodoSource(d.items[i])
	case itemlist.Delete:
		scope, ref := a.todoScope(), d.items[i].Ref
		if d.canMutate(todoTarget{teamID: scope.teamID, ref: ref}) {
			row := d.rows[i]
			a.openConfirmPrompt("Remove to-do?", row.Destination+": "+row.Preview, func() tea.Msg {
				return todoRemoveConfirmedMsg{scope: scope, ref: ref}
			})
			d.removePromptSeq = a.confirmPromptSeq
		}
	}
	if a.mode == ModeTodos && !d.list.IsVisible() {
		a.SetMode(ModeNormal)
	}
	return nil
}

func (a *App) openTodoSource(item core.TodoItem) tea.Cmd {
	if item.Found {
		threadTS := item.ThreadTS
		if ids.MessageTS(threadTS) == item.Ref.MessageTS {
			threadTS = "" // A thread parent is a channel-level message.
		}
		loc := Location{TeamID: ids.TeamID(a.activeTeamID), ChannelID: item.Ref.ChannelID, MessageTS: item.Ref.MessageTS, ThreadTS: threadTS}
		previous := a.pendingLinkNav
		if cmd, ok := a.applyLocation(loc, false); ok {
			if p := a.pendingLinkNav; p != nil && p != previous {
				p.fromTodo = true
			}
			a.SetMode(ModeNormal)
			return scopeTodoJump(a.todoScope(), cmd)
		}
		// The conversation is not in the local catalog. Do not join it or
		// use a link that names another channel, message, or thread.
		p, ok := slackurl.Parse(item.Permalink)
		if ok && p.ChannelID == loc.ChannelID && p.MessageTS == loc.MessageTS && p.ThreadTS == loc.ThreadTS && a.browserOpener != nil {
			a.SetMode(ModeNormal)
			return a.browserOpener(item.Permalink)
		}
	}
	return toastWithClear(a, "Source message unavailable", 3*time.Second)
}
