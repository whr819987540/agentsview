package sync_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.kenn.io/agentsview/internal/dbtest"
	"go.kenn.io/agentsview/internal/parser"
	"go.kenn.io/agentsview/internal/sync"
)

// TestSyncAntigravityBrainTranscriptStoresFailedToolCalls pins that a tool the
// brain transcript logged as failed is stored and counted as a failure. The
// output text of a file read says nothing the failure heuristics recognize, so
// only the logged status marks it.
func TestSyncAntigravityBrainTranscriptStoresFailedToolCalls(t *testing.T) {
	t.Parallel()
	database := dbtest.OpenTestDB(t)
	root := t.TempDir()
	engine := sync.NewEngine(t.Context(), database, sync.EngineConfig{
		AgentDirs: map[parser.AgentType][]string{parser.AgentAntigravity: {root}},
		Machine:   "devbox",
	})
	const id = "0d0d0d0d-1111-4222-8333-444444444444"
	path := filepath.Join(root, "brain", id,
		".system_generated", "logs", "transcript_full.jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-07T12:00:00Z","content":"read a.go"}
{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-07T12:00:01Z","tool_calls":[{"name":"view_file","args":{"AbsolutePath":"/w/a.go"}}]}
{"step_index":2,"source":"MODEL","type":"GENERIC","status":"ERROR","created_at":"2026-12-07T12:00:02Z","content":"Created At: 2026-12-07T12:00:02Z\nCompleted At: 2026-12-07T12:00:02Z\nuser rejected this command"}
{"step_index":3,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-07T12:00:03Z","content":"The read was rejected."}
`), 0o600))
	require.Zero(t, engine.SyncAll(t.Context(), nil).Failed)

	msgs := fetchMessages(t, database, "antigravity:"+id)
	require.Len(t, msgs, 3)
	require.Len(t, msgs[1].ToolCalls, 1)
	call := msgs[1].ToolCalls[0]
	assert.Equal(t, "user rejected this command", call.ResultContent)
	require.Len(t, call.ResultEvents, 1)
	assert.Equal(t, "errored", call.ResultEvents[0].Status)
	sess, err := database.GetSession(t.Context(), "antigravity:"+id)
	require.NoError(t, err)
	require.NotNil(t, sess)
	assert.Equal(t, 1, sess.ToolFailureSignalCount)
}
