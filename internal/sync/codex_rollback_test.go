package sync_test

import (
	"database/sql"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.kenn.io/agentsview/internal/db"
	"go.kenn.io/agentsview/internal/testjsonl"
)

const (
	rollbackThread = "019f329b-a65a-7a61-ae6d-9eea81fc4e18"
	rollbackParent = "019f328a-9b2b-7592-bba5-49045a177ca9"
	rollbackFile   = "rollout-2026-07-05T14-08-11-" + rollbackThread + ".jsonl"
	rollbackTime   = "2026-07-05T14:09:00Z"
)

func rollbackAppend(t *testing.T, path string, lines ...string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	_, err = f.WriteString(testjsonl.JoinJSONL(lines...))
	require.NoError(t, err)
	require.NoError(t, f.Close())
}

func rollbackCall(id string) string {
	return testjsonl.CodexFunctionCallWithCallIDJSON("exec_command", id, map[string]any{"cmd": "ls"}, rollbackTime)
}

func rollbackOutput(id, text string) string {
	return testjsonl.CodexFunctionCallOutputJSON(id, text, rollbackTime)
}

// rollbackResults maps each stored call to its result.
func rollbackResults(t *testing.T, database *db.DB) map[string]string {
	t.Helper()
	results := make(map[string]string)
	for _, m := range fetchMessages(t, database, "codex:"+rollbackThread) {
		for _, call := range m.ToolCalls {
			result := call.ResultContent
			if result == "" && len(call.ResultEvents) == 1 {
				result = call.ResultEvents[0].Content
			}
			results[call.ToolUseID] = result
		}
	}
	return results
}

// A command that is still running when the file is first read gets its output
// later. The records a rollback removed hold no stored message, so they must
// not shift where that output goes.
func TestCodexOutputAfterRollbackReachesItsCall(t *testing.T) {
	t.Parallel()
	env := setupTestEnv(t)
	path := env.writeCodexSession(t, "2026/07/05", rollbackFile, testjsonl.JoinJSONL(
		testjsonl.CodexSessionMetaJSON(rollbackThread, "/tmp", "user", rollbackTime),
		testjsonl.CodexMsgJSON("user", "keep question", rollbackTime),
		testjsonl.CodexMsgJSON("assistant", "keep answer", rollbackTime),
		testjsonl.CodexMsgJSON("user", "wrong question", rollbackTime),
		testjsonl.CodexMsgJSON("assistant", "wrong answer", rollbackTime),
		testjsonl.CodexThreadRolledBackJSON(rollbackTime, 1),
		testjsonl.CodexMsgJSON("user", "right question", rollbackTime),
		rollbackCall("c1"), rollbackCall("c2"), rollbackCall("c3"),
	))
	env.engine.SyncAll(t.Context(), nil)

	rollbackAppend(t, path, rollbackOutput("c1", "first output"), rollbackOutput("c2", "second output"))
	env.engine.SyncPaths([]string{path})
	assert.Equal(t, map[string]string{
		"c1": "first output", "c2": "second output", "c3": "",
	}, rollbackResults(t, env.db))

	rollbackAppend(t, path, rollbackOutput("c3", "third output"))
	env.engine.SyncPaths([]string{path})
	assert.Equal(t, map[string]string{
		"c1": "first output", "c2": "second output", "c3": "third output",
	}, rollbackResults(t, env.db))
}

// An output whose call is not stored where the parser expects it is read
// again with the whole file, once, instead of being dropped.
func TestCodexOutputForMissingCallReparsesOnce(t *testing.T) {
	t.Parallel()
	env := setupTestEnv(t)
	path := env.writeCodexSession(t, "2026/07/05", rollbackFile, testjsonl.JoinJSONL(
		testjsonl.CodexSessionMetaJSON(rollbackThread, "/tmp", "user", rollbackTime),
		testjsonl.CodexMsgJSON("user", "question", rollbackTime),
		rollbackCall("c1"),
	))
	env.engine.SyncAll(t.Context(), nil)
	require.NoError(t, env.db.Update(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), "UPDATE tool_calls SET call_index = call_index + 1")
		return err
	}))

	rollbackAppend(t, path, rollbackOutput("c1", "late output"))
	env.engine.SyncPaths([]string{path})
	assert.Equal(t, map[string]string{"c1": "late output"}, rollbackResults(t, env.db))

	revision, err := env.db.TranscriptRevision(t.Context(), "codex:"+rollbackThread)
	require.NoError(t, err)
	env.engine.SyncPaths([]string{path})
	assert.Zero(t, env.engine.SyncAll(t.Context(), nil).Synced, "an unchanged file needs no further parse")
	after, err := env.db.TranscriptRevision(t.Context(), "codex:"+rollbackThread)
	require.NoError(t, err)
	assert.Equal(t, revision, after)
}

// A fork whose parent is gone keeps saved messages its source no longer
// yields. A rollback removes messages on purpose, so those must go.
func TestCodexForkWithoutParentAppliesRollback(t *testing.T) {
	t.Parallel()
	env := setupTestEnv(t)
	turn := func(id, text string) []string {
		return []string{
			testjsonl.CodexTurnContextWithIDJSON("gpt-5.4", id, rollbackTime),
			testjsonl.CodexMsgJSON("user", text+" question", rollbackTime),
			testjsonl.CodexMsgJSON("assistant", text+" answer", rollbackTime),
		}
	}
	lines := append([]string{
		testjsonl.CodexForkedSessionMetaJSON(rollbackThread, rollbackParent, "/tmp", "user", rollbackTime),
	}, turn("019f329c-1116-71e3-8642-dd342794a025", "keep")...)
	lines = append(lines, turn("019f329d-1116-71e3-8642-dd342794a025", "wrong")...)
	path := env.writeCodexSession(t, "2026/07/05", rollbackFile, testjsonl.JoinJSONL(lines...))
	env.engine.SyncAll(t.Context(), nil)

	rollbackAppend(t, path, append(
		[]string{testjsonl.CodexThreadRolledBackJSON(rollbackTime, 1)},
		turn("019f329e-1116-71e3-8642-dd342794a025", "right")...,
	)...)
	env.engine.SyncPaths([]string{path})

	var contents []string
	for _, m := range fetchMessages(t, env.db, "codex:"+rollbackThread) {
		contents = append(contents, m.Content)
	}
	assert.Equal(t, []string{"keep question", "keep answer", "right question", "right answer"}, contents)
}
