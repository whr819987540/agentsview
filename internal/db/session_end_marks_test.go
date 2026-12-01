package db

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSessionEndMarkLifecycle(t *testing.T) {
	d := testDB(t)
	ctx := t.Context()
	insertSession(t, d, "ended", "alpha", func(s *Session) {
		s.StartedAt = new("2026-10-01T09:00:00Z")
		s.EndedAt = new("2026-10-01T10:00:00Z")
	})
	insertSession(t, d, "unstarted", "alpha")

	marks, err := d.ListSessionEndMarks(ctx)
	require.NoError(t, err)
	assert.Empty(t, marks)
	assert.NotNil(t, marks, "an empty list encodes as [] for the API")

	mark, ok, err := d.MarkSessionEnded(ctx, "ended", EndMarkRow, EndMarkDone)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, SessionEndMark{SessionID: "ended", ActivityAt: "2026-10-01T10:00:00Z", Kind: EndMarkRow, State: EndMarkDone}, mark,
		"the mark returns what it stored")
	_, ok, err = d.MarkSessionEnded(ctx, "missing", EndMarkRow, EndMarkDone)
	require.NoError(t, err)
	assert.False(t, ok, "a mark needs an existing session")

	// A session with neither start nor end falls back to its creation time.
	_, ok, err = d.MarkSessionEnded(ctx, "unstarted", EndMarkRow, EndMarkDone)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, map[string]string{
		"ended":     "2026-10-01T10:00:00Z",
		"unstarted": sessionCreatedAt(t, d, "unstarted"),
	}, endMarkActivity(t, d))

	// Marking again after new activity moves the mark to it.
	insertSession(t, d, "ended", "alpha", func(s *Session) {
		s.StartedAt = new("2026-10-01T09:00:00Z")
		s.EndedAt = new("2026-10-03T12:00:00Z")
	})
	_, ok, err = d.MarkSessionEnded(ctx, "ended", EndMarkRow, EndMarkDone)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "2026-10-03T12:00:00Z", endMarkActivity(t, d)["ended"])

	require.NoError(t, d.UnmarkSessionEnded(ctx, "ended", EndMarkRow, EndMarkDone))
	require.NoError(t, d.UnmarkSessionEnded(ctx, "ended", EndMarkRow, EndMarkDone), "unmarking twice succeeds")
	assert.NotContains(t, endMarkActivity(t, d), "ended")

	require.NoError(t, d.DeleteSession(ctx, "unstarted"))
	assert.NotContains(t, endMarkActivity(t, d), "unstarted",
		"deleting a session removes its mark")
}

// seedEndMarkRow stores a sidebar row: root, a continuation, a subagent of
// the continuation, an empty child and a trashed child.
func seedEndMarkRow(t *testing.T, d *DB) {
	t.Helper()
	insertSession(t, d, "root", "alpha", func(s *Session) {
		s.StartedAt = new("2026-10-01T09:00:00Z")
		s.EndedAt = new("2026-10-01T10:00:00Z")
	})
	insertSession(t, d, "cont", "alpha", func(s *Session) {
		s.ParentSessionID = new("root")
		s.RelationshipType = "continuation"
		s.StartedAt = new("2026-10-01T10:01:00Z")
		s.EndedAt = new("2026-10-01T10:30:00Z")
	})
	insertSession(t, d, "sub", "alpha", func(s *Session) {
		s.ParentSessionID = new("cont")
		s.RelationshipType = "subagent"
		s.StartedAt = new("2026-10-01T10:10:00Z")
		// Later than cont's end by half a second. Compared as text it
		// sorts before "2026-10-01T10:30:00Z".
		s.EndedAt = new("2026-10-01T10:30:00.5Z")
	})
	insertSession(t, d, "empty", "alpha", func(s *Session) {
		s.ParentSessionID = new("root")
		s.MessageCount = 0
		s.EndedAt = new("2026-10-01T12:00:00Z")
	})
	insertSession(t, d, "unrelated", "alpha", func(s *Session) {
		s.EndedAt = new("2026-10-01T13:00:00Z")
	})
}

func TestMarkSessionEndedTakesTheWholeRowsLatestActivity(t *testing.T) {
	tests := []struct {
		name   string
		target string
		trash  bool
		want   string
	}{
		{
			name:   "root mark covers its continuation and subagent",
			target: "root",
			want:   "2026-10-01T10:30:00.5Z",
		},
		{
			name:   "a mark on a session lower in the row walks up to its root",
			target: "cont",
			want:   "2026-10-01T10:30:00.5Z",
		},
		{
			name:   "trashed sessions still count",
			target: "root",
			trash:  true,
			want:   "2026-10-01T11:00:00Z",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := testDB(t)
			ctx := t.Context()
			seedEndMarkRow(t, d)
			if tt.trash {
				insertSession(t, d, "trashed", "alpha", func(s *Session) {
					s.ParentSessionID = new("root")
					s.EndedAt = new("2026-10-01T11:00:00Z")
				})
				require.NoError(t, d.SoftDeleteSession(ctx, "trashed"))
			}

			mark, ok, err := d.MarkSessionEnded(ctx, tt.target, EndMarkRow, EndMarkDone)
			require.NoError(t, err)
			require.True(t, ok)
			assert.Equal(t, tt.want, mark.ActivityAt)
			assert.Equal(t, map[string]string{tt.target: tt.want}, endMarkActivity(t, d))
		})
	}
}

// seedBranchRow stores a sidebar row with two forks of the root: "fork",
// whose subagent is its latest activity, and "sibling", the row's latest.
func seedBranchRow(t *testing.T, d *DB) {
	t.Helper()
	insertSession(t, d, "root", "alpha", func(s *Session) {
		s.StartedAt = new("2026-10-01T09:00:00Z")
		s.EndedAt = new("2026-10-01T10:00:00Z")
	})
	insertSession(t, d, "fork", "alpha", func(s *Session) {
		s.ParentSessionID = new("root")
		s.RelationshipType = "fork"
		s.StartedAt = new("2026-10-01T10:05:00Z")
		s.EndedAt = new("2026-10-01T10:20:00Z")
	})
	insertSession(t, d, "forksub", "alpha", func(s *Session) {
		s.ParentSessionID = new("fork")
		s.RelationshipType = "subagent"
		s.StartedAt = new("2026-10-01T10:10:00Z")
		s.EndedAt = new("2026-10-01T10:40:00Z")
	})
	insertSession(t, d, "sibling", "alpha", func(s *Session) {
		s.ParentSessionID = new("root")
		s.RelationshipType = "fork"
		s.StartedAt = new("2026-10-01T10:30:00Z")
		s.EndedAt = new("2026-10-01T11:00:00Z")
	})
}

func TestMarkSessionEndedTakesTheCoveredSessionsLatestActivity(t *testing.T) {
	tests := []struct {
		name   string
		target string
		kind   string
		want   string
	}{
		{
			name:   "a branch mark covers the fork and its subagent, not its sibling",
			target: "fork",
			kind:   EndMarkBranch,
			want:   "2026-10-01T10:40:00Z",
		},
		{
			name:   "a row mark on the fork covers the whole row",
			target: "fork",
			kind:   EndMarkRow,
			want:   "2026-10-01T11:00:00Z",
		},
		{
			name:   "a branch mark on the root covers every descendant",
			target: "root",
			kind:   EndMarkBranch,
			want:   "2026-10-01T11:00:00Z",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := testDB(t)
			seedBranchRow(t, d)

			mark, ok, err := d.MarkSessionEnded(t.Context(), tt.target, tt.kind, EndMarkDone)
			require.NoError(t, err)
			require.True(t, ok)
			want := SessionEndMark{SessionID: tt.target, ActivityAt: tt.want, Kind: tt.kind, State: EndMarkDone}
			assert.Equal(t, want, mark)
			marks, err := d.ListSessionEndMarks(t.Context())
			require.NoError(t, err)
			assert.Equal(t, []SessionEndMark{want}, marks)
		})
	}
}

func TestListSessionEndMarksDropsOutdatedBranchMarks(t *testing.T) {
	d := testDB(t)
	ctx := t.Context()
	seedBranchRow(t, d)
	_, ok, err := d.MarkSessionEnded(ctx, "fork", EndMarkBranch, EndMarkDone)
	require.NoError(t, err)
	require.True(t, ok)

	// The sibling is resumed: the branch mark still holds.
	insertSession(t, d, "sibling", "alpha", func(s *Session) {
		s.ParentSessionID = new("root")
		s.RelationshipType = "fork"
		s.EndedAt = new("2026-10-01T15:00:00Z")
	})
	assert.Equal(t, map[string]string{"fork": "2026-10-01T10:40:00Z"}, endMarkActivity(t, d),
		"activity outside the branch keeps its mark")

	// The fork's subagent runs again: the branch has newer activity.
	insertSession(t, d, "forksub", "alpha", func(s *Session) {
		s.ParentSessionID = new("fork")
		s.RelationshipType = "subagent"
		s.EndedAt = new("2026-10-01T16:00:00Z")
	})
	assert.Empty(t, endMarkActivity(t, d), "activity inside the branch ends its mark")
	assert.Empty(t, storedEndMarkIDs(t, d), "listing deletes the outdated mark")
}

func TestSessionEndMarkKindsOnOneSession(t *testing.T) {
	d := testDB(t)
	ctx := t.Context()
	seedBranchRow(t, d)

	_, ok, err := d.MarkSessionEnded(ctx, "fork", EndMarkRow, EndMarkDone)
	require.NoError(t, err)
	require.True(t, ok)
	_, ok, err = d.MarkSessionEnded(ctx, "fork", EndMarkBranch, EndMarkDone)
	require.NoError(t, err)
	require.True(t, ok)
	marks, err := d.ListSessionEndMarks(ctx)
	require.NoError(t, err)
	assert.Equal(t, []SessionEndMark{
		{SessionID: "fork", ActivityAt: "2026-10-01T10:40:00Z", Kind: EndMarkBranch, State: EndMarkDone},
	}, marks, "a session holds one mark; the newer kind replaces the older")

	require.NoError(t, d.UnmarkSessionEnded(ctx, "fork", EndMarkRow, EndMarkDone))
	assert.Equal(t, []string{"fork"}, storedEndMarkIDs(t, d),
		"removing a row mark keeps the branch mark")
	require.NoError(t, d.UnmarkSessionEnded(ctx, "fork", EndMarkBranch, EndMarkDone))
	assert.Empty(t, storedEndMarkIDs(t, d))

	_, _, err = d.MarkSessionEnded(ctx, "fork", "thread", EndMarkDone)
	require.ErrorContains(t, err, `unknown end mark kind "thread"`)
	require.ErrorContains(t, d.UnmarkSessionEnded(ctx, "fork", "", EndMarkDone), "unknown end mark kind")
}

func TestSessionEndMarkKindMigrationKeepsLegacyMarksAsRowMarks(t *testing.T) {
	path := createClosedTestDB(t, tempDBPath(t, "sessions.db"), func(d *DB) {
		seedBranchRow(t, d)
		_, ok, err := d.MarkSessionEnded(t.Context(), "fork", EndMarkRow, EndMarkDone)
		require.NoError(t, err)
		require.True(t, ok)
	})
	execRawSQLite(t, path, "ALTER TABLE session_end_marks DROP COLUMN kind")

	d, err := Open(t.Context(), path)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, d.Close()) })

	marks, err := d.ListSessionEndMarks(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []SessionEndMark{
		{SessionID: "fork", ActivityAt: "2026-10-01T11:00:00Z", Kind: EndMarkRow, State: EndMarkDone},
	}, marks)
}

func TestMarkSessionEndedSkipsEmptyTimestamps(t *testing.T) {
	d := testDB(t)
	insertSession(t, d, "legacy", "alpha", func(s *Session) {
		s.StartedAt = new("2026-10-01T09:00:00Z")
		s.EndedAt = new("")
	})

	mark, ok, err := d.MarkSessionEnded(t.Context(), "legacy", EndMarkRow, EndMarkDone)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "2026-10-01T09:00:00Z", mark.ActivityAt,
		"an empty end time falls back to the start time")
}

func TestMarkSessionEndedSurvivesAParentCycle(t *testing.T) {
	d := testDB(t)
	insertSession(t, d, "a", "alpha", func(s *Session) {
		s.ParentSessionID = new("b")
		s.EndedAt = new("2026-10-01T10:00:00Z")
	})
	insertSession(t, d, "b", "alpha", func(s *Session) {
		s.ParentSessionID = new("a")
		s.EndedAt = new("2026-10-01T11:00:00Z")
	})

	mark, ok, err := d.MarkSessionEnded(t.Context(), "a", EndMarkRow, EndMarkDone)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "2026-10-01T11:00:00Z", mark.ActivityAt)
}

func TestListSessionEndMarksDropsOutdatedMarks(t *testing.T) {
	d := testDB(t)
	ctx := t.Context()
	seedEndMarkRow(t, d)
	for _, id := range []string{"root", "unrelated"} {
		_, ok, err := d.MarkSessionEnded(ctx, id, EndMarkRow, EndMarkDone)
		require.NoError(t, err)
		require.True(t, ok)
	}

	// The continuation is resumed after the mark.
	insertSession(t, d, "cont", "alpha", func(s *Session) {
		s.ParentSessionID = new("root")
		s.RelationshipType = "continuation"
		s.StartedAt = new("2026-10-01T10:01:00Z")
		s.EndedAt = new("2026-10-01T14:00:00Z")
	})
	assert.Equal(t, map[string]string{"unrelated": "2026-10-01T13:00:00Z"},
		endMarkActivity(t, d), "new activity in the row ends the mark")
	assert.Equal(t, []string{"unrelated"}, storedEndMarkIDs(t, d),
		"listing deletes the outdated mark")

	// Trashing, then deleting, the resumed session must not bring the
	// mark back.
	require.NoError(t, d.SoftDeleteSession(ctx, "cont"))
	assert.NotContains(t, endMarkActivity(t, d), "root")
	require.NoError(t, d.DeleteSession(ctx, "cont"))
	assert.NotContains(t, endMarkActivity(t, d), "root")
}

func TestListSessionEndMarksForScope(t *testing.T) {
	d := testDB(t)
	ctx := t.Context()
	for _, s := range []struct{ id, project string }{
		{"a1", "alpha"}, {"b1", "beta"}, {"g1", "gamma"},
	} {
		insertSession(t, d, s.id, s.project, func(sess *Session) {
			sess.EndedAt = new("2026-10-01T10:00:00Z")
		})
		_, ok, err := d.MarkSessionEnded(ctx, s.id, EndMarkRow, EndMarkDone)
		require.NoError(t, err)
		require.True(t, ok)
	}

	tests := []struct {
		name              string
		projects, exclude []string
		want              []string
	}{
		{name: "unscoped", want: []string{"a1", "b1", "g1"}},
		{name: "projects", projects: []string{"alpha", "gamma"}, want: []string{"a1", "g1"}},
		{name: "excluded", exclude: []string{"alpha"}, want: []string{"b1", "g1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			marks, err := d.ListSessionEndMarksForScope(ctx, tt.projects, tt.exclude)
			require.NoError(t, err)
			ids := make([]string, 0, len(marks))
			for _, mark := range marks {
				ids = append(ids, mark.SessionID)
			}
			assert.Equal(t, tt.want, ids)
		})
	}
}

func TestListSessionEndMarksDropsMarksWithoutATime(t *testing.T) {
	d := testDB(t)
	insertSession(t, d, "legacy", "alpha", func(s *Session) {
		s.EndedAt = new("2026-10-01T10:00:00Z")
	})
	_, err := d.getWriter().Exec(t.Context(),
		`INSERT INTO session_end_marks (session_id, activity_at) VALUES ('legacy', '')`)
	require.NoError(t, err)

	assert.Empty(t, endMarkActivity(t, d))
	assert.Empty(t, storedEndMarkIDs(t, d))
}

func TestCopySessionMetadataFromPreservesSessionEndMarks(t *testing.T) {
	tests := []struct {
		name       string
		legacy     bool
		branchKind string
		keptState  string
	}{
		{name: "kinds and states are kept", branchKind: EndMarkBranch, keptState: EndMarkLater},
		{
			name: "marks from before kinds and states cover a row and mean done", legacy: true,
			branchKind: EndMarkRow, keptState: EndMarkDone,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			dir := t.TempDir()
			srcPath := filepath.Join(dir, "src.db")
			src, err := Open(ctx, srcPath)
			require.NoError(t, err)
			for _, id := range []string{"kept", "branch", "gone"} {
				insertSession(t, src, id, "alpha", func(s *Session) {
					s.EndedAt = new("2026-10-01T10:00:00Z")
				})
			}
			for id, mark := range map[string][2]string{
				"kept":   {EndMarkRow, EndMarkLater},
				"branch": {EndMarkBranch, EndMarkDone},
				"gone":   {EndMarkRow, EndMarkDone},
			} {
				_, ok, err := src.MarkSessionEnded(ctx, id, mark[0], mark[1])
				require.NoError(t, err)
				require.True(t, ok)
			}
			require.NoError(t, src.Close())
			if tt.legacy {
				execRawSQLite(t, srcPath, "ALTER TABLE session_end_marks DROP COLUMN kind")
				execRawSQLite(t, srcPath, "ALTER TABLE session_end_marks DROP COLUMN state")
			}

			// The rebuilt archive re-synced only "kept" and "branch".
			dst, err := Open(ctx, filepath.Join(dir, "dst.db"))
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, dst.Close()) })
			for _, id := range []string{"kept", "branch"} {
				insertSession(t, dst, id, "alpha", func(s *Session) {
					s.EndedAt = new("2026-10-01T10:00:00Z")
				})
			}

			require.NoError(t, dst.CopySessionMetadataFrom(t.Context(), srcPath))

			marks, err := dst.ListSessionEndMarks(ctx)
			require.NoError(t, err)
			assert.Equal(t, []SessionEndMark{
				{SessionID: "branch", ActivityAt: "2026-10-01T10:00:00Z", Kind: tt.branchKind, State: EndMarkDone},
				{SessionID: "kept", ActivityAt: "2026-10-01T10:00:00Z", Kind: EndMarkRow, State: tt.keptState},
			}, marks)
		})
	}
}

func TestOpenReadOnlyListsSessionEndMarksAndRejectsEdits(t *testing.T) {
	path := createClosedTestDB(t, tempDBPath(t, "sessions.db"), func(d *DB) {
		for _, id := range []string{"a1", "a2"} {
			insertSession(t, d, id, "alpha", func(s *Session) {
				s.EndedAt = new("2026-10-01T10:00:00Z")
			})
			_, ok, err := d.MarkSessionEnded(t.Context(), id, EndMarkRow, EndMarkDone)
			require.NoError(t, err)
			require.True(t, ok)
		}
		// a2 has activity after its mark.
		insertSession(t, d, "a2", "alpha", func(s *Session) {
			s.EndedAt = new("2026-10-01T11:00:00Z")
		})
	})
	readonly := openReadOnlyTestDB(t, path)

	assert.Equal(t, map[string]string{"a1": "2026-10-01T10:00:00Z"}, endMarkActivity(t, readonly),
		"a read-only archive hides the outdated mark")
	assert.Equal(t, []string{"a1", "a2"}, storedEndMarkIDs(t, readonly),
		"a read-only archive does not delete it")

	ctx := t.Context()
	requireReadOnlyOp(t, "MarkSessionEnded", func() error {
		_, _, err := readonly.MarkSessionEnded(ctx, "a1", EndMarkRow, EndMarkDone)
		return err
	})
	requireReadOnlyOp(t, "UnmarkSessionEnded", func() error {
		return readonly.UnmarkSessionEnded(ctx, "a1", EndMarkRow, EndMarkDone)
	})
}

// endMarkActivity lists end marks as session ID -> activity time.
func endMarkActivity(t *testing.T, d *DB) map[string]string {
	t.Helper()
	marks, err := d.ListSessionEndMarks(t.Context())
	require.NoError(t, err)
	out := make(map[string]string, len(marks))
	for _, mark := range marks {
		out[mark.SessionID] = mark.ActivityAt
	}
	return out
}

// storedEndMarkIDs returns the session IDs of every stored mark, in effect
// or not.
func storedEndMarkIDs(t *testing.T, d *DB) []string {
	t.Helper()
	rows, err := d.getReader().QueryContext(t.Context(),
		`SELECT session_id FROM session_end_marks ORDER BY session_id`)
	require.NoError(t, err)
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		require.NoError(t, rows.Scan(&id))
		ids = append(ids, id)
	}
	require.NoError(t, rows.Err())
	return ids
}

func sessionCreatedAt(t *testing.T, d *DB, id string) string {
	t.Helper()
	var createdAt string
	require.NoError(t, d.getReader().QueryRowContext(t.Context(),
		`SELECT created_at FROM sessions WHERE id = ?`, id).Scan(&createdAt))
	return createdAt
}
