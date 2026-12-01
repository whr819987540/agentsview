package sync

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.kenn.io/agentsview/internal/db"
	"go.kenn.io/agentsview/internal/dbtest"
	"go.kenn.io/agentsview/internal/parser"
	"go.kenn.io/agentsview/internal/testjsonl"
)

// ringSessionID names member i of a test family.
func ringSessionID(i int) string {
	return fmt.Sprintf("c1000000-0000-4000-8000-%012d", i)
}

// writeRecordedFork writes a Claude transcript for session i that starts at
// hour 10+i and, when forkOf is not negative, records with a derived-from
// record that it was forked from session forkOf.
func writeRecordedFork(t *testing.T, dir string, i, forkOf int) {
	t.Helper()
	id := ringSessionID(i)
	ts := fmt.Sprintf("2026-11-27T%02d:00:00Z", 10+i)
	var lines []string
	if forkOf >= 0 {
		lines = append(lines, fmt.Sprintf(
			`{"type":"derived-from","v":1,"sessionId":%q,"sessions":[{"type":"claude_code_session","id":%q,"via":"fork"}]}`,
			id, ringSessionID(forkOf),
		))
	}
	lines = append(lines,
		testjsonl.ClaudeEntryJSON("user", fmt.Sprintf("question %d", i), ts, fmt.Sprintf("u-%d", i), "", "/work"),
		testjsonl.ClaudeEntryJSON("assistant", fmt.Sprintf("answer %d", i), ts, fmt.Sprintf("a-%d", i), fmt.Sprintf("u-%d", i), "/work"),
	)
	require.NoError(t, os.WriteFile(
		filepath.Join(dir, id+".jsonl"), []byte(testjsonl.JoinJSONL(lines...)), 0o644,
	))
}

// storedParents returns the stored parent of each family member.
func storedParents(t *testing.T, database *db.DB, n int) map[string]string {
	t.Helper()
	parents := make(map[string]string, n)
	for i := range n {
		sess, err := database.GetSession(t.Context(), ringSessionID(i))
		require.NoError(t, err)
		require.NotNil(t, sess, ringSessionID(i))
		parents[ringSessionID(i)] = derefString(sess.ParentSessionID)
	}
	return parents
}

// requireNoParentCycle follows each stored parent chain and fails when it
// returns to a session it already passed.
func requireNoParentCycle(t *testing.T, parents map[string]string) {
	t.Helper()
	for start := range parents {
		seen := map[string]bool{}
		for id := start; id != ""; id = parents[id] {
			require.False(t, seen[id], "parent cycle through %s", id)
			seen[id] = true
		}
	}
}

// Each transcript of a ring records the previous one as its fork parent and
// the first records the last. The parser takes each record at its word, so
// only the write can see that the links loop. The oldest session's link
// points at a younger session, so it is the one refused, and the family
// keeps the chain from its root.
func TestSyncRefusesRecordedForkParentCycle(t *testing.T) {
	t.Parallel()
	for _, n := range []int{3, 6} {
		t.Run(fmt.Sprintf("%d sessions", n), func(t *testing.T) {
			t.Parallel()
			database := openTestDB(t)
			root := t.TempDir()
			dir := filepath.Join(root, "project")
			require.NoError(t, os.MkdirAll(dir, 0o755))
			for i := range n {
				writeRecordedFork(t, dir, i, (i+n-1)%n)
			}
			engine := NewEngine(t.Context(), database, EngineConfig{
				AgentDirs: map[parser.AgentType][]string{parser.AgentClaude: {root}},
				Machine:   "local",
			})
			t.Cleanup(engine.Close)
			require.Equal(t, n, engine.SyncAll(t.Context(), nil).Synced)

			parents := storedParents(t, database, n)
			requireNoParentCycle(t, parents)
			want := map[string]string{ringSessionID(0): ""}
			for i := 1; i < n; i++ {
				want[ringSessionID(i)] = ringSessionID(i - 1)
			}
			assert.Equal(t, want, parents)
		})
	}
}

// A link written later that would close a loop with links already stored is
// refused, and the stored links stay.
func TestSyncRefusesLineageLinkClosingStoredChain(t *testing.T) {
	t.Parallel()
	const n = 4
	database := openTestDB(t)
	root := t.TempDir()
	dir := filepath.Join(root, "project")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	writeRecordedFork(t, dir, 0, -1)
	for i := 1; i < n; i++ {
		writeRecordedFork(t, dir, i, i-1)
	}
	cfg := EngineConfig{
		AgentDirs: map[parser.AgentType][]string{parser.AgentClaude: {root}},
		Machine:   "local",
	}
	engine := NewEngine(t.Context(), database, cfg)
	t.Cleanup(engine.Close)
	require.Equal(t, n, engine.SyncAll(t.Context(), nil).Synced)

	// The root now records the newest session as its fork parent.
	writeRecordedFork(t, dir, 0, n-1)
	future := time.Now().Add(time.Hour)
	require.NoError(t, os.Chtimes(filepath.Join(dir, ringSessionID(0)+".jsonl"), future, future))
	require.Equal(t, 1, engine.SyncAll(t.Context(), nil).Synced)

	parents := storedParents(t, database, n)
	requireNoParentCycle(t, parents)
	assert.Empty(t, parents[ringSessionID(0)])
	for i := 1; i < n; i++ {
		assert.Equal(t, ringSessionID(i-1), parents[ringSessionID(i)])
	}
}

// A chain deeper than the walk's bound is not mistaken for a loop.
func TestRefuseLineageParentCyclesAcceptsDeepChain(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	const depth = lineageCycleMaxSteps + 6
	for i := range depth {
		id := fmt.Sprintf("deep-%03d", i)
		var opts []func(*db.Session)
		if i > 0 {
			parent := fmt.Sprintf("deep-%03d", i-1)
			opts = append(opts, func(s *db.Session) {
				s.ParentSessionID = &parent
				s.RelationshipType = string(parser.RelContinuation)
			})
		}
		dbtest.SeedSession(t, database, id, "project", opts...)
	}
	engine := &Engine{db: database}
	batch := []pendingWrite{{sess: parser.ParsedSession{
		ID:               "deep-tail",
		ParentSessionID:  fmt.Sprintf("deep-%03d", depth-1),
		RelationshipType: parser.RelFork,
	}}}
	require.NoError(t, engine.refuseLineageParentCycles(t.Context(), batch))
	assert.Equal(t, fmt.Sprintf("deep-%03d", depth-1), batch[0].sess.ParentSessionID)
	assert.Equal(t, parser.RelFork, batch[0].sess.RelationshipType)
}
