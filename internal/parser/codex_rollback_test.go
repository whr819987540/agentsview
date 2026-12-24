package parser

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.kenn.io/agentsview/internal/testjsonl"
)

const (
	codexInterruptedText = "<turn_aborted>\nThe user interrupted the previous turn on purpose.\n</turn_aborted>"
	codexEnvironmentText = "<environment_context>\n  <current_date>2024-01-02</current_date>\n</environment_context>"
	codexShellText       = "<user_shell_command>\n<command>\nls\n</command>\n<result>\nExit code: 0\nDuration: 0.1000 seconds\nOutput:\na.go\n</result>\n</user_shell_command>"
)

func codexRollbackEvent(kind, turnID string) string {
	return fmt.Sprintf(`{"type":"event_msg","timestamp":"%s","payload":{"type":"%s","turn_id":"%s"}}`, tsEarly, kind, turnID)
}

// codexRollbackTurn is a finished turn as Codex records it: the start event,
// the context it refreshes, the prompt, the answer, and the end event.
func codexRollbackTurn(turnID, text string) []string {
	return []string{
		codexRollbackEvent("task_started", turnID),
		testjsonl.CodexMsgJSON("user", codexEnvironmentText, tsEarly),
		testjsonl.CodexTurnContextWithIDJSON("gpt-5.4", turnID, tsEarly),
		testjsonl.CodexMsgJSON("user", text+" question", tsEarly),
		testjsonl.CodexMsgJSON("assistant", text+" answer", tsEarly),
		codexRollbackEvent("task_complete", turnID),
	}
}

// num_turns counts the prompts of a thread. Codex records text of its own as
// user messages too, and that text goes with the prompt it was written for.
func TestCodexRollbackRemovesWholeTurns(t *testing.T) {
	t.Parallel()
	user := func(text string) string { return testjsonl.CodexMsgJSON("user", text, tsEarly) }
	assistant := func(text string) string { return testjsonl.CodexMsgJSON("assistant", text, tsEarly) }
	rollBack := func(turns int) string { return testjsonl.CodexThreadRolledBackJSON(tsEarly, turns) }
	tests := []struct {
		name    string
		records [][]string
		want    []string
		status  TerminationStatus
	}{
		{
			name: "interrupted turn",
			records: [][]string{codexRollbackTurn("t1", "keep"), {
				codexRollbackEvent("task_started", "t2"),
				testjsonl.CodexTurnContextWithIDJSON("gpt-5.4", "t2", tsEarly),
				user("wrong question"), assistant("partial answer"),
				user(codexInterruptedText),
				codexRollbackEvent("turn_aborted", "t2"),
				rollBack(1),
			}, codexRollbackTurn("t3", "right")},
			want:   []string{"keep question", "keep answer", "right question", "right answer"},
			status: TerminationAwaitingUser,
		},
		{
			name: "context between turns",
			records: [][]string{
				codexRollbackTurn("t1", "keep"), codexRollbackTurn("t2", "wrong"),
				codexRollbackTurn("t3", "worse"),
				{rollBack(2)},
				codexRollbackTurn("t4", "right"),
			},
			want:   []string{"keep question", "keep answer", "right question", "right answer"},
			status: TerminationAwaitingUser,
		},
		{
			name: "nothing after the rollback",
			records: [][]string{
				codexRollbackTurn("t1", "keep"), codexRollbackTurn("t2", "wrong"), {rollBack(1)},
			},
			want:   []string{"keep question", "keep answer"},
			status: TerminationAwaitingUser,
		},
		{
			name: "injected instructions",
			records: [][]string{codexRollbackTurn("t1", "keep"), {
				user("wrong question"),
				user("# AGENTS.md instructions for /tmp\n\n<INSTRUCTIONS>\nBe brief.\n</INSTRUCTIONS>"),
				user("<skill>\n<name>x</name>\nDo it.\n</skill>"),
				user(`<codex_internal_context source="goal">go on</codex_internal_context>`),
				user(`<hook_prompt hook_run_id="stop:1">Go on.</hook_prompt>`),
				assistant("wrong answer"),
				rollBack(1),
			}},
			want:   []string{"keep question", "keep answer"},
			status: TerminationAwaitingUser,
		},
		{
			name: "shell command before the prompt",
			records: [][]string{
				codexRollbackTurn("t1", "keep"),
				{user(codexShellText)},
				codexRollbackTurn("t2", "wrong"),
				{rollBack(1)},
			},
			want:   []string{"keep question", "keep answer"},
			status: TerminationAwaitingUser,
		},
		{
			name: "shell command inside an earlier turn",
			records: [][]string{{
				user("keep question"), user(codexShellText), assistant("keep answer"),
			}, codexRollbackTurn("t2", "wrong"), {rollBack(1)}},
			want: []string{"keep question", "!ls", codexShellText, "keep answer"},
		},
		{
			name: "prompt added to a running turn",
			records: [][]string{{
				codexRollbackEvent("task_started", "t1"),
				user("keep question"), assistant("keep answer"),
				user("wrong addition"), assistant("wrong answer"),
				codexRollbackEvent("task_complete", "t1"),
				rollBack(1),
			}},
			want:   []string{"keep question", "keep answer"},
			status: TerminationAwaitingUser,
		},
		{
			name: "earlier turn finishing late",
			records: [][]string{{
				codexRollbackEvent("task_started", "t1"), user("keep question"),
				codexRollbackEvent("task_started", "t2"), user("wrong question"),
				codexRollbackEvent("task_complete", "t1"),
				`{"type":"event_msg","timestamp":"` + tsEarly + `","payload":{"type":"item_completed","turn_id":"t1","item":{"type":"FileChange","id":"patch","status":"completed","changes":{"a.go":{"type":"add","content":"a"}}}}}`,
				codexRollbackEvent("task_complete", "t2"),
				rollBack(1),
			}},
			want:   []string{"keep question", "[Edit: a.go]"},
			status: TerminationAwaitingUser,
		},
		{
			name: "compaction after the turn",
			records: [][]string{codexRollbackTurn("t1", "keep"), codexRollbackTurn("t2", "wrong"), {
				codexRollbackEvent("task_started", "t3"),
				`{"type":"compacted","timestamp":"` + tsEarly + `","payload":{"message":"summary"}}`,
				codexRollbackEvent("task_complete", "t3"),
				rollBack(1),
			}},
			want:   []string{"keep question", "keep answer", "summary"},
			status: TerminationAwaitingUser,
		},
		{
			name: "more turns than the thread has",
			records: [][]string{
				codexRollbackTurn("t1", "wrong"), {rollBack(99)}, codexRollbackTurn("t2", "right"),
			},
			want:   []string{"right question", "right answer"},
			status: TerminationAwaitingUser,
		},
		{
			name: "rollback after a rollback",
			records: [][]string{
				codexRollbackTurn("t1", "keep"), codexRollbackTurn("t2", "wrong"),
				{rollBack(1)},
				codexRollbackTurn("t3", "worse"),
				{rollBack(1)},
				codexRollbackTurn("t4", "right"),
			},
			want:   []string{"keep question", "keep answer", "right question", "right answer"},
			status: TerminationAwaitingUser,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			lines := []string{testjsonl.CodexSessionMetaJSON("rollback", "/tmp", "user", tsEarly)}
			for _, group := range tt.records {
				lines = append(lines, group...)
			}
			sess, msgs := runCodexParserTest(t, "rollback.jsonl", testjsonl.JoinJSONL(lines...), false)
			require.NotNil(t, sess)
			assert.Equal(t, tt.want, parsedMessageContents(msgs))
			assert.Equal(t, tt.status, sess.TerminationStatus)
		})
	}
}

// Messages from other agents start turns as well, both in the current record
// and in the assistant message older versions wrote.
func TestCodexRollbackCountsAgentMessages(t *testing.T) {
	t.Parallel()
	agentMessage := func(text string) string {
		return `{"type":"response_item","timestamp":"` + tsEarly + `","payload":{"type":"agent_message","author":"/root","recipient":"/root/worker","content":[{"type":"encrypted_content","encrypted_content":"` + text + `"}]}}`
	}
	legacy := testjsonl.CodexMsgJSON("assistant", `{"author":"/root","recipient":"/root/worker","content":"wrong task","trigger_turn":true}`, tsEarly)
	for name, wrong := range map[string][]string{
		"agent message": {
			`{"type":"inter_agent_communication_metadata","timestamp":"` + tsEarly + `","payload":{"trigger_turn":true}}`,
			agentMessage("wrong task"),
		},
		"assistant message": {legacy},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			lines := append([]string{
				testjsonl.CodexSessionMetaWithFieldsJSON("rollback", "/tmp", "user", tsEarly, map[string]any{"agent_path": "/root/worker"}),
				agentMessage("keep task"),
				testjsonl.CodexMsgJSON("assistant", "keep answer", tsEarly),
			}, wrong...)
			lines = append(lines,
				testjsonl.CodexMsgJSON("assistant", "wrong answer", tsEarly),
				testjsonl.CodexThreadRolledBackJSON(tsEarly, 1),
			)
			_, msgs := runCodexParserTest(t, "rollback.jsonl", testjsonl.JoinJSONL(lines...), false)
			assert.Equal(t, []string{"keep task", "keep answer"}, parsedMessageContents(msgs))
		})
	}
}

// An append is read without the records before it, so its results name their
// call by the position the full parse stored it at.
func TestCodexAppendAfterRollbackTargetsStoredCall(t *testing.T) {
	t.Parallel()
	prefix := testjsonl.JoinJSONL(
		testjsonl.CodexSessionMetaJSON("rollback", "/tmp", "user", tsEarly),
		testjsonl.CodexMsgJSON("user", "keep question", tsEarly),
		testjsonl.CodexMsgJSON("assistant", "keep answer", tsEarly),
		testjsonl.CodexMsgJSON("user", "wrong question", tsEarly),
		testjsonl.CodexMsgJSON("assistant", "wrong answer", tsEarly),
		testjsonl.CodexThreadRolledBackJSON(tsEarly, 1),
		testjsonl.CodexMsgJSON("user", "right question", tsEarly),
		testjsonl.CodexFunctionCallWithCallIDJSON("exec_command", "call", map[string]any{"cmd": "ls"}, tsEarly),
	)
	_, stored := runCodexParserTest(t, "prefix.jsonl", prefix, false)
	require.Len(t, stored, 4)
	require.Len(t, stored[3].ToolCalls, 1)

	path := createTestFile(t, "rollback.jsonl", prefix+testjsonl.JoinJSONL(
		testjsonl.CodexFunctionCallOutputJSON("call", "output", tsEarly),
	))
	result, err := newCodexTestProvider(t).parseSessionFromDetailed(
		t.Context(), path, int64(len(prefix)), len(stored), false,
	)
	require.NoError(t, err)
	require.Len(t, result.toolCallUpdates, 1)
	assert.Equal(t, stored[3].Ordinal, result.toolCallUpdates[0].MessageOrdinal)
	assert.True(t, result.toolCallUpdates[0].TargetKnown)
}
