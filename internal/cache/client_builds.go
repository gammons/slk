package cache

import (
	"database/sql"
	"errors"
	"fmt"
)

// SetClientBuild records the Slack build timestamp last reported for a
// workspace. The workspace need not have a workspaces row yet.
func (db *DB) SetClientBuild(workspaceID, versionTS string) error {
	_, err := db.conn.Exec(`
		INSERT INTO client_builds (workspace_id, version_ts) VALUES (?, ?)
		ON CONFLICT(workspace_id) DO UPDATE SET version_ts = excluded.version_ts
	`, workspaceID, versionTS)
	if err != nil {
		return fmt.Errorf("saving client build: %w", err)
	}
	return nil
}

// ClientBuild returns the build timestamp SetClientBuild last recorded
// for a workspace, or "" if there is none.
func (db *DB) ClientBuild(workspaceID string) (string, error) {
	var ts string
	err := db.conn.QueryRow(`
		SELECT version_ts FROM client_builds WHERE workspace_id = ?
	`, workspaceID).Scan(&ts)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("getting client build: %w", err)
	}
	return ts, nil
}
