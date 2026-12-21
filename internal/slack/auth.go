// Package slackclient wraps the slack-go library with token management,
// Socket Mode event handling, and a simplified Web API interface.
package slackclient

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Token holds browser session credentials for a single Slack workspace.
type Token struct {
	AccessToken string `json:"access_token"` // xoxc-... token
	Cookie      string `json:"cookie"`       // d cookie value
	Domain      string `json:"domain"`       // workspace subdomain (to re-mint)
	TeamID      string `json:"team_id"`
	TeamName    string `json:"team_name"`
	// UserID is the authenticated Slack user from auth.test. Browser-session
	// renewal compares it so a browser signed in as another account cannot
	// silently replace the saved one. Empty on tokens saved before this was
	// recorded; a live check backfills it.
	UserID string `json:"user_id,omitempty"`
	// Source is TokenSourceBrowser for a token signed in from a pasted
	// browser session, TokenSourceLogin for one from the browser extension
	// (slk --add-workspace --login), and empty for one read from the Slack
	// desktop app.
	Source string `json:"source,omitempty"`
}

// TokenSourceBrowser marks a token the user signed in from a pasted browser
// session (slk --add-workspace --browser). Startup re-minting leaves it
// alone: the desktop app may be signed in to the same workspace as someone
// else. healLoginTokens renews it from its saved d cookie.
const TokenSourceBrowser = "browser"

// TokenSourceLogin marks a token signed in through the browser extension
// (slk --add-workspace --login). Startup re-minting from the desktop app
// leaves it alone for the same reason as TokenSourceBrowser; healLoginTokens
// renews it from its saved d cookie or the browser extension instead.
const TokenSourceLogin = "login"

// SelfManaged reports whether the token is renewed by slk's own browser
// sign-in paths rather than from the Slack desktop app's session.
func (t Token) SelfManaged() bool {
	return t.Source == TokenSourceBrowser || t.Source == TokenSourceLogin
}

// TokenStore persists Slack tokens as JSON files in a directory,
// one file per workspace ({teamID}.json).
type TokenStore struct {
	dir string
}

// NewTokenStore creates a TokenStore that reads/writes to the given directory.
func NewTokenStore(dir string) *TokenStore {
	return &TokenStore{dir: dir}
}

// Save writes a token to disk, creating the directory if needed.
// File permissions are restricted to owner-only (0600).
func (s *TokenStore) Save(token Token) error {
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return fmt.Errorf("creating token dir: %w", err)
	}

	data, err := json.MarshalIndent(token, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling token: %w", err)
	}

	path := filepath.Join(s.dir, token.TeamID+".json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		return fmt.Errorf("writing token: %w", err)
	}
	return nil
}

// Load reads a token for the given team ID from disk.
// Returns an error if the token file does not exist.
func (s *TokenStore) Load(teamID string) (Token, error) {
	path := filepath.Join(s.dir, teamID+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Token{}, fmt.Errorf("token not found for team %s", teamID)
		}
		return Token{}, fmt.Errorf("reading token: %w", err)
	}

	var token Token
	if err := json.Unmarshal(data, &token); err != nil {
		return Token{}, fmt.Errorf("unmarshaling token: %w", err)
	}
	return token, nil
}

// List returns all tokens stored on disk.
// Corrupted token files are silently skipped.
func (s *TokenStore) List() ([]Token, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("listing tokens: %w", err)
	}

	var tokens []Token
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		teamID := strings.TrimSuffix(entry.Name(), ".json")
		token, err := s.Load(teamID)
		if err != nil {
			continue // skip corrupted tokens
		}
		tokens = append(tokens, token)
	}
	return tokens, nil
}

// Delete removes a token file for the given team ID.
// Returns nil if the file does not exist.
func (s *TokenStore) Delete(teamID string) error {
	path := filepath.Join(s.dir, teamID+".json")
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("deleting token: %w", err)
	}
	return nil
}
