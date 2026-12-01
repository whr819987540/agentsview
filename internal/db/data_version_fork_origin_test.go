package db

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// legacyLineage names the line of builds that last wrote an archive before
// this merged build first opened it.
type legacyLineage string

const (
	forkLineage     legacyLineage = "fork"
	upstreamLineage legacyLineage = "upstream"
)

// shapeLegacyArchive gives the closed archive at path the schema its lineage
// had at version: a pre-merge fork build had the sidebar tables and none of
// the tables upstream added after 126; an upstream build had the reverse.
func shapeLegacyArchive(t *testing.T, path string, lineage legacyLineage, version int) {
	t.Helper()
	drop := []string{"session_labels", "codex_fork_state", "commit_trailers"}
	if lineage == upstreamLineage {
		drop = []string{"session_folder_members", "session_folders", "session_end_marks"}
	}
	conn, err := sql.Open(sqliteArchiveDriverName, makeDSN(path, false))
	require.NoError(t, err)
	defer conn.Close()
	for _, table := range drop {
		_, err := conn.ExecContext(t.Context(), "DROP TABLE IF EXISTS "+table)
		require.NoError(t, err)
	}
	_, err = conn.ExecContext(t.Context(), fmt.Sprintf("PRAGMA user_version = %d", version))
	require.NoError(t, err)
	require.NoError(t, conn.Close())
}

// openOnce opens and closes the archive as a merged build's first start does.
// Schema initialization then adds every table either lineage lacked.
func openOnce(t *testing.T, path string) {
	t.Helper()
	d, err := Open(t.Context(), path)
	require.NoError(t, err)
	require.NoError(t, d.Close())
}

// legacyArchive builds a source archive with populate, shapes it as lineage
// left it at version, and opens it once with this build.
func legacyArchive(
	t *testing.T, lineage legacyLineage, version int, populate func(*DB),
) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "old.db")
	src := testDBAtPath(t, path, "src")
	if populate != nil {
		populate(src)
	}
	require.NoError(t, src.Close())
	shapeLegacyArchive(t, path, lineage, version)
	openOnce(t, path)
	return path
}

func attachedDataVersion(t *testing.T, path string) int {
	t.Helper()
	ctx := t.Context()
	conn, err := testDB(t).getWriter().Conn(ctx)
	require.NoError(t, err)
	defer conn.Close()
	_, err = conn.ExecContext(ctx, "ATTACH DATABASE ? AS old_db", path)
	require.NoError(t, err)
	defer func() { _, _ = conn.ExecContext(ctx, "DETACH DATABASE old_db") }()
	version, err := oldDBDataVersion(ctx, conn)
	require.NoError(t, err)
	return version
}

func storedUserVersion(t *testing.T, path string) int {
	t.Helper()
	conn, err := sql.Open(sqliteArchiveDriverName, makeDSN(path, true))
	require.NoError(t, err)
	defer conn.Close()
	version, _, err := readUserVersion(t.Context(), conn)
	require.NoError(t, err)
	return version
}

func TestForkOriginArchiveReadsAsSharedBaseVersion(t *testing.T) {
	for _, tc := range []struct {
		name    string
		lineage legacyLineage
		version int
		// opens counts merged-build opens before the rebuild reads the archive.
		opens int
		// merged keeps both table sets, as on an archive a merged build wrote
		// and `agentsview switch` later lowered for an older build.
		merged bool
		want   int
	}{
		{name: "fork_134", lineage: forkLineage, version: 134, opens: 1, want: forkBaseDataVersion},
		{name: "fork_134_reopened", lineage: forkLineage, version: 134, opens: 2, want: forkBaseDataVersion},
		{name: "fork_127", lineage: forkLineage, version: 127, opens: 1, want: forkBaseDataVersion},
		{name: "fork_135", lineage: forkLineage, version: 135, opens: 1, want: forkBaseDataVersion},
		{name: "fork_134_never_opened", lineage: forkLineage, version: 134, want: forkBaseDataVersion},
		{name: "fork_126", lineage: forkLineage, version: 126, opens: 1, want: 126},
		{name: "upstream_134", lineage: upstreamLineage, version: 134, opens: 1, want: 134},
		{name: "upstream_134_reopened", lineage: upstreamLineage, version: 134, opens: 2, want: 134},
		{name: "upstream_131", lineage: upstreamLineage, version: 131, opens: 2, want: 131},
		{name: "merged_archive_lowered_to_134", version: 134, opens: 2, merged: true, want: 134},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "old.db")
			require.NoError(t, testDBAtPath(t, path, "src").Close())
			if tc.merged {
				conn, err := sql.Open(sqliteArchiveDriverName, makeDSN(path, false))
				require.NoError(t, err)
				_, err = conn.ExecContext(t.Context(), fmt.Sprintf("PRAGMA user_version = %d", tc.version))
				require.NoError(t, err)
				require.NoError(t, conn.Close())
			} else {
				shapeLegacyArchive(t, path, tc.lineage, tc.version)
			}
			for range tc.opens {
				openOnce(t, path)
			}
			assert.Equal(t, tc.want, attachedDataVersion(t, path))
			assert.Equal(t, tc.version, storedUserVersion(t, path),
				"the stored version is never rewritten")
		})
	}
}

// Each subtest seeds a source archive with the rows one upstream rebuild step
// migrates when the previous archive is below its version gate. A fork archive
// at 134 must take every step, since its rows have upstream 126's shape; an
// upstream archive at 134 already passed the 131 and 134 steps and must not
// repeat them.
func TestForkOriginArchiveRunsUpstreamCodexRebuildSteps(t *testing.T) {
	thread := "codex:" + legacyThread
	page1 := thread + "_" + legacyRoll1
	steps := []struct {
		name string
		// gate is the version below which upstream runs the step.
		gate     int
		populate func(t *testing.T, src *DB)
		// rebuild runs the step against a fresh archive and reports whether
		// it applied.
		rebuild func(t *testing.T, srcPath string) bool
	}{
		{
			name: "revert_page_kept_under_its_page_id",
			gate: codexRevertPageDataVersion,
			populate: func(t *testing.T, src *DB) {
				t.Helper()
				insertSession(t, src, thread, "project", func(s *Session) {
					s.Agent = "codex"
					s.FilePath = legacyPageFile(legacyRoll1)
				})
				insertMessages(t, src, Message{SessionID: thread, Role: "assistant", Content: "Archived page"})
			},
			rebuild: func(t *testing.T, srcPath string) bool {
				t.Helper()
				dst := testDB(t)
				insertSession(t, dst, thread, "project", func(s *Session) { s.Agent = "codex" })
				ids, err := dst.CopyOrphanedDataFromExcluding(t.Context(), srcPath, nil)
				require.NoError(t, err)
				return assert.ObjectsAreEqual([]string{page1}, ids)
			},
		},
		{
			name: "thread_deletion_covers_its_pages",
			gate: codexRevertPageDataVersion,
			populate: func(t *testing.T, src *DB) {
				t.Helper()
				_, err := src.getWriter().Exec(t.Context(), "INSERT INTO excluded_sessions(id) VALUES (?)", thread)
				require.NoError(t, err)
			},
			rebuild: func(t *testing.T, srcPath string) bool {
				t.Helper()
				dst := testDB(t)
				require.NoError(t, dst.CopyExcludedSessionsFrom(t.Context(), srcPath))
				return dst.IsSessionExcluded(t.Context(), page1)
			},
		},
		{
			name: "thread_trash_covers_its_pages",
			gate: codexRevertPageDataVersion,
			populate: func(t *testing.T, src *DB) {
				t.Helper()
				insertSession(t, src, thread, "project", func(s *Session) { s.Agent = "codex" })
				require.NoError(t, src.SoftDeleteSession(t.Context(), thread))
			},
			rebuild: func(t *testing.T, srcPath string) bool {
				t.Helper()
				ctx := t.Context()
				dst := testDB(t)
				require.NoError(t, dst.CopyArchiveIdentityFrom(ctx, srcPath))
				_, err := dst.CopyTrashedDataFrom(ctx, srcPath)
				require.NoError(t, err)
				insertSession(t, dst, page1, "project", func(s *Session) { s.Agent = "codex" })
				require.NoError(t, dst.CopySessionMetadataFrom(ctx, srcPath))
				return dst.IsSessionTrashed(ctx, page1)
			},
		},
		{
			name: "rollout_page_moves_to_canonical_id",
			gate: codexLegacyPageHeaderDataVersion,
			populate: func(t *testing.T, src *DB) {
				t.Helper()
				insertSession(t, src, "codex:"+legacyRoll1, "project", func(s *Session) {
					s.Agent = "codex"
					s.FilePath = legacyPageFile(legacyRoll1)
				})
				_, err := src.getWriter().Exec(t.Context(),
					"INSERT INTO starred_sessions(session_id) VALUES (?)", "codex:"+legacyRoll1)
				require.NoError(t, err)
			},
			rebuild: func(t *testing.T, srcPath string) bool {
				t.Helper()
				ctx := t.Context()
				dst := testDB(t)
				insertSession(t, dst, thread, "project", func(s *Session) { s.Agent = "codex" })
				_, err := dst.CopyOrphanedDataFromExcluding(ctx, srcPath, nil)
				require.NoError(t, err)
				require.NoError(t, dst.CopySessionMetadataFrom(ctx, srcPath))
				moved, err := dst.GetSession(ctx, page1)
				require.NoError(t, err)
				var starred int
				require.NoError(t, dst.getReader().QueryRow(ctx,
					"SELECT count(*) FROM starred_sessions WHERE session_id = ?", page1).Scan(&starred))
				return moved != nil && starred == 1
			},
		},
		{
			name: "rollout_deletion_covers_canonical_page",
			gate: codexLegacyPageHeaderDataVersion,
			populate: func(t *testing.T, src *DB) {
				t.Helper()
				_, err := src.getWriter().Exec(t.Context(),
					"INSERT INTO excluded_sessions(id) VALUES (?)", "codex:"+legacyRoll1)
				require.NoError(t, err)
			},
			rebuild: func(t *testing.T, srcPath string) bool {
				t.Helper()
				// Reads match a page by its bare rollout ID at any version, so
				// check the row the step adds for the purge and inventory.
				dst := testDB(t)
				insertSession(t, dst, page1, "project", func(s *Session) { s.Agent = "codex" })
				require.NoError(t, dst.CopyExcludedSessionsFrom(t.Context(), srcPath))
				var rows int
				require.NoError(t, dst.getReader().QueryRow(t.Context(),
					"SELECT count(*) FROM excluded_sessions WHERE id = ?", page1).Scan(&rows))
				return rows == 1
			},
		},
	}
	for _, step := range steps {
		for _, lineage := range []legacyLineage{forkLineage, upstreamLineage} {
			t.Run(step.name+"/"+string(lineage)+"_134", func(t *testing.T) {
				srcPath := legacyArchive(t, lineage, 134, func(src *DB) { step.populate(t, src) })
				want := lineage == forkLineage || 134 < step.gate
				assert.Equal(t, want, step.rebuild(t, srcPath))
			})
		}
	}
}
