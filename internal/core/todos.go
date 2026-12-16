package core

import (
	"errors"
	"strings"

	"github.com/gammons/slk/internal/ids"
)

// TodoRef identifies the exact channel message or reply saved as a to-do.
type TodoRef struct {
	ChannelID ids.ChannelID
	MessageTS ids.MessageTS
}

// Valid reports whether the ref names a channel and a decimal Slack timestamp.
func (r TodoRef) Valid() bool {
	if strings.TrimSpace(string(r.ChannelID)) == "" {
		return false
	}
	seconds, micros, ok := strings.Cut(string(r.MessageTS), ".")
	if !ok || seconds == "" || len(micros) != 6 {
		return false
	}
	for _, part := range [...]string{seconds, micros} {
		for i := 0; i < len(part); i++ {
			if part[i] < '0' || part[i] > '9' {
				return false
			}
		}
	}
	return true
}

// TodoItem remains actionable by Ref even if Slack no longer serves its source.
type TodoItem struct {
	Ref       TodoRef
	ThreadTS  ids.ThreadTS
	Text      string
	Found     bool
	Completed bool
	Permalink string
}

// TodoService reads and changes the signed-in user's Slack message to-dos.
// Calls block; the UI runs them in commands with the originating workspace.
type TodoService interface {
	List(teamID string) ([]TodoItem, error)
	Add(teamID string, ref TodoRef) error
	Complete(teamID string, ref TodoRef) error
	Cancel(teamID string, ref TodoRef) error
}

type TodoServiceFuncs struct {
	List     func(teamID string) ([]TodoItem, error)
	Add      func(teamID string, ref TodoRef) error
	Complete func(teamID string, ref TodoRef) error
	Cancel   func(teamID string, ref TodoRef) error
}

type todoAdapter struct{ fns TodoServiceFuncs }

func NewTodoService(fns TodoServiceFuncs) TodoService { return todoAdapter{fns: fns} }

func (a todoAdapter) List(teamID string) ([]TodoItem, error) {
	if a.fns.List == nil {
		return nil, errors.ErrUnsupported
	}
	return a.fns.List(teamID)
}

func (a todoAdapter) Add(teamID string, ref TodoRef) error {
	if a.fns.Add == nil {
		return errors.ErrUnsupported
	}
	return a.fns.Add(teamID, ref)
}

func (a todoAdapter) Complete(teamID string, ref TodoRef) error {
	if a.fns.Complete == nil {
		return errors.ErrUnsupported
	}
	return a.fns.Complete(teamID, ref)
}

func (a todoAdapter) Cancel(teamID string, ref TodoRef) error {
	if a.fns.Cancel == nil {
		return errors.ErrUnsupported
	}
	return a.fns.Cancel(teamID, ref)
}
