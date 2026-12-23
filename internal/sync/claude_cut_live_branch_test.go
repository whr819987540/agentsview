package sync_test

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.kenn.io/agentsview/internal/db"
	"go.kenn.io/agentsview/internal/parser"
	"go.kenn.io/agentsview/internal/testjsonl"
)

// claudeRewoundLines is a transcript whose user ran four turns, rewound to the
// first reply, and went on from there.
func claudeRewoundLines() []string {
	return []string{
		testjsonl.ClaudeEntryJSON("user", "root prompt", "2026-01-01T00:00:00Z", "u1", ""),
		claudeUsageAssistantJSON("a1", "u1", "m1", "2026-01-01T00:00:01Z", "root reply", 10),
		testjsonl.ClaudeEntryJSON("user", "old two", "2026-01-01T00:00:02Z", "u2", "a1"),
		testjsonl.ClaudeEntryJSON("user", "old three", "2026-01-01T00:00:04Z", "u3", "u2"),
		testjsonl.ClaudeEntryJSON("user", "old four", "2026-01-01T00:00:06Z", "u4", "u3"),
		testjsonl.ClaudeEntryJSON("user", "old five", "2026-01-01T00:00:08Z", "u5", "u4"),
		testjsonl.ClaudeEntryJSON("user", "live prompt", "2026-01-01T00:01:00Z", "f1", "a1"),
		claudeUsageAssistantJSON("fa1", "f1", "mf1", "2026-01-01T00:01:01Z", "live reply", 10),
	}
}

// The session follows the branch written last, so a rewrite cut off between an
// abandoned branch and the live one parses as the abandoned branch. That must
// not replace the live conversation in the archive.
func TestClaudeRewriteCutBeforeLiveBranchKeepsIt(t *testing.T) {
	t.Parallel()
	env := setupSingleAgentTestEnv(t, parser.AgentClaude)
	t.Cleanup(env.engine.Close)

	lines := claudeRewoundLines()
	path := env.writeClaudeSession(t, "proj", "rewound.jsonl", testjsonl.JoinJSONL(lines...))
	env.engine.SyncAll(t.Context(), nil)

	assertArchive := func() {
		t.Helper()
		assertMessageContent(t, env.db, "rewound",
			"root prompt", "root reply", "live prompt", "live reply")
		assertMessageContent(t, env.db, "rewound-u2", "old two", "old three", "old four", "old five")
		fork, err := env.db.GetSessionFull(t.Context(), "rewound-u2")
		require.NoError(t, err)
		require.NotNil(t, fork)
		assert.Nil(t, fork.SourceMissingAt)
	}
	assertArchive()

	torn := testjsonl.JoinJSONL(lines[:6]...) + lines[6][:32]
	require.NoError(t, os.WriteFile(path, []byte(torn), 0o644))
	require.NoError(t, env.engine.SyncPathsContext(t.Context(), []string{path}))
	assertArchive()

	// The finished rewrite is read whole again.
	require.NoError(t, os.WriteFile(path, []byte(testjsonl.JoinJSONL(lines...)), 0o644))
	require.NoError(t, env.engine.SyncPathsContext(t.Context(), []string{path}))
	assertArchive()
	main, err := env.db.GetSessionFull(t.Context(), "rewound")
	require.NoError(t, err)
	require.NotNil(t, main)
	assert.Equal(t, db.CurrentDataVersion(), main.DataVersion)
}

// A rewrite can also end on a complete line of the abandoned branch. Nothing
// marks it unfinished, so it replaces the session, and the archive must hold
// that branch alone instead of its later turns appended to the live ones.
func TestClaudeCompleteRewriteOntoOlderBranchDoesNotMixBranches(t *testing.T) {
	t.Parallel()
	env := setupSingleAgentTestEnv(t, parser.AgentClaude)
	t.Cleanup(env.engine.Close)

	lines := claudeRewoundLines()
	path := env.writeClaudeSession(t, "proj", "rewound.jsonl", testjsonl.JoinJSONL(lines...))
	env.engine.SyncAll(t.Context(), nil)

	require.NoError(t, os.WriteFile(path, []byte(testjsonl.JoinJSONL(lines[:6]...)), 0o644))
	require.NoError(t, env.engine.SyncPathsContext(t.Context(), []string{path}))
	assertMessageContent(t, env.db, "rewound",
		"root prompt", "root reply", "old two", "old three", "old four", "old five")
}
