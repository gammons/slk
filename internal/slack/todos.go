package slackclient

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ids"
	"github.com/gammons/slk/internal/slackurl"
)

const (
	todoOpen      = "to_do"
	todoCompleted = "completed"
)

// ListTodos follows the native To-dos tab's order, keeping refs that can no
// longer be hydrated so the user can still complete or remove them.
func (c *Client) ListTodos(ctx context.Context) ([]core.TodoItem, error) {
	form := url.Values{"filter": {"todo_with_completed"}, "limit": {"50"}}
	cursors := make(map[string]bool)
	seen := make(map[core.TodoRef]bool)
	refs := make(map[string][]string)
	var rows []core.TodoItem
	for {
		raw, err := c.todoCall(ctx, "saved.list", form)
		if err != nil {
			return nil, err
		}
		var page struct {
			Items []json.RawMessage `json:"saved_items"`
			Meta  struct {
				Cursor string `json:"next_cursor"`
			} `json:"response_metadata"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, fmt.Errorf("saved.list: invalid response")
		}
		for _, rawItem := range page.Items {
			var item struct {
				Type  string        `json:"item_type"`
				ID    ids.ChannelID `json:"item_id"`
				TS    ids.MessageTS `json:"ts"`
				State string        `json:"todo_state"`
			}
			if json.Unmarshal(rawItem, &item) != nil || item.Type != "message" || (item.State != todoOpen && item.State != todoCompleted) {
				continue
			}
			ref := core.TodoRef{ChannelID: item.ID, MessageTS: item.TS}
			if !ref.Valid() || seen[ref] {
				continue
			}
			seen[ref] = true
			rows = append(rows, core.TodoItem{Ref: ref, Completed: item.State == todoCompleted})
			channel := string(ref.ChannelID)
			refs[channel] = append(refs[channel], string(ref.MessageTS))
		}
		cursor := page.Meta.Cursor
		if cursor == "" {
			break
		}
		if cursors[cursor] {
			return nil, fmt.Errorf("saved.list: repeated cursor")
		}
		cursors[cursor] = true
		form.Set("cursor", cursor)
	}
	if len(rows) == 0 {
		return rows, nil
	}
	// GetActivityMessages returns no bodies when every batch fails. The
	// saved refs are still authoritative, even without any source previews.
	bodies, _ := c.GetActivityMessages(ctx, refs)
	for i := range rows {
		row := &rows[i]
		msg, ok := bodies[core.ActivityMsgKey(string(row.Ref.ChannelID), string(row.Ref.MessageTS))]
		if !ok || msg.Deleted {
			continue
		}
		if msg.ThreadTS == ids.ThreadTS(row.Ref.MessageTS) {
			msg.ThreadTS = ""
		}
		row.Found, row.Text, row.ThreadTS = true, msg.Text, msg.ThreadTS
		row.Permalink, _ = slackurl.Build(c.teamURL, row.Ref.ChannelID, row.Ref.MessageTS, row.ThreadTS)
	}
	return rows, nil
}

// AddTodo saves a message without setting a reminder.
func (c *Client) AddTodo(ctx context.Context, ref core.TodoRef) error {
	return c.writeTodo(ctx, "saved.add", ref, todoOpen, url.Values{"todo_state": {todoOpen}})
}

// CompleteTodo marks the to-do completed without removing it from the list.
func (c *Client) CompleteTodo(ctx context.Context, ref core.TodoRef) error {
	return c.writeTodo(ctx, "saved.update", ref, todoCompleted, url.Values{
		"mark": {todoCompleted}, "todo_state": {todoCompleted}, "date_due": {"0"},
	})
}

// CancelTodo removes the to-do, not its source message.
func (c *Client) CancelTodo(ctx context.Context, ref core.TodoRef) error {
	return c.writeTodo(ctx, "saved.delete", ref, "", url.Values{})
}

func (c *Client) writeTodo(ctx context.Context, method string, ref core.TodoRef, state string, form url.Values) error {
	if !ref.Valid() {
		return fmt.Errorf("%s: invalid message reference", method)
	}
	form.Set("item_type", "message")
	form.Set("item_id", string(ref.ChannelID))
	form.Set("ts", string(ref.MessageTS))
	raw, err := c.todoCall(ctx, method, form)
	if err != nil || state == "" {
		return err
	}
	var resp struct {
		Item struct {
			State json.RawMessage `json:"todo_state"`
		} `json:"item"`
	}
	if json.Unmarshal(raw, &resp) != nil {
		return fmt.Errorf("%s: invalid item response", method)
	}
	if resp.Item.State != nil {
		var confirmed string
		if json.Unmarshal(resp.Item.State, &confirmed) != nil || confirmed != state {
			return fmt.Errorf("%s: Slack did not confirm the requested to-do state", method)
		}
	}
	return nil
}

func (c *Client) todoCall(ctx context.Context, method string, form url.Values) ([]byte, error) {
	raw, err := c.postForm(ctx, method, form)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%s: request failed", method)
	}
	if parseOKResponse(method, raw) != nil {
		// The shared parser includes raw bodies in diagnostics. Do not pass
		// those through the to-do port; bodies can include private messages.
		return nil, fmt.Errorf("%s: Slack did not confirm the request", method)
	}
	return raw, nil
}
