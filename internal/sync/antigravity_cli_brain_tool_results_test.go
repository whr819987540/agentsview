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

func appendSyncProtoVarint(dst []byte, v uint64) []byte {
	for v >= 0x80 {
		dst = append(dst, byte(v)|0x80)
		v >>= 7
	}
	return append(dst, byte(v))
}

func appendSyncProtoVarintField(dst []byte, fieldNum uint64, v uint64) []byte {
	dst = appendSyncProtoVarint(dst, fieldNum<<3)
	return appendSyncProtoVarint(dst, v)
}

func appendSyncProtoBytesField(dst []byte, fieldNum uint64, data []byte) []byte {
	dst = appendSyncProtoVarint(dst, (fieldNum<<3)|2)
	dst = appendSyncProtoVarint(dst, uint64(len(data)))
	return append(dst, data...)
}

func appendSyncProtoStringField(dst []byte, fieldNum uint64, s string) []byte {
	return appendSyncProtoBytesField(dst, fieldNum, []byte(s))
}

func TestAntigravityCLISideQuestionDBSyncPairsToolResultsAndInheritsProject(t *testing.T) {
	t.Parallel()
	const (
		parentID      = "a1a1a1a1-0000-4000-8000-000000000001"
		btwID         = "b2b2b2b2-0000-4000-8000-000000000002"
		btwSessionID  = "antigravity-cli:" + btwID
		boundaryProse = "Above is the conversation history from the parent conversation; what follows is a side question (/btw) branched from that conversation."
		readArgs      = `{"EndLine":10,"Path":"/workspace/service-alpha/config.yaml","StartLine":1}`
		editArgs      = `{"Path":"/workspace/service-alpha/missing.yaml","Replacement":"y","Target":"x"}`
		readOutput    = "Showing lines 1-2 of 2\n1: host: 127.0.0.1\n2: port: 9000"
	)

	root := t.TempDir()
	workspace := filepath.Join(t.TempDir(), "service-alpha")
	require.NoError(t, os.MkdirAll(workspace, 0o755))
	convDir := filepath.Join(root, "conversations")
	require.NoError(t, os.MkdirAll(convDir, 0o755))

	metaPB := func(sec uint64, source uint64, tcID, tcName, tcArgs string) []byte {
		var ts []byte
		ts = appendSyncProtoVarintField(ts, 1, sec)
		var meta []byte
		meta = appendSyncProtoBytesField(meta, 1, ts)
		meta = appendSyncProtoVarintField(meta, 3, source)
		if tcID != "" {
			var tc []byte
			tc = appendSyncProtoStringField(tc, 1, tcID)
			tc = appendSyncProtoStringField(tc, 2, tcName)
			if tcArgs != "" {
				tc = appendSyncProtoStringField(tc, 3, tcArgs)
			}
			meta = appendSyncProtoBytesField(meta, 4, tc)
		}
		return meta
	}

	userStepPB := func(sec uint64, text string) []byte {
		var ui []byte
		ui = appendSyncProtoStringField(ui, 2, text)
		var step []byte
		step = appendSyncProtoVarintField(step, 1, 14)
		step = appendSyncProtoVarintField(step, 4, 3)
		step = appendSyncProtoBytesField(step, 5, metaPB(sec, 4, "", "", ""))
		step = appendSyncProtoBytesField(step, 19, ui)
		return step
	}

	plannerTextStepPB := func(sec uint64, response, thinking string) []byte {
		var pr []byte
		if response != "" {
			pr = appendSyncProtoStringField(pr, 1, response)
		}
		if thinking != "" {
			pr = appendSyncProtoStringField(pr, 3, thinking)
		}
		var step []byte
		step = appendSyncProtoVarintField(step, 1, 15)
		step = appendSyncProtoVarintField(step, 4, 3)
		step = appendSyncProtoBytesField(step, 5, metaPB(sec, 2, "", "", ""))
		step = appendSyncProtoBytesField(step, 20, pr)
		return step
	}

	parentSteps := []struct {
		idx      int
		stepType int
		status   int
		payload  []byte
	}{
		{0, 14, 3, userStepPB(1795970000, "parent setup question")},
		{1, 15, 3, plannerTextStepPB(1795970005, "parent setup answer", "")},
	}

	parentPath := filepath.Join(convDir, parentID+".db")
	copyAntigravityCLITestSchemaTemplate(t, parentPath)
	parentConn := openAntigravityCLITestDB(t, parentPath)
	defer parentConn.Close()
	_, err := parentConn.ExecContext(t.Context(),
		`ALTER TABLE steps ADD COLUMN status INTEGER NOT NULL DEFAULT 0`)
	require.NoError(t, err)
	for _, s := range parentSteps {
		_, err := parentConn.ExecContext(t.Context(),
			`INSERT INTO steps (idx, step_type, status, step_payload) VALUES (?, ?, ?, ?)`,
			s.idx, s.stepType, s.status, s.payload)
		require.NoError(t, err)
	}
	require.NoError(t, parentConn.Close())

	// Build /btw child database with FORK reference at parent step 1 and no brain/ or history entry for btwID.
	var sysMsg []byte
	sysMsg = appendSyncProtoStringField(sysMsg, 1, boundaryProse)
	sysMsg = appendSyncProtoStringField(sysMsg, 3, "side_question_boundary")
	var boundaryStep []byte
	boundaryStep = appendSyncProtoVarintField(boundaryStep, 1, 101)
	boundaryStep = appendSyncProtoVarintField(boundaryStep, 4, 3)
	boundaryStep = appendSyncProtoBytesField(boundaryStep, 5, metaPB(1795970010, 5, "", "", ""))
	boundaryStep = appendSyncProtoBytesField(boundaryStep, 114, sysMsg)

	var tcRead, tcEdit, prCalls []byte
	tcRead = appendSyncProtoStringField(tcRead, 1, "call_read_cfg")
	tcRead = appendSyncProtoStringField(tcRead, 2, "read_file")
	tcRead = appendSyncProtoStringField(tcRead, 3, readArgs)
	tcEdit = appendSyncProtoStringField(tcEdit, 1, "call_edit_cfg")
	tcEdit = appendSyncProtoStringField(tcEdit, 2, "edit_file")
	tcEdit = appendSyncProtoStringField(tcEdit, 3, editArgs)
	prCalls = appendSyncProtoStringField(prCalls, 3, "Checking config.yaml and missing.yaml.")
	prCalls = appendSyncProtoBytesField(prCalls, 7, tcRead)
	prCalls = appendSyncProtoBytesField(prCalls, 7, tcEdit)
	var toolCallStep []byte
	toolCallStep = appendSyncProtoVarintField(toolCallStep, 1, 15)
	toolCallStep = appendSyncProtoVarintField(toolCallStep, 4, 3)
	toolCallStep = appendSyncProtoBytesField(toolCallStep, 5, metaPB(1795970012, 2, "", "", ""))
	toolCallStep = appendSyncProtoBytesField(toolCallStep, 20, prCalls)

	var genRes, genBody, genOKStep []byte
	genRes = appendSyncProtoStringField(genRes, 1, readOutput)
	genBody = appendSyncProtoBytesField(genBody, 2, genRes)
	genOKStep = appendSyncProtoVarintField(genOKStep, 1, 132)
	genOKStep = appendSyncProtoVarintField(genOKStep, 4, 3)
	genOKStep = appendSyncProtoBytesField(genOKStep, 5, metaPB(1795970013, 2, "call_read_cfg", "read_file", readArgs))
	genOKStep = appendSyncProtoBytesField(genOKStep, 140, genBody)

	var errDetails, emptyGenBody, genErrStep []byte
	errDetails = appendSyncProtoStringField(errDetails, 2, "file does not exist")
	emptyGenBody = appendSyncProtoBytesField(emptyGenBody, 2, nil)
	genErrStep = appendSyncProtoVarintField(genErrStep, 1, 132)
	genErrStep = appendSyncProtoVarintField(genErrStep, 4, 7)
	genErrStep = appendSyncProtoBytesField(genErrStep, 5, metaPB(1795970014, 2, "call_edit_cfg", "edit_file", editArgs))
	genErrStep = appendSyncProtoBytesField(genErrStep, 31, errDetails)
	genErrStep = appendSyncProtoBytesField(genErrStep, 140, emptyGenBody)

	childSteps := append(parentSteps,
		struct {
			idx      int
			stepType int
			status   int
			payload  []byte
		}{2, 101, 3, boundaryStep},
		struct {
			idx      int
			stepType int
			status   int
			payload  []byte
		}{3, 14, 3, userStepPB(1795970011, "what port is configured?")},
		struct {
			idx      int
			stepType int
			status   int
			payload  []byte
		}{4, 15, 3, toolCallStep},
		struct {
			idx      int
			stepType int
			status   int
			payload  []byte
		}{5, 132, 3, genOKStep},
		struct {
			idx      int
			stepType int
			status   int
			payload  []byte
		}{6, 132, 7, genErrStep},
		struct {
			idx      int
			stepType int
			status   int
			payload  []byte
		}{7, 15, 3, plannerTextStepPB(1795970015, "Port 9000 on 127.0.0.1.", "Answering concisely.")},
	)

	var forkRef []byte
	forkRef = appendSyncProtoVarintField(forkRef, 2, 1)
	forkRef = appendSyncProtoVarintField(forkRef, 5, 2) // CORTEX_TRAJECTORY_REFERENCE_TYPE_FORK
	forkRef = appendSyncProtoStringField(forkRef, 6, parentID)

	childPath := filepath.Join(convDir, btwID+".db")
	copyAntigravityCLITestSchemaTemplate(t, childPath)
	childConn := openAntigravityCLITestDB(t, childPath)
	defer childConn.Close()
	_, err = childConn.ExecContext(t.Context(),
		`ALTER TABLE steps ADD COLUMN status INTEGER NOT NULL DEFAULT 0`)
	require.NoError(t, err)
	_, err = childConn.ExecContext(t.Context(),
		`CREATE TABLE IF NOT EXISTS parent_references (idx INTEGER PRIMARY KEY, data BLOB)`)
	require.NoError(t, err)
	_, err = childConn.ExecContext(t.Context(),
		`INSERT INTO parent_references (idx, data) VALUES (0, ?)`, forkRef)
	require.NoError(t, err)
	for _, s := range childSteps {
		_, err := childConn.ExecContext(t.Context(),
			`INSERT INTO steps (idx, step_type, status, step_payload) VALUES (?, ?, ?, ?)`,
			s.idx, s.stepType, s.status, s.payload)
		require.NoError(t, err)
	}
	require.NoError(t, childConn.Close())

	// Only parentID is recorded in history.jsonl (plus the /btw slash command attached to parentID).
	history := strings.Join([]string{
		`{"display":"parent setup question","timestamp":1795970000000,"workspace":"` + workspace + `","conversationId":"` + parentID + `"}`,
		`{"display":"/btw what port is configured?","timestamp":1795970011000,"workspace":"` + workspace + `","conversationId":"` + parentID + `","type":"slash_command"}`,
	}, "\n") + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(root, "history.jsonl"), []byte(history), 0o600))

	archivePath := filepath.Join(t.TempDir(), "archive.db")
	database, err := db.Open(t.Context(), archivePath)
	require.NoError(t, err)
	defer func() { require.NoError(t, database.Close()) }()

	engine := sync.NewEngine(t.Context(), database, sync.EngineConfig{
		AgentDirs: map[parser.AgentType][]string{parser.AgentAntigravityCLI: {root}},
		Machine:   "local",
	})
	defer engine.Close()

	require.Equal(t, 2, engine.SyncAll(t.Context(), nil).Synced)

	sess, err := database.GetSessionFull(t.Context(), btwSessionID)
	require.NoError(t, err)
	assert.Equal(t, parser.TranscriptFidelityFull, sess.TranscriptFidelity)
	assert.Equal(t, "service_alpha", sess.Project)
	assert.Equal(t, workspace, sess.Cwd)
	require.NotNil(t, sess.ParentSessionID)
	assert.Equal(t, "antigravity-cli:"+parentID, *sess.ParentSessionID)
	assert.Equal(t, 1, sess.UserMessageCount)
	assert.Equal(t, 4, sess.MessageCount,
		"stored messages are system boundary + user prompt + tool-call planner + final planner; GENERIC carriers are folded and dropped")

	msgs := fetchMessages(t, database, btwSessionID)
	require.Len(t, msgs, 4)

	assert.Equal(t, "system", msgs[0].Role)
	assert.True(t, msgs[0].IsSystem)
	assert.Equal(t, boundaryProse, msgs[0].Content)

	assert.Equal(t, "user", msgs[1].Role)
	assert.False(t, msgs[1].IsSystem)
	assert.Equal(t, "what port is configured?", msgs[1].Content)

	assert.Equal(t, "assistant", msgs[2].Role)
	assert.Equal(t, "[Read: config.yaml]\n[Edit: missing.yaml]", msgs[2].Content)
	assert.Equal(t, "Checking config.yaml and missing.yaml.", msgs[2].ThinkingText)
	require.Len(t, msgs[2].ToolCalls, 2)
	assert.Equal(t, "read_file", msgs[2].ToolCalls[0].ToolName)
	assert.Equal(t, readOutput, msgs[2].ToolCalls[0].ResultContent)
	assert.Equal(t, "edit_file", msgs[2].ToolCalls[1].ToolName)
	assert.Equal(t, "file does not exist", msgs[2].ToolCalls[1].ResultContent)
	assert.Equal(t, new("errored"), msgs[2].ToolCalls[1].ObservedOutcome)

	assert.Equal(t, "assistant", msgs[3].Role)
	assert.Equal(t, "Port 9000 on 127.0.0.1.", msgs[3].Content)
	assert.Equal(t, "Answering concisely.", msgs[3].ThinkingText)
}
