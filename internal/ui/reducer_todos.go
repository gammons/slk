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
	scope   todoScope
	loadSeq uint64
	items   []core.TodoItem
	err     error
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

func (a *App) loadTodos(scope todoScope) tea.Cmd {
	svc := a.todoSvc
	d := &a.todos
	d.loadSeq++
	loadSeq := d.loadSeq
	d.loading = true
	clear(d.completedWhileLoading)
	return func() tea.Msg {
		items, err := svc.List(scope.teamID)
		return todosLoadedMsg{scope: scope, loadSeq: loadSeq, items: items, err: err}
	}
}

func (d *todoDialog) canMutate(target todoTarget) bool {
	return !d.pending[target] && !d.stale[target.ref]
}

func (a *App) mutateTodo(scope todoScope, ref core.TodoRef, action todoAction, run func(string, core.TodoRef) error) tea.Cmd {
	d := &a.todos
	target := todoTarget{teamID: scope.teamID, ref: ref}
	if !ref.Valid() || !d.canMutate(target) {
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
		if a.mode != ModeTodos || m.scope != a.todoScope() || !a.todos.loading || m.loadSeq != a.todos.loadSeq {
			return nil, true
		}
		return a.showTodos(m), true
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

func (a *App) showTodos(m todosLoadedMsg) tea.Cmd {
	d := &a.todos
	d.loading = false
	defer clear(d.completedWhileLoading)
	if m.err != nil {
		const failed = "Could not load Slack to-dos"
		d.list.SetEmpty(failed)
		if len(d.items) > 0 {
			return toastWithClear(a, failed, 3*time.Second)
		}
		return nil
	}
	d.list.SetEmpty(todoEmpty)
	clear(d.stale)
	var selected core.TodoRef
	if i, ok := d.list.Selected(); ok {
		selected = d.items[i].Ref
	}
	selectedIndex := -1
	items, rows := d.items[:0], d.rows[:0]
	if n := len(m.items); n > cap(items) {
		items = make([]core.TodoItem, 0, n)
		rows = make([]itemlist.Row, 0, n)
	}
	for _, item := range m.items {
		if !item.Ref.Valid() {
			continue
		}
		if item.Ref == selected {
			selectedIndex = len(items)
		}
		item.Completed = item.Completed || d.completedWhileLoading[item.Ref]
		preview := "Message unavailable"
		if item.Found {
			preview = previewText(a.flatten(item.Text))
		}
		marker := "Open"
		if item.Completed {
			marker = "Completed"
		}
		items = append(items, item)
		rows = append(rows, itemlist.Row{Destination: a.listDestinationLabel(item.Ref.ChannelID), Marker: marker, Preview: preview})
	}
	if len(items) == 0 {
		items, rows = nil, nil
	} else if len(items) < len(d.items) {
		clear(d.items[len(items):])
		clear(d.rows[len(rows):])
	}
	d.items, d.rows = items, rows
	d.list.SetRows(d.rows)
	if selectedIndex >= 0 {
		d.list.Select(selectedIndex)
	}
	return nil
}

func (a *App) finishTodoMutation(m todoMutatedMsg) tea.Cmd {
	d := &a.todos
	delete(d.pending, todoTarget{teamID: m.scope.teamID, ref: m.ref})
	scope := a.todoScope()
	if m.scope != scope {
		if m.err == nil && a.mode == ModeTodos && m.scope.teamID == scope.teamID && m.scope.seq < scope.seq && a.todoSvc != nil {
			if d.stale == nil {
				d.stale = make(map[core.TodoRef]bool)
			}
			d.stale[m.ref] = true
			return a.loadTodos(scope)
		}
		return nil
	}
	if m.action == todoComplete && a.mode != ModeTodos {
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
		if d.loading {
			if d.completedWhileLoading == nil {
				d.completedWhileLoading = make(map[core.TodoRef]bool)
			}
			d.completedWhileLoading[m.ref] = true
		}
	case todoRemove:
		if m.err != nil {
			return toastWithClear(a, "Could not remove Slack to-do", 3*time.Second)
		}
		return toastWithClear(a, "To-do removed", 3*time.Second)
	}
	return nil
}
