package parser

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/mattn/go-sqlite3"
)

// IsPermissionError reports whether err represents an OS permission denial
// (such as EPERM, EACCES, or Windows ERROR_ACCESS_DENIED), including SQLite
// open failures whose underlying SystemErrno is a permission error (such as
// macOS TCC blocking a Group Container).
func IsPermissionError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrPermission) {
		return true
	}
	if sqliteErr, ok := errors.AsType[sqlite3.Error](err); ok {
		return isPermissionErrno(sqliteErr.SystemErrno)
	}
	if sqliteErrPtr, ok := errors.AsType[*sqlite3.Error](err); ok && sqliteErrPtr != nil {
		return isPermissionErrno(sqliteErrPtr.SystemErrno)
	}
	return false
}

func isPermissionErrno(errno syscall.Errno) bool {
	if errno == 0 {
		return false
	}
	return errors.Is(errno, os.ErrPermission) ||
		errno == syscall.EPERM ||
		errno == syscall.EACCES
}

type sqliteReadOptions struct {
	// Only archive copies that cannot change may skip SQLite locking and WAL reads.
	stableSnapshot bool
	// Zero preserves the driver's busy timeout rather than overriding it.
	busyTimeoutMS int
}

// openSQLiteReadOnly shares source-database URI and read policies. Opening is
// lazy, as with sql.Open; callers retain ownership of queries and Close.
func openSQLiteReadOnly(path string, options sqliteReadOptions) (*sql.DB, error) {
	dsn := "file:" + sqliteURIPath(path) + "?mode=ro"
	if options.busyTimeoutMS != 0 {
		dsn += "&_busy_timeout=" + strconv.Itoa(options.busyTimeoutMS)
	}
	if options.stableSnapshot {
		return sql.Open("sqlite3", dsn+sqliteImmutableParam)
	}
	return sql.OpenDB(sqliteReadConnector{path: path, dsn: dsn}), nil
}

const sqliteImmutableParam = "&immutable=1"

// sqliteReadConnector opens a live source database read-only. A WAL database
// without WAL frames or a rollback journal holds all committed data in the
// main file. Opening a quiet WAL database with plain mode=ro makes SQLite
// create or rewrite -wal and -shm sidecars on writable directories (triggering
// filesystem watchers, including our own) and fail on read-only mounts. In
// both cases, opening directly as immutable avoids sidecar writes while still
// using normal WAL-aware reads whenever active WAL frames or a rollback
// journal are present.
type sqliteReadConnector struct{ path, dsn string }

func (sqliteReadConnector) Driver() driver.Driver { return &sqlite3.SQLiteDriver{} }

func (c sqliteReadConnector) Connect(context.Context) (driver.Conn, error) {
	if isSQLiteWALMode(c.path) && c.canOpenImmutable() {
		if conn, err := c.Driver().Open(c.dsn + sqliteImmutableParam); err == nil {
			if c.canOpenImmutable() {
				return conn, nil
			}
			_ = conn.Close()
		}
	}
	// Open reads the schema, so it fails when SQLite cannot open the WAL files.
	conn, err := c.Driver().Open(c.dsn)
	sqliteErr, _ := errors.AsType[sqlite3.Error](err)
	needsWrite := sqliteErr.Code == sqlite3.ErrCantOpen || sqliteErr.Code == sqlite3.ErrReadonly
	if !needsWrite || !c.canOpenImmutable() {
		return conn, err
	}
	return c.Driver().Open(c.dsn + sqliteImmutableParam)
}

func (c sqliteReadConnector) canOpenImmutable() bool {
	// SQLite keeps these files beside the target of a symlink, except on
	// Windows, where they are beside the link.
	target, linkErr := filepath.EvalSymlinks(c.path)
	if linkErr != nil {
		return false
	}
	paths := []string{c.path}
	if target != c.path {
		paths = append(paths, target)
	}
	for _, path := range paths {
		_, statErr := os.Stat(path + "-journal")
		if sqliteWALHasFrames(path+"-wal") || !errors.Is(statErr, os.ErrNotExist) {
			return false
		}
	}
	return true
}

// isSQLiteWALMode reports whether path's 100-byte SQLite header declares WAL
// format version 2 in its write or read version byte (bytes 18 and 19).
func isSQLiteWALMode(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var header [20]byte
	if _, err := f.ReadAt(header[:], 0); err != nil {
		return false
	}
	return bytes.Equal(header[:len(sqliteHeaderMagic)], sqliteHeaderMagic) &&
		(header[18] == 2 || header[19] == 2)
}

// OpenSQLiteReadOnly opens another application's live SQLite database
// read-only with the given busy timeout. Callers own Close.
func OpenSQLiteReadOnly(path string, busyTimeoutMS int) (*sql.DB, error) {
	return openSQLiteReadOnly(path, sqliteReadOptions{busyTimeoutMS: busyTimeoutMS})
}

// sqliteURIPath escapes a filesystem path for use in a SQLite file: URI.
// SQLite percent-decodes URI paths and stops parsing them at '?' or '#',
// and go-sqlite3 splits its driver parameters at the first '?', so these
// characters in a real path would open the wrong file or silently drop
// options such as mode=ro.
func sqliteURIPath(path string) string {
	return strings.NewReplacer(
		"%", "%25",
		"?", "%3F",
		"#", "%23",
	).Replace(path)
}
