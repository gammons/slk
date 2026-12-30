package slackclient

import (
	"context"
	"fmt"

	"github.com/slack-go/slack"

	"github.com/gammons/slk/internal/slackhttp"
)

// FileAuth is the credentials this client sends, for downloading its
// workspace's files.
func (c *Client) FileAuth() slackhttp.TeamAuth {
	return slackhttp.TeamAuth{TeamID: c.teamID, Token: c.token, DCookie: c.cookie}
}

// GetFileInfo fetches one file's metadata (files.info): its name and
// the url_private a download needs.
func (c *Client) GetFileInfo(ctx context.Context, fileID string) (*slack.File, error) {
	f, _, _, err := c.api.GetFileInfoContext(ctx, fileID, 0, 0)
	if err != nil {
		return nil, fmt.Errorf("getting file %s: %w", fileID, err)
	}
	return f, nil
}
