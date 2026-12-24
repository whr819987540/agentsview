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

// codexSpentCount is a token_count for one call. total is the running total
// of the thread, which Codex does not take back on a rollback.
func codexSpentCount(ts string, input, output, total int) string {
	return fmt.Sprintf(`{"type":"event_msg","timestamp":"%s","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":%d,"output_tokens":%d,"total_tokens":%d},"total_token_usage":{"total_tokens":%d}}}}`,
		ts, input, output, input+output, total)
}

func codexSpentRecord(ts, response string, input, output, total int) string {
	return fmt.Sprintf(`{"type":"token_usage_record","timestamp":"%s","payload":{"response_id":"%s","usage":{"input_tokens":%d,"output_tokens":%d,"total_tokens":%d},"thread_token_usage":{"total_tokens":%d}}}`,
		ts, response, input, output, input+output, total)
}

type codexSpent struct {
	Model, Tier, Time string
	Input, Output     int
	Hidden            bool
}

// codexSpentRows lists the usage a parse stored, in transcript order.
func codexSpentRows(msgs []ParsedMessage) []codexSpent {
	var rows []codexSpent
	for _, m := range msgs {
		if len(m.TokenUsage) == 0 {
			continue
		}
		rows = append(rows, codexSpent{
			Model: m.Model, Tier: m.ProviderID, Time: m.Timestamp.UTC().Format("15:04:05"),
			Input: m.ContextTokens, Output: m.OutputTokens,
			Hidden: m.IsSystem && m.Content == "" && len(m.ToolCalls) == 0 && !m.HasToolUse,
		})
	}
	return rows
}

func codexShownContents(msgs []ParsedMessage) []string {
	var shown []string
	for _, m := range msgs {
		if !m.IsSystem {
			shown = append(shown, m.Content)
		}
	}
	return shown
}

// The tokens of a turn the user went back past were spent, so they stay under
// that turn's model, service tier, and time. Nothing else of it does.
func TestCodexRollbackKeepsSpentTokens(t *testing.T) {
	t.Parallel()
	settings := func(tier string) string {
		return `{"type":"event_msg","timestamp":"` + tsEarly + `","payload":{"type":"thread_settings_applied","thread_settings":{"model_provider_id":"openai","service_tier":"` + tier + `"}}}`
	}
	turn := func(id, model, text, tool string, counts ...string) []string {
		lines := []string{
			codexRollbackEvent("task_started", id),
			testjsonl.CodexTurnContextWithIDJSON(model, id, tsEarly),
			testjsonl.CodexMsgJSON("user", text+" question", tsEarly),
		}
		if tool != "" {
			lines = append(lines, testjsonl.CodexFunctionCallWithCallIDJSON("exec_command", tool, map[string]any{"cmd": "ls"}, tsEarly))
		}
		lines = append(lines, testjsonl.CodexMsgJSON("assistant", text+" answer", tsEarly))
		return append(append(lines, counts...), codexRollbackEvent("task_complete", id))
	}
	lines := append([]string{testjsonl.CodexSessionMetaJSON("rollback", "/tmp", "user", tsEarly)},
		turn("t1", "gpt-5.4", "keep", "", codexSpentCount("2024-01-01T10:01:00Z", 100, 10, 110))...)
	lines = append(lines, settings("priority"))
	lines = append(lines, turn("t2", "gpt-5.5", "wrong", "call",
		codexSpentCount("2024-01-01T11:02:00Z", 200, 20, 330),
		codexSpentCount("2024-01-01T11:03:00Z", 300, 30, 660),
	)...)
	lines = append(lines, settings("default"), testjsonl.CodexThreadRolledBackJSON("2024-01-01T12:00:00Z", 1))
	lines = append(lines, turn("t3", "gpt-5.4", "right", "", codexSpentCount("2024-01-01T12:04:00Z", 400, 40, 1100))...)

	sess, msgs := runCodexParserTest(t, "rollback.jsonl", testjsonl.JoinJSONL(lines...), false)
	assert.Equal(t, []string{"keep question", "keep answer", "right question", "right answer"}, codexShownContents(msgs))
	assert.Equal(t, []codexSpent{
		{Model: "gpt-5.4", Time: "10:00:00", Input: 100, Output: 10},
		{Model: "gpt-5.5", Tier: "openai-priority", Time: "11:02:00", Input: 200, Output: 20, Hidden: true},
		{Model: "gpt-5.5", Tier: "openai-priority", Time: "11:03:00", Input: 300, Output: 30, Hidden: true},
		{Model: "gpt-5.4", Time: "10:00:00", Input: 400, Output: 40},
	}, codexSpentRows(msgs))
	assert.Equal(t, 100, sess.TotalOutputTokens)
	assert.Equal(t, 2, sess.UserMessageCount)
	for _, m := range msgs {
		assert.Empty(t, m.ToolCalls, "the removed tool call stays out")
	}
}

// Codex reports a response in a usage record and again in a token_count, and
// repeats a token_count that has not changed. Both are recognized by comparing
// with earlier events, including those of removed turns.
func TestCodexRollbackKeepsUsageBaseline(t *testing.T) {
	t.Parallel()
	turn := func(id, text string, counts ...string) []string {
		lines := []string{
			testjsonl.CodexTurnContextWithIDJSON("gpt-5.4", id, tsEarly),
			testjsonl.CodexMsgJSON("user", text+" question", tsEarly),
			testjsonl.CodexMsgJSON("assistant", text+" answer", tsEarly),
		}
		return append(lines, counts...)
	}
	rollBack := testjsonl.CodexThreadRolledBackJSON(tsEarly, 1)
	for name, tt := range map[string]struct {
		wrong, right []string
		want         []int
	}{
		"record and count in both turns": {
			wrong: []string{codexSpentRecord(tsEarly, "r2", 200, 20, 330), codexSpentCount(tsEarly, 200, 20, 330)},
			right: []string{codexSpentRecord(tsEarly, "r3", 300, 30, 660), codexSpentCount(tsEarly, 300, 30, 660)},
			want:  []int{10, 20, 30},
		},
		"count only in the removed turn": {
			wrong: []string{codexSpentCount(tsEarly, 200, 20, 330)},
			right: []string{codexSpentRecord(tsEarly, "r3", 300, 30, 660), codexSpentCount(tsEarly, 300, 30, 660)},
			want:  []int{10, 20, 30},
		},
		"count repeated after the rollback": {
			wrong: []string{codexSpentCount(tsEarly, 200, 20, 330)},
			right: []string{codexSpentCount(tsEarly, 200, 20, 330), codexSpentCount(tsEarly, 300, 30, 660)},
			want:  []int{10, 20, 30},
		},
		"count repeated inside the removed turn": {
			wrong: []string{codexSpentCount(tsEarly, 200, 20, 330), codexSpentCount(tsEarly, 200, 20, 330)},
			right: []string{codexSpentCount(tsEarly, 300, 30, 660)},
			want:  []int{10, 20, 30},
		},
		// Codex estimates the context again after dropping the turn. The
		// estimate has a total but no counters, and nothing was sent.
		"context estimate": {
			wrong: []string{codexSpentCount(tsEarly, 200, 20, 330), `{"type":"event_msg","timestamp":"` + tsEarly + `","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":0,"output_tokens":0,"total_tokens":120},"total_token_usage":{"total_tokens":330}}}}`},
			right: []string{codexSpentCount(tsEarly, 300, 30, 660)},
			want:  []int{10, 20, 30},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			lines := append([]string{testjsonl.CodexSessionMetaJSON("rollback", "/tmp", "user", tsEarly)},
				turn("t1", "keep", codexSpentCount(tsEarly, 100, 10, 110))...)
			lines = append(append(lines, turn("t2", "wrong", tt.wrong...)...), rollBack)
			lines = append(lines, turn("t3", "right", tt.right...)...)
			sess, msgs := runCodexParserTest(t, "rollback.jsonl", testjsonl.JoinJSONL(lines...), false)
			var output []int
			for _, row := range codexSpentRows(msgs) {
				output = append(output, row.Output)
			}
			assert.Equal(t, tt.want, output)
			assert.Equal(t, 60, sess.TotalOutputTokens)
		})
	}
}

// A fork that copied its history counts only what it spent itself. The parent
// counts the copied turns, whether or not they were rolled back.
func TestCodexForkRollbackCountsOwnTokensOnly(t *testing.T) {
	t.Parallel()
	const (
		parentID = "a1000000-0000-4000-8000-000000000001"
		childID  = "a1000000-0000-4000-8000-000000000002"
	)
	turn := func(id, text string, output, total int) []string {
		return []string{
			testjsonl.CodexTurnContextWithIDJSON("gpt-5.4", id, tsEarly),
			testjsonl.CodexMsgJSON("user", text+" question", tsEarly),
			testjsonl.CodexMsgJSON("assistant", text+" answer", tsEarly),
			codexSpentCount(tsEarly, 100, output, total),
		}
	}
	rollBack := func(turns int) []string { return []string{testjsonl.CodexThreadRolledBackJSON(tsEarly, turns)} }
	parentMeta := []string{testjsonl.CodexSessionMetaJSON(parentID, "/tmp", "user", tsEarly)}
	forkMeta := []string{testjsonl.CodexForkedSessionMetaJSON(childID, parentID, "/tmp", "user", tsEarly)}
	p1, p2 := turn("p1", "first", 1, 101), turn("p2", "second", 2, 203)
	for name, tt := range map[string]struct {
		parent, child [][]string
		shown         []string
		output        []int
	}{
		"copied rollback": {
			parent: [][]string{p1, p2, rollBack(1)},
			child:  [][]string{p1, p2, rollBack(1), turn("c1", "child", 4, 307)},
			shown:  []string{"child question", "child answer"},
			output: []int{4},
		},
		"own rollback": {
			parent: [][]string{p1},
			child:  [][]string{p1, turn("c1", "wrong", 4, 205), rollBack(1), turn("c2", "right", 8, 313)},
			shown:  []string{"right question", "right answer"},
			output: []int{4, 8},
		},
		"rollback into the copy": {
			parent: [][]string{p1, p2},
			child:  [][]string{p1, p2, turn("c1", "wrong", 4, 307), rollBack(2), turn("c2", "right", 8, 415)},
			shown:  []string{"right question", "right answer"},
			output: []int{4, 8},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			write := func(id string, groups ...[]string) string {
				var lines []string
				for _, group := range groups {
					lines = append(lines, group...)
				}
				return writeFileIn(t, root, "rollout-2026-01-10T10-00-00-"+id+".jsonl", []byte(testjsonl.JoinJSONL(lines...)))
			}
			write(parentID, append([][]string{parentMeta}, tt.parent...)...)
			path := write(childID, append([][]string{forkMeta, parentMeta}, tt.child...)...)
			sess, msgs, err := newCodexTestProvider(t, root).parseSession(path, "local", false)
			require.NoError(t, err)
			require.NotNil(t, sess)
			assert.Equal(t, tt.shown, codexShownContents(msgs))
			var output []int
			for _, row := range codexSpentRows(msgs) {
				output = append(output, row.Output)
			}
			assert.Equal(t, tt.output, output)
		})
	}
}
