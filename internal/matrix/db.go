//go:build goolm && sqlite_fts5

package matrix

import (
	"errors"
	"io/fs"
	"net/url"
	"os"

	"go.mau.fi/util/dbutil"
	_ "modernc.org/sqlite" // the "sqlite" driver: pure Go, the one slk's cache uses
)

// dbDriver is modernc.org/sqlite, which slk already links for its Slack
// cache. gomuks uses mattn/go-sqlite3 (registered as "sqlite3-fk-wal"
// by go.mau.fi/util/dbutil/litestream), which needs cgo and the
// sqlite_fts5 build tag; slk's Linux and Windows releases build with
// CGO_ENABLED=0. modernc includes FTS5, which hicli's search table
// needs. dbutil takes the dialect from the driver name's "sqlite" prefix.
const dbDriver = "sqlite"

// dbPragmas are the ones litestream's sqlite3-fk-wal driver sets on
// every connection, which hicli's schema and write patterns assume.
const dbPragmas = "&_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)" +
	"&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)"

// openDB opens the SQLite database at path the way gomuks does
// (pkg/gomuks/gomuks.go): transactions begin IMMEDIATE, so concurrent
// writers queue on busy_timeout. With the default deferred transactions a
// read-then-write transaction fails at once with "database is locked"
// when another writer got there first, and hicli does not retry the
// saves it loses that way (decrypted events after a key backup import).
func openDB(path string) (*dbutil.Database, error) {
	if err := makePrivate(path); err != nil {
		return nil, err
	}
	uri := "file:" + (&url.URL{Path: path}).EscapedPath() + "?_txlock=immediate" + dbPragmas
	db, err := dbutil.NewWithDialect(uri, dbDriver)
	if err != nil {
		return nil, err
	}
	db.RawDB.SetMaxOpenConns(5)
	db.RawDB.SetMaxIdleConns(1)
	return db, nil
}

// makePrivate makes the database at path and its WAL companions readable
// only by the owner: they hold decrypted messages and the access token.
// It creates the main file 0600 if missing, since SQLite gives the -wal
// and -shm files it creates later the main file's mode, and tightens
// files an earlier version left at the umask default.
func makePrivate(path string) error {
	f, err := os.OpenFile(path, os.O_RDONLY|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	f.Close()
	for _, name := range []string{path, path + "-wal", path + "-shm"} {
		if err := os.Chmod(name, 0o600); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}
