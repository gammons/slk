package ui

import (
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ui/itemlist"
)

// todoScope identifies one list opening in a workspace. A load or completion
// additionally needs that list to be open. A removal keeps its scope across
// the handoff from the list to the confirmation prompt and back to normal.
type todoScope struct {
	teamID string
	seq    uint64
}

func (a *App) todoScope() todoScope { return todoScope{teamID: a.activeTeamID, seq: a.todos.seq} }

type todoTarget struct {
	teamID string
	ref    core.TodoRef
}

type todosLoadedMsg struct {
	scope todoScope
	items []core.TodoItem
	err   error
}

type todoRemoveConfirmedMsg struct {
	scope todoScope
	ref   core.TodoRef
}

type todoAction uint8

const (
	todoAdd todoAction = iota
	todoComplete
	todoRemove
)

type todoMutatedMsg struct {
	scope  todoScope
	ref    core.TodoRef
	action todoAction
	err    error
}

type todoJumpMsg struct {
	scope  todoScope
	result tea.Msg
}

// Scope the two deferred results that can move the selection themselves.
// Thread loads already check the pending navigation pointer.
func scopeTodoJump(scope todoScope, cmd tea.Cmd) tea.Cmd {
	if cmd == nil {
		return nil
	}
	return func() tea.Msg {
		result := cmd()
		switch result.(type) {
		case ChannelSelectedMsg, MessagesAroundLoadedMsg:
			return todoJumpMsg{scope: scope, result: result}
		default:
			return result
		}
	}
}

func (a *App) mutateTodo(scope todoScope, ref core.TodoRef, action todoAction, run func(string, core.TodoRef) error) tea.Cmd {
	d := &a.todos
	target := todoTarget{teamID: scope.teamID, ref: ref}
	if !ref.Valid() || d.pending[target] {
		return nil
	}
	if d.pending == nil {
		d.pending = make(map[todoTarget]bool)
	}
	d.pending[target] = true
	return func() tea.Msg {
		return todoMutatedMsg{scope: scope, ref: ref, action: action, err: run(scope.teamID, ref)}
	}
}

var reduceTodos reducerFunc = func(a *App, msg tea.Msg) (tea.Cmd, bool) {
	switch m := msg.(type) {
	case todosLoadedMsg:
		if a.mode == ModeTodos && m.scope == a.todoScope() {
			a.showTodos(m)
		}
		return nil, true
	case todoRemoveConfirmedMsg:
		if m.scope != a.todoScope() || a.todoSvc == nil {
			return nil, true
		}
		return a.mutateTodo(m.scope, m.ref, todoRemove, a.todoSvc.Cancel), true
	case todoMutatedMsg:
		return a.finishTodoMutation(m), true
	case todoJumpMsg:
		if m.scope != a.todoScope() {
			return nil, true
		}
		return reduceChannels(a, m.result)
	}
	return nil, false
}

func (a *App) showTodos(m todosLoadedMsg) {
	d := &a.todos
	if m.err != nil {
		d.list.SetEmpty("Could not load Slack to-dos")
		return
	}
	d.list.SetEmpty(todoEmpty)
	if len(m.items) == 0 {
		return
	}
	d.items = make([]core.TodoItem, 0, len(m.items))
	d.rows = make([]itemlist.Row, 0, len(m.items))
	for _, item := range m.items {
		if !item.Ref.Valid() {
			continue
		}
		preview := "Message unavailable"
		if item.Found {
			preview = previewText(a.flatten(item.Text))
		}
		marker := "Open"
		if item.Completed {
			marker = "Completed"
		}
		d.items = append(d.items, item)
		d.rows = append(d.rows, itemlist.Row{Destination: a.listDestinationLabel(item.Ref.ChannelID), Marker: marker, Preview: preview})
	}
	d.list.SetRows(d.rows)
}

func (a *App) finishTodoMutation(m todoMutatedMsg) tea.Cmd {
	d := &a.todos
	delete(d.pending, todoTarget{teamID: m.scope.teamID, ref: m.ref})
	if m.scope != a.todoScope() || (m.action == todoComplete && a.mode != ModeTodos) {
		return nil
	}
	switch m.action {
	case todoAdd:
		if m.err != nil {
			return toastWithClear(a, "Could not add Slack to-do", 3*time.Second)
		}
		return toastWithClear(a, "Added to Slack to-dos", 3*time.Second)
	case todoComplete:
		if m.err != nil {
			return toastWithClear(a, "Could not complete Slack to-do", 3*time.Second)
		}
		for i := range d.items {
			if d.items[i].Ref == m.ref {
				d.items[i].Completed = true
				d.rows[i].Marker = "Completed"
				break
			}
		}
	case todoRemove:
		if m.err != nil {
			return toastWithClear(a, "Could not remove Slack to-do", 3*time.Second)
		}
		return toastWithClear(a, "To-do removed", 3*time.Second)
	}
	return nil
}
