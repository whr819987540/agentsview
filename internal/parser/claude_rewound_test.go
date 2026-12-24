package parser

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.kenn.io/agentsview/internal/testjsonl"
)

// rewoundView is a ParsedRewoundInput with its timestamp as text, so test
// tables can spell it out.
type rewoundView struct {
	UUID, After, Time, Content string
}

func viewRewound(inputs []ParsedRewoundInput) []rewoundView {
	out := make([]rewoundView, 0, len(inputs))
	for _, input := range inputs {
		out = append(out, rewoundView{
			UUID:    input.SourceUUID,
			After:   input.AfterUUID,
			Time:    input.Timestamp.UTC().Format(time.RFC3339),
			Content: input.Content,
		})
	}
	return out
}

func claudeToolResultLine(timestamp, uuid, parentUUID, toolUseID string) string {
	return `{"type":"user","timestamp":"` + timestamp + `","uuid":"` + uuid +
		`","parentUuid":"` + parentUUID + `","message":{"role":"user",` +
		`"content":[{"type":"tool_result","tool_use_id":"` + toolUseID +
		`","content":"ok"}]}}`
}

func claudeToolUseLine(timestamp, uuid, parentUUID, toolUseID string) string {
	return `{"type":"assistant","timestamp":"` + timestamp + `","uuid":"` + uuid +
		`","parentUuid":"` + parentUUID + `","message":{"role":"assistant",` +
		`"content":[{"type":"tool_use","id":"` + toolUseID +
		`","name":"Bash","input":{"command":"ls"}}]}}`
}

func TestClaudeRewoundInputs(t *testing.T) {
	tests := []struct {
		name    string
		content string
		// want lists the rewound inputs of each result, in result order.
		want [][]rewoundView
	}{
		{
			name: "linear transcript has none",
			content: testjsonl.NewSessionBuilder().
				AddClaudeUserWithUUID("2024-01-01T10:00:00Z", "hello", "a", "").
				AddClaudeAssistantWithUUID("2024-01-01T10:00:01Z", "hi", "b", "a").
				String(),
			want: [][]rewoundView{{}},
		},
		{
			// The user asked c, rewound to b, and asked e instead.
			name: "rewind follows the input before the fork point",
			content: testjsonl.NewSessionBuilder().
				AddClaudeUserWithUUID("2024-01-01T10:00:00Z", "hello", "a", "").
				AddClaudeAssistantWithUUID("2024-01-01T10:00:01Z", "hi", "b", "a").
				AddClaudeUserWithUUID("2024-01-01T10:00:02Z", "first try", "c", "b").
				AddClaudeAssistantWithUUID("2024-01-01T10:00:03Z", "first answer", "d", "c").
				AddClaudeUserWithUUID("2024-01-01T10:01:00Z", "retry", "e", "b").
				AddClaudeAssistantWithUUID("2024-01-01T10:01:01Z", "retry answer", "f", "e").
				String(),
			want: [][]rewoundView{{
				{"c", "a", "2024-01-01T10:00:02Z", "first try"},
			}},
		},
		{
			// The abandoned branch ran a tool before its second input,
			// and the user rewound inside it before rewinding past it.
			// Tool results are not inputs, so e follows c, and the
			// nested rewind g follows c as well.
			name: "inputs inside an abandoned branch follow each other",
			content: testjsonl.NewSessionBuilder().
				AddClaudeUserWithUUID("2024-01-01T10:00:00Z", "hello", "a", "").
				AddClaudeAssistantWithUUID("2024-01-01T10:00:01Z", "hi", "b", "a").
				AddClaudeUserWithUUID("2024-01-01T10:00:02Z", "plan it", "c", "b").
				AddRaw(claudeToolUseLine("2024-01-01T10:00:03Z", "d", "c", "toolu_1")).
				AddRaw(claudeToolResultLine("2024-01-01T10:00:04Z", "d2", "d", "toolu_1")).
				AddClaudeAssistantWithUUID("2024-01-01T10:00:05Z", "planned", "d3", "d2").
				AddClaudeUserWithUUID("2024-01-01T10:00:06Z", "now build it", "e", "d3").
				AddClaudeAssistantWithUUID("2024-01-01T10:00:07Z", "built", "f", "e").
				AddClaudeUserWithUUID("2024-01-01T10:00:08Z", "only test it", "g", "d3").
				AddClaudeAssistantWithUUID("2024-01-01T10:00:09Z", "tested", "h", "g").
				AddClaudeUserWithUUID("2024-01-01T10:01:00Z", "start over", "i", "b").
				AddClaudeAssistantWithUUID("2024-01-01T10:01:01Z", "ok", "j", "i").
				String(),
			want: [][]rewoundView{{
				{"c", "a", "2024-01-01T10:00:02Z", "plan it"},
				{"e", "c", "2024-01-01T10:00:06Z", "now build it"},
				{"g", "c", "2024-01-01T10:00:08Z", "only test it"},
			}},
		},
		{
			// Retrying an assistant reply forks at the reply; the
			// abandoned reply's follow-up still follows a.
			name: "fork point after an assistant reply",
			content: testjsonl.NewSessionBuilder().
				AddClaudeUserWithUUID("2024-01-01T10:00:00Z", "hello", "a", "").
				AddClaudeAssistantWithUUID("2024-01-01T10:00:01Z", "hi", "b", "a").
				AddClaudeUserWithUUID("2024-01-01T10:00:02Z", "go on", "c", "b").
				AddClaudeAssistantWithUUID("2024-01-01T10:00:03Z", "more", "d", "c").
				AddClaudeAssistantWithUUID("2024-01-01T10:01:00Z", "hi again", "e", "a").
				String(),
			want: [][]rewoundView{{
				{"c", "a", "2024-01-01T10:00:02Z", "go on"},
			}},
		},
		{
			// A long abandoned branch becomes a fork session, and a short
			// rewind inside it belongs to that fork, not the main session.
			name: "short rewind inside a fork session",
			content: testjsonl.NewSessionBuilder().
				AddClaudeUserWithUUID("2024-01-01T10:00:00Z", "hello", "a", "").
				AddClaudeAssistantWithUUID("2024-01-01T10:00:01Z", "hi", "b", "a").
				AddClaudeUserWithUUID("2024-01-01T10:00:02Z", "q1", "c", "b").
				AddClaudeAssistantWithUUID("2024-01-01T10:00:03Z", "a1", "d", "c").
				AddClaudeUserWithUUID("2024-01-01T10:00:04Z", "q2", "e", "d").
				AddClaudeAssistantWithUUID("2024-01-01T10:00:05Z", "a2", "f", "e").
				AddClaudeUserWithUUID("2024-01-01T10:00:06Z", "q3 draft", "g", "f").
				AddClaudeAssistantWithUUID("2024-01-01T10:00:07Z", "a3 draft", "h", "g").
				AddClaudeUserWithUUID("2024-01-01T10:00:08Z", "q3", "k", "f").
				AddClaudeAssistantWithUUID("2024-01-01T10:00:09Z", "a3", "l", "k").
				AddClaudeUserWithUUID("2024-01-01T10:00:10Z", "q4", "m", "l").
				AddClaudeAssistantWithUUID("2024-01-01T10:00:11Z", "a4", "n", "m").
				AddClaudeUserWithUUID("2024-01-01T10:01:00Z", "other", "i", "b").
				AddClaudeAssistantWithUUID("2024-01-01T10:01:01Z", "sure", "j", "i").
				String(),
			want: [][]rewoundView{
				{},
				{{"g", "e", "2024-01-01T10:00:06Z", "q3 draft"}},
			},
		},
		{
			// A branch that holds only assistant retries has no inputs.
			name: "retried reply without inputs",
			content: testjsonl.NewSessionBuilder().
				AddClaudeUserWithUUID("2024-01-01T10:00:00Z", "hello", "a", "").
				AddClaudeAssistantWithUUID("2024-01-01T10:00:01Z", "hi", "b", "a").
				AddClaudeAssistantWithUUID("2024-01-01T10:00:02Z", "hello there", "c", "a").
				String(),
			want: [][]rewoundView{{}},
		},
		{
			// The transcript shows a prompt that is only a pasted image, so
			// rewinding past it leaves an input behind like any other. The
			// image itself is not stored with the dropped branch.
			name: "prompt of only a pasted image",
			content: testjsonl.NewSessionBuilder().
				AddClaudeUserWithUUID("2024-01-01T10:00:00Z", "hello", "a", "").
				AddClaudeAssistantWithUUID("2024-01-01T10:00:01Z", "hi", "b", "a").
				AddRaw(`{"type":"user","timestamp":"2024-01-01T10:00:02Z","uuid":"c","parentUuid":"b","message":{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"iVBORw0KGgo="}}]}}`).
				AddClaudeAssistantWithUUID("2024-01-01T10:00:03Z", "a picture", "d", "c").
				AddClaudeUserWithUUID("2024-01-01T10:01:00Z", "in words", "e", "b").
				String(),
			want: [][]rewoundView{{
				{"c", "a", "2024-01-01T10:00:02Z", ImageUnavailable},
			}},
		},
		{
			// Claude Code records the output of a ! command as a user row.
			// The command is an input, its output is not.
			name: "output of a ! command",
			content: testjsonl.NewSessionBuilder().
				AddClaudeUserWithUUID("2024-01-01T10:00:00Z", "hello", "a", "").
				AddClaudeAssistantWithUUID("2024-01-01T10:00:01Z", "hi", "b", "a").
				AddClaudeUserWithUUID("2024-01-01T10:00:02Z", "<bash-input>git status</bash-input>", "c", "b").
				AddClaudeUserWithUUID("2024-01-01T10:00:03Z", "<bash-stdout>clean</bash-stdout><bash-stderr></bash-stderr>", "d", "c").
				AddClaudeUserWithUUID("2024-01-01T10:01:00Z", "retry", "e", "b").
				String(),
			want: [][]rewoundView{{
				{"c", "a", "2024-01-01T10:00:02Z", "<bash-input>git status</bash-input>"},
			}},
		},
		{
			// A harness delivered three of the abandoned turns. They are not
			// inputs and add no weight, so the branch stays below the fork
			// threshold and leaves only the typed ones behind. A prompt that
			// quotes a delivery past its first line was typed.
			name: "text a harness delivered",
			content: testjsonl.NewSessionBuilder().
				AddClaudeUserWithUUID("2024-01-01T10:00:00Z", "hello", "a", "").
				AddClaudeAssistantWithUUID("2024-01-01T10:00:01Z", "hi", "b", "a").
				AddClaudeUserWithUUID("2024-01-01T10:00:02Z", "first try", "c", "b").
				AddClaudeUserWithUUID("2024-01-01T10:00:03Z", `<hook_prompt hook_run_id="stop:abc">Keep working</hook_prompt>`, "d", "c").
				AddClaudeUserWithUUID("2024-01-01T10:00:04Z", "Delegated task node:delegated-task:abc [completed]: done", "e", "d").
				AddClaudeUserWithUUID("2024-01-01T10:00:05Z", "Update on pull request #1 (https://example.com/pull/1), which T3 Code is watching for you:\nUpdated", "f", "e").
				AddClaudeUserWithUUID("2024-01-01T10:00:06Z", "What is this?\nDelegated task node:delegated-task:abc [completed]: done", "g", "f").
				AddClaudeUserWithUUID("2024-01-01T10:01:00Z", "retry", "h", "b").
				String(),
			want: [][]rewoundView{{
				{"c", "a", "2024-01-01T10:00:02Z", "first try"},
				{"g", "c", "2024-01-01T10:00:06Z", "What is this?\nDelegated task node:delegated-task:abc [completed]: done"},
			}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			results := parseTestContent(t, "rewound.jsonl", tt.content, len(tt.want))
			for i, want := range tt.want {
				got := results[i].Session.RewoundInputs
				require.NotNil(t, got, "result %d reports its rewound inputs", i)
				assert.Equal(t, want, viewRewound(got), "result %d", i)
			}
		})
	}
}

// Claude Code gives a prompt no parent when nothing precedes it, so a rewind
// to the conversation's first prompt writes the replacement as a second
// root. The parser follows the root with the latest write and treats the
// others like any other abandoned branch.
func TestClaudeRewindToFirstPrompt(t *testing.T) {
	type wantResult struct {
		id        string
		parent    string
		rel       RelationshipType
		first     string
		prompts   []string
		rewound   []rewoundView
		forkPoint string
	}
	tests := []struct {
		name    string
		content string
		want    []wantResult
	}{
		{
			// The user sent a prompt, pressed Esc Esc before any reply,
			// and sent a corrected one.
			name: "abandoned before any reply",
			content: testjsonl.NewSessionBuilder().
				AddClaudeUserWithUUID("2024-01-01T10:00:00Z", "first question with a typo", "u0", "").
				AddRaw(claudeAttachmentLine("2024-01-01T10:00:00Z", "x0", "u0")).
				AddClaudeUserWithUUID("2024-01-01T10:00:13Z", "first question", "u1", "").
				AddRaw(claudeAttachmentLine("2024-01-01T10:00:13Z", "x1", "u1")).
				AddClaudeAssistantWithUUID("2024-01-01T10:00:20Z", "first answer", "a1", "x1").
				AddClaudeUserWithUUID("2024-01-01T10:05:00Z", "second question", "u2", "a1").
				AddClaudeAssistantWithUUID("2024-01-01T10:05:10Z", "second answer", "a2", "u2").
				String(),
			want: []wantResult{{
				id:      "first-prompt",
				first:   "first question",
				prompts: []string{"first question", "second question"},
				rewound: []rewoundView{
					{"u0", "", "2024-01-01T10:00:00Z", "first question with a typo"},
				},
			}},
		},
		{
			// A short abandoned conversation keeps its prompts as rewound
			// inputs, each after the one it followed.
			name: "abandoned after a short exchange",
			content: testjsonl.NewSessionBuilder().
				AddClaudeUserWithUUID("2024-01-01T10:00:00Z", "draft", "u0", "").
				AddClaudeAssistantWithUUID("2024-01-01T10:00:05Z", "draft answer", "a0", "u0").
				AddClaudeUserWithUUID("2024-01-01T10:00:10Z", "draft follow-up", "u0b", "a0").
				AddClaudeAssistantWithUUID("2024-01-01T10:00:15Z", "follow-up answer", "a0b", "u0b").
				AddClaudeUserWithUUID("2024-01-01T10:01:00Z", "real start", "u1", "").
				AddClaudeAssistantWithUUID("2024-01-01T10:01:05Z", "real answer", "a1", "u1").
				String(),
			want: []wantResult{{
				id:      "first-prompt",
				first:   "real start",
				prompts: []string{"real start"},
				rewound: []rewoundView{
					{"u0", "", "2024-01-01T10:00:00Z", "draft"},
					{"u0b", "u0", "2024-01-01T10:00:10Z", "draft follow-up"},
				},
			}},
		},
		{
			// Rewinding to the first prompt twice leaves three roots.
			name: "rewound twice",
			content: testjsonl.NewSessionBuilder().
				AddClaudeUserWithUUID("2024-01-01T10:00:00Z", "try one", "u0", "").
				AddClaudeUserWithUUID("2024-01-01T10:00:05Z", "try two", "u0b", "").
				AddClaudeUserWithUUID("2024-01-01T10:00:10Z", "try three", "u1", "").
				AddClaudeAssistantWithUUID("2024-01-01T10:00:15Z", "answer", "a1", "u1").
				String(),
			want: []wantResult{{
				id:      "first-prompt",
				first:   "try three",
				prompts: []string{"try three"},
				rewound: []rewoundView{
					{"u0", "", "2024-01-01T10:00:00Z", "try one"},
					{"u0b", "", "2024-01-01T10:00:05Z", "try two"},
				},
			}},
		},
		{
			// An abandoned conversation of more than three prompts stays
			// a fork session of the one that replaced it.
			name: "long abandoned conversation becomes a fork",
			content: testjsonl.NewSessionBuilder().
				AddClaudeUserWithUUID("2024-01-01T10:00:00Z", "q1", "u0", "").
				AddClaudeAssistantWithUUID("2024-01-01T10:00:01Z", "a1", "b0", "u0").
				AddClaudeUserWithUUID("2024-01-01T10:00:02Z", "q2", "c0", "b0").
				AddClaudeAssistantWithUUID("2024-01-01T10:00:03Z", "a2", "d0", "c0").
				AddClaudeUserWithUUID("2024-01-01T10:00:04Z", "q3", "e0", "d0").
				AddClaudeAssistantWithUUID("2024-01-01T10:00:05Z", "a3", "f0", "e0").
				AddClaudeUserWithUUID("2024-01-01T10:00:06Z", "q4", "g0", "f0").
				AddClaudeAssistantWithUUID("2024-01-01T10:00:07Z", "a4", "h0", "g0").
				AddClaudeUserWithUUID("2024-01-01T10:01:00Z", "start over", "u1", "").
				AddClaudeAssistantWithUUID("2024-01-01T10:01:01Z", "sure", "a5", "u1").
				String(),
			want: []wantResult{
				{
					id:      "first-prompt",
					first:   "start over",
					prompts: []string{"start over"},
					rewound: []rewoundView{},
				},
				{
					id:      "first-prompt-u0",
					parent:  "first-prompt",
					rel:     RelFork,
					first:   "q1",
					prompts: []string{"q1", "q2", "q3", "q4"},
					rewound: []rewoundView{},
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			results := parseTestContent(t, "first-prompt.jsonl", tt.content, len(tt.want))
			for i, want := range tt.want {
				sess := results[i].Session
				assert.Equal(t, want.id, sess.ID, "result %d", i)
				assert.Equal(t, want.parent, sess.ParentSessionID, "result %d", i)
				assert.Equal(t, want.rel, sess.RelationshipType, "result %d", i)
				assert.Equal(t, want.first, sess.FirstMessage, "result %d", i)
				assert.Equal(t, want.prompts, userContents(results[i].Messages), "result %d", i)
				assert.Equal(t, len(want.prompts), sess.UserMessageCount, "result %d", i)
				require.NotNil(t, sess.RewoundInputs, "result %d", i)
				assert.Equal(t, want.rewound, viewRewound(sess.RewoundInputs), "result %d", i)
				require.NotNil(t, sess.ClaudeLinearParse, "result %d", i)
				assert.False(t, *sess.ClaudeLinearParse, "result %d", i)
				assert.True(t, sess.ForkedDAG, "result %d", i)
				require.NotNil(t, sess.ForkPointUUID, "result %d", i)
				assert.Equal(t, want.forkPoint, *sess.ForkPointUUID, "result %d", i)
			}
		})
	}
}

// Roots that are not all parentless prompts send the parser down the
// linear path, which shows every entry and so reports no rewound inputs.
func TestClaudeRewoundInputsLinearFallback(t *testing.T) {
	tests := []struct {
		name    string
		content string
	}{
		{
			// /compact writes a parentless boundary and a summary under
			// it. The history before the boundary is not abandoned, but
			// without logicalParentUuid nothing links the two.
			name: "compact boundary without a link",
			content: testjsonl.NewSessionBuilder().
				AddClaudeUserWithUUID("2024-01-01T10:00:00Z", "hello", "a", "").
				AddClaudeAssistantWithUUID("2024-01-01T10:00:01Z", "hi", "b", "a").
				AddRaw(`{"type":"system","subtype":"compact_boundary","uuid":"cb","parentUuid":null,"timestamp":"2024-01-01T10:00:30Z","content":"Conversation compacted"}`).
				AddRaw(`{"type":"user","uuid":"cs","parentUuid":"cb","isCompactSummary":true,"timestamp":"2024-01-01T10:00:31Z","message":{"role":"user","content":"This session is being continued from a previous conversation."}}`).
				AddClaudeUserWithUUID("2024-01-01T10:01:00Z", "again", "c", "cs").
				String(),
		},
		{
			// A prompt under a parentless non-message record has a
			// parent of its own, so it is not a conversation start.
			name: "prompt under a parentless record",
			content: testjsonl.NewSessionBuilder().
				AddClaudeUserWithUUID("2024-01-01T10:00:00Z", "hello", "a", "").
				AddClaudeAssistantWithUUID("2024-01-01T10:00:01Z", "hi", "b", "a").
				AddRaw(`{"type":"system","subtype":"compact_boundary","uuid":"cb","parentUuid":null,"timestamp":"2024-01-01T10:00:30Z","content":"Conversation compacted"}`).
				AddClaudeUserWithUUID("2024-01-01T10:01:00Z", "again", "c", "cb").
				String(),
		},
		{
			// Legacy transcripts embedded subagent conversations as
			// sidechain trees with their own roots.
			name: "sidechain root",
			content: testjsonl.NewSessionBuilder().
				AddClaudeUserWithUUID("2024-01-01T10:00:00Z", "hello", "a", "").
				AddClaudeAssistantWithUUID("2024-01-01T10:00:01Z", "hi", "b", "a").
				AddRaw(`{"type":"user","uuid":"s1","isSidechain":true,"timestamp":"2024-01-01T10:00:02Z","message":{"role":"user","content":"subagent task"}}`).
				String(),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			results := parseTestContent(t, "linear-fallback.jsonl", tt.content, 1)

			require.NotNil(t, results[0].Session.ClaudeLinearParse)
			assert.True(t, *results[0].Session.ClaudeLinearParse)
			assert.NotNil(t, results[0].Session.RewoundInputs)
			assert.Empty(t, results[0].Session.RewoundInputs)
			assert.Contains(t, userContents(results[0].Messages), "hello")
		})
	}
}

// Only a typed prompt can be a rewind to the start of the conversation, so
// harness deliveries without a parent keep every row, and a chained one stays
// on the session's path.
func TestClaudeHarnessDeliveriesStayInTranscript(t *testing.T) {
	t.Parallel()
	const delivery = "Delegated task node:delegated-task:abc [completed]: done"
	for _, tt := range []struct {
		name, parent string
	}{
		{"without a parent", ""},
		{"chained", "a"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			results := parseTestContent(t, "harness.jsonl", testjsonl.NewSessionBuilder().
				AddClaudeUserWithUUID("2024-01-01T10:00:00Z", "typed", "a", "").
				AddClaudeUserWithUUID("2024-01-01T10:00:01Z", delivery, "b", tt.parent).
				String(), 1)
			assert.Equal(t, []string{"typed", delivery}, parsedMessageContents(results[0].Messages))
			assert.Equal(t, SourceSubtypeHarnessMessage, results[0].Messages[1].SourceSubtype)
			assert.Empty(t, results[0].Session.RewoundInputs)
		})
	}
}
