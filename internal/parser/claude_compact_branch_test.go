package parser

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.kenn.io/agentsview/internal/testjsonl"
)

// compactRecords returns the two records /compact appends: a boundary without
// a parentUuid that names the last record before it, and the summary the
// conversation continues from.
func compactRecords(minute int, id, logicalParent string) []string {
	logical := ""
	if logicalParent != "" {
		logical = fmt.Sprintf(`"logicalParentUuid":%q,`, logicalParent)
	}
	return []string{
		fmt.Sprintf(`{"type":"system","subtype":"compact_boundary","uuid":%q,"parentUuid":null,%s"timestamp":"2024-01-01T10:%02d:00Z","content":"Conversation compacted"}`,
			id, logical, minute),
		fmt.Sprintf(`{"type":"user","uuid":"%s-sum","parentUuid":%q,"isCompactSummary":true,"timestamp":"2024-01-01T10:%02d:01Z","message":{"role":"user","content":"summary %s"}}`,
			id, id, minute, id),
	}
}

func addTurns(b *testjsonl.SessionBuilder, first, last int, parent string) *testjsonl.SessionBuilder {
	for i := first; i <= last; i++ {
		u, a := fmt.Sprintf("u%d", i), fmt.Sprintf("a%d", i)
		b = b.AddClaudeUserWithUUID(fmt.Sprintf("2024-01-01T10:%02d:10Z", i), "prompt "+u, u, parent).
			AddClaudeAssistantWithUUID(fmt.Sprintf("2024-01-01T10:%02d:20Z", i), "reply "+a, a, u)
		parent = a
	}
	return b
}

func addRecords(b *testjsonl.SessionBuilder, records []string) *testjsonl.SessionBuilder {
	for _, r := range records {
		b = b.AddRaw(r)
	}
	return b
}

func contentsOf(msgs []ParsedMessage) []string {
	out := make([]string, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, m.Content)
	}
	return out
}

// /compact continues the branch written last, so a rewind before it keeps its
// meaning: the main session follows that branch across the boundary, a long
// abandoned branch stays a fork, and a short one stays among the rewound
// inputs.
func TestClaudeCompactKeepsRewoundBranchesApart(t *testing.T) {
	t.Parallel()
	type want struct {
		id        string
		messages  []string
		rewound   []string
		forkPoint string
	}
	tests := []struct {
		name    string
		content string
		want    []want
	}{
		{
			name: "long abandoned branch",
			content: addTurns(addRecords(addTurns(addTurns(testjsonl.NewSessionBuilder(),
				1, 5, ""), 6, 6, "a1"), compactRecords(7, "cb", "a6")), 8, 8, "cb-sum").String(),
			want: []want{
				{
					id: "compact",
					messages: []string{
						"prompt u1", "reply a1", "prompt u6", "reply a6",
						"summary cb", "prompt u8", "reply a8",
					},
				},
				{
					id: "compact-u2",
					messages: []string{
						"prompt u2", "reply a2", "prompt u3", "reply a3",
						"prompt u4", "reply a4", "prompt u5", "reply a5",
					},
					forkPoint: "a1",
				},
			},
		},
		{
			name: "short abandoned branch",
			content: addTurns(addRecords(addTurns(addTurns(testjsonl.NewSessionBuilder(),
				1, 3, ""), 4, 4, "a1"), compactRecords(5, "cb", "a4")), 6, 6, "cb-sum").String(),
			want: []want{{
				id: "compact",
				messages: []string{
					"prompt u1", "reply a1", "prompt u4", "reply a4",
					"summary cb", "prompt u6", "reply a6",
				},
				rewound: []string{"prompt u2", "prompt u3"},
			}},
		},
		{
			name: "rewind after compacting, then compacting again",
			content: addTurns(addRecords(addTurns(addTurns(addRecords(addTurns(testjsonl.NewSessionBuilder(),
				1, 1, ""), compactRecords(2, "cb", "a1")), 3, 7, "cb-sum"), 8, 8, "a3"),
				compactRecords(9, "cc", "a8")), 10, 10, "cc-sum").String(),
			want: []want{
				{
					id: "compact",
					messages: []string{
						"prompt u1", "reply a1", "summary cb", "prompt u3", "reply a3",
						"prompt u8", "reply a8", "summary cc", "prompt u10", "reply a10",
					},
				},
				{
					id: "compact-u4",
					messages: []string{
						"prompt u4", "reply a4", "prompt u5", "reply a5",
						"prompt u6", "reply a6", "prompt u7", "reply a7",
					},
					forkPoint: "a3",
				},
			},
		},
		{
			// The boundary names a record that is no message.
			name: "boundary after a turn_duration record",
			content: addTurns(addRecords(addTurns(testjsonl.NewSessionBuilder(), 1, 2, "").
				AddRaw(`{"type":"system","subtype":"turn_duration","uuid":"td","parentUuid":"a2","timestamp":"2024-01-01T10:02:30Z"}`),
				compactRecords(3, "cb", "td")), 4, 4, "cb-sum").String(),
			want: []want{{
				id: "compact",
				messages: []string{
					"prompt u1", "reply a1", "prompt u2", "reply a2",
					"summary cb", "prompt u4", "reply a4",
				},
			}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			results := parseTestContent(t, "compact.jsonl", tt.content, len(tt.want))
			for i, want := range tt.want {
				sess, msgs := results[i].Session, results[i].Messages
				assert.Equal(t, want.id, sess.ID)
				assert.Equal(t, want.messages, contentsOf(msgs), want.id)
				var rewound []string
				for _, input := range sess.RewoundInputs {
					rewound = append(rewound, input.Content)
				}
				assert.Equal(t, want.rewound, rewound, want.id)
				require.NotNil(t, sess.ForkPointUUID)
				assert.Equal(t, want.forkPoint, *sess.ForkPointUUID, want.id)
				require.NotNil(t, sess.ClaudeLinearParse)
				assert.False(t, *sess.ClaudeLinearParse, want.id)
				for _, m := range msgs {
					assert.Equal(t, len(m.Content) > 7 && m.Content[:7] == "summary", m.IsCompactBoundary, m.Content)
				}
			}
		})
	}
}

// Without a usable link to the conversation before the boundary, or with
// another root in the file, the parser cannot tell an abandoned branch from
// history, so it keeps every message in file order.
func TestClaudeCompactWithoutUsableLinkKeepsEveryMessage(t *testing.T) {
	t.Parallel()
	rewound := func() *testjsonl.SessionBuilder {
		return addTurns(addTurns(testjsonl.NewSessionBuilder(), 1, 5, ""), 6, 6, "a1")
	}
	all := []string{
		"prompt u1", "reply a1", "prompt u2", "reply a2", "prompt u3", "reply a3",
		"prompt u4", "reply a4", "prompt u5", "reply a5", "prompt u6", "reply a6",
		"summary cb", "prompt u8", "reply a8",
	}
	tests := []struct {
		name    string
		content string
		want    []string
	}{
		{
			name:    "no logicalParentUuid",
			content: addTurns(addRecords(rewound(), compactRecords(7, "cb", "")), 8, 8, "cb-sum").String(),
			want:    all,
		},
		{
			name:    "logicalParentUuid names no record in the file",
			content: addTurns(addRecords(rewound(), compactRecords(7, "cb", "elsewhere")), 8, 8, "cb-sum").String(),
			want:    all,
		},
		{
			name:    "logicalParentUuid names a later record",
			content: addTurns(addRecords(rewound(), compactRecords(7, "cb", "u8")), 8, 8, "cb-sum").String(),
			want:    all,
		},
		{
			name: "logicalParentUuid leads back to the boundary",
			content: addTurns(addRecords(rewound().
				AddRaw(`{"type":"system","subtype":"informational","uuid":"loop","parentUuid":"cb","timestamp":"2024-01-01T10:06:30Z"}`),
				compactRecords(7, "cb", "loop")), 8, 8, "cb-sum").String(),
			want: all,
		},
		{
			name: "a second conversation start",
			content: addTurns(addRecords(rewound().
				AddClaudeUserWithUUID("2024-01-01T10:06:30Z", "start over", "u0", ""),
				compactRecords(7, "cb", "u0")), 8, 8, "cb-sum").String(),
			want: append(append(append([]string{}, all[:12]...), "start over"), all[12:]...),
		},
		{
			name: "an embedded sidechain",
			content: addTurns(addRecords(rewound().
				AddRaw(`{"type":"user","uuid":"s1","isSidechain":true,"timestamp":"2024-01-01T10:06:30Z","message":{"role":"user","content":"subagent task"}}`),
				compactRecords(7, "cb", "a6")), 8, 8, "cb-sum").String(),
			want: append(append(append([]string{}, all[:12]...), "subagent task"), all[12:]...),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			results := parseTestContent(t, "compact.jsonl", tt.content, 1)
			assert.Equal(t, tt.want, contentsOf(results[0].Messages))
			require.NotNil(t, results[0].Session.ClaudeLinearParse)
			assert.True(t, *results[0].Session.ClaudeLinearParse)
			assert.Empty(t, results[0].Session.RewoundInputs)
		})
	}
}

// A handoff copies a compacted chain from its boundary on. The boundary's
// logicalParentUuid then names a record that follows it, so the boundary
// starts the copy's chain.
func TestClaudeCompactBoundaryStartsCopiedChain(t *testing.T) {
	t.Parallel()
	content := addTurns(addTurns(addRecords(testjsonl.NewSessionBuilder(),
		compactRecords(1, "cb", "a2")), 2, 3, "cb-sum"), 4, 4, "a2").String()
	results := parseTestContent(t, "copy.jsonl", content, 1)
	assert.Equal(t, []string{
		"summary cb", "prompt u2", "reply a2", "prompt u4", "reply a4",
	}, contentsOf(results[0].Messages))
	require.Len(t, results[0].Session.RewoundInputs, 1)
	assert.Equal(t, "prompt u3", results[0].Session.RewoundInputs[0].Content)
}

// A /branch file whose first own action is /compact still reports the copied
// record its history continues.
func TestClaudeCompactFirstInBranchFileKeepsForkPoint(t *testing.T) {
	t.Parallel()
	b := testjsonl.NewSessionBuilder().
		AddRaw(claudeForkedFromLine("user", "2024-01-01T10:00:00Z", "p1", "", "parent-sess", "old q1")).
		AddRaw(claudeForkedFromLine("assistant", "2024-01-01T10:00:01Z", "p2", "p1", "parent-sess", "old a1"))
	content := addTurns(addRecords(b, compactRecords(2, "cb", "p2")), 3, 3, "cb-sum").String()
	results := parseTestContent(t, "branched.jsonl", content, 1)
	sess := results[0].Session
	assert.Equal(t, []string{"summary cb", "prompt u3", "reply a3"}, contentsOf(results[0].Messages))
	assert.Equal(t, "parent-sess", sess.ParentSessionID)
	assert.Equal(t, RelFork, sess.RelationshipType)
	require.NotNil(t, sess.ForkPointUUID)
	assert.Equal(t, "p2", *sess.ForkPointUUID)
}

// Claude Code runs tools while a response still streams, so a later chunk of
// the response can hang off the result of an earlier call while the
// conversation goes on from another result. A compacted session without a
// rewind keeps every message, in file order.
func TestClaudeCompactKeepsWholeParallelResponse(t *testing.T) {
	t.Parallel()
	call := func(second int, uuid, parent, messageID, tool string) string {
		return fmt.Sprintf(`{"type":"assistant","uuid":%q,"parentUuid":%q,"timestamp":"2024-01-01T10:00:%02dZ","message":{"id":%q,"role":"assistant","model":"claude-opus-4-1","content":[{"type":"tool_use","id":%q,"name":"Bash","input":{"command":"run %s"}}]}}`,
			uuid, parent, second, messageID, tool, tool)
	}
	result := func(second int, uuid, parent, tool string) string {
		return fmt.Sprintf(`{"type":"user","uuid":%q,"parentUuid":%q,"timestamp":"2024-01-01T10:00:%02dZ","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":%q,"content":"out %s"}]}}`,
			uuid, parent, second, tool, tool)
	}
	records := []string{
		call(1, "c1", "p", "m1", "t1"),
		call(2, "c2", "c1", "m1", "t2"),
		result(3, "r2", "c2", "t2"),
		call(4, "c3", "r2", "m1", "t3"),
		result(5, "r3", "c3", "t3"),
		result(6, "r1", "c1", "t1"),
		call(7, "c4", "r1", "m2", "t4"),
		result(8, "r4", "c4", "t4"),
	}
	content := addTurns(addRecords(addRecords(testjsonl.NewSessionBuilder().
		AddClaudeUserWithUUID("2024-01-01T10:00:00Z", "start", "p", ""),
		records), compactRecords(1, "cb", "r4")), 2, 2, "cb-sum").String()
	results := parseTestContent(t, "compact.jsonl", content, 1)
	var uuids []string
	for _, m := range results[0].Messages {
		uuids = append(uuids, m.SourceUUID)
	}
	assert.Equal(t, []string{
		"p", "c2", "r2", "c3", "r3", "r1", "c4", "r4", "cb-sum", "u2", "a2",
	}, uuids)
	assert.Empty(t, results[0].Session.RewoundInputs)
}
