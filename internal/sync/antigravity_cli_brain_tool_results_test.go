package sync_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.kenn.io/agentsview/internal/db"
	"go.kenn.io/agentsview/internal/parser"
	"go.kenn.io/agentsview/internal/sync"
)

func TestAntigravityCLIBrainTranscriptSyncPairsToolResultsAndKeepsLiveFullFidelity(t *testing.T) {
	t.Parallel()
	const (
		convID    = "b3b3b3b3-0000-4000-8000-000000000003"
		sessionID = "antigravity-cli:" + convID
	)

	root := t.TempDir()
	convDir := filepath.Join(root, "conversations")
	require.NoError(t, os.MkdirAll(convDir, 0o755))

	dbPath := filepath.Join(convDir, convID+".db")
	copyAntigravityCLITestSchemaTemplate(t, dbPath)
	conn := openAntigravityCLITestDB(t, dbPath)
	defer conn.Close()
	_, err := conn.ExecContext(t.Context(),
		`ALTER TABLE steps ADD COLUMN status INTEGER NOT NULL DEFAULT 0`)
	require.NoError(t, err)

	insertStep := func(idx, stepType, status int, text string) {
		t.Helper()
		insertAntigravityCLIStep(t, conn, idx, stepType, text)
		_, err := conn.ExecContext(t.Context(),
			`UPDATE steps SET status = ? WHERE idx = ?`, status, idx)
		require.NoError(t, err)
	}
	// Completed turn (0..3) plus a live GENERATING step (4) not yet in transcript.jsonl.
	insertStep(0, 14, 3, "inspect notes and run status")
	insertStep(1, 15, 3, "sqlite fallback planner")
	insertStep(2, 132, 3, "sqlite fallback file output")
	insertStep(3, 132, 3, "sqlite fallback command output")
	insertStep(4, 15, 8, "streaming reply in progress")
	require.NoError(t, conn.Close())

	transcript := strings.Join([]string{
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-07T12:00:00Z","content":"inspect notes and run status"}`,
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-07T12:00:01Z","thinking":"Check both.","tool_calls":[{"name":"read_file","args":{"Path":"\"/workspace/notes.md\"","StartLine":"1","EndLine":"2"}},{"name":"run_command","args":{"CommandLine":"\"git status -sb\"","WaitMsBeforeAsync":"5000"}}]}`,
		`{"step_index":2,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-07T12:00:02Z","content":"Created At: 2026-12-07T04:00:01-08:00\nCompleted At: 2026-12-07T04:00:02-08:00\nShowing lines 1-2 of 2\n1: hello\n2: world"}`,
		`{"step_index":3,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-07T12:00:03Z","content":"Created At: 2026-12-07T04:00:02-08:00\nCompleted At: 2026-12-07T04:00:03-08:00\nCommand exited with code 0.\n\nCommand output:\n## main"}`,
	}, "\n") + "\n"
	brainPath := filepath.Join(root, "brain", convID, ".system_generated", "logs", "transcript.jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(brainPath), 0o755))
	require.NoError(t, os.WriteFile(brainPath, []byte(transcript), 0o600))

	archivePath := filepath.Join(t.TempDir(), "archive.db")
	database, err := db.Open(t.Context(), archivePath)
	require.NoError(t, err)
	defer func() { require.NoError(t, database.Close()) }()

	engine := sync.NewEngine(t.Context(), database, sync.EngineConfig{
		AgentDirs: map[parser.AgentType][]string{parser.AgentAntigravityCLI: {root}},
		Machine:   "local",
	})
	defer engine.Close()

	require.Equal(t, 1, engine.SyncAll(t.Context(), nil).Synced)

	sess, err := database.GetSessionFull(t.Context(), sessionID)
	require.NoError(t, err)
	assert.Equal(t, parser.TranscriptFidelityFull, sess.TranscriptFidelity)
	assert.Equal(t, 2, sess.MessageCount,
		"paired GENERIC tool-result carriers must be folded and dropped from stored messages")
	assert.Equal(t, 1, sess.UserMessageCount)

	msgs := fetchMessages(t, database, sessionID)
	require.Len(t, msgs, 2)
	assert.Equal(t, "user", msgs[0].Role)
	assert.Equal(t, "inspect notes and run status", msgs[0].Content)

	planner := msgs[1]
	assert.Equal(t, "assistant", planner.Role)
	assert.Equal(t, "[Read: notes.md]\n[Bash: run_command]", planner.Content)
	require.Len(t, planner.ToolCalls, 2)

	var readArgs map[string]any
	require.NoError(t, json.Unmarshal([]byte(planner.ToolCalls[0].InputJSON), &readArgs))
	assert.Equal(t, "/workspace/notes.md", readArgs["Path"])
	assert.Equal(t, "Showing lines 1-2 of 2\n1: hello\n2: world", planner.ToolCalls[0].ResultContent)

	var cmdArgs map[string]any
	require.NoError(t, json.Unmarshal([]byte(planner.ToolCalls[1].InputJSON), &cmdArgs))
	assert.Equal(t, "git status -sb", cmdArgs["CommandLine"])
	assert.Equal(t, "Command exited with code 0.\n\nCommand output:\n## main", planner.ToolCalls[1].ResultContent)
}

func TestAntigravityCLIBrainTranscriptSyncPrefersFullOverCompact(t *testing.T) {
	t.Parallel()
	const (
		convID        = "c4c4c4c4-0000-4000-8000-000000000004"
		sessionID     = "antigravity-cli:" + convID
		wantFullReply = "| arm | tok/s | p50 |\n|---|---:|---:|\n| arm_a | 82.9 | 17.0 |\n| arm_b | 82.4 | 27.0 |\n\nDone."
	)

	root := t.TempDir()
	convDir := filepath.Join(root, "conversations")
	require.NoError(t, os.MkdirAll(convDir, 0o755))

	dbPath := filepath.Join(convDir, convID+".db")
	copyAntigravityCLITestSchemaTemplate(t, dbPath)
	conn := openAntigravityCLITestDB(t, dbPath)
	defer conn.Close()
	_, err := conn.ExecContext(t.Context(),
		`ALTER TABLE steps ADD COLUMN status INTEGER NOT NULL DEFAULT 0`)
	require.NoError(t, err)
	for _, row := range []struct {
		idx      int
		stepType int
		text     string
	}{
		{0, 14, "show benchmark table"},
		{1, 15, "sqlite fallback reply"},
	} {
		insertAntigravityCLIStep(t, conn, row.idx, row.stepType, row.text)
		_, err := conn.ExecContext(t.Context(),
			`UPDATE steps SET status = 3 WHERE idx = ?`, row.idx)
		require.NoError(t, err)
	}
	require.NoError(t, conn.Close())

	logsDir := filepath.Join(root, "brain", convID, ".system_generated", "logs")
	require.NoError(t, os.MkdirAll(logsDir, 0o755))
	compact := strings.Join([]string{
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-08T10:00:00Z","content":"show benchmark table"}`,
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-08T10:00:05Z","content":"| arm | tok/s | p50 |\n|---|---:|---:|\n| arm_a | 82.9 | 17.0 |\n| arm_b | 82.4 \n<truncated 128 bytes>\n Done.","truncated_fields":["content"]}`,
	}, "\n") + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(logsDir, "transcript.jsonl"), []byte(compact), 0o600))

	archivePath := filepath.Join(t.TempDir(), "archive.db")
	database, err := db.Open(t.Context(), archivePath)
	require.NoError(t, err)
	defer func() { require.NoError(t, database.Close()) }()

	engine := sync.NewEngine(t.Context(), database, sync.EngineConfig{
		AgentDirs: map[parser.AgentType][]string{parser.AgentAntigravityCLI: {root}},
		Machine:   "local",
	})
	defer engine.Close()

	require.Equal(t, 1, engine.SyncAll(t.Context(), nil).Synced)
	beforeMsgs := fetchMessages(t, database, sessionID)
	require.Len(t, beforeMsgs, 2)
	assert.Contains(t, beforeMsgs[1].Content, "<truncated 128 bytes>")

	full := strings.Join([]string{
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-08T10:00:00Z","content":"show benchmark table"}`,
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-08T10:00:05Z","content":"| arm | tok/s | p50 |\n|---|---:|---:|\n| arm_a | 82.9 | 17.0 |\n| arm_b | 82.4 | 27.0 |\n\nDone."}`,
	}, "\n") + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(logsDir, "transcript_full.jsonl"), []byte(full), 0o600))

	require.Equal(t, 1, engine.SyncAll(t.Context(), nil).Synced,
		"writing transcript_full.jsonl must invalidate the companion fingerprint and reparse")
	afterMsgs := fetchMessages(t, database, sessionID)
	require.Len(t, afterMsgs, 2)
	assert.Equal(t, wantFullReply, afterMsgs[1].Content)
}
