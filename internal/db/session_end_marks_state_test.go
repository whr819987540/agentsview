package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// endMarkStates maps each stored mark to its state.
func endMarkStates(t *testing.T, d *DB) map[string]string {
	t.Helper()
	marks, err := d.ListSessionEndMarks(t.Context())
	require.NoError(t, err)
	out := make(map[string]string, len(marks))
	for _, mark := range marks {
		out[mark.SessionID] = mark.State
	}
	return out
}

// A session holds one mark, so the state set last wins, whichever kind it
// covers.
func TestSessionEndMarkStatesReplaceEachOther(t *testing.T) {
	d := testDB(t)
	ctx := t.Context()
	seedBranchRow(t, d)

	steps := []struct {
		kind, state string
	}{
		{EndMarkRow, EndMarkDone},
		{EndMarkRow, EndMarkLater},
		{EndMarkBranch, EndMarkDone},
		{EndMarkBranch, EndMarkLater},
		{EndMarkRow, EndMarkDone},
	}
	for _, step := range steps {
		mark, ok, err := d.MarkSessionEnded(ctx, "fork", step.kind, step.state)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, step.state, mark.State)
		marks, err := d.ListSessionEndMarks(ctx)
		require.NoError(t, err)
		require.Len(t, marks, 1, "after %s %s", step.kind, step.state)
		assert.Equal(t, step.kind, marks[0].Kind)
		assert.Equal(t, step.state, marks[0].State)
	}

	_, _, err := d.MarkSessionEnded(ctx, "fork", EndMarkRow, "soon")
	require.ErrorContains(t, err, `unknown end mark state "soon"`)
	require.ErrorContains(t, d.UnmarkSessionEnded(ctx, "fork", EndMarkRow, ""),
		"unknown end mark state")
}

// A later mark is a reminder: activity after it leaves it in place, while
// the same activity ends a done mark.
func TestLaterMarkOutlivesNewerActivity(t *testing.T) {
	d := testDB(t)
	ctx := t.Context()
	seedEndMarkRow(t, d)
	for id, state := range map[string]string{"root": EndMarkLater, "unrelated": EndMarkDone} {
		_, ok, err := d.MarkSessionEnded(ctx, id, EndMarkRow, state)
		require.NoError(t, err)
		require.True(t, ok)
	}

	// Both rows see activity after their marks.
	insertSession(t, d, "cont", "alpha", func(s *Session) {
		s.ParentSessionID = new("root")
		s.RelationshipType = "continuation"
		s.StartedAt = new("2026-10-01T10:01:00Z")
		s.EndedAt = new("2026-10-01T14:00:00Z")
	})
	insertSession(t, d, "unrelated", "alpha", func(s *Session) {
		s.EndedAt = new("2026-10-01T15:00:00Z")
	})

	assert.Equal(t, map[string]string{"root": EndMarkLater}, endMarkStates(t, d))
	assert.Equal(t, []string{"root"}, storedEndMarkIDs(t, d),
		"listing deletes only the outdated done mark")
}

// Removing a mark names its state, so a request to remove a done mark that
// arrives after the later mark replaced it leaves the later mark.
func TestUnmarkSessionEndedMatchesTheState(t *testing.T) {
	d := testDB(t)
	ctx := t.Context()
	seedBranchRow(t, d)
	_, ok, err := d.MarkSessionEnded(ctx, "fork", EndMarkBranch, EndMarkLater)
	require.NoError(t, err)
	require.True(t, ok)

	require.NoError(t, d.UnmarkSessionEnded(ctx, "fork", EndMarkBranch, EndMarkDone))
	assert.Equal(t, map[string]string{"fork": EndMarkLater}, endMarkStates(t, d))

	require.NoError(t, d.UnmarkSessionEnded(ctx, "fork", EndMarkBranch, EndMarkLater))
	assert.Empty(t, storedEndMarkIDs(t, d))
}

// The cleanup of outdated marks runs after the list read them. A done mark
// set again as later in between keeps its activity time, so the cleanup
// must not take it for the outdated done mark.
func TestDeleteOutdatedSessionEndMarksSparesMarksSetAgainAsLater(t *testing.T) {
	d := testDB(t)
	ctx := t.Context()
	seedBranchRow(t, d)
	done, ok, err := d.MarkSessionEnded(ctx, "fork", EndMarkBranch, EndMarkDone)
	require.NoError(t, err)
	require.True(t, ok)
	later, ok, err := d.MarkSessionEnded(ctx, "fork", EndMarkBranch, EndMarkLater)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, done.ActivityAt, later.ActivityAt, "no activity in between")

	require.NoError(t, d.deleteOutdatedSessionEndMarks(ctx, []SessionEndMark{done}))
	assert.Equal(t, map[string]string{"fork": EndMarkLater}, endMarkStates(t, d))
}

func TestSessionEndMarkStateMigrationKeepsLegacyMarksAsDone(t *testing.T) {
	path := createClosedTestDB(t, tempDBPath(t, "sessions.db"), func(d *DB) {
		seedBranchRow(t, d)
		_, ok, err := d.MarkSessionEnded(t.Context(), "fork", EndMarkBranch, EndMarkLater)
		require.NoError(t, err)
		require.True(t, ok)
	})
	execRawSQLite(t, path, "ALTER TABLE session_end_marks DROP COLUMN state")

	d, err := Open(t.Context(), path)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, d.Close()) })

	marks, err := d.ListSessionEndMarks(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []SessionEndMark{
		{SessionID: "fork", ActivityAt: "2026-10-01T10:40:00Z", Kind: EndMarkBranch, State: EndMarkDone},
	}, marks)

	_, ok, err := d.MarkSessionEnded(t.Context(), "fork", EndMarkBranch, EndMarkLater)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, map[string]string{"fork": EndMarkLater}, endMarkStates(t, d),
		"the migrated column takes later marks")
}
