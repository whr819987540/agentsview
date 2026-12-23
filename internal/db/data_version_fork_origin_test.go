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
	// mergedForkLineage is a fork build from between the two 2026-12 merges,
	// which stamped 198-205 on top of upstream 197.
	mergedForkLineage legacyLineage = "merged_fork"
)

// shapeLegacyArchive gives the closed archive at path the schema its lineage
// had at version: a pre-merge fork build had the sidebar tables and none of
// the tables upstream added after 126; an upstream build had the reverse; a
// fork build after the first merge had both, up to upstream 197.
func shapeLegacyArchive(t *testing.T, path string, lineage legacyLineage, version int) {
	t.Helper()
	var drop []string
	switch lineage {
	case forkLineage:
		drop = []string{
			"TABLE IF EXISTS session_labels", "TABLE IF EXISTS codex_fork_state",
			"TABLE IF EXISTS commit_trailers",
		}
	case upstreamLineage:
		drop = []string{
			"TABLE IF EXISTS session_folder_members", "TABLE IF EXISTS session_folders",
			"TABLE IF EXISTS session_end_marks",
		}
	case mergedForkLineage:
		drop = []string{
			"TRIGGER IF EXISTS session_pr_links_insert", "TRIGGER IF EXISTS session_pr_links_update",
			"TRIGGER IF EXISTS session_pr_links_delete", "TRIGGER IF EXISTS codex_retry_session_excluded",
			"TABLE IF EXISTS session_pr_links", "TABLE IF EXISTS session_push_receipts",
			"TABLE IF EXISTS codex_retry_events", "TABLE IF EXISTS codex_retry_cursors",
		}
	}
	conn, err := sql.Open(sqliteArchiveDriverName, makeDSN(path, false))
	require.NoError(t, err)
	defer conn.Close()
	for _, object := range drop {
		_, err := conn.ExecContext(t.Context(), "DROP "+object)
		require.NoError(t, err)
	}
	if lineage == mergedForkLineage {
		_, err := conn.ExecContext(t.Context(), "ALTER TABLE session_project_assignments DROP COLUMN inherited")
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
		// Fork builds after the first merge ran every upstream step through
		// 197, so their versions read as stored.
		{name: "merged_fork_198", lineage: mergedForkLineage, version: 198, opens: 1, want: 198},
		{name: "merged_fork_205", lineage: mergedForkLineage, version: 205, opens: 2, want: 205},
		{name: "merged_fork_205_never_opened", lineage: mergedForkLineage, version: 205, want: 205},
		{name: "upstream_205", lineage: upstreamLineage, version: 205, opens: 1, want: 205},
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

// Upstream declares every version from 198 through 256 scoped, and this fork
// stamped 198-205 for parser changes of its own. An archive at any of these
// versions must rebuild in full, or sessions of providers outside upstream's
// scopes would keep the output of an older parser.
func TestForkMergeVersionRebuildsArchivesInFull(t *testing.T) {
	for _, tc := range []struct {
		lineage legacyLineage
		version int
	}{
		{forkLineage, 136},
		{mergedForkLineage, 198},
		{mergedForkLineage, 205},
		{upstreamLineage, 205},
		{upstreamLineage, ForkRebuildDataVersion - 1},
	} {
		t.Run(fmt.Sprintf("%s_%d", tc.lineage, tc.version), func(t *testing.T) {
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "old.db")
			src := testDBAtPath(t, path, "src")
			insertSession(t, src, "kept", "project")
			require.NoError(t, src.Close())
			shapeLegacyArchive(t, path, tc.lineage, tc.version)

			needsResync, fullRebuild, schemaRepair, err := ArchiveResyncState(ctx, path)
			require.NoError(t, err)
			assert.True(t, needsResync)
			assert.True(t, fullRebuild)
			assert.False(t, schemaRepair)
			assert.Nil(t, ScopedDataVersionProviders(tc.version, CurrentDataVersion()))

			opened, err := Open(ctx, path)
			require.NoError(t, err)
			assert.True(t, opened.NeedsResync(), "a writable open keeps asking for the rebuild")
			require.NoError(t, opened.Close())
			assert.Equal(t, tc.version, storedUserVersion(t, path),
				"only the rebuild's replacement archive takes the new version")
		})
	}
}

// A rebuild from the fork's last version before the merge carries the fork's
// own curation and session columns, for a session parsed again and for one
// whose source is gone, and fills upstream's tables the old archive lacked.
func TestRebuildFromForkVersion205KeepsForkState(t *testing.T) {
	ctx := t.Context()
	var folderID, nestedID int64
	path := legacyArchive(t, mergedForkLineage, 205, func(src *DB) {
		insertSession(t, src, "plan", "alpha", func(s *Session) { s.EndedAt = new("2026-05-01T10:00:00Z") })
		insertSession(t, src, "exec", "alpha", func(s *Session) { s.EndedAt = new("2026-05-02T10:00:00Z") })
		insertSession(t, src, "gone", "alpha", func(s *Session) {
			s.EndedAt = new("2026-05-03T10:00:00Z")
			s.RewoundInputs = []RewoundInput{{Content: "abandoned prompt"}}
			s.ForkPointUUID = new("parent-message")
			s.PRLinks = []PRLink{{Host: "github.com", Repository: "example/app", Number: 7}}
		})
		folder, err := src.CreateSessionFolder(ctx, "alpha", "Release", nil)
		require.NoError(t, err)
		nested, err := src.CreateSessionFolder(ctx, "alpha", "Docs", &folder.ID)
		require.NoError(t, err)
		folderID, nestedID = folder.ID, nested.ID
		require.NoError(t, src.MoveSessionsToFolder(ctx, nested.ID, []string{"exec", "gone"}))
		_, err = src.SetSessionContinuation(ctx, "exec", "plan")
		require.NoError(t, err)
		_, marked, err := src.MarkSessionEnded(ctx, "gone", EndMarkBranch, EndMarkDone)
		require.NoError(t, err)
		require.True(t, marked)
		_, marked, err = src.MarkSessionEnded(ctx, "exec", EndMarkRow, EndMarkLater)
		require.NoError(t, err)
		require.True(t, marked)
		_, err = src.AssignSessionProject(ctx, "plan", "beta")
		require.NoError(t, err)
	})

	dst := testDB(t)
	for _, id := range []string{"plan", "exec"} {
		insertSession(t, dst, id, "alpha")
	}
	require.NoError(t, dst.CopyArchiveIdentityFrom(ctx, path))
	require.NoError(t, dst.CopyExcludedSessionsFrom(ctx, path))
	require.NoError(t, dst.CopySyncStateFrom(ctx, path))
	copied, err := dst.CopyOrphanedDataFromExcluding(ctx, path, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"gone"}, copied)
	require.NoError(t, dst.CopySessionMetadataFrom(ctx, path))

	folders, err := dst.ListSessionFolders(ctx)
	require.NoError(t, err)
	require.Len(t, folders, 2)
	assert.Equal(t, nestedID, folders[0].ID)
	assert.Equal(t, &folderID, folders[0].ParentID)
	assert.Equal(t, []string{"exec", "gone"}, folders[0].SessionIDs)
	assert.Equal(t, folderID, folders[1].ID)

	links, err := dst.ListSessionContinuations(ctx)
	require.NoError(t, err)
	require.Len(t, links, 1)
	assert.Equal(t, "exec", links[0].SessionID)
	assert.Equal(t, "plan", links[0].PreviousSessionID)

	var marks []SessionEndMark
	rows, err := dst.getReader().Query(ctx,
		`SELECT session_id, activity_at, kind, state FROM session_end_marks ORDER BY session_id`)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var mark SessionEndMark
		require.NoError(t, rows.Scan(&mark.SessionID, &mark.ActivityAt, &mark.Kind, &mark.State))
		marks = append(marks, mark)
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, []SessionEndMark{
		{SessionID: "exec", ActivityAt: "2026-05-02T10:00:00Z", Kind: EndMarkRow, State: EndMarkLater},
		{SessionID: "gone", ActivityAt: "2026-05-03T10:00:00Z", Kind: EndMarkBranch, State: EndMarkDone},
	}, marks)

	inputs, err := dst.GetSessionRewoundInputs(ctx, "gone")
	require.NoError(t, err)
	require.Len(t, inputs, 1)
	assert.Equal(t, "abandoned prompt", inputs[0].Content)
	forkPoint, err := dst.GetSessionForkPoint(ctx, "gone")
	require.NoError(t, err)
	assert.Equal(t, "parent-message", forkPoint)

	moved, err := dst.GetSession(ctx, "plan")
	require.NoError(t, err)
	assert.Equal(t, "beta", moved.Project)
	assert.True(t, moved.ProjectAssigned, "an assignment from before inherited moves stays the user's own")
	var repository string
	require.NoError(t, dst.getReader().QueryRow(ctx,
		`SELECT repository FROM session_pr_links WHERE session_id = 'gone'`).Scan(&repository))
	assert.Equal(t, "example/app", repository)
}
