package parser

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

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
	return sql.OpenDB(sqliteReadConnector{
		path:             path,
		dsn:              dsn,
		disableImmutable: &atomic.Bool{},
	}), nil
}

const (
	sqliteImmutableParam = "&immutable=1"
	// sqliteActiveWALWindow bounds how recently a main database and its WAL
	// sidecar must have been modified to assume a live writer may still hold
	// the database open right after PRAGMA wal_checkpoint(TRUNCATE).
	sqliteActiveWALWindow = 5 * time.Second
)

// errSQLiteImmutableSourceChanged is returned when a quiet WAL database that
// was proactively opened with immutable=1 changes while rows are being read.
// Failing closed prevents a concurrent checkpoint from silently producing a
// torn mixed snapshot.
var errSQLiteImmutableSourceChanged = errors.New("sqlite source modified during immutable read")

// sqliteReadConnector opens a live source database read-only. A quiet WAL
// database without WAL frames or a rollback journal holds all committed data in
// the main file. Opening a quiet WAL database with plain mode=ro makes SQLite
// create or rewrite -wal and -shm sidecars on writable directories (triggering
// filesystem watchers, including our own) and fail on read-only mounts.
//
// Proactively opening with immutable=1 is safe only when no live writer is
// actively checkpointing the database, and every proactive immutable connection
// validates the main DB header/stat and sidecars across pool reuse, queries,
// and row iteration so concurrent WAL commits or checkpoints trigger a
// WAL-aware mode=ro retry or fail closed instead of silently returning stale
// or torn snapshots.
type sqliteReadConnector struct {
	path             string
	dsn              string
	disableImmutable *atomic.Bool
}

func (sqliteReadConnector) Driver() driver.Driver { return &sqlite3.SQLiteDriver{} }

func (c sqliteReadConnector) Connect(context.Context) (driver.Conn, error) {
	if c.disableImmutable == nil || !c.disableImmutable.Load() {
		if snap, ok := captureQuietWALSnapshot(c.path, time.Now()); ok {
			if conn, err := c.Driver().Open(c.dsn + sqliteImmutableParam); err == nil {
				if snap.stillMatches() {
					if sqliteConn, ok := conn.(*sqlite3.SQLiteConn); ok && sqliteConn != nil {
						return &validatedImmutableConn{
							SQLiteConn:       sqliteConn,
							snap:             snap,
							disableImmutable: c.disableImmutable,
						}, nil
					}
					return conn, nil
				}
				_ = conn.Close()
				if c.disableImmutable != nil {
					c.disableImmutable.Store(true)
				}
			}
		}
	}
	// Open reads the schema, so it fails when SQLite cannot open the WAL files.
	conn, err := c.Driver().Open(c.dsn)
	sqliteErr, _ := errors.AsType[sqlite3.Error](err)
	needsWrite := sqliteErr.Code == sqlite3.ErrCantOpen || sqliteErr.Code == sqlite3.ErrReadonly
	if !needsWrite || !c.canOpenImmutableFallback() {
		return conn, err
	}
	return c.Driver().Open(c.dsn + sqliteImmutableParam)
}

func (c sqliteReadConnector) canOpenImmutableFallback() bool {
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
	return sqliteSidecarsAllowImmutable(paths)
}

type sqliteImmutableSnapshot struct {
	target    string
	paths     []string
	dbSize    int64
	dbMtimeNS int64
	dbInode   uint64
	dbDevice  uint64
	header    [sqliteHeaderProbeSize]byte
}

func captureQuietWALSnapshot(path string, now time.Time) (sqliteImmutableSnapshot, bool) {
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return sqliteImmutableSnapshot{}, false
	}
	paths := []string{path}
	if target != path {
		paths = append(paths, target)
	}
	snap, dbModTime, ok := readSQLiteWALHeaderSnapshot(target, paths)
	if !ok {
		return sqliteImmutableSnapshot{}, false
	}
	if !sqliteSidecarsAllowImmutable(paths) {
		return sqliteImmutableSnapshot{}, false
	}
	if sqliteHasActiveWALWriter(paths, dbModTime, now) {
		return sqliteImmutableSnapshot{}, false
	}
	return snap, true
}

func readSQLiteWALHeaderSnapshot(
	target string,
	paths []string,
) (sqliteImmutableSnapshot, time.Time, bool) {
	f, err := os.Open(target)
	if err != nil {
		return sqliteImmutableSnapshot{}, time.Time{}, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return sqliteImmutableSnapshot{}, time.Time{}, false
	}
	var header [sqliteHeaderProbeSize]byte
	if _, err := f.ReadAt(header[:], 0); err != nil {
		return sqliteImmutableSnapshot{}, time.Time{}, false
	}
	if !bytes.Equal(header[:len(sqliteHeaderMagic)], sqliteHeaderMagic) ||
		(header[18] != 2 && header[19] != 2) {
		return sqliteImmutableSnapshot{}, time.Time{}, false
	}
	inode, device := sourceFileIdentityForFile(f, info)
	return sqliteImmutableSnapshot{
		target:    target,
		paths:     paths,
		dbSize:    info.Size(),
		dbMtimeNS: info.ModTime().UnixNano(),
		dbInode:   inode,
		dbDevice:  device,
		header:    header,
	}, info.ModTime(), true
}

func sqliteSidecarsAllowImmutable(paths []string) bool {
	for _, p := range paths {
		_, statErr := os.Stat(p + "-journal")
		if sqliteWALHasFrames(p+"-wal") || !errors.Is(statErr, os.ErrNotExist) {
			return false
		}
	}
	return true
}

// sqliteHasActiveWALWriter reports whether the database looks actively held by
// a live WAL writer right after a checkpoint/truncate: a -shm sidecar exists
// and both the main database and a WAL sidecar were modified within
// sqliteActiveWALWindow. Cleanly closed WAL databases remove -shm, and closed
// databases whose leftover -shm was bumped by another read-only reader keep an
// old main-database mtime, so both still qualify for immutable reads.
func sqliteHasActiveWALWriter(paths []string, dbModTime, now time.Time) bool {
	if !withinActiveWALWindow(dbModTime, now) {
		return false
	}
	for _, p := range paths {
		shmInfo, err := os.Stat(p + "-shm")
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return true
		}
		if withinActiveWALWindow(shmInfo.ModTime(), now) {
			return true
		}
		if walInfo, walErr := os.Stat(p + "-wal"); walErr == nil &&
			withinActiveWALWindow(walInfo.ModTime(), now) {
			return true
		}
	}
	return false
}

func withinActiveWALWindow(modTime, now time.Time) bool {
	delta := now.Sub(modTime)
	if delta < 0 {
		delta = -delta
	}
	return delta < sqliteActiveWALWindow
}

func (s sqliteImmutableSnapshot) stillMatches() bool {
	if !sqliteSidecarsAllowImmutable(s.paths) {
		return false
	}
	cur, _, ok := readSQLiteWALHeaderSnapshot(s.target, s.paths)
	if !ok {
		return false
	}
	return cur.dbSize == s.dbSize &&
		cur.dbMtimeNS == s.dbMtimeNS &&
		cur.dbInode == s.dbInode &&
		cur.dbDevice == s.dbDevice &&
		cur.header == s.header
}

var (
	_ driver.Validator          = (*validatedImmutableConn)(nil)
	_ driver.SessionResetter    = (*validatedImmutableConn)(nil)
	_ driver.Pinger             = (*validatedImmutableConn)(nil)
	_ driver.QueryerContext     = (*validatedImmutableConn)(nil)
	_ driver.ExecerContext      = (*validatedImmutableConn)(nil)
	_ driver.ConnPrepareContext = (*validatedImmutableConn)(nil)
	_ driver.ConnBeginTx        = (*validatedImmutableConn)(nil)
	_ driver.StmtQueryContext   = (*validatedImmutableStmt)(nil)
	_ driver.StmtExecContext    = (*validatedImmutableStmt)(nil)
)

type validatedImmutableConn struct {
	*sqlite3.SQLiteConn
	snap             sqliteImmutableSnapshot
	disableImmutable *atomic.Bool
	invalidated      atomic.Bool
}

func (c *validatedImmutableConn) invalidate() {
	c.invalidated.Store(true)
	if c.disableImmutable != nil {
		c.disableImmutable.Store(true)
	}
}

func (c *validatedImmutableConn) stillValid() bool {
	if c.invalidated.Load() {
		return false
	}
	if !c.snap.stillMatches() {
		c.invalidate()
		return false
	}
	return true
}

func (c *validatedImmutableConn) mapError(err error) error {
	if !c.stillValid() || isSQLiteImmutableRetryErr(err) {
		c.invalidate()
		return driver.ErrBadConn
	}
	return err
}

func (c *validatedImmutableConn) wrapRows(rows driver.Rows) (driver.Rows, error) {
	if !c.stillValid() {
		_ = rows.Close()
		return nil, driver.ErrBadConn
	}
	if sqliteRows, ok := rows.(*sqlite3.SQLiteRows); ok && sqliteRows != nil {
		return &validatedImmutableRows{SQLiteRows: sqliteRows, conn: c}, nil
	}
	return rows, nil
}

func (c *validatedImmutableConn) IsValid() bool {
	return c.stillValid()
}

func (c *validatedImmutableConn) ResetSession(context.Context) error {
	if !c.stillValid() {
		return driver.ErrBadConn
	}
	return nil
}

func (c *validatedImmutableConn) Ping(ctx context.Context) error {
	if !c.stillValid() {
		return driver.ErrBadConn
	}
	if err := c.SQLiteConn.Ping(ctx); err != nil {
		return c.mapError(err)
	}
	if !c.stillValid() {
		return driver.ErrBadConn
	}
	return nil
}

func (c *validatedImmutableConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if !c.stillValid() {
		return nil, driver.ErrBadConn
	}
	return c.SQLiteConn.BeginTx(ctx, opts)
}

func (c *validatedImmutableConn) Prepare(query string) (driver.Stmt, error) {
	if !c.stillValid() {
		return nil, driver.ErrBadConn
	}
	stmt, err := c.SQLiteConn.Prepare(query)
	if err != nil {
		return nil, c.mapError(err)
	}
	if sqliteStmt, ok := stmt.(*sqlite3.SQLiteStmt); ok && sqliteStmt != nil {
		return &validatedImmutableStmt{SQLiteStmt: sqliteStmt, conn: c}, nil
	}
	return stmt, nil
}

func (c *validatedImmutableConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	if !c.stillValid() {
		return nil, driver.ErrBadConn
	}
	stmt, err := c.SQLiteConn.PrepareContext(ctx, query)
	if err != nil {
		return nil, c.mapError(err)
	}
	if sqliteStmt, ok := stmt.(*sqlite3.SQLiteStmt); ok && sqliteStmt != nil {
		return &validatedImmutableStmt{SQLiteStmt: sqliteStmt, conn: c}, nil
	}
	return stmt, nil
}

func (c *validatedImmutableConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if !c.stillValid() {
		return nil, driver.ErrBadConn
	}
	rows, err := c.SQLiteConn.QueryContext(ctx, query, args)
	if err != nil {
		return nil, c.mapError(err)
	}
	return c.wrapRows(rows)
}

func (c *validatedImmutableConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if !c.stillValid() {
		return nil, driver.ErrBadConn
	}
	res, err := c.SQLiteConn.ExecContext(ctx, query, args)
	if err != nil {
		return nil, c.mapError(err)
	}
	return res, nil
}

type validatedImmutableStmt struct {
	*sqlite3.SQLiteStmt
	conn *validatedImmutableConn
}

func (s *validatedImmutableStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	if !s.conn.stillValid() {
		return nil, driver.ErrBadConn
	}
	rows, err := s.SQLiteStmt.QueryContext(ctx, args)
	if err != nil {
		return nil, s.conn.mapError(err)
	}
	return s.conn.wrapRows(rows)
}

func (s *validatedImmutableStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	if !s.conn.stillValid() {
		return nil, driver.ErrBadConn
	}
	res, err := s.SQLiteStmt.ExecContext(ctx, args)
	if err != nil {
		return nil, s.conn.mapError(err)
	}
	return res, nil
}

type validatedImmutableRows struct {
	*sqlite3.SQLiteRows
	conn      *validatedImmutableConn
	validated bool
}

func (r *validatedImmutableRows) Next(dest []driver.Value) error {
	err := r.SQLiteRows.Next(dest)
	if errors.Is(err, io.EOF) {
		r.validated = true
		if !r.conn.stillValid() {
			return errSQLiteImmutableSourceChanged
		}
		return io.EOF
	}
	if err != nil {
		r.validated = true
		if !r.conn.stillValid() || isSQLiteImmutableRetryErr(err) {
			r.conn.invalidate()
		}
		return err
	}
	return nil
}

func (r *validatedImmutableRows) Close() error {
	err := r.SQLiteRows.Close()
	if !r.validated {
		r.validated = true
		if !r.conn.stillValid() {
			return errors.Join(err, errSQLiteImmutableSourceChanged)
		}
	}
	return err
}

func isSQLiteImmutableRetryErr(err error) bool {
	if sqliteErr, ok := errors.AsType[sqlite3.Error](err); ok {
		return sqliteErr.Code == sqlite3.ErrCorrupt ||
			sqliteErr.Code == sqlite3.ErrNotADB ||
			sqliteErr.Code == sqlite3.ErrIoErr
	}
	if sqliteErrPtr, ok := errors.AsType[*sqlite3.Error](err); ok && sqliteErrPtr != nil {
		return sqliteErrPtr.Code == sqlite3.ErrCorrupt ||
			sqliteErrPtr.Code == sqlite3.ErrNotADB ||
			sqliteErrPtr.Code == sqlite3.ErrIoErr
	}
	return false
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
