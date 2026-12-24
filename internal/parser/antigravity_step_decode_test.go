package parser

import (
	"database/sql"
	"encoding/json/v2"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDecodeAntigravityStepBodies pins how each gemini_coder.Step body
// becomes a message. This fork stores the harness's own rows with the system
// role, where upstream keeps the user role, and records each message's step
// type as its source type.
func TestDecodeAntigravityStepBodies(t *testing.T) {
	read := agTestToolCall{id: "call_read", name: "read_file", args: `{"Path":"/w/a.go"}`}
	tests := []struct {
		name    string
		kind    int
		payload []byte
		want    ParsedMessage
		wantNo  bool
	}{
		{
			name:    "user input",
			kind:    14,
			payload: agTestUserStep(1779000000, "  fix the build  "),
			want:    ParsedMessage{Role: RoleUser, Content: "fix the build", DialogueText: new("fix the build"), SourceType: "USER_INPUT"},
		},
		{
			name:    "planner reply with thinking",
			kind:    15,
			payload: agTestPlannerStep(1779000000, "Done.", "Checked the log."),
			want: ParsedMessage{
				Role: RoleAssistant, SourceType: "PLANNER_RESPONSE", Content: "Done.", DialogueText: new("Done."),
				ThinkingText: "Checked the log.", HasThinking: true,
			},
		},
		{
			name:    "planner thinking only has empty dialogue",
			kind:    15,
			payload: agTestPlannerStep(1779000000, "", "Checked the log."),
			want: ParsedMessage{
				Role: RoleAssistant, SourceType: "PLANNER_RESPONSE", Content: "", DialogueText: new(""),
				ThinkingText: "Checked the log.", HasThinking: true,
			},
		},
		{
			name:    "planner whitespace response with thinking has empty dialogue",
			kind:    15,
			payload: agTestPlannerStep(1779000000, "  \n", "Checked the log."),
			want: ParsedMessage{
				Role: RoleAssistant, SourceType: "PLANNER_RESPONSE", Content: "  \n", DialogueText: new(""),
				ThinkingText: "Checked the log.", HasThinking: true,
			},
		},
		{
			// This fork's header names the file, not the tool.
			name:    "planner that only calls a tool shows the call header",
			kind:    15,
			payload: agTestPlannerStep(1779000000, "", "", read),
			want: ParsedMessage{
				Role: RoleAssistant, SourceType: "PLANNER_RESPONSE", Content: "[Read: a.go]", DialogueText: new(""), HasToolUse: true,
				ToolCalls: []ParsedToolCall{{
					ToolUseID: "call_read", ToolName: "read_file", Category: "Read",
					InputJSON: `{"Path":"/w/a.go"}`, Rendering: "[Read: a.go]",
				}},
			},
		},
		{
			name: "tool output becomes the result of its call",
			kind: 132,
			payload: agTestToolStep(1779000000, read,
				"Created At: 2026-11-30T20:43:42Z\nCompleted At: 2026-11-30T20:43:43Z\npackage a"),
			want: ParsedMessage{
				Role: RoleUser, DialogueText: new(""), SourceType: "GENERIC",
				ToolResults: []ParsedToolResult{{
					ToolUseID: "call_read", Source: "tool_result",
					ContentRaw: `"package a"`, ContentLength: 9,
				}},
			},
		},
		{
			name:    "tool output keeps a leading label that is not a timestamp",
			kind:    132,
			payload: agTestToolStep(1779000000, read, "Created At: application record"),
			want: ParsedMessage{
				Role: RoleUser, DialogueText: new(""), SourceType: "GENERIC",
				ToolResults: []ParsedToolResult{{
					ToolUseID:     "call_read",
					Source:        "tool_result",
					ContentRaw:    `"Created At: application record"`,
					ContentLength: 30,
				}},
			},
		},
		{
			name:    "error message is a system row",
			kind:    17,
			payload: agTestErrorStep(1779000000, "Individual quota reached."),
			want:    ParsedMessage{Role: RoleSystem, IsSystem: true, SourceType: "ERROR_MESSAGE", Content: "Individual quota reached."},
		},
		{
			name:    "system message is a system row",
			kind:    101,
			payload: agTestSystemStep(1779000000, "task finished\x00"),
			want:    ParsedMessage{Role: RoleSystem, IsSystem: true, SourceType: "SYSTEM_MESSAGE", Content: "task finished�"},
		},
		{
			name: "compaction checkpoint is a system row with its summary",
			kind: 23,
			payload: agTestStep(23, 1779000000, nil, pbField{num: 30, wire: pbWireBytes, bytes: encodePB([]pbField{
				// captured_user_requests (30) holds CapturedUserRequest.text (1).
				{num: 30, wire: pbWireBytes, bytes: encodePB([]pbField{{num: 1, wire: pbWireBytes, bytes: []byte("fix the build")}})},
				{num: 30, wire: pbWireBytes, bytes: encodePB([]pbField{{num: 1, wire: pbWireBytes, bytes: []byte("then ship it")}})},
				{num: 5, wire: pbWireBytes, bytes: []byte("The build was fixed.")},
			})}),
			want: ParsedMessage{
				Role: RoleSystem, IsSystem: true, SourceType: "CHECKPOINT",
				Content: "[Checkpoint]\nUser Requests: fix the build, then ship it\nThe build was fixed.",
			},
		},
		{
			name: "slash command before the prompt text is written as /name",
			kind: 14,
			payload: agTestStep(14, 1779000000, nil, pbField{num: 19, wire: pbWireBytes, bytes: encodePB([]pbField{
				{num: 3, wire: pbWireBytes, bytes: agTestSlashItem("plan")},
				{num: 3, wire: pbWireBytes, bytes: encodePB([]pbField{{num: 1, wire: pbWireBytes, bytes: []byte(" Summarize calc.py")}})},
				{num: 3, wire: pbWireBytes, bytes: encodePB([]pbField{{num: 1, wire: pbWireBytes, bytes: []byte("<runtime_info>harness</runtime_info>")}})},
			})}),
			want: ParsedMessage{Role: RoleUser, SourceType: "USER_INPUT", Content: "/plan Summarize calc.py", DialogueText: new("/plan Summarize calc.py")},
		},
		{
			name: "a tool step of an unknown type answers its call",
			kind: 38,
			payload: agTestStep(38, 1779000000,
				[]pbField{{num: 4, wire: pbWireBytes, bytes: read.encode()}},
				pbField{num: 47, wire: pbWireBytes, bytes: []byte("typed output this decoder does not read")}),
			want: ParsedMessage{
				Role: RoleUser, DialogueText: new(""),
				ToolResults: []ParsedToolResult{{
					ToolUseID: "call_read", Source: "tool_result", ContentRaw: `""`,
				}},
			},
		},
		{
			name:    "body this decoder does not read has nothing to show",
			kind:    8,
			payload: agTestStep(8, 1779000000, nil, pbField{num: 41, wire: pbWireBytes, bytes: []byte("x")}),
			wantNo:  true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := decodeAntigravityStep(4, tt.kind, tt.payload)
			if tt.wantNo {
				assert.False(t, ok)
				return
			}
			require.True(t, ok)
			want := tt.want
			want.Timestamp = time.Unix(1779000000, 0)
			want.ContentLength = len(want.Content)
			assert.Equal(t, want, got)
		})
	}
}

// agTestSlashItem is a TextOrScopeItem holding slash command name.
func agTestSlashItem(name string) []byte {
	info := encodePB([]pbField{{num: 1, wire: pbWireBytes, bytes: []byte(name)}})
	slash := encodePB([]pbField{{num: 1, wire: pbWireBytes, bytes: info}})
	scope := encodePB([]pbField{{num: 27, wire: pbWireBytes, bytes: slash}})
	return encodePB([]pbField{{num: 2, wire: pbWireBytes, bytes: scope}})
}

// TestAntigravityDBRestoresClearedToolCalls pins that a planner step that
// lost its tool_calls when Antigravity cleared it gets each call back from
// the tool step that ran it, so the output still pairs with a call.
func TestAntigravityDBRestoresClearedToolCalls(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	id := "eeee5555-ffff-0000-1111-222222222222"
	mustMkdir(t, filepath.Join(root, "conversations"))
	path := filepath.Join(root, "conversations", id+".db")
	db, err := sql.Open("sqlite3", path)
	require.NoError(t, err)
	createAntigravityStepTables(t, db)
	run := agTestToolCall{id: "call_run", name: "run_command", args: `{"CommandLine":"go test ./..."}`}
	read := agTestToolCall{id: "call_read", name: "read_file", args: `{"Path":"/w/a.go"}`}
	for _, step := range []struct {
		idx, kind int
		payload   []byte
	}{
		{0, 14, agTestUserStep(1779000000, "run the tests")},
		// A cleared planner keeps its thinking but not its tool_calls.
		{1, 15, agTestPlannerStep(1779000010, "", "Run them.")},
		{2, 132, agTestToolStep(1779000020, run, "ok")},
		// A completely cleared planner has neither prose nor thinking left.
		{3, 15, agTestStep(15, 1779000025, nil)},
		{4, 132, agTestToolStep(1779000027, read, "package a")},
		{5, 15, agTestPlannerStep(1779000030, "All tests pass.", "")},
	} {
		mustExec(t, db, `INSERT INTO steps (idx, step_type, step_payload) VALUES (?, ?, ?)`,
			step.idx, step.kind, step.payload)
	}
	require.NoError(t, db.Close())

	sess, msgs, err := parseAntigravityCLITestSession(t, path, "", "m")
	require.NoError(t, err)
	require.Len(t, msgs, 6)
	assert.Equal(t, TranscriptFidelityFull, sess.TranscriptFidelity)
	assert.Equal(t, 1, sess.UserMessageCount)
	assert.Equal(t, new("run the tests"), msgs[0].DialogueText)
	planner := msgs[1]
	assert.Equal(t, RoleAssistant, planner.Role)
	assert.Equal(t, "Run them.", planner.ThinkingText)
	assert.Equal(t, new(""), planner.DialogueText)
	require.Len(t, planner.ToolCalls, 1)
	assert.Equal(t, "call_run", planner.ToolCalls[0].ToolUseID)
	assert.Equal(t, "run_command", planner.ToolCalls[0].ToolName)
	assert.Equal(t, planner.ToolCalls[0].Rendering, planner.Content)
	require.Len(t, msgs[2].ToolResults, 1)
	assert.Equal(t, "call_run", msgs[2].ToolResults[0].ToolUseID)
	assert.Equal(t, new(""), msgs[2].DialogueText)
	assert.Equal(t, RoleAssistant, msgs[3].Role)
	assert.Equal(t, new(""), msgs[3].DialogueText)
	require.Len(t, msgs[3].ToolCalls, 1)
	assert.Equal(t, "call_read", msgs[3].ToolCalls[0].ToolUseID)
	assert.Equal(t, "All tests pass.", msgs[5].Content)
	assert.Equal(t, new("All tests pass."), msgs[5].DialogueText)
}

// agTestBrainLine is one brain transcript line.
func agTestBrainLine(t *testing.T, line map[string]any) string {
	t.Helper()
	data, err := json.Marshal(line)
	require.NoError(t, err)
	return string(data) + "\n"
}

// agTestInsertSteps writes step rows of the given kinds and payloads.
func agTestInsertSteps(rows ...[]byte) func(*testing.T, *sql.DB) {
	return func(t *testing.T, db *sql.DB) {
		t.Helper()
		for idx, payload := range rows {
			fields, err := agProtoParse(payload)
			require.NoError(t, err)
			kind, _ := agProtoFind(fields, 1)
			mustExec(t, db, `INSERT INTO steps (idx, step_type, step_payload) VALUES (?, ?, ?)`,
				idx, kind.Varint, payload)
		}
	}
}

// TestAntigravityDBFillsClearedStepsFromBrainTranscript pins that steps whose
// content Antigravity cleared from the database take it from the brain
// transcript line with the same step_index, while content the database holds
// stays as decoded. The transcript has no line for the prompt, so it does not
// cover the database; this fork shows a transcript that does (see
// TestAntigravityBrainTranscriptTakesCallsFromDatabase).
func TestAntigravityDBFillsClearedStepsFromBrainTranscript(t *testing.T) {
	t.Parallel()
	const id = "eeee6666-ffff-0000-1111-222222222222"
	run := agTestToolCall{id: "call_run", name: "run_command", args: `{"CommandLine":"make"}`}
	// A cleared generic step keeps its call but not its output.
	clearedOutput := agTestStep(132, 1779000020,
		[]pbField{{num: 4, wire: pbWireBytes, bytes: run.encode()}},
		pbField{num: 140, wire: pbWireBytes, bytes: encodePB([]pbField{
			{num: 2, wire: pbWireBytes, bytes: encodePB([]pbField{{num: 3, wire: pbWireBytes, bytes: []byte{0x08, 0x01}}})},
		})})
	path := antigravityCLIBrainFixture{
		setupDB: agTestInsertSteps(
			agTestUserStep(1779000000, "build it"),
			agTestPlannerStep(1779000010, "", "", run),
			clearedOutput,
			// A cleared system message has no body left.
			agTestStep(101, 1779000030, nil),
			agTestPlannerStep(1779000040, "Built.", ""),
		),
		transcript: agTestBrainLine(t, map[string]any{"step_index": 1, "source": "MODEL", "type": "PLANNER_RESPONSE", "tool_calls": []any{map[string]any{"name": "run_command", "args": map[string]any{}}}}) +
			agTestBrainLine(t, map[string]any{"step_index": 2, "source": "MODEL", "type": "GENERIC", "content": "Created At: 2026-05-17T06:40:20Z\nok: built"}) +
			agTestBrainLine(t, map[string]any{"step_index": 3, "source": "SYSTEM", "type": "SYSTEM_MESSAGE", "content": "task finished"}) +
			agTestBrainLine(t, map[string]any{"step_index": 4, "source": "MODEL", "type": "PLANNER_RESPONSE", "content": "brain copy of the reply", "thinking": "Make succeeded."}),
	}.write(t, id)

	sess, msgs, err := parseAntigravityCLITestSession(t, path, "", "m")
	require.NoError(t, err)
	assert.Equal(t, TranscriptFidelityFull, sess.TranscriptFidelity)
	require.Len(t, msgs, 5)
	require.Len(t, msgs[2].ToolResults, 1)
	assert.Equal(t, "call_run", msgs[2].ToolResults[0].ToolUseID)
	assert.Equal(t, "ok: built", msgs[2].ToolResults[0].DecodedContent())
	assert.True(t, msgs[3].IsSystem)
	assert.Equal(t, "task finished", msgs[3].Content)
	assert.Equal(t, "Built.", msgs[4].Content, "database text wins over the brain copy")
	assert.Equal(t, "Make succeeded.", msgs[4].ThinkingText)
}

// TestAntigravityDBFillsClearedPlannerFromBrainTranscript pins that a planner
// step with nothing left in the database takes its reply and thinking from the
// brain transcript, and still gets its calls back from the tool steps.
func TestAntigravityDBFillsClearedPlannerFromBrainTranscript(t *testing.T) {
	t.Parallel()
	const id = "eeee7777-ffff-0000-1111-222222222222"
	run := agTestToolCall{id: "call_run", name: "run_command", args: `{"CommandLine":"make"}`}
	path := antigravityCLIBrainFixture{
		setupDB: agTestInsertSteps(
			agTestUserStep(1779000000, "build it"),
			agTestStep(15, 1779000010, nil),
			agTestToolStep(1779000020, run, "ok"),
			agTestStep(15, 1779000030, nil),
		),
		transcript: agTestBrainLine(t, map[string]any{"step_index": 1, "source": "MODEL", "type": "PLANNER_RESPONSE", "content": "Building now.", "thinking": "Use make.", "tool_calls": []any{map[string]any{"name": "run_command", "args": map[string]any{}}}}) +
			agTestBrainLine(t, map[string]any{"step_index": 3, "source": "MODEL", "type": "PLANNER_RESPONSE", "content": "Built."}),
	}.write(t, id)

	sess, msgs, err := parseAntigravityCLITestSession(t, path, "", "m")
	require.NoError(t, err)
	assert.Equal(t, TranscriptFidelityFull, sess.TranscriptFidelity)
	require.Len(t, msgs, 4)
	assert.Equal(t, "Building now.", msgs[1].Content)
	assert.Equal(t, new("Building now."), msgs[1].DialogueText)
	assert.Equal(t, "Use make.", msgs[1].ThinkingText)
	require.Len(t, msgs[1].ToolCalls, 1)
	assert.Equal(t, "call_run", msgs[1].ToolCalls[0].ToolUseID)
	assert.Empty(t, msgs[1].ToolCalls[0].Rendering, "a turn with prose shows no call header")
	assert.Equal(t, "Built.", msgs[3].Content)
	assert.True(t, time.Unix(1779000030, 0).Equal(msgs[3].Timestamp))
}

// TestAntigravityBrainTranscriptTakesCallsFromDatabase pins that a brain
// transcript that covers the database supplies the text, while the database
// names the call each output answers. The outputs finish in the reverse of
// call order, so the log alone would swap them.
func TestAntigravityBrainTranscriptTakesCallsFromDatabase(t *testing.T) {
	const id = "eeeeabab-ffff-0000-1111-222222222222"
	first := agTestToolCall{id: "call_a", name: "read_file", args: `{"Path":"/w/a.txt"}`}
	second := agTestToolCall{id: "call_b", name: "read_file", args: `{"Path":"/w/b.txt"}`}
	failed := encodePB([]pbField{
		{num: 1, wire: pbWireVarint, varint: 132},
		{num: 4, wire: pbWireVarint, varint: uint64(antigravityStepStatusError)},
		{num: 5, wire: pbWireBytes, bytes: encodePB([]pbField{
			{num: 1, wire: pbWireBytes, bytes: encodePB([]pbField{{num: 1, wire: pbWireVarint, varint: 1779000030}})},
			{num: 4, wire: pbWireBytes, bytes: first.encode()},
		})},
		{num: 31, wire: pbWireBytes, bytes: encodePB([]pbField{{num: 1, wire: pbWireBytes, bytes: []byte("a.txt does not exist")}})},
	})
	brainCall := func(path string) map[string]any {
		return map[string]any{"name": "read_file", "args": map[string]any{"Path": path}}
	}
	transcript := agTestBrainLine(t, map[string]any{"step_index": 0, "source": "USER_EXPLICIT", "type": "USER_INPUT", "created_at": "2026-05-17T06:40:00Z", "content": "read both files"}) +
		agTestBrainLine(t, map[string]any{"step_index": 1, "source": "MODEL", "type": "PLANNER_RESPONSE", "created_at": "2026-05-17T06:40:10Z", "tool_calls": []any{brainCall("/w/a.txt"), brainCall("/w/b.txt")}}) +
		agTestBrainLine(t, map[string]any{"step_index": 2, "source": "MODEL", "type": "GENERIC", "created_at": "2026-05-17T06:40:20Z", "content": "Created At: 2026-05-17T06:40:20Z\nbravo"}) +
		agTestBrainLine(t, map[string]any{"step_index": 3, "source": "MODEL", "type": "GENERIC", "created_at": "2026-05-17T06:40:30Z", "content": ""}) +
		agTestBrainLine(t, map[string]any{"step_index": 4, "source": "MODEL", "type": "PLANNER_RESPONSE", "created_at": "2026-05-17T06:40:40Z", "content": "brain copy of the reply"})
	for _, p := range agTestParsers {
		t.Run(p.name, func(t *testing.T) {
			path := antigravityCLIBrainFixture{
				setupDB: agTestInsertSteps(
					agTestUserStep(1779000000, "read both files"),
					agTestPlannerStep(1779000010, "", "", first, second),
					agTestToolStep(1779000020, second, "bravo"),
					failed,
					agTestPlannerStep(1779000040, "Only b.txt exists.", ""),
				),
				transcript: transcript,
			}.write(t, id)
			msgs, err := p.parse(t, path)
			require.NoError(t, err)
			require.Len(t, msgs, 5)
			require.Len(t, msgs[1].ToolCalls, 2)
			assert.Equal(t, "call_a", msgs[1].ToolCalls[0].ToolUseID)
			assert.Equal(t, "call_b", msgs[1].ToolCalls[1].ToolUseID)
			assert.Equal(t, "bravo", agTestToolResultText(msgs, "call_b"))
			assert.Equal(t, "a.txt does not exist", agTestToolResultText(msgs, "call_a"))
			require.Len(t, msgs[3].ToolResults, 1)
			assert.Equal(t, "errored", msgs[3].ToolResults[0].Status)
			assert.Equal(t, "tool_result", msgs[3].ToolResults[0].Source,
				"the engine stores an outcome only for a result with a source")
			assert.Equal(t, "brain copy of the reply", msgs[4].Content)
		})
	}
}

// TestAntigravityBrainTranscriptDropsRewoundBranch pins that lines a rewind
// left behind past the database's last step stay out of the conversation, and
// that their tool outputs do not answer the new branch's calls. A line logged
// after that step is kept.
func TestAntigravityBrainTranscriptDropsRewoundBranch(t *testing.T) {
	const id = "eeeecdcd-ffff-0000-1111-222222222222"
	run := agTestToolCall{id: "call_run", name: "run_command", args: `{"CommandLine":"make"}`}
	line := func(idx int, stamp, source, stepType, content string, calls ...any) string {
		return agTestBrainLine(t, map[string]any{
			"step_index": idx, "source": source, "type": stepType,
			"created_at": stamp, "content": content, "tool_calls": calls,
		})
	}
	// The database starts at 2026-05-17T06:40:00Z.
	kept := line(0, "2026-05-17T06:40:00Z", "USER_EXPLICIT", "USER_INPUT", "build it")
	abandoned := line(1, "2026-05-17T06:40:05Z", "MODEL", "PLANNER_RESPONSE", "old plan") +
		line(2, "2026-05-17T06:40:06Z", "MODEL", "GENERIC", "old output") +
		line(3, "2026-05-17T06:40:07Z", "MODEL", "PLANNER_RESPONSE", "old reply")
	current := line(1, "2026-05-17T06:50:00Z", "MODEL", "PLANNER_RESPONSE", "",
		map[string]any{"name": "run_command", "args": map[string]any{}})
	tests := []struct {
		name  string
		extra string
		want  []string
	}{
		{name: "abandoned lines", want: []string{"build it", "[Bash: run_command]"}},
		{
			name:  "a line logged after the last step",
			extra: line(4, "2026-05-17T06:51:00Z", "MODEL", "PLANNER_RESPONSE", "new reply"),
			want:  []string{"build it", "[Bash: run_command]", "new reply"},
		},
	}
	for _, tt := range tests {
		for _, p := range agTestParsers {
			t.Run(tt.name+"/"+p.name, func(t *testing.T) {
				path := antigravityCLIBrainFixture{
					setupDB: agTestInsertSteps(
						agTestUserStep(1779000000, "build it"),
						agTestPlannerStep(1779000600, "", "", run),
					),
					transcript: kept + abandoned + current + tt.extra,
				}.write(t, id)
				msgs, err := p.parse(t, path)
				require.NoError(t, err)
				var contents []string
				for _, msg := range msgs {
					contents = append(contents, msg.Content)
				}
				assert.Equal(t, tt.want, contents)
				assert.Empty(t, agTestToolResultText(msgs, "call_run"))
			})
		}
	}
}

func TestAntigravityDBFillsTypedToolOutput(t *testing.T) {
	t.Parallel()
	const id = "eeee8888-ffff-0000-1111-222222222222"
	view := agTestToolCall{id: "call_view", name: "view_file", args: `{"AbsolutePath":"/w/a.go"}`}
	steps := agTestInsertSteps(
		agTestUserStep(1779000000, "show a.go"),
		agTestPlannerStep(1779000010, "", "", view),
		// A typed VIEW_FILE body (field 41 here) the decoder does not read.
		agTestStep(8, 1779000020,
			[]pbField{{num: 4, wire: pbWireBytes, bytes: view.encode()}},
			pbField{num: 41, wire: pbWireBytes, bytes: []byte("package a")}),
	)
	transcript := agTestBrainLine(t, map[string]any{"step_index": 2, "source": "MODEL", "type": "VIEW_FILE", "content": "brain: package a"})

	path := antigravityCLIBrainFixture{setupDB: steps, transcript: transcript}.write(t, id)
	_, msgs, err := parseAntigravityCLITestSession(t, path, "", "m")
	require.NoError(t, err)
	assert.Equal(t, "brain: package a", agTestToolResultText(msgs, "call_view"))
}

// TestReconcileAntigravityCLIHistoryKeepsSystemRowsAndToolResults pins that
// history prompts line up with user turns only, so a system row or a tool
// result is never taken for a prompt and overwritten. Each case has as many
// database rows as history prompts, which is when undated prompts pair in
// order.
func TestReconcileAntigravityCLIHistoryKeepsSystemRowsAndToolResults(t *testing.T) {
	prompt := ParsedMessage{Role: RoleUser, Content: "first prompt"}
	history := []antigravityHistoryRow{
		{content: "first prompt"}, {content: "second prompt"},
	}
	tests := []struct {
		name  string
		other ParsedMessage
	}{
		{
			name:  "quota error",
			other: ParsedMessage{Role: RoleUser, IsSystem: true, Content: "Individual quota reached."},
		},
		{
			name:  "tool result",
			other: ParsedMessage{Role: RoleUser, ToolResults: []ParsedToolResult{{ToolUseID: "call", ContentRaw: `"ok"`}}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, rewound := reconcileAntigravityCLIHistory(
				"conv", antigravityCLIFork{},
				[]ParsedMessage{prompt, tt.other}, []int{0, 1},
				map[int]bool{0: true}, history,
			)

			assert.Empty(t, rewound)
			require.Len(t, got, 3)
			assert.Equal(t, "first prompt", got[0].Content)
			assert.Equal(t, tt.other.Content, got[1].Content)
			assert.Equal(t, tt.other.IsSystem, got[1].IsSystem)
			assert.Equal(t, tt.other.ToolResults, got[1].ToolResults)
			assert.Equal(t, "second prompt", got[2].Content)
			assert.False(t, got[2].IsSystem)
		})
	}
}

// TestAntigravityDBRestoresClearedToolCallsWithinTurn pins that a restored
// call never joins a planner step from an earlier turn.
func TestAntigravityDBRestoresClearedToolCallsWithinTurn(t *testing.T) {
	t.Parallel()
	const id = "eeee9999-ffff-0000-1111-222222222222"
	first := agTestToolCall{id: "call_first", name: "run_command", args: `{"CommandLine":"a"}`}
	later := agTestToolCall{id: "call_later", name: "run_command", args: `{"CommandLine":"b"}`}
	path := antigravityCLIBrainFixture{
		setupDB: agTestInsertSteps(
			agTestUserStep(1779000000, "first turn"),
			agTestPlannerStep(1779000010, "Running a.", ""),
			agTestToolStep(1779000020, first, "a done"),
			agTestUserStep(1779000030, "second turn"),
			agTestToolStep(1779000040, later, "b done"),
		),
	}.write(t, id)

	_, msgs, err := parseAntigravityCLITestSession(t, path, "", "m")
	require.NoError(t, err)
	require.Greater(t, len(msgs), 1)
	require.Len(t, msgs[1].ToolCalls, 1)
	assert.Equal(t, "call_first", msgs[1].ToolCalls[0].ToolUseID)
}

// agTestParsers runs a scenario through both Antigravity providers, which
// share the database decode and brain transcript fill but select sources in
// their own code.
var agTestParsers = []struct {
	name  string
	parse func(t *testing.T, path string) ([]ParsedMessage, error)
}{
	{"cli", func(t *testing.T, path string) ([]ParsedMessage, error) {
		t.Helper()
		_, msgs, err := parseAntigravityCLITestSession(t, path, "", "m")
		return msgs, err
	}},
	{"ide", func(t *testing.T, path string) ([]ParsedMessage, error) {
		t.Helper()
		_, msgs, _, err := parseAntigravityTestSession(t, path, "", "m")
		return msgs, err
	}},
}

// agTestToolResultText returns the output stored for call id, if any.
func agTestToolResultText(msgs []ParsedMessage, id string) string {
	for _, m := range msgs {
		for _, r := range m.ToolResults {
			if r.ToolUseID == id {
				return r.DecodedContent()
			}
		}
	}
	return ""
}

func TestAntigravityProvidersSelectSources(t *testing.T) {
	const id = "eeeecccc-ffff-0000-1111-222222222222"
	view := agTestToolCall{id: "call_view", name: "view_file", args: `{"AbsolutePath":"/w/a.go"}`}
	brainOutput := agTestBrainLine(t, map[string]any{"step_index": 2, "source": "MODEL", "type": "VIEW_FILE", "content": "brain: package a"})
	tests := []struct {
		name       string
		third      []byte
		transcript string
		dirBrain   bool
		want       string
	}{
		{
			name:       "brain transcript fills an empty tool output",
			third:      agTestToolStep(1779000020, view, ""),
			transcript: brainOutput,
			want:       "brain: package a",
		},
		{
			name:     "unreadable brain transcript does not block the database",
			third:    agTestToolStep(1779000020, view, "db: package a"),
			dirBrain: true,
			want:     "db: package a",
		},
	}
	for _, tt := range tests {
		for _, p := range agTestParsers {
			t.Run(tt.name+"/"+p.name, func(t *testing.T) {
				path := antigravityCLIBrainFixture{
					setupDB: agTestInsertSteps(
						agTestUserStep(1779000000, "show a.go"),
						agTestPlannerStep(1779000010, "", "", view),
						tt.third,
					),
					transcript: tt.transcript,
				}.write(t, id)
				if tt.dirBrain {
					mustMkdir(t, antigravityBrainTranscriptPath(filepath.Dir(filepath.Dir(path)), id))
				}
				msgs, err := p.parse(t, path)
				require.NoError(t, err)
				assert.Equal(t, tt.want, agTestToolResultText(msgs, "call_view"))
			})
		}
	}
}

// TestAntigravityFailsWhenNeededBrainTranscriptIsUnreadable pins that a
// brain transcript that must stand in for a database that yields nothing fails
// the parse in both providers, so the archived transcript is kept, rather than
// storing nothing.
func TestAntigravityFailsWhenNeededBrainTranscriptIsUnreadable(t *testing.T) {
	const id = "eeeedddd-ffff-0000-1111-222222222222"
	for _, p := range agTestParsers {
		t.Run(p.name, func(t *testing.T) {
			path := antigravityCLIBrainFixture{
				// A checkpoint step with no body: the database yields nothing.
				setupDB: agTestInsertSteps(agTestStep(23, 1779000000, nil)),
			}.write(t, id)
			mustMkdir(t, antigravityBrainTranscriptPath(filepath.Dir(filepath.Dir(path)), id))

			_, err := p.parse(t, path)
			require.Error(t, err)
		})
	}
}

func TestAntigravityDialogueTextAcrossPaths(t *testing.T) {
	t.Run("cli db normalizes user request envelope and keeps brain artifact dialogue", func(t *testing.T) {
		const id = "eeeeaaaa-ffff-0000-1111-222222222222"
		wrapped := "<USER_REQUEST>\nFix the visible export\n</USER_REQUEST>\n<ADDITIONAL_METADATA>ignored</ADDITIONAL_METADATA>"
		path := antigravityCLIBrainFixture{
			setupDB: agTestInsertSteps(
				agTestUserStep(1779000000, wrapped),
				agTestPlannerStep(1779000010, "", "Private plan"),
				agTestPlannerStep(1779000020, "Updated the parser.", "Checked tests"),
				agTestSystemStep(1779000030, "System notice"),
			),
		}.write(t, id)
		root := filepath.Dir(filepath.Dir(path))
		mustMkdir(t, filepath.Join(root, "brain", id))
		mustWrite(t, filepath.Join(root, "brain", id, "plan.md"), []byte("# Plan\nShip it"))

		_, msgs, err := parseAntigravityCLITestSession(t, path, "", "m")
		require.NoError(t, err)
		require.Len(t, msgs, 5)
		// Brain artifact has zero timestamp so it sorts before dated steps.
		assert.Equal(t, "[plan.md]\n# Plan\nShip it", msgs[0].Content)
		assert.Equal(t, new("[plan.md]\n# Plan\nShip it"), msgs[0].DialogueText)
		assert.Equal(t, "Fix the visible export", msgs[1].Content)
		assert.Equal(t, new("Fix the visible export"), msgs[1].DialogueText)
		assert.Equal(t, new(""), msgs[2].DialogueText)
		assert.Equal(t, new("Updated the parser."), msgs[3].DialogueText)
		assert.True(t, msgs[4].IsSystem)
		assert.Nil(t, msgs[4].DialogueText)
	})

	t.Run("cli history merge updates dialogue text on replaced prompt", func(t *testing.T) {
		dbMsgs := []ParsedMessage{{
			Role:         RoleUser,
			Content:      "raw fallback",
			DialogueText: new("raw fallback"),
		}}
		merged, _ := reconcileAntigravityCLIHistory(
			"conv", antigravityCLIFork{}, dbMsgs, nil, nil,
			[]antigravityHistoryRow{{content: "actual prompt"}},
		)
		require.Len(t, merged, 1)
		assert.Equal(t, "actual prompt", merged[0].Content)
		assert.Equal(t, new("actual prompt"), merged[0].DialogueText)
	})

	t.Run("trajectory sidecar classifies dialogue across step types", func(t *testing.T) {
		const id = "eeeebbbb-ffff-0000-1111-222222222222"
		root := t.TempDir()
		convDir := filepath.Join(root, "conversations")
		mustMkdir(t, convDir)
		pbPath := filepath.Join(convDir, id+".pb")
		mustWrite(t, pbPath, []byte("encrypted-placeholder"))
		sidecarPath := filepath.Join(convDir, id+".trajectory.json")
		mustWrite(t, sidecarPath, []byte(`{
			"steps": [
				{
					"type": "CORTEX_STEP_TYPE_USER_INPUT",
					"metadata": {"createdAt": "2026-05-20T10:00:00Z"},
					"userInput": {"userResponse": "<USER_REQUEST>\nSummarize diff\n</USER_REQUEST><ADDITIONAL_METADATA>meta</ADDITIONAL_METADATA>"}
				},
				{
					"type": "CORTEX_STEP_TYPE_PLANNER_RESPONSE",
					"metadata": {"createdAt": "2026-05-20T10:00:01Z"},
					"plannerResponse": {"thinking": "Inspecting git diff", "response": "", "toolCalls": [{"id": "tc-1", "name": "run_command", "argumentsJson": "{\"CommandLine\":\"git diff\"}"}]}
				},
				{
					"type": "CORTEX_STEP_TYPE_RUN_COMMAND",
					"metadata": {"createdAt": "2026-05-20T10:00:02Z", "executionId": "tc-1"},
					"runCommand": {"combinedOutput": "diff --git a/a.go b/a.go"}
				},
				{
					"type": "CORTEX_STEP_TYPE_PLANNER_RESPONSE",
					"metadata": {"createdAt": "2026-05-20T10:00:03Z"},
					"plannerResponse": {"thinking": "Thinking only", "response": ""}
				},
				{
					"type": "CORTEX_STEP_TYPE_SYSTEM_MESSAGE",
					"metadata": {"createdAt": "2026-05-20T10:00:04Z"},
					"systemMessage": {"message": "System banner"}
				},
				{
					"type": "CORTEX_STEP_TYPE_CHECKPOINT",
					"metadata": {"createdAt": "2026-05-20T10:00:05Z"},
					"checkpoint": {"sessionSummary": "Compacted state"}
				},
				{
					"type": "CORTEX_STEP_TYPE_PLANNER_RESPONSE",
					"metadata": {"createdAt": "2026-05-20T10:00:06Z"},
					"plannerResponse": {"thinking": "Ready to reply", "response": "One file changed."}
				}
			]
		}`))

		_, msgs, err := parseAntigravityCLITestSession(t, pbPath, "", "m")
		require.NoError(t, err)
		require.Len(t, msgs, 7)
		assert.Equal(t, new("Summarize diff"), msgs[0].DialogueText)
		assert.Equal(t, new(""), msgs[1].DialogueText)
		assert.Equal(t, new(""), msgs[2].DialogueText)
		require.Len(t, msgs[2].ToolResults, 1)
		assert.Equal(t, new(""), msgs[3].DialogueText)
		assert.True(t, msgs[4].IsSystem)
		assert.Nil(t, msgs[4].DialogueText)
		assert.True(t, msgs[5].IsSystem)
		assert.Nil(t, msgs[5].DialogueText)
		assert.Equal(t, new("One file changed."), msgs[6].DialogueText)
	})

	t.Run("ide db with brain artifact and brain transcript fallback populates dialogue", func(t *testing.T) {
		const id = "eeeef111-ffff-0000-1111-222222222222"
		path := antigravityCLIBrainFixture{
			setupDB: agTestInsertSteps(
				agTestUserStep(1779000000, "Explain the change"),
				agTestPlannerStep(1779000010, "", "Let me inspect"),
				agTestPlannerStep(1779000020, "It populates dialogue.", "Done thinking"),
				agTestErrorStep(1779000030, "Quota reached."),
			),
		}.write(t, id)
		root := filepath.Dir(filepath.Dir(path))
		mustMkdir(t, filepath.Join(root, "brain", id))
		mustWrite(t, filepath.Join(root, "brain", id, "plan.md"), []byte("# Plan\nVerify IDE"))

		_, msgs, _, err := parseAntigravityTestSession(t, path, "", "m")
		require.NoError(t, err)
		require.Len(t, msgs, 5)
		assert.Equal(t, new("[plan.md]\n# Plan\nVerify IDE"), msgs[0].DialogueText)
		assert.Equal(t, new("Explain the change"), msgs[1].DialogueText)
		assert.Equal(t, new(""), msgs[2].DialogueText)
		assert.Equal(t, new("It populates dialogue."), msgs[3].DialogueText)
		assert.True(t, msgs[4].IsSystem)
		assert.Nil(t, msgs[4].DialogueText)
	})

	t.Run("legacy pb history and brain artifact fallback populates dialogue", func(t *testing.T) {
		const id = "eeeef000-ffff-0000-1111-222222222222"
		root := t.TempDir()
		convDir := filepath.Join(root, "conversations")
		mustMkdir(t, convDir)
		pbPath := filepath.Join(convDir, id+".pb")
		mustWrite(t, pbPath, []byte("encrypted-placeholder"))
		mustWrite(t, filepath.Join(root, "history.jsonl"), []byte(`{"conversationId":"`+id+`","workspace":"/tmp/proj","timestamp":1779000000000,"display":"legacy prompt"}`+"\n"))
		mustMkdir(t, filepath.Join(root, "brain", id))
		mustWrite(t, filepath.Join(root, "brain", id, "task.md"), []byte("# Tasks\n- Verify export"))

		_, msgs, err := parseAntigravityCLITestSession(t, pbPath, "", "m")
		require.NoError(t, err)
		require.Len(t, msgs, 2)
		assert.Equal(t, new("[task.md]\n# Tasks\n- Verify export"), msgs[0].DialogueText)
		assert.Equal(t, new("legacy prompt"), msgs[1].DialogueText)
	})
}
