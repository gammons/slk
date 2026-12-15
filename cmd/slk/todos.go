package main

import (
	"context"
	"fmt"
	"time"

	"github.com/gammons/slk/internal/core"
	slackclient "github.com/gammons/slk/internal/slack"
)

const todoTimeout = 10 * time.Second

func todoService(router *workspaceRouter) core.TodoService {
	clientFor := func(teamID string) (*slackclient.Client, error) {
		if workspace := router.ByID(teamID); workspace != nil && workspace.Client != nil {
			return workspace.Client, nil
		}
		return nil, fmt.Errorf("to-dos: workspace %q is unavailable", teamID)
	}
	write := func(call func(*slackclient.Client, context.Context, core.TodoRef) error) func(string, core.TodoRef) error {
		return func(teamID string, ref core.TodoRef) error {
			client, err := clientFor(teamID)
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(context.Background(), todoTimeout)
			defer cancel()
			return call(client, ctx, ref)
		}
	}
	return core.NewTodoService(core.TodoServiceFuncs{
		List: func(teamID string) ([]core.TodoItem, error) {
			client, err := clientFor(teamID)
			if err != nil {
				return nil, err
			}
			ctx, cancel := context.WithTimeout(context.Background(), todoTimeout)
			defer cancel()
			return client.ListTodos(ctx)
		},
		Add:      write((*slackclient.Client).AddTodo),
		Complete: write((*slackclient.Client).CompleteTodo),
		Cancel:   write((*slackclient.Client).CancelTodo),
	})
}
