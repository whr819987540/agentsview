package parser

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSQLiteURIPath(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "plain", in: "/data/opencode.db", want: "/data/opencode.db"},
		{name: "hash", in: "/data/pro#ject/x.db", want: "/data/pro%23ject/x.db"},
		{name: "question mark", in: "/data/a?b/x.db", want: "/data/a%3Fb/x.db"},
		{name: "percent", in: "/data/100%/x.db", want: "/data/100%25/x.db"},
		{
			name: "percent sequence stays literal",
			in:   "/data/a%3Fb/x.db",
			want: "/data/a%253Fb/x.db",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, sqliteURIPath(tc.in))
		})
	}
}

func TestOpenSQLiteWithSpecialCharPath(t *testing.T) {
	t.Parallel()
	// '#' would end the URI path (dropping mode=ro into the fragment) and
	// '%41' would percent-decode to 'A' if the path were not escaped.
	dir := filepath.Join(t.TempDir(), "pro#ject %41")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	dbPath := filepath.Join(dir, "opencode.db")

	writer, err := sql.Open("sqlite3", dbPath)
	require.NoError(t, err)
	_, err = writer.ExecContext(t.Context(), "CREATE TABLE t (x INTEGER); INSERT INTO t VALUES (1)")
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	db, err := openOpenCodeDB(dbPath)
	require.NoError(t, err)
	defer db.Close()

	var n int
	require.NoError(t, db.QueryRowContext(t.Context(), "SELECT count(*) FROM t").Scan(&n))
	assert.Equal(t, 1, n)

	_, err = db.ExecContext(t.Context(), "INSERT INTO t VALUES (2)")
	require.Error(t, err, "mode=ro must survive special characters in the path")
}

func TestOpenSQLiteReadOnlyStableSnapshot(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "snapshot.db")
	writer, err := sql.Open("sqlite3", dbPath)
	require.NoError(t, err)
	_, err = writer.ExecContext(t.Context(), `PRAGMA journal_mode=WAL;
		CREATE TABLE messages (content TEXT);
		INSERT INTO messages VALUES ('snapshot content')`)
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	reader, err := openSQLiteReadOnly(dbPath, sqliteReadOptions{
		stableSnapshot: true,
		busyTimeoutMS:  3000,
	})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, reader.Close()) })
	var content string
	require.NoError(t, reader.QueryRowContext(t.Context(), "SELECT content FROM messages").Scan(&content))
	assert.Equal(t, "snapshot content", content)
	// Immutable archive copies must not create live WAL coordination files.
	assert.NoFileExists(t, dbPath+"-wal")
	assert.NoFileExists(t, dbPath+"-shm")
	_, err = reader.ExecContext(t.Context(), "DELETE FROM messages")
	require.Error(t, err)
}

// blockSQLiteSharedMemory makes the directory of dbPath read-only, so SQLite
// cannot create the -wal and -shm files it needs to read a WAL database. The
// broken link in place of -shm keeps that true for a test run as root.
func blockSQLiteSharedMemory(t *testing.T, dbPath string) {
	t.Helper()
	dir := filepath.Dir(dbPath)
	require.NoError(t, os.Symlink(filepath.Join(dir, "missing", "shm"), dbPath+"-shm"))
	require.NoError(t, os.Chmod(dir, 0o555))
	t.Cleanup(func() { require.NoError(t, os.Chmod(dir, 0o755)) })
}

func TestOpenSQLiteReadOnlyWithoutSharedMemory(t *testing.T) {
	live := filepath.Join(t.TempDir(), "live.db")
	writer, err := sql.Open("sqlite3", live)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, writer.Close()) })
	writer.SetMaxOpenConns(1)
	mustExec(t, writer, `PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0;
		CREATE TABLE messages (content TEXT); INSERT INTO messages VALUES ('checkpointed');
		PRAGMA wal_checkpoint(TRUNCATE); INSERT INTO messages VALUES ('only in the WAL')`)
	require.NoError(t, os.WriteFile(live+"-journal", []byte("journal"), 0o600))

	for _, tc := range []struct {
		name, left string
		besideLink bool
		want       int
	}{
		{name: "checkpointed database", want: 1},
		{name: "commit left in the WAL is an error", left: "-wal"},
		{name: "unfinished transaction is an error", left: "-journal"},
		{name: "commit left in the WAL beside the link is an error", left: "-wal", besideLink: true},
		{name: "unfinished transaction beside the link is an error", left: "-journal", besideLink: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			copied, link := filepath.Join(t.TempDir(), "copy.db"), filepath.Join(t.TempDir(), "link.db")
			leftTo := copied + tc.left
			if tc.besideLink {
				leftTo = link + tc.left
			}
			for from, to := range map[string]string{live: copied, live + tc.left: leftTo} {
				data, err := os.ReadFile(from)
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(to, data, 0o600))
			}
			blockSQLiteSharedMemory(t, copied)
			require.NoError(t, os.Symlink(copied, link))
			// Windows looks for the shared memory file beside the link.
			blockSQLiteSharedMemory(t, link)
			db, err := openSQLiteReadOnly(link, sqliteReadOptions{})
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, db.Close()) })
			var count int
			err = db.QueryRowContext(t.Context(), "SELECT count(*) FROM messages").Scan(&count)
			assert.Equal(t, tc.want == 0, err != nil, "%v", err)
			assert.Equal(t, tc.want, count)
		})
	}
}

func TestOpenSQLiteReadOnlyClosedWALDoesNotCreateOrTouchSidecars(t *testing.T) {
	t.Parallel()

	createClosedWALDB := func(t *testing.T, dbPath string) {
		t.Helper()
		writer, err := sql.Open("sqlite3", dbPath)
		require.NoError(t, err)
		mustExec(t, writer, `PRAGMA journal_mode=WAL;
			CREATE TABLE messages (content TEXT);
			INSERT INTO messages VALUES ('committed')`)
		require.NoError(t, writer.Close())
		require.NoFileExists(t, dbPath+"-wal")
		require.NoFileExists(t, dbPath+"-shm")
	}

	t.Run("closed WAL database creates no sidecars", func(t *testing.T) {
		t.Parallel()
		dbPath := filepath.Join(t.TempDir(), "closed.db")
		createClosedWALDB(t, dbPath)

		reader, err := openSQLiteReadOnly(dbPath, sqliteReadOptions{})
		require.NoError(t, err)
		var content string
		require.NoError(t, reader.QueryRowContext(t.Context(), "SELECT content FROM messages").Scan(&content))
		assert.Equal(t, "committed", content)
		assert.NoFileExists(t, dbPath+"-wal", "reading a closed WAL DB must not create -wal while open")
		assert.NoFileExists(t, dbPath+"-shm", "reading a closed WAL DB must not create -shm while open")
		require.NoError(t, reader.Close())
		assert.NoFileExists(t, dbPath+"-wal", "reading a closed WAL DB must not leave -wal after close")
		assert.NoFileExists(t, dbPath+"-shm", "reading a closed WAL DB must not leave -shm after close")
	})

	t.Run("closed WAL database with leftover empty sidecars does not touch them", func(t *testing.T) {
		t.Parallel()
		dbPath := filepath.Join(t.TempDir(), "polluted.db")
		createClosedWALDB(t, dbPath)

		walPath := dbPath + "-wal"
		shmPath := dbPath + "-shm"
		oldTime := time.Now().Add(-time.Hour).Truncate(time.Second)
		require.NoError(t, os.WriteFile(walPath, nil, 0o600))
		require.NoError(t, os.WriteFile(shmPath, make([]byte, 32*1024), 0o600))
		require.NoError(t, os.Chtimes(walPath, oldTime, oldTime))
		require.NoError(t, os.Chtimes(shmPath, oldTime, oldTime))
		walBefore, err := os.Stat(walPath)
		require.NoError(t, err)
		shmBefore, err := os.Stat(shmPath)
		require.NoError(t, err)

		reader, err := openSQLiteReadOnly(dbPath, sqliteReadOptions{})
		require.NoError(t, err)
		var content string
		require.NoError(t, reader.QueryRowContext(t.Context(), "SELECT content FROM messages").Scan(&content))
		assert.Equal(t, "committed", content)
		require.NoError(t, reader.Close())

		walAfter, err := os.Stat(walPath)
		require.NoError(t, err, "leftover empty -wal should not be deleted or recreated")
		assert.Equal(t, walBefore.ModTime(), walAfter.ModTime(), "leftover empty -wal mtime must stay unchanged")
		assert.Equal(t, walBefore.Size(), walAfter.Size())

		shmAfter, err := os.Stat(shmPath)
		require.NoError(t, err, "leftover -shm should not be deleted or recreated")
		assert.Equal(t, shmBefore.ModTime(), shmAfter.ModTime(), "leftover -shm mtime must stay unchanged")
		assert.Equal(t, shmBefore.Size(), shmAfter.Size())
	})

	t.Run("symlink to closed WAL database creates no sidecars", func(t *testing.T) {
		t.Parallel()
		target := filepath.Join(t.TempDir(), "target.db")
		link := filepath.Join(t.TempDir(), "link.db")
		createClosedWALDB(t, target)
		require.NoError(t, os.Symlink(target, link))

		reader, err := openSQLiteReadOnly(link, sqliteReadOptions{})
		require.NoError(t, err)
		var content string
		require.NoError(t, reader.QueryRowContext(t.Context(), "SELECT content FROM messages").Scan(&content))
		assert.Equal(t, "committed", content)
		require.NoError(t, reader.Close())

		for _, base := range []string{target, link} {
			assert.NoFileExists(t, base+"-wal")
			assert.NoFileExists(t, base+"-shm")
		}
	})

	t.Run("rollback journal database remains readable without sidecars", func(t *testing.T) {
		t.Parallel()
		dbPath := filepath.Join(t.TempDir(), "delete-mode.db")
		writer, err := sql.Open("sqlite3", dbPath)
		require.NoError(t, err)
		mustExec(t, writer, `PRAGMA journal_mode=DELETE;
			CREATE TABLE messages (content TEXT);
			INSERT INTO messages VALUES ('delete-mode')`)
		require.NoError(t, writer.Close())

		reader, err := openSQLiteReadOnly(dbPath, sqliteReadOptions{})
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, reader.Close()) })
		var content string
		require.NoError(t, reader.QueryRowContext(t.Context(), "SELECT content FROM messages").Scan(&content))
		assert.Equal(t, "delete-mode", content)
		assert.NoFileExists(t, dbPath+"-wal")
		assert.NoFileExists(t, dbPath+"-shm")
	})

	t.Run("live WAL database with frames still reads uncommitted WAL rows", func(t *testing.T) {
		t.Parallel()
		dbPath := filepath.Join(t.TempDir(), "live.db")
		writer, err := sql.Open("sqlite3", dbPath)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, writer.Close()) })
		writer.SetMaxOpenConns(1)
		mustExec(t, writer, `PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0;
			CREATE TABLE messages (content TEXT);
			INSERT INTO messages VALUES ('checkpointed');
			PRAGMA wal_checkpoint(TRUNCATE);
			INSERT INTO messages VALUES ('in-wal')`)

		walInfo, err := os.Stat(dbPath + "-wal")
		require.NoError(t, err)
		require.Greater(t, walInfo.Size(), sqliteWALHeaderSize)

		reader, err := openSQLiteReadOnly(dbPath, sqliteReadOptions{})
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, reader.Close()) })
		var count int
		require.NoError(t, reader.QueryRowContext(t.Context(), "SELECT count(*) FROM messages").Scan(&count))
		assert.Equal(t, 2, count)
	})

	t.Run("polluted closed WAL DB with recent shm mtime but old DB mtime does not touch sidecars", func(t *testing.T) {
		t.Parallel()
		dbPath := filepath.Join(t.TempDir(), "recent-shm-old-db.db")
		createClosedWALDB(t, dbPath)

		oldDBTime := time.Now().Add(-time.Hour).Truncate(time.Second)
		require.NoError(t, os.Chtimes(dbPath, oldDBTime, oldDBTime))

		walPath := dbPath + "-wal"
		shmPath := dbPath + "-shm"
		recentTime := time.Now().Add(-time.Second).Truncate(time.Second)
		require.NoError(t, os.WriteFile(walPath, nil, 0o600))
		require.NoError(t, os.WriteFile(shmPath, make([]byte, 32*1024), 0o600))
		require.NoError(t, os.Chtimes(walPath, recentTime, recentTime))
		require.NoError(t, os.Chtimes(shmPath, recentTime, recentTime))
		walBefore, err := os.Stat(walPath)
		require.NoError(t, err)
		shmBefore, err := os.Stat(shmPath)
		require.NoError(t, err)

		reader, err := openSQLiteReadOnly(dbPath, sqliteReadOptions{})
		require.NoError(t, err)
		var content string
		require.NoError(t, reader.QueryRowContext(t.Context(), "SELECT content FROM messages").Scan(&content))
		assert.Equal(t, "committed", content)
		require.NoError(t, reader.Close())

		walAfter, err := os.Stat(walPath)
		require.NoError(t, err)
		assert.Equal(t, walBefore.ModTime(), walAfter.ModTime())
		shmAfter, err := os.Stat(shmPath)
		require.NoError(t, err)
		assert.Equal(t, shmBefore.ModTime(), shmAfter.ModTime())
	})
}

func TestOpenSQLiteReadOnlyLiveWALTruncateSafety(t *testing.T) {
	t.Parallel()

	seedHotWALDB := func(t *testing.T, dbPath string, nRows int) *sql.DB {
		t.Helper()
		writer, err := sql.Open("sqlite3", dbPath+"?_busy_timeout=5000")
		require.NoError(t, err)
		t.Cleanup(func() { _ = writer.Close() })
		writer.SetMaxOpenConns(1)
		mustExec(t, writer, `PRAGMA journal_mode=WAL;
			PRAGMA synchronous=NORMAL;
			PRAGMA page_size=4096;
			PRAGMA auto_vacuum=FULL;
			CREATE TABLE messages (id INTEGER PRIMARY KEY, body TEXT);`)
		payload := strings.Repeat("A", 3500)
		tx, err := writer.BeginTx(t.Context(), nil)
		require.NoError(t, err)
		for i := range nRows {
			_, err := tx.ExecContext(t.Context(), `INSERT INTO messages(id, body) VALUES (?, ?)`, i, payload)
			require.NoError(t, err)
		}
		require.NoError(t, tx.Commit())
		mustExec(t, writer, `PRAGMA wal_checkpoint(TRUNCATE);`)
		return writer
	}

	t.Run("active writer after TRUNCATE preserves snapshot isolation across concurrent checkpoint", func(t *testing.T) {
		t.Parallel()
		dbPath := filepath.Join(t.TempDir(), "hot-wal.db")
		writer := seedHotWALDB(t, dbPath, 400)

		reader, err := openSQLiteReadOnly(dbPath, sqliteReadOptions{busyTimeoutMS: 3000})
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, reader.Close()) })

		rows, err := reader.QueryContext(t.Context(), `SELECT id, body FROM messages ORDER BY id`)
		require.NoError(t, err)
		defer rows.Close()

		var sawA, sawZ int
		for sawA+sawZ < 5 && rows.Next() {
			var id int
			var body string
			require.NoError(t, rows.Scan(&id, &body))
			if strings.HasPrefix(body, "A") {
				sawA++
			} else if strings.HasPrefix(body, "Z") {
				sawZ++
			}
		}
		require.Equal(t, 5, sawA)

		tx2, err := writer.BeginTx(t.Context(), nil)
		require.NoError(t, err)
		_, err = tx2.ExecContext(t.Context(), `DELETE FROM messages WHERE id >= 10`)
		require.NoError(t, err)
		for i := 1000; i < 1400; i++ {
			_, err = tx2.ExecContext(t.Context(), `INSERT INTO messages(id, body) VALUES (?, ?)`, i, strings.Repeat("Z", 3500))
			require.NoError(t, err)
		}
		require.NoError(t, tx2.Commit())
		var busy, logFrames, checkpointed int
		require.NoError(t, writer.QueryRowContext(t.Context(), `PRAGMA wal_checkpoint(PASSIVE)`).Scan(&busy, &logFrames, &checkpointed))

		for rows.Next() {
			var id int
			var body string
			require.NoError(t, rows.Scan(&id, &body))
			if strings.HasPrefix(body, "A") {
				sawA++
			} else if strings.HasPrefix(body, "Z") {
				sawZ++
			}
		}
		require.NoError(t, rows.Err())
		assert.Equal(t, 400, sawA, "active WAL reader must see consistent 400 pre-checkpoint rows")
		assert.Zero(t, sawZ, "active WAL reader must not see post-checkpoint rows in its open snapshot")
	})

	t.Run("idle WAL DB opened immutable sees subsequent WAL commit on reused sql.DB", func(t *testing.T) {
		t.Parallel()
		dbPath := filepath.Join(t.TempDir(), "idle-reused.db")
		writer := seedHotWALDB(t, dbPath, 1)

		// Backdate DB and empty sidecars so openSQLiteReadOnly starts in proactive immutable mode.
		oldTime := time.Now().Add(-time.Hour).Truncate(time.Second)
		for _, p := range []string{dbPath, dbPath + "-wal", dbPath + "-shm"} {
			require.NoError(t, os.Chtimes(p, oldTime, oldTime))
		}

		reader, err := openSQLiteReadOnly(dbPath, sqliteReadOptions{busyTimeoutMS: 3000})
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, reader.Close()) })

		var n1 int
		require.NoError(t, reader.QueryRowContext(t.Context(), `SELECT count(*) FROM messages`).Scan(&n1))
		require.Equal(t, 1, n1)

		// Writer commits a new row to -wal while reader's *sql.DB stays open.
		mustExec(t, writer, `INSERT INTO messages(id, body) VALUES (2, 'second')`)

		var n2 int
		require.NoError(t, reader.QueryRowContext(t.Context(), `SELECT count(*) FROM messages`).Scan(&n2))
		assert.Equal(t, 2, n2, "reused *sql.DB must discard stale immutable conn and see new WAL commits")
	})

	t.Run("idle WAL DB opened immutable fails closed if writer checkpoints mid-scan", func(t *testing.T) {
		t.Parallel()
		dbPath := filepath.Join(t.TempDir(), "idle-midscan.db")
		writer := seedHotWALDB(t, dbPath, 400)

		// Backdate DB and empty sidecars so openSQLiteReadOnly starts in proactive immutable mode.
		oldTime := time.Now().Add(-time.Hour).Truncate(time.Second)
		for _, p := range []string{dbPath, dbPath + "-wal", dbPath + "-shm"} {
			require.NoError(t, os.Chtimes(p, oldTime, oldTime))
		}

		reader, err := openSQLiteReadOnly(dbPath, sqliteReadOptions{busyTimeoutMS: 3000})
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, reader.Close()) })

		func() {
			rows, err := reader.QueryContext(t.Context(), `SELECT id, body FROM messages ORDER BY id`)
			require.NoError(t, err)
			defer rows.Close()

			for range 5 {
				require.True(t, rows.Next())
				var id int
				var body string
				require.NoError(t, rows.Scan(&id, &body))
			}

			// Writer wakes up mid-scan, mutates pages, and checkpoints back into the main DB.
			tx2, err := writer.BeginTx(t.Context(), nil)
			require.NoError(t, err)
			_, err = tx2.ExecContext(t.Context(), `DELETE FROM messages WHERE id >= 10`)
			require.NoError(t, err)
			for i := 1000; i < 1400; i++ {
				_, err = tx2.ExecContext(t.Context(), `INSERT INTO messages(id, body) VALUES (?, ?)`, i, strings.Repeat("Z", 3500))
				require.NoError(t, err)
			}
			require.NoError(t, tx2.Commit())
			mustExec(t, writer, `PRAGMA wal_checkpoint(TRUNCATE);`)

			var scanErr error
			for rows.Next() {
				var id int
				var body string
				if err := rows.Scan(&id, &body); err != nil {
					scanErr = err
					break
				}
			}
			require.Error(t, errors.Join(scanErr, rows.Err()),
				"mid-scan checkpoint during proactive immutable read must fail closed rather than silently returning torn rows")
		}()

		// Subsequent query on the same *sql.DB must recover cleanly via WAL-aware mode=ro.
		var count int
		require.NoError(t, reader.QueryRowContext(t.Context(), `SELECT count(*) FROM messages`).Scan(&count))
		assert.Equal(t, 410, count)
	})
}
