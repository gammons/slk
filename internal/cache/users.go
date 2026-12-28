package cache

import (
	"fmt"
	"time"
)

type User struct {
	ID          string
	WorkspaceID string
	// HomeTeamID is Slack's user team_id, not the workspace that first
	// cached this globally keyed profile. Empty means unknown; placeholder
	// upserts must not erase a known home team.
	HomeTeamID  string
	Name        string
	DisplayName string
	AvatarURL   string
	Presence    string
	// IsBot is true for Slack apps and classic bots (the union of
	// slack.User.IsBot and IsAppUser). Used to bucket their DMs into
	// the "Apps" sidebar section so they don't clutter the human DM
	// list.
	IsBot bool
	// Deleted is Slack's deactivated flag. It is a property of the
	// account, not of a workspace membership, and a full profile
	// overwrites it like IsBot, so a reactivated user leaves the set.
	Deleted bool
	// IsExternal is relative to WorkspaceID, never a global user attribute.
	// Reads derive it from HomeTeamID when known. The stored flag is only
	// a legacy fallback for the workspace that first cached the profile.
	IsExternal bool
	// StatusEmoji, StatusText and StatusExpiration are the user's
	// custom status as Slack last reported it. StatusExpiration is a
	// Unix time; 0 means the status never expires. An expired status
	// is stored as sent, and renderers decide whether to show it.
	StatusEmoji      string
	StatusText       string
	StatusExpiration int64
	// HuddleState and HuddleExpiration are Slack's huddle_state and
	// huddle_state_expiration_ts, stored as sent like the status.
	// "default_unset" (or empty) means the user is not in a huddle.
	HuddleState      string
	HuddleExpiration int64
	UpdatedAt        int64
}

// UpsertUser writes the presence, status and huddle columns on insert
// only. Several callers upsert a placeholder record built without a
// profile (presence is always the "away" placeholder: no profile source
// carries it), so writing them on conflict would blank real values;
// changes go through UpdatePresence, UpdateUserStatus and the edge
// revalidation writes instead.
// The original workspace association is retained on conflict; another
// workspace may refresh the profile/home team but not its legacy external flag.
// deleted, unlike status, IS written on conflict: every caller passes a full
// profile's Deleted. A future caller that upserts a placeholder must read the
// row's flag first, or it will un-delete a deactivated user.
//
// updated_at is stamped with the current time unless the caller sets
// UpdatedAt; the resolver reads it as the profile's age.
func (db *DB) UpsertUser(u User) error {
	if u.UpdatedAt == 0 {
		u.UpdatedAt = time.Now().Unix()
	}
	_, err := db.conn.Exec(`
		INSERT INTO users (id, workspace_id, home_team_id, name, display_name, avatar_url, presence, is_bot, deleted, is_external, status_emoji, status_text, status_expiration, huddle_state, huddle_expiration, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name,
			display_name=excluded.display_name,
			avatar_url=excluded.avatar_url,
			is_bot=excluded.is_bot,
			deleted=excluded.deleted,
			home_team_id=COALESCE(NULLIF(excluded.home_team_id, ''), users.home_team_id),
			is_external=CASE WHEN users.workspace_id=excluded.workspace_id
				THEN excluded.is_external ELSE users.is_external END,
			updated_at=excluded.updated_at
	`, u.ID, u.WorkspaceID, u.HomeTeamID, u.Name, u.DisplayName, u.AvatarURL, u.Presence, u.IsBot, u.Deleted, u.IsExternal,
		u.StatusEmoji, u.StatusText, u.StatusExpiration, u.HuddleState, u.HuddleExpiration, u.UpdatedAt)
	if err != nil {
		return fmt.Errorf("upserting user: %w", err)
	}
	return nil
}

// StampUserUpdatedAt sets updated_at on a row that has none (written
// before profiles were stamped, or by a writer that does not stamp), so
// a legacy row's age counts from now instead of from the epoch.
func (db *DB) StampUserUpdatedAt(id string, at int64) error {
	_, err := db.conn.Exec(`UPDATE users SET updated_at = ? WHERE id = ? AND updated_at = 0`, at, id)
	if err != nil {
		return fmt.Errorf("stamping user %s: %w", id, err)
	}
	return nil
}

// FillUserAvatarURL sets id's avatar_url only when it is empty, and
// never creates a row. It exists for users Slack's edge endpoints
// left without one (they carry only image_original, which is absent
// for users who never uploaded an avatar), backfilled from users.info.
// A URL already stored, e.g. by an edge revalidation, is kept; the
// other columns are untouched, unlike UpsertUser.
func (db *DB) FillUserAvatarURL(id, url string) error {
	_, err := db.conn.Exec(`UPDATE users SET avatar_url = ? WHERE id = ? AND avatar_url = ''`, url, id)
	if err != nil {
		return fmt.Errorf("filling avatar for user %s: %w", id, err)
	}
	return nil
}

func (db *DB) GetUser(id string) (User, error) {
	var u User
	err := db.conn.QueryRow(`
		SELECT id, workspace_id, home_team_id, name, display_name, avatar_url, presence, is_bot, deleted,
			CASE WHEN home_team_id != '' THEN home_team_id != workspace_id ELSE is_external END,
			status_emoji, status_text, status_expiration, huddle_state, huddle_expiration, updated_at
		FROM users WHERE id = ?
	`, id).Scan(&u.ID, &u.WorkspaceID, &u.HomeTeamID, &u.Name, &u.DisplayName, &u.AvatarURL, &u.Presence, &u.IsBot, &u.Deleted, &u.IsExternal,
		&u.StatusEmoji, &u.StatusText, &u.StatusExpiration, &u.HuddleState, &u.HuddleExpiration, &u.UpdatedAt)
	if err != nil {
		return u, fmt.Errorf("getting user: %w", err)
	}
	return u, nil
}

// UserIDHandles returns user ID -> Slack handle for every cached user,
// across workspaces. users.workspace_id records the workspace that first
// cached the row; on an Enterprise Grid the same person is met in several
// workspaces, and the @ picker has to match their handle in all of them.
// Rows without a handle are skipped.
func (db *DB) UserIDHandles() (map[string]string, error) {
	rows, err := db.conn.Query(`SELECT id, name FROM users WHERE name != ''`)
	if err != nil {
		return nil, fmt.Errorf("listing user handles: %w", err)
	}
	defer rows.Close()

	handles := map[string]string{}
	for rows.Next() {
		var id, handle string
		if err := rows.Scan(&id, &handle); err != nil {
			return nil, fmt.Errorf("scanning user handle: %w", err)
		}
		handles[id] = handle
	}
	return handles, rows.Err()
}

func (db *DB) ListUsers(workspaceID string) ([]User, error) {
	rows, err := db.conn.Query(`
		SELECT id, workspace_id, home_team_id, name, display_name, avatar_url, presence, is_bot, deleted,
			CASE WHEN home_team_id != '' THEN home_team_id != workspace_id ELSE is_external END,
			status_emoji, status_text, status_expiration, huddle_state, huddle_expiration, updated_at
		FROM users WHERE workspace_id = ? ORDER BY display_name, name
	`, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("listing users: %w", err)
	}
	defer rows.Close()

	var users []User
	for rows.Next() {
		var u User
		if err := rows.Scan(&u.ID, &u.WorkspaceID, &u.HomeTeamID, &u.Name, &u.DisplayName, &u.AvatarURL, &u.Presence, &u.IsBot, &u.Deleted, &u.IsExternal,
			&u.StatusEmoji, &u.StatusText, &u.StatusExpiration, &u.HuddleState, &u.HuddleExpiration, &u.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scanning user: %w", err)
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

// UserHandles returns handle -> display name for every cached user, not
// only those attributed to one workspace. users.workspace_id records the
// workspace that first cached the row; on an Enterprise Grid a user met
// in one workspace is the same person in every workspace, and an mpdm
// channel name carries handles from whichever workspaces its members
// came from. A user with no display name falls back to the handle; a row
// with no handle is skipped.
func (db *DB) UserHandles() (map[string]string, error) {
	rows, err := db.conn.Query(`SELECT name, display_name FROM users WHERE name != ''`)
	if err != nil {
		return nil, fmt.Errorf("listing user handles: %w", err)
	}
	defer rows.Close()

	handles := map[string]string{}
	for rows.Next() {
		var handle, display string
		if err := rows.Scan(&handle, &display); err != nil {
			return nil, fmt.Errorf("scanning user handle: %w", err)
		}
		if display == "" {
			display = handle
		}
		handles[handle] = display
	}
	return handles, rows.Err()
}

// ExternalUsers returns a caller-owned set of cached users external to
// workspaceID. Known home teams can be classified in any workspace, regardless
// of which workspace first inserted the profile. Old rows without a home team
// use their legacy flag only in their original workspace; unknown teams are
// otherwise treated as internal until a profile supplies the home team.
func (db *DB) ExternalUsers(workspaceID string) (map[string]bool, error) {
	rows, err := db.conn.Query(`
		SELECT id FROM users
		WHERE (home_team_id != '' AND home_team_id != ?)
			OR (home_team_id = '' AND workspace_id = ? AND is_external = 1)
	`, workspaceID, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("listing external users: %w", err)
	}
	defer rows.Close()

	external := make(map[string]bool)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scanning external user: %w", err)
		}
		external[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing external users: %w", err)
	}
	return external, nil
}

// DeactivatedUsers returns a caller-owned set of every cached user Slack
// reports as deactivated. It is global, not per workspace: an account is
// deactivated everywhere, and a profile is keyed by user ID alone, so the
// workspace that first cached the row says nothing about who may see it.
func (db *DB) DeactivatedUsers() (map[string]bool, error) {
	rows, err := db.conn.Query(`SELECT id FROM users WHERE deleted = 1`)
	if err != nil {
		return nil, fmt.Errorf("listing deactivated users: %w", err)
	}
	defer rows.Close()

	deactivated := make(map[string]bool)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scanning deactivated user: %w", err)
		}
		deactivated[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing deactivated users: %w", err)
	}
	return deactivated, nil
}

// MarkUserDeleted records that id is deactivated, from a source that
// carries no profile (an IM's is_user_deleted). It never creates a row, so
// it cannot invent a placeholder profile; a peer with no row is known to
// the running process only. Only a profile can clear the flag again.
func (db *DB) MarkUserDeleted(id string) error {
	_, err := db.conn.Exec(`UPDATE users SET deleted = 1 WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("marking user %s deleted: %w", id, err)
	}
	return nil
}

// ClearUserDeleted records that a profile shows id active again. Like
// MarkUserDeleted it never creates a row; the full-profile writers clear
// the flag themselves, so this is for profile observations that bypass them.
func (db *DB) ClearUserDeleted(id string) error {
	_, err := db.conn.Exec(`UPDATE users SET deleted = 0 WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("clearing deleted for user %s: %w", id, err)
	}
	return nil
}

func (db *DB) UpdatePresence(userID, presence string) error {
	_, err := db.conn.Exec(`UPDATE users SET presence = ? WHERE id = ?`, presence, userID)
	if err != nil {
		return fmt.Errorf("updating presence: %w", err)
	}
	return nil
}

// ListUserStatuses returns the users in workspaceID that have a custom
// status set or are in a huddle, with only ID and the status and huddle
// fields populated. Expired values are included as stored; renderers
// hide them.
func (db *DB) ListUserStatuses(workspaceID string) ([]User, error) {
	rows, err := db.conn.Query(`
		SELECT id, status_emoji, status_text, status_expiration, huddle_state, huddle_expiration
		FROM users
		WHERE workspace_id = ?
			AND (status_emoji != '' OR status_text != '' OR huddle_state = 'in_a_huddle')
	`, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("listing user statuses: %w", err)
	}
	defer rows.Close()

	var users []User
	for rows.Next() {
		u := User{WorkspaceID: workspaceID}
		if err := rows.Scan(&u.ID, &u.StatusEmoji, &u.StatusText, &u.StatusExpiration, &u.HuddleState, &u.HuddleExpiration); err != nil {
			return nil, fmt.Errorf("scanning user status: %w", err)
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

// UpdateUserStatus records a user's custom status and huddle state.
// Empty values with zero expirations clear them.
func (db *DB) UpdateUserStatus(userID, emoji, text string, expiration int64, huddleState string, huddleExpiration int64) error {
	_, err := db.conn.Exec(`
		UPDATE users
		SET status_emoji = ?, status_text = ?, status_expiration = ?, huddle_state = ?, huddle_expiration = ?
		WHERE id = ?`,
		emoji, text, expiration, huddleState, huddleExpiration, userID)
	if err != nil {
		return fmt.Errorf("updating user status: %w", err)
	}
	return nil
}

// UsersHomeTeams returns every cached user's home team: id →
// HomeTeamID, empty when unknown. A caller that knows which teams are
// internal (an Enterprise Grid's member workspaces) uses it to take
// them back out of ExternalUsers, whose home_team_id != workspace_id
// rule cannot know the grid.
func (db *DB) UsersHomeTeams() map[string]string {
	rows, err := db.conn.Query(`SELECT id, home_team_id FROM users WHERE home_team_id != ''`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := make(map[string]string)
	for rows.Next() {
		var id, team string
		if err := rows.Scan(&id, &team); err != nil {
			return out
		}
		out[id] = team
	}
	return out
}
