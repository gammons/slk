package cache

import (
	"database/sql"
	"fmt"
	"strings"

	"github.com/gammons/slk/internal/debuglog"
	_ "modernc.org/sqlite"
)

type DB struct {
	conn *sql.DB
	// ftsDisabled is set when the FTS5 migration fails (e.g. the
	// sqlite driver was built without FTS5); search degrades to LIKE
	// queries instead of failing startup.
	ftsDisabled bool
}

// dsnPragmas are appended to every DSN passed to New(). They are
// applied per-connection by modernc.org/sqlite as the pool opens new
// connections, which is the only reliable way to set per-connection
// pragmas (a one-off conn.Exec only sets the pragma on the single
// connection that ran it). See issue #9: without busy_timeout, two
// goroutines that write at the same time fail the second with
// SQLITE_BUSY immediately instead of waiting, which the reconnect
// backfill silently swallowed.
//
//   - busy_timeout(5000): writers wait up to 5s for a competing
//     writer to finish before returning SQLITE_BUSY. Five seconds
//     comfortably covers the bursty fan-out in runChannelPhase.
//   - journal_mode(WAL): concurrent readers don't block the writer.
//     WAL persists in the file header once set, but applying it
//     per-connection is harmless and keeps it visible in the DSN
//     alongside busy_timeout.
//   - foreign_keys(ON): mirrors the previous one-shot PRAGMA exec.
//   - journal_size_limit(64 MiB): once a checkpoint has restarted the
//     WAL, truncate the -wal file back to this size instead of leaving
//     its high-water mark on disk for the rest of the session. Seen
//     in the wild: a 172 MB -wal beside a 50 MB database. This does
//     not bound the live WAL; wal_autocheckpoint (default 1000 pages)
//     still decides when a checkpoint runs.
const dsnPragmas = "_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)" +
	"&_pragma=journal_size_limit(67108864)"

// maxOpenConns bounds the pool for disk-backed databases. database/sql
// otherwise opens a connection per concurrent caller, and the pure-Go
// sqlite driver does not scale with them: every 16-bit atomic load,
// which is what each wal-index hash probe in walFindFrame is, goes
// through a single process-wide mutex in modernc.org/libc. A burst of
// goroutines querying at once (the threads-list refresh while a busy
// channel streams in, the reconnect backfill fan-out) then burns cores
// in lock contention instead of finishing. Profiled on a 1,000-row
// thread_subscriptions table with a 40k-frame WAL: nine OS threads,
// ~3 cores, all in Mutex.lockSlow under walFindFrame, UI stalled.
// SQLite serialises writers anyway, so the cap only queues readers.
// Five matches internal/matrix/db.go.
const maxOpenConns = 5

// appendPragmas returns dsn with the per-connection pragmas spliced
// into its query string. Handles plain paths, ":memory:", and
// already-URI-formatted DSNs (file:..., or path?key=value).
func appendPragmas(dsn string) string {
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	return dsn + sep + dsnPragmas
}

func New(dsn string) (*DB, error) {
	conn, err := sql.Open("sqlite", appendPragmas(dsn))
	if err != nil {
		return nil, fmt.Errorf("opening database: %w", err)
	}

	// SQLite ":memory:" databases are per-connection: each new
	// connection in the pool gets its own empty database. Pin the
	// pool to a single connection so concurrent writers all see the
	// same in-memory schema. Disk-backed DSNs get maxOpenConns.
	if strings.HasPrefix(dsn, ":memory:") {
		conn.SetMaxOpenConns(1)
	} else {
		conn.SetMaxOpenConns(maxOpenConns)
	}

	db := &DB{conn: conn}
	if err := db.migrate(); err != nil {
		conn.Close()
		return nil, fmt.Errorf("running migrations: %w", err)
	}

	return db, nil
}

func (db *DB) Close() error {
	return db.conn.Close()
}

func (db *DB) migrate() error {
	schema := `
	CREATE TABLE IF NOT EXISTS workspaces (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		domain TEXT NOT NULL DEFAULT '',
		icon_url TEXT NOT NULL DEFAULT '',
		last_synced_at INTEGER NOT NULL DEFAULT 0
	);

	CREATE TABLE IF NOT EXISTS users (
		id TEXT PRIMARY KEY,
		workspace_id TEXT NOT NULL,
		name TEXT NOT NULL,
		display_name TEXT NOT NULL DEFAULT '',
		avatar_url TEXT NOT NULL DEFAULT '',
		presence TEXT NOT NULL DEFAULT 'away',
		is_bot INTEGER NOT NULL DEFAULT 0,
		updated_at INTEGER NOT NULL DEFAULT 0,
		FOREIGN KEY (workspace_id) REFERENCES workspaces(id)
	);

	CREATE TABLE IF NOT EXISTS channels (
		id TEXT PRIMARY KEY,
		workspace_id TEXT NOT NULL,
		name TEXT NOT NULL,
		type TEXT NOT NULL DEFAULT 'channel',
		topic TEXT NOT NULL DEFAULT '',
		is_member INTEGER NOT NULL DEFAULT 0,
		is_starred INTEGER NOT NULL DEFAULT 0,
		last_read_ts TEXT NOT NULL DEFAULT '',
		has_unread INTEGER NOT NULL DEFAULT 0,
		mention_count INTEGER NOT NULL DEFAULT 0,
		updated_at INTEGER NOT NULL DEFAULT 0,
		FOREIGN KEY (workspace_id) REFERENCES workspaces(id)
	);

	CREATE TABLE IF NOT EXISTS messages (
		ts TEXT NOT NULL,
		channel_id TEXT NOT NULL,
		workspace_id TEXT NOT NULL,
		user_id TEXT NOT NULL DEFAULT '',
		text TEXT NOT NULL DEFAULT '',
		thread_ts TEXT NOT NULL DEFAULT '',
		reply_count INTEGER NOT NULL DEFAULT 0,
		edited_at TEXT NOT NULL DEFAULT '',
		is_deleted INTEGER NOT NULL DEFAULT 0,
		raw_json TEXT NOT NULL DEFAULT '',
		created_at INTEGER NOT NULL DEFAULT 0,
		subtype TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (ts, channel_id)
	);

	CREATE TABLE IF NOT EXISTS reactions (
		message_ts TEXT NOT NULL,
		channel_id TEXT NOT NULL,
		emoji TEXT NOT NULL,
		user_ids TEXT NOT NULL DEFAULT '[]',
		count INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (message_ts, channel_id, emoji)
	);

	CREATE TABLE IF NOT EXISTS files (
		id TEXT PRIMARY KEY,
		message_ts TEXT NOT NULL DEFAULT '',
		channel_id TEXT NOT NULL DEFAULT '',
		name TEXT NOT NULL DEFAULT '',
		mimetype TEXT NOT NULL DEFAULT '',
		size INTEGER NOT NULL DEFAULT 0,
		url_private TEXT NOT NULL DEFAULT '',
		local_path TEXT NOT NULL DEFAULT '',
		thumbnail_path TEXT NOT NULL DEFAULT ''
	);

	CREATE TABLE IF NOT EXISTS frecent_emoji (
		emoji TEXT PRIMARY KEY,
		use_count INTEGER NOT NULL DEFAULT 0,
		last_used INTEGER NOT NULL DEFAULT 0
	);

	CREATE TABLE IF NOT EXISTS sidebar_sections (
		section   TEXT PRIMARY KEY,
		collapsed INTEGER NOT NULL
	);

	CREATE TABLE IF NOT EXISTS channel_visits (
		workspace_id TEXT NOT NULL,
		channel_id TEXT NOT NULL,
		last_visited INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (workspace_id, channel_id)
	);

	CREATE TABLE IF NOT EXISTS thread_subscriptions (
		workspace_id TEXT NOT NULL,
		channel_id   TEXT NOT NULL,
		thread_ts    TEXT NOT NULL,
		last_read    TEXT NOT NULL DEFAULT '',
		active       INTEGER NOT NULL DEFAULT 1,
		updated_at   INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (workspace_id, channel_id, thread_ts)
	);

	CREATE TABLE IF NOT EXISTS marks (
		workspace_id TEXT NOT NULL,
		letter       TEXT NOT NULL,
		channel_id   TEXT NOT NULL,
		message_ts   TEXT NOT NULL DEFAULT '',
		thread_ts    TEXT NOT NULL DEFAULT '',
		channel_name TEXT NOT NULL DEFAULT '',
		channel_type TEXT NOT NULL DEFAULT '',
		author_name  TEXT NOT NULL DEFAULT '',
		excerpt      TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (workspace_id, letter)
	);

	CREATE INDEX IF NOT EXISTS idx_messages_channel ON messages(channel_id, ts);
	CREATE INDEX IF NOT EXISTS idx_messages_thread_ts ON messages(channel_id, thread_ts, is_deleted, ts);
	CREATE INDEX IF NOT EXISTS idx_channels_workspace ON channels(workspace_id);
	CREATE INDEX IF NOT EXISTS idx_users_workspace ON users(workspace_id);
	CREATE INDEX IF NOT EXISTS idx_channel_visits_recent ON channel_visits(workspace_id, last_visited DESC);
	CREATE INDEX IF NOT EXISTS idx_thread_subs_workspace
		ON thread_subscriptions(workspace_id, active);

	CREATE TABLE IF NOT EXISTS channel_members (
		workspace_id TEXT NOT NULL,
		channel_id   TEXT NOT NULL,
		user_id      TEXT NOT NULL,
		updated_at   INTEGER NOT NULL,
		PRIMARY KEY (workspace_id, channel_id, user_id)
	);

	CREATE TABLE IF NOT EXISTS channel_membership_meta (
		workspace_id        TEXT NOT NULL,
		channel_id          TEXT NOT NULL,
		last_full_fetch_at  INTEGER NOT NULL,
		PRIMARY KEY (workspace_id, channel_id)
	);

	CREATE INDEX IF NOT EXISTS idx_channel_members_channel
		ON channel_members(workspace_id, channel_id);

	CREATE TABLE IF NOT EXISTS custom_emoji (
		workspace_id TEXT NOT NULL,
		name         TEXT NOT NULL,
		value        TEXT NOT NULL,
		PRIMARY KEY (workspace_id, name)
	);

	CREATE TABLE IF NOT EXISTS custom_emoji_meta (
		workspace_id TEXT PRIMARY KEY,
		fetched_at   INTEGER NOT NULL
	);

	CREATE TABLE IF NOT EXISTS client_builds (
		workspace_id TEXT PRIMARY KEY,
		version_ts   TEXT NOT NULL
	);
	`

	if _, err := db.conn.Exec(schema); err != nil {
		return err
	}

	// Replaced by idx_messages_thread_ts, which the schema above creates first.
	if _, err := db.conn.Exec(`DROP INDEX IF EXISTS idx_messages_thread`); err != nil {
		return fmt.Errorf("dropping idx_messages_thread: %w", err)
	}

	// Idempotent column-level migrations for existing databases.
	// SQLite's ADD COLUMN has no IF NOT EXISTS, so we probe first.
	if err := db.addColumnIfMissing("messages", "subtype",
		"ALTER TABLE messages ADD COLUMN subtype TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := db.addColumnIfMissing("users", "is_bot",
		"ALTER TABLE users ADD COLUMN is_bot INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	if err := db.addColumnIfMissing("channels", "synced_at",
		"ALTER TABLE channels ADD COLUMN synced_at INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	if err := db.addColumnIfMissing("channels", "latest_synced_ts",
		"ALTER TABLE channels ADD COLUMN latest_synced_ts TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := db.addColumnIfMissing("channels", "has_unread",
		"ALTER TABLE channels ADD COLUMN has_unread INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	if err := db.addColumnIfMissing("channels", "mention_count",
		"ALTER TABLE channels ADD COLUMN mention_count INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	if err := db.addColumnIfMissing("users", "is_external",
		"ALTER TABLE users ADD COLUMN is_external INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	if err := db.addColumnIfMissing("thread_subscriptions", "latest_reply",
		"ALTER TABLE thread_subscriptions ADD COLUMN latest_reply TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := db.addColumnIfMissing("thread_subscriptions", "active_set_us",
		"ALTER TABLE thread_subscriptions ADD COLUMN active_set_us INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	if err := db.addColumnIfMissing("marks", "channel_type",
		"ALTER TABLE marks ADD COLUMN channel_type TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	// Version stamps for Slack's conditional cache-revalidation
	// protocol (edgeapi updated_ids). channels.version is a
	// millisecond int, users.version a second int, messages.version an
	// opaque string from conversations.history's latest_updates. Zero
	// or empty means "never seen", which is what we send to ask for a
	// full record.
	if err := db.addColumnIfMissing("channels", "version",
		"ALTER TABLE channels ADD COLUMN version INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	if err := db.addColumnIfMissing("users", "version",
		"ALTER TABLE users ADD COLUMN version INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	if err := db.addColumnIfMissing("messages", "version",
		"ALTER TABLE messages ADD COLUMN version TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	// External classification is relative to a workspace, whereas profiles
	// are keyed globally by user ID. Persist the home team so each workspace
	// derives its own flag. Like status/huddle backfill below, reset versions
	// once to request full profiles for pre-migration rows. Do not infer a
	// home team from the old boolean: it may already have been overwritten
	// by resolution in another workspace.
	hadHomeTeam, err := db.hasColumn("users", "home_team_id")
	if err != nil {
		return err
	}
	if !hadHomeTeam {
		if _, err := db.conn.Exec(`UPDATE users SET version = 0`); err != nil {
			return fmt.Errorf("resetting user versions for home-team backfill: %w", err)
		}
	}
	if err := db.addColumnIfMissing("users", "home_team_id",
		"ALTER TABLE users ADD COLUMN home_team_id TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	// Deactivated flag, used to hide DMs and people pickers. Same one-time
	// version reset as the columns below, so revalidation refetches the
	// users bootstrap asks about and fills it.
	hadDeleted, err := db.hasColumn("users", "deleted")
	if err != nil {
		return err
	}
	if !hadDeleted {
		if _, err := db.conn.Exec(`UPDATE users SET version = 0`); err != nil {
			return fmt.Errorf("resetting user versions for deleted backfill: %w", err)
		}
	}
	if err := db.addColumnIfMissing("users", "deleted",
		"ALTER TABLE users ADD COLUMN deleted INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	// Custom status, rendered next to other users' names. Conditional
	// revalidation only returns users whose version moved, so a user
	// cached before these columns existed would never be refetched to
	// fill them. Zeroing users.version once, when the columns first
	// appear, makes the next revalidation fetch every cached user in
	// full. The reset runs before the columns are added, so a crash
	// part-way leaves the group incomplete and the next start resets
	// again.
	hadStatus, err := db.hasColumns("users", "status_emoji", "status_text", "status_expiration")
	if err != nil {
		return err
	}
	if !hadStatus {
		if _, err := db.conn.Exec(`UPDATE users SET version = 0`); err != nil {
			return fmt.Errorf("resetting user versions for status backfill: %w", err)
		}
	}
	if err := db.addColumnIfMissing("users", "status_emoji",
		"ALTER TABLE users ADD COLUMN status_emoji TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := db.addColumnIfMissing("users", "status_text",
		"ALTER TABLE users ADD COLUMN status_text TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := db.addColumnIfMissing("users", "status_expiration",
		"ALTER TABLE users ADD COLUMN status_expiration INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	// Huddle state, shown next to other users' names like the status.
	// The same one-time version reset, keyed on its own column group,
	// so a database that already gained the status columns refetches
	// too.
	hadHuddle, err := db.hasColumns("users", "huddle_state", "huddle_expiration")
	if err != nil {
		return err
	}
	if !hadHuddle {
		if _, err := db.conn.Exec(`UPDATE users SET version = 0`); err != nil {
			return fmt.Errorf("resetting user versions for huddle backfill: %w", err)
		}
	}
	if err := db.addColumnIfMissing("users", "huddle_state",
		"ALTER TABLE users ADD COLUMN huddle_state TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := db.addColumnIfMissing("users", "huddle_expiration",
		"ALTER TABLE users ADD COLUMN huddle_expiration INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}

	// Full-text search index. FTS5 may be unavailable in unusual
	// driver builds; search degrades to LIKE rather than failing
	// startup.
	if err := db.migrateSearch(); err != nil {
		debuglog.Cache("migrateSearch failed, degrading to LIKE search: %v", err)
		db.ftsDisabled = true
	}

	return nil
}

// hasColumn reports whether table already has column.
func (db *DB) hasColumn(table, column string) (bool, error) {
	rows, err := db.conn.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return false, fmt.Errorf("inspecting %s columns: %w", table, err)
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return false, fmt.Errorf("scanning %s columns: %w", table, err)
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

// hasColumns reports whether table already has every column in
// columns.
func (db *DB) hasColumns(table string, columns ...string) (bool, error) {
	for _, column := range columns {
		ok, err := db.hasColumn(table, column)
		if err != nil {
			return false, err
		}
		if !ok {
			return false, nil
		}
	}
	return true, nil
}

// addColumnIfMissing runs the given DDL only if the column isn't
// already present on the table. Used for additive schema migrations on
// pre-existing databases.
func (db *DB) addColumnIfMissing(table, column, ddl string) error {
	has, err := db.hasColumn(table, column)
	if err != nil {
		return err
	}
	if has {
		return nil // already present
	}
	if _, err := db.conn.Exec(ddl); err != nil {
		return fmt.Errorf("adding %s.%s: %w", table, column, err)
	}
	return nil
}
