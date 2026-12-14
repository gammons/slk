package ui

import "github.com/gammons/slk/internal/core"

// SetTodoService wires Slack message to-dos. A nil service is unavailable.
func (a *App) SetTodoService(service core.TodoService) { a.todoSvc = service }
