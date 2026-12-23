// ABOUTME: Tests for DAG fork detection in Claude JSONL session files.
// ABOUTME: Validates rewind live-branch selection, abandoned-branch preservation, and backward compat.
package parser

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.kenn.io/agentsview/internal/testjsonl"
)

func parseTestContent(t *testing.T, name, content string, expectedLen int) []ParseResult {
	t.Helper()
	path := createTestFile(t, name, content)
	results, err := parseClaudeSession(path, "proj", "local")
	require.NoError(t, err, "ParseClaudeSession")
	require.Len(t, results, expectedLen)
	return results
}

func formatTime(ts time.Time) string {
	return ts.Format(time.RFC3339)
}

func TestForkDetection_RepeatedUUIDKeepsSmallGapRetry(t *testing.T) {
	t.Parallel()
	// Each c record reaches d, so b has three user turns. Repeated visits
	// to d must not inflate that count past the small-gap retry threshold.
	content := testjsonl.NewSessionBuilder().
		AddClaudeUserWithUUID("2024-01-01T10:00:00Z", "start", "r", "").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:01Z", "reply", "b", "r").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:02Z", "part one", "c", "b").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:03Z", "part two", "c", "b").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:04Z", "part three", "c", "b").
		AddClaudeUserWithUUID("2024-01-01T10:00:05Z", "follow-up", "d", "c").
		AddClaudeUserWithUUID("2024-01-01T10:01:00Z", "retry", "z", "r").
		String()

	results := parseTestContent(t, "repeated-uuid-retry.jsonl", content, 1)
	require.Len(t, results[0].Messages, 2)
	assertMessage(t, results[0].Messages[0], RoleUser, "start")
	assertMessage(t, results[0].Messages[1], RoleUser, "retry")
}

func TestForkDetection_LinearSession(t *testing.T) {
	t.Parallel()
	// Linear chain: a -> b -> c -> d, all with uuid/parentUuid.
	// Should return 1 result with 4 messages.
	content := testjsonl.NewSessionBuilder().
		AddClaudeUserWithUUID("2024-01-01T10:00:00Z", "hello", "a", "").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:01Z", "hi there", "b", "a").
		AddClaudeUserWithUUID("2024-01-01T10:00:02Z", "next question", "c", "b").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:03Z", "answer", "d", "c").
		String()

	results := parseTestContent(t, "linear.jsonl", content, 1)

	assertSessionMeta(t, &results[0].Session, "linear", "proj", AgentClaude)
	assertMessageCount(t, len(results[0].Messages), 4)
}

func TestForkDetection_SequentialForksCountOverlappingSubtrees(t *testing.T) {
	t.Parallel()
	// The fixture writes the main line first and each abandoned
	// branch after it. Upstream keeps the first child as the main
	// line; this fork follows the branch Claude Code shows, the one
	// that holds the file's latest write. That is the last branch,
	// forked at turn 15, so the main session runs u0..a15 and then
	// that branch's 4 turns, and the original tail u16..a19 becomes
	// a fork session like the two earlier branches.
	path := buildForkyClaudeFile(t, 20, 3)
	results, err := parseClaudeSession(path, "proj", "local")
	require.NoError(t, err)
	require.Len(t, results, 4)
	assert.Equal(t, 20, results[0].Session.UserMessageCount)
	main := results[0].Messages
	require.NotEmpty(t, main)
	assert.Equal(t, "fork 2 answer 3", main[len(main)-1].Content)
	assert.Equal(t, 4, results[1].Session.UserMessageCount)
	assert.Equal(t, "forky-f0u0", results[1].Session.ID)
	assert.Equal(t, "forky-f1u0", results[2].Session.ID)
	assert.Equal(t, "forky-u16", results[3].Session.ID)
	assert.Equal(t, 4, results[3].Session.UserMessageCount)
}

func TestForkDetection_ParentAfterDescendants(t *testing.T) {
	t.Parallel()
	// c is written last, after the retry z. Upstream keeps the first
	// child b as the main line and stores z as a fork. This fork
	// follows the branch holding the latest write, which is b's
	// subtree because c sits at the file's end, and a branch of at
	// most forkThreshold turns is a retry: z becomes a rewound input
	// instead of a session.
	content := testjsonl.NewSessionBuilder().
		AddClaudeUserWithUUID("2024-01-01T10:00:00Z", "start", "a", "").
		AddClaudeUserWithUUID("2024-01-01T10:00:01Z", "main1", "b", "a").
		AddClaudeUserWithUUID("2024-01-01T10:00:03Z", "main2", "d", "c").
		AddClaudeUserWithUUID("2024-01-01T10:00:04Z", "main3", "e", "d").
		AddClaudeUserWithUUID("2024-01-01T10:00:05Z", "main4", "f", "e").
		AddClaudeUserWithUUID("2024-01-01T10:00:06Z", "retry", "z", "a").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:02Z", "reply", "c", "b").
		String()

	results := parseTestContent(t, "unordered.jsonl", content, 1)
	assert.Equal(t, 5, results[0].Session.UserMessageCount)
	require.Len(t, results[0].Messages, 6)
	assert.Equal(t, "main4", results[0].Messages[5].Content)
	require.Len(t, results[0].Session.RewoundInputs, 1)
	assert.Equal(t, "z", results[0].Session.RewoundInputs[0].SourceUUID)
	assert.Equal(t, "retry", results[0].Session.RewoundInputs[0].Content)
	assert.Equal(t, "a", results[0].Session.RewoundInputs[0].AfterUUID)
}

func TestForkDetection_LargeGapForkPropagatesPRLinks(t *testing.T) {
	t.Parallel()
	// A rewind (esc+esc) past a substantial branch: the user ran
	// 4 user turns (c,e,g,k), rewound back to b, and continued
	// with i->j. The live conversation — what Claude Code itself
	// displays — is a,b,i,j; the abandoned branch c..l has 4 user
	// turns (> forkThreshold) and is preserved as a fork session.
	// A pull request link the file records belongs to every branch.
	//
	//   a(user) -> b(asst) -> c(user) -> d(asst) -> e(user) -> f(asst)
	//                         -> g(user) -> h(asst) -> k(user) -> l(asst)
	//                      -> i(user) -> j(asst)   [live branch after rewind]
	content := testjsonl.NewSessionBuilder().
		AddClaudeUserWithUUID("2024-01-01T10:00:00Z", "hello", "a", "").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:01Z", "hi", "b", "a").
		AddClaudeUserWithUUID("2024-01-01T10:00:02Z", "q1", "c", "b").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:03Z", "a1", "d", "c").
		AddClaudeUserWithUUID("2024-01-01T10:00:04Z", "q2", "e", "d").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:05Z", "a2", "f", "e").
		AddClaudeUserWithUUID("2024-01-01T10:00:06Z", "q3", "g", "f").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:07Z", "a3", "h", "g").
		AddClaudeUserWithUUID("2024-01-01T10:00:08Z", "q4", "k", "h").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:09Z", "a4", "l", "k").
		// Live branch appended after the rewind
		AddClaudeUserWithUUID("2024-01-01T10:01:00Z", "fork q1", "i", "b").
		AddClaudeAssistantWithUUID("2024-01-01T10:01:01Z", "fork a1", "j", "i").
		String()
	content = testjsonl.JoinJSONL(content,
		`{"type":"pr-link","prNumber":7,`+
			`"prUrl":"https://github.com/owner/repo/pull/7",`+
			`"prRepository":"owner/repo","timestamp":"2024-01-01T10:01:02Z"}`)

	results := parseTestContent(t, "fork.jsonl", content, 2)

	// Main session: the live branch (a,b,i,j).
	main := results[0]
	assertSessionMeta(t, &main.Session, "fork", "proj", AgentClaude)
	assertMessageCount(t, len(main.Messages), 4)
	assertMessage(t, main.Messages[2], RoleUser, "fork q1")
	assertMessage(t, main.Messages[3], RoleAssistant, "fork a1")
	assert.Empty(t, main.Session.ParentSessionID, "main ParentSessionID")

	// Fork session: the abandoned branch (c..l).
	fork := results[1]
	assert.Equal(t, "fork-c", fork.Session.ID, "fork session ID")
	assertMessageCount(t, len(fork.Messages), 8)
	assert.Equal(t, "fork", fork.Session.ParentSessionID, "fork ParentSessionID")
	assert.Equal(t, RelFork, fork.Session.RelationshipType, "fork RelationshipType")
	assert.Equal(t, "q1", fork.Session.FirstMessage, "fork FirstMessage")

	// The fork branched after b; the main session inherits nothing.
	require.NotNil(t, fork.Session.ForkPointUUID)
	assert.Equal(t, "b", *fork.Session.ForkPointUUID, "fork ForkPointUUID")
	require.NotNil(t, main.Session.ForkPointUUID)
	assert.Empty(t, *main.Session.ForkPointUUID, "main ForkPointUUID")

	for _, r := range results {
		require.Len(t, r.Session.PRLinks, 1, r.Session.ID)
		assert.Equal(t, 7, r.Session.PRLinks[0].Number, r.Session.ID)
	}
}

func TestForkDetection_SmallGapRetry(t *testing.T) {
	t.Parallel()
	// A quick rewind: the user asked c, rewound to b, and asked e
	// instead. The abandoned branch c,d has only 1 user turn
	// (<= forkThreshold), so it is dropped as retry noise and the
	// session shows just the live path: a,b,e,f.
	content := testjsonl.NewSessionBuilder().
		AddClaudeUserWithUUID("2024-01-01T10:00:00Z", "hello", "a", "").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:01Z", "hi", "b", "a").
		AddClaudeUserWithUUID("2024-01-01T10:00:02Z", "first try", "c", "b").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:03Z", "first answer", "d", "c").
		// Retry from b (later in file)
		AddClaudeUserWithUUID("2024-01-01T10:01:00Z", "retry", "e", "b").
		AddClaudeAssistantWithUUID("2024-01-01T10:01:01Z", "retry answer", "f", "e").
		String()

	results := parseTestContent(t, "retry.jsonl", content, 1)

	// Latest branch wins: a, b, e, f
	assertMessageCount(t, len(results[0].Messages), 4)
	assertMessage(t, results[0].Messages[0], RoleUser, "hello")
	assertMessage(t, results[0].Messages[1], RoleAssistant, "hi")
	assertMessage(t, results[0].Messages[2], RoleUser, "retry")
	assertMessage(t, results[0].Messages[3], RoleAssistant, "retry answer")
}

func TestForkDetection_ReminderPrefixedIDEContextDoesNotPromoteObsoleteBranch(
	t *testing.T,
) {
	const reminder = "<system-reminder>context</system-reminder>\n"
	content := testjsonl.NewSessionBuilder().
		AddClaudeUserWithUUID("2024-01-01T10:00:00Z", "start", "a", "").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:01Z", "ok", "b", "a").
		AddClaudeUserWithUUID(
			"2024-01-01T10:00:02Z",
			reminder+"<ide_opened_file>one</ide_opened_file>",
			"c", "b",
		).
		AddClaudeUserWithUUID(
			"2024-01-01T10:00:03Z",
			reminder+"<ide_selection>two</ide_selection>",
			"d", "c",
		).
		AddClaudeUserWithUUID(
			"2024-01-01T10:00:04Z",
			reminder+"<ide_opened_file>three</ide_opened_file>",
			"e", "d",
		).
		AddClaudeUserWithUUID(
			"2024-01-01T10:00:05Z",
			reminder+"<ide_selection>four</ide_selection>",
			"f", "e",
		).
		AddClaudeUserWithUUID(
			"2024-01-01T10:01:00Z", "real retry", "z", "b",
		).
		AddClaudeAssistantWithUUID(
			"2024-01-01T10:01:01Z", "retry answer", "zz", "z",
		).
		String()

	results := parseTestContent(t, "ide-context-fork.jsonl", content, 1)
	require.Len(t, results[0].Messages, 4)
	assert.Equal(t, "real retry", results[0].Messages[2].Content)
	assert.Equal(t, "retry answer", results[0].Messages[3].Content)
}

func TestForkDetection_IDEEnvelopeWithDiscardedRemainderDoesNotPromoteObsoleteBranch(
	t *testing.T,
) {
	const discardedRemainder = "<ide_opened_file>context</ide_opened_file>\n" +
		"<command-name></command-name>"
	content := testjsonl.NewSessionBuilder().
		AddClaudeUserWithUUID("2024-01-01T10:00:00Z", "start", "a", "").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:01Z", "ok", "b", "a").
		AddClaudeUserWithUUID("2024-01-01T10:00:02Z", "q1", "c", "b").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:03Z", "a1", "d", "c").
		AddClaudeUserWithUUID("2024-01-01T10:00:04Z", "q2", "e", "d").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:05Z", "a2", "f", "e").
		AddClaudeUserWithUUID("2024-01-01T10:00:06Z", "q3", "g", "f").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:07Z", "a3", "h", "g").
		AddClaudeUserWithUUID(
			"2024-01-01T10:00:08Z", discardedRemainder, "i", "h",
		).
		AddClaudeUserWithUUID(
			"2024-01-01T10:01:00Z", "real retry", "z", "b",
		).
		AddClaudeAssistantWithUUID(
			"2024-01-01T10:01:01Z", "retry answer", "zz", "z",
		).
		String()

	results := parseTestContent(t, "ide-command-fork.jsonl", content, 1)
	require.Len(t, results[0].Messages, 4)
	assert.Equal(t, "real retry", results[0].Messages[2].Content)
	assert.Equal(t, "retry answer", results[0].Messages[3].Content)
}

func TestForkDetection_NoUUIDs(t *testing.T) {
	t.Parallel()
	// Entries without uuid fields — should work as before, 1 result.
	content := testjsonl.NewSessionBuilder().
		AddClaudeUser("2024-01-01T10:00:00Z", "hello").
		AddClaudeAssistant("2024-01-01T10:00:01Z", "hi").
		AddClaudeUser("2024-01-01T10:00:02Z", "bye").
		AddClaudeAssistant("2024-01-01T10:00:03Z", "goodbye").
		String()

	results := parseTestContent(t, "nouuid.jsonl", content, 1)

	assertMessageCount(t, len(results[0].Messages), 4)
	assertMessage(t, results[0].Messages[0], RoleUser, "hello")
}

func TestForkDetection_MixedUUIDs(t *testing.T) {
	t.Parallel()
	// Some entries have uuid, some don't — fall back to linear.
	content := testjsonl.NewSessionBuilder().
		AddClaudeUser("2024-01-01T10:00:00Z", "no uuid").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:01Z", "has uuid", "x", "").
		AddClaudeUser("2024-01-01T10:00:02Z", "no uuid again").
		String()

	results := parseTestContent(t, "mixed.jsonl", content, 1)

	assertMessageCount(t, len(results[0].Messages), 3)
}

func TestForkDetection_NestedFork(t *testing.T) {
	t.Parallel()
	// Two successive rewinds. The user ran c..l (5 user turns),
	// rewound to b and ran m..v (5 user turns), then rewound again
	// to n and continued with w,x. The live conversation is
	// a,b,m,n,w,x; both abandoned branches are substantial
	// (> forkThreshold user turns) and preserved as forks.
	content := testjsonl.NewSessionBuilder().
		AddClaudeUserWithUUID("2024-01-01T10:00:00Z", "start", "a", "").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:01Z", "ok", "b", "a").
		// Main branch from b
		AddClaudeUserWithUUID("2024-01-01T10:00:02Z", "main1", "c", "b").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:03Z", "m-ok1", "d", "c").
		AddClaudeUserWithUUID("2024-01-01T10:00:04Z", "main2", "e", "d").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:05Z", "m-ok2", "f", "e").
		AddClaudeUserWithUUID("2024-01-01T10:00:06Z", "main3", "g", "f").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:07Z", "m-ok3", "h", "g").
		AddClaudeUserWithUUID("2024-01-01T10:00:08Z", "main4", "k", "h").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:09Z", "m-ok4", "l", "k").
		// Fork branch from b
		AddClaudeUserWithUUID("2024-01-01T10:01:00Z", "fork1", "m", "b").
		AddClaudeAssistantWithUUID("2024-01-01T10:01:01Z", "f-ok1", "n", "m").
		AddClaudeUserWithUUID("2024-01-01T10:01:02Z", "fork2", "o", "n").
		AddClaudeAssistantWithUUID("2024-01-01T10:01:03Z", "f-ok2", "p", "o").
		AddClaudeUserWithUUID("2024-01-01T10:01:04Z", "fork3", "q", "p").
		AddClaudeAssistantWithUUID("2024-01-01T10:01:05Z", "f-ok3", "r", "q").
		AddClaudeUserWithUUID("2024-01-01T10:01:06Z", "fork4", "s", "r").
		AddClaudeAssistantWithUUID("2024-01-01T10:01:07Z", "f-ok4", "tt", "s").
		AddClaudeUserWithUUID("2024-01-01T10:01:08Z", "fork5", "u", "tt").
		AddClaudeAssistantWithUUID("2024-01-01T10:01:09Z", "f-ok5", "v", "u").
		// Nested fork from n (within the fork branch)
		AddClaudeUserWithUUID("2024-01-01T10:02:00Z", "nested", "w", "n").
		AddClaudeAssistantWithUUID("2024-01-01T10:02:01Z", "n-ok", "x", "w").
		String()

	// Expect 3 results: the live path plus the two abandoned
	// branches, discovered in walk order along the live path.
	results := parseTestContent(t, "nested-fork.jsonl", content, 3)

	// Main: the live path a,b,m,n,w,x = 6 messages.
	main := results[0]
	assertMessageCount(t, len(main.Messages), 6)
	assertMessage(t, main.Messages[4], RoleUser, "nested")
	assertMessage(t, main.Messages[5], RoleAssistant, "n-ok")

	// First rewind's abandoned branch: c..l = 8 messages.
	fork := results[1]
	assert.Equal(t, "nested-fork-c", fork.Session.ID, "fork ID")
	assertMessageCount(t, len(fork.Messages), 8)
	assert.Equal(t, RelFork, fork.Session.RelationshipType, "fork RelationshipType")
	// Both fork points sit on the live path, so both abandoned
	// branches parent to the root session.
	assert.Equal(t, "nested-fork", fork.Session.ParentSessionID, "fork ParentSessionID")

	// Second rewind's abandoned branch: o..v = 8 messages.
	nested := results[2]
	assert.Equal(t, "nested-fork-o", nested.Session.ID, "nested ID")
	assertMessageCount(t, len(nested.Messages), 8)
	assert.Equal(t, RelFork, nested.Session.RelationshipType, "nested RelationshipType")
	assert.Equal(t, "nested-fork", nested.Session.ParentSessionID, "nested ParentSessionID")
}

func TestForkDetection_AbandonedBranchKeepsItsOwnLivePath(t *testing.T) {
	// Rewind inside a branch that is later abandoned wholesale.
	// The user ran c..h, rewound to d and continued with m..r
	// (the branch's own live tail), then rewound all the way back
	// to b and continued with y,z. The preserved fork session must
	// show the abandoned branch as it looked when it was left:
	// c,d,m..r — not the branch's own abandoned tail e..h (2 user
	// turns <= forkThreshold, dropped as noise).
	content := testjsonl.NewSessionBuilder().
		AddClaudeUserWithUUID("2024-01-01T10:00:00Z", "start", "a", "").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:01Z", "ok", "b", "a").
		AddClaudeUserWithUUID("2024-01-01T10:00:02Z", "q1", "c", "b").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:03Z", "a1", "d", "c").
		AddClaudeUserWithUUID("2024-01-01T10:00:04Z", "old1", "e", "d").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:05Z", "old-a1", "f", "e").
		AddClaudeUserWithUUID("2024-01-01T10:00:06Z", "old2", "g", "f").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:07Z", "old-a2", "h", "g").
		// First rewind: back to d, continue inside the branch.
		AddClaudeUserWithUUID("2024-01-01T10:01:00Z", "q2", "m", "d").
		AddClaudeAssistantWithUUID("2024-01-01T10:01:01Z", "a2", "n", "m").
		AddClaudeUserWithUUID("2024-01-01T10:01:02Z", "q3", "o", "n").
		AddClaudeAssistantWithUUID("2024-01-01T10:01:03Z", "a3", "p", "o").
		AddClaudeUserWithUUID("2024-01-01T10:01:04Z", "q4", "q", "p").
		AddClaudeAssistantWithUUID("2024-01-01T10:01:05Z", "a4", "r", "q").
		// Second rewind: all the way back to b.
		AddClaudeUserWithUUID("2024-01-01T10:02:00Z", "fresh", "y", "b").
		AddClaudeAssistantWithUUID("2024-01-01T10:02:01Z", "fresh-a", "z", "y").
		String()

	results := parseTestContent(t, "abandoned-live.jsonl", content, 2)

	// Main: the live path a,b,y,z.
	main := results[0]
	assertMessageCount(t, len(main.Messages), 4)
	assertMessage(t, main.Messages[2], RoleUser, "fresh")

	// The abandoned branch keeps its own live path: c,d,m..r.
	// Its internally-abandoned tail e..h is dropped.
	fork := results[1]
	assert.Equal(t, "abandoned-live-c", fork.Session.ID, "fork ID")
	assertMessageCount(t, len(fork.Messages), 8)
	assertMessage(t, fork.Messages[0], RoleUser, "q1")
	assertMessage(t, fork.Messages[2], RoleUser, "q2")
	assertMessage(t, fork.Messages[7], RoleAssistant, "a4")
	assert.Equal(t, "abandoned-live", fork.Session.ParentSessionID, "fork ParentSessionID")
}

func TestForkDetection_MultipleRoots(t *testing.T) {
	t.Parallel()
	// Two entries with empty parentUuid = two roots. When they are not
	// all prompts, as with a legacy sidechain tree embedded in the
	// file, the roots are not a rewind to the first prompt, so the
	// parser falls back to linear parsing, returning all messages.
	content := testjsonl.NewSessionBuilder().
		AddClaudeUserWithUUID("2024-01-01T10:00:00Z", "root one", "a", "").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:01Z", "reply one", "b", "a").
		AddRaw(`{"type":"user","uuid":"c","isSidechain":true,"timestamp":"2024-01-01T10:00:02Z","message":{"role":"user","content":"root two"}}`).
		AddRaw(`{"type":"assistant","uuid":"d","parentUuid":"c","isSidechain":true,"timestamp":"2024-01-01T10:00:03Z","message":{"content":[{"type":"text","text":"reply two"}]}}`).
		String()

	results := parseTestContent(t, "multi-root.jsonl", content, 1)

	// All 4 messages must be present.
	assertMessageCount(t, len(results[0].Messages), 4)
	assertMessage(t, results[0].Messages[0], RoleUser, "root one")
	assertMessage(t, results[0].Messages[1], RoleAssistant, "reply one")
	assertMessage(t, results[0].Messages[2], RoleUser, "root two")
	assertMessage(t, results[0].Messages[3], RoleAssistant, "reply two")
}

func TestForkDetection_DisconnectedParent(t *testing.T) {
	t.Parallel()
	// Entry "c" has parentUuid "nonexistent" which doesn't match
	// any entry's uuid. This means the DAG is disconnected, so
	// we should fall back to linear parsing.
	content := testjsonl.NewSessionBuilder().
		AddClaudeUserWithUUID("2024-01-01T10:00:00Z", "hello", "a", "").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:01Z", "hi", "b", "a").
		AddClaudeUserWithUUID("2024-01-01T10:00:02Z", "orphan", "c", "nonexistent").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:03Z", "orphan reply", "d", "c").
		String()

	results := parseTestContent(t, "disconnected.jsonl", content, 1)

	// All 4 messages must be present.
	assertMessageCount(t, len(results[0].Messages), 4)
	assertMessage(t, results[0].Messages[0], RoleUser, "hello")
	assertMessage(t, results[0].Messages[1], RoleAssistant, "hi")
	assertMessage(t, results[0].Messages[2], RoleUser, "orphan")
	assertMessage(t, results[0].Messages[3], RoleAssistant, "orphan reply")
}

func TestSessionBoundsIncludeNonMessageEvents(t *testing.T) {
	t.Parallel()
	// A trailing queue-operation event has a later timestamp
	// than any user/assistant message. Session endedAt should
	// still reflect that later timestamp.
	queueLine := `{"type":"queue-operation","operation":"enqueue",` +
		`"timestamp":"2024-01-01T11:00:00Z","content":"{}"}`

	content := testjsonl.NewSessionBuilder().
		AddClaudeUser("2024-01-01T10:00:00Z", "hello").
		AddClaudeAssistant("2024-01-01T10:00:01Z", "hi").
		AddRaw(queueLine).
		String()

	results := parseTestContent(t, "queue-ts.jsonl", content, 1)

	sess := results[0].Session
	assert.Equal(t, "2024-01-01T11:00:00Z", formatTime(sess.EndedAt), "EndedAt")
}

func TestSessionBoundsStartedAtFromLeadingEvent(t *testing.T) {
	t.Parallel()
	// A leading non-message event has an earlier timestamp
	// than the first user message. StartedAt should reflect it.
	earlyLine := `{"type":"queue-operation","operation":"enqueue",` +
		`"timestamp":"2024-01-01T09:00:00Z","content":"{}"}`

	content := testjsonl.NewSessionBuilder().
		AddRaw(earlyLine).
		AddClaudeUser("2024-01-01T10:00:00Z", "hello").
		AddClaudeAssistant("2024-01-01T10:00:01Z", "hi").
		String()

	results := parseTestContent(t, "early-queue.jsonl", content, 1)

	sess := results[0].Session
	assert.Equal(t, "2024-01-01T09:00:00Z", formatTime(sess.StartedAt), "StartedAt")
}

func TestForkDetection_NestedForkCountsFullSubtree(t *testing.T) {
	t.Parallel()
	// Regression test: the user-turn count must cover the entire
	// subtree of an abandoned branch, not just one child path.
	// A first-child-only traversal would see 1 user turn here
	// (c -> d -> e dead-ends) and drop the branch as retry
	// noise instead of preserving it as a fork session.
	//
	// DAG:  root(a) -> b (fork)
	//   Abandoned child: c(user) -> d(asst, fork)
	//                   d -> e(asst, dead-end)
	//                   d -> f(user) -> g(asst) -> h(user) ->
	//                        i(asst) -> j(user) -> k(asst)
	//   Live child: z(user, appended after the rewind)
	//
	// First-child-only count for c: c(user,1) -> d(asst) ->
	//   e(asst, no children) = 1 user turn <= 3 -> dropped!
	// Full-subtree count for c: c,f,h,j = 4 > 3 -> preserved.
	content := testjsonl.NewSessionBuilder().
		AddClaudeUserWithUUID("2024-01-01T10:00:00Z", "start", "a", "").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:01Z", "ok", "b", "a").
		// First child branch from b: large subtree
		AddClaudeUserWithUUID("2024-01-01T10:00:02Z", "main1", "c", "b").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:03Z", "m-ok1", "d", "c").
		// Nested fork at d: first child is a dead-end
		AddClaudeAssistantWithUUID("2024-01-01T10:00:04Z", "dead-end", "e", "d").
		// Second child of d's fork continues the real conversation
		AddClaudeUserWithUUID("2024-01-01T10:00:05Z", "main2", "f", "d").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:06Z", "m-ok2", "g", "f").
		AddClaudeUserWithUUID("2024-01-01T10:00:07Z", "main3", "h", "g").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:08Z", "m-ok3", "i", "h").
		AddClaudeUserWithUUID("2024-01-01T10:00:09Z", "main4", "j", "i").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:10Z", "m-ok4", "k", "j").
		// Second child of b's fork: trivial retry
		AddClaudeUserWithUUID("2024-01-01T10:01:00Z", "retry", "z", "b").
		String()

	// The abandoned subtree has 4 user turns (c,f,h,j) > 3, so it
	// must be preserved as a fork session. We expect 2 results:
	// the live path (a,b,z = 3 msgs) and the abandoned branch
	// (c,d,f,g,h,i,j,k = 8 msgs — its dead-end "e" is dropped).
	results := parseTestContent(t, "nested-fork-subtree.jsonl", content, 2)

	main := results[0]
	assertMessageCount(t, len(main.Messages), 3)
	assertMessage(t, main.Messages[2], RoleUser, "retry")

	fork := results[1]
	assert.Equal(t, "nested-fork-subtree-c", fork.Session.ID, "fork ID")
	assertMessageCount(t, len(fork.Messages), 8)
	assertMessage(t, fork.Messages[0], RoleUser, "main1")
	assert.Equal(t, RelFork, fork.Session.RelationshipType, "fork RelationshipType")
}

// claudeAttachmentLine builds a modern-format attachment record that
// carries uuid/parentUuid and so participates in the session DAG.
func claudeAttachmentLine(ts, uuid, parentUuid string) string {
	return `{"type":"attachment","timestamp":"` + ts +
		`","uuid":"` + uuid + `","parentUuid":"` + parentUuid +
		`","attachment":{"type":"task_reminder"}}`
}

// claudeSystemLine builds a modern-format system record that carries
// uuid/parentUuid and so participates in the session DAG.
func claudeSystemLine(ts, uuid, parentUuid string) string {
	return `{"type":"system","timestamp":"` + ts +
		`","uuid":"` + uuid + `","parentUuid":"` + parentUuid +
		`","content":"hook ran","subtype":"informational"}`
}

func TestForkDetection_RewindThroughNonMessageEntries(t *testing.T) {
	// Claude Code 2.x threads the uuid/parentUuid chain through
	// attachment and system records: assistant replies parent to
	// the last attachment, not to the user message. A rewind fork
	// must still be detected by resolving parent references
	// through those non-message records instead of falling back
	// to linear parsing (which would show both branches).
	//
	//   a(user) -> att1 -> att2 -> b(asst) -> sys1
	//     sys1 -> c(user) -> att3 -> d(asst)   [abandoned by rewind]
	//     sys1 -> e(user) -> att4 -> f(asst)   [live branch]
	content := testjsonl.NewSessionBuilder().
		AddClaudeUserWithUUID("2024-01-01T10:00:00Z", "hello", "a", "").
		AddRaw(claudeAttachmentLine("2024-01-01T10:00:01Z", "att1", "a")).
		AddRaw(claudeAttachmentLine("2024-01-01T10:00:02Z", "att2", "att1")).
		AddClaudeAssistantWithUUID("2024-01-01T10:00:03Z", "hi", "b", "att2").
		AddRaw(claudeSystemLine("2024-01-01T10:00:04Z", "sys1", "b")).
		AddClaudeUserWithUUID("2024-01-01T10:00:05Z", "first try", "c", "sys1").
		AddRaw(claudeAttachmentLine("2024-01-01T10:00:06Z", "att3", "c")).
		AddClaudeAssistantWithUUID("2024-01-01T10:00:07Z", "first answer", "d", "att3").
		// Rewind: new user input re-parents to sys1.
		AddClaudeUserWithUUID("2024-01-01T10:01:00Z", "retry", "e", "sys1").
		AddRaw(claudeAttachmentLine("2024-01-01T10:01:01Z", "att4", "e")).
		AddClaudeAssistantWithUUID("2024-01-01T10:01:02Z", "retry answer", "f", "att4").
		String()

	results := parseTestContent(t, "modern-rewind.jsonl", content, 1)

	// Only the live branch is shown: a,b,e,f. The abandoned
	// branch c,d (1 user turn) is dropped.
	assertMessageCount(t, len(results[0].Messages), 4)
	assertMessage(t, results[0].Messages[0], RoleUser, "hello")
	assertMessage(t, results[0].Messages[1], RoleAssistant, "hi")
	assertMessage(t, results[0].Messages[2], RoleUser, "retry")
	assertMessage(t, results[0].Messages[3], RoleAssistant, "retry answer")
}

func TestForkDetection_RewindWithChunkedAssistantRuns(t *testing.T) {
	// Streamed assistant responses are written as several JSONL
	// entries sharing one message.id, each parenting the previous
	// chunk. Chunk merging absorbs all but one entry, so DAG
	// resolution must follow parent references through absorbed
	// chunk uuids (and the merged entry must adopt the run's
	// incoming parent) or every chunked session degrades to
	// linear parsing and a rewind shows both branches.
	chunk := func(ts, uuid, parentUuid, mid, text string) string {
		return `{"type":"assistant","timestamp":"` + ts +
			`","uuid":"` + uuid + `","parentUuid":"` + parentUuid +
			`","message":{"id":"` + mid +
			`","content":[{"type":"text","text":"` + text + `"}]}}`
	}
	content := testjsonl.NewSessionBuilder().
		AddClaudeUserWithUUID("2024-01-01T10:00:00Z", "hello", "a", "").
		AddRaw(chunk("2024-01-01T10:00:01Z", "b1", "a", "msg_1", "part one")).
		AddRaw(chunk("2024-01-01T10:00:02Z", "b2", "b1", "msg_1", "part two")).
		AddClaudeUserWithUUID("2024-01-01T10:00:03Z", "first try", "c", "b2").
		AddRaw(chunk("2024-01-01T10:00:04Z", "d1", "c", "msg_2", "old one")).
		AddRaw(chunk("2024-01-01T10:00:05Z", "d2", "d1", "msg_2", "old two")).
		// Rewind: new user input re-parents to the middle of the
		// first assistant run (an absorbed chunk uuid).
		AddClaudeUserWithUUID("2024-01-01T10:01:00Z", "retry", "e", "b1").
		AddRaw(chunk("2024-01-01T10:01:01Z", "f1", "e", "msg_3", "new answer")).
		String()

	results := parseTestContent(t, "chunked-rewind.jsonl", content, 1)

	// Live branch only: a, merged(b1,b2), e, f1. The abandoned
	// branch c,d (1 user turn) is dropped.
	msgs := results[0].Messages
	assertMessageCount(t, len(msgs), 4)
	assertMessage(t, msgs[0], RoleUser, "hello")
	assertMessage(t, msgs[1], RoleAssistant, "part one")
	assertMessage(t, msgs[1], RoleAssistant, "part two")
	assertMessage(t, msgs[2], RoleUser, "retry")
	assertMessage(t, msgs[3], RoleAssistant, "new answer")
}

// claudeToolResultUserLine builds a user record whose content is a
// single tool_result block — the carrier shape Claude Code writes
// for tool outputs. type=user on disk, but not a conversation turn.
func claudeToolResultUserLine(ts, uuid, parentUuid, toolUseID string) string {
	return `{"type":"user","timestamp":"` + ts +
		`","uuid":"` + uuid + `","parentUuid":"` + parentUuid +
		`","message":{"content":[{"type":"tool_result","tool_use_id":"` +
		toolUseID + `","content":"ok"}]}}`
}

func TestForkDetection_ToolResultsDoNotInflateAbandonedBranch(t *testing.T) {
	// A typo-fix rewind over a tool-heavy turn (regression for a
	// real session): the abandoned branch has just 2 real user
	// prompts plus an interrupt notice, but 4 additional type=user
	// records (tool_result carriers). Raw user-entry counting saw
	// 7 > forkThreshold and preserved the branch as a fork
	// session; real-turn counting must drop it as retry noise.
	toolUse := func(ts, uuid, parentUuid, id string) string {
		return `{"type":"assistant","timestamp":"` + ts +
			`","uuid":"` + uuid + `","parentUuid":"` + parentUuid +
			`","message":{"content":[{"type":"tool_use","id":"` + id +
			`","name":"WebSearch","input":{}}]}}`
	}
	content := testjsonl.NewSessionBuilder().
		AddClaudeUserWithUUID("2024-01-01T10:00:00Z", "hello", "a", "").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:01Z", "hi", "b", "a").
		// Abandoned branch: typo'd prompt with tool activity.
		AddClaudeUserWithUUID("2024-01-01T10:00:02Z", "tell me about the situwation", "c", "b").
		AddRaw(toolUse("2024-01-01T10:00:03Z", "d", "c", "tu1")).
		AddRaw(claudeToolResultUserLine("2024-01-01T10:00:04Z", "e", "d", "tu1")).
		AddRaw(toolUse("2024-01-01T10:00:05Z", "f", "e", "tu2")).
		AddRaw(claudeToolResultUserLine("2024-01-01T10:00:06Z", "g", "f", "tu2")).
		AddClaudeUserWithUUID("2024-01-01T10:00:07Z", "[Request interrupted by user for tool use]", "h", "g").
		AddClaudeUserWithUUID("2024-01-01T10:00:08Z", "the situation", "i", "h").
		AddRaw(toolUse("2024-01-01T10:00:09Z", "j", "i", "tu3")).
		AddRaw(claudeToolResultUserLine("2024-01-01T10:00:10Z", "k", "j", "tu3")).
		AddRaw(toolUse("2024-01-01T10:00:11Z", "l", "k", "tu4")).
		AddRaw(claudeToolResultUserLine("2024-01-01T10:00:12Z", "m", "l", "tu4")).
		// Rewind: corrected prompt re-parents to b.
		AddClaudeUserWithUUID("2024-01-01T10:01:00Z", "tell me about the situation", "y", "b").
		AddClaudeAssistantWithUUID("2024-01-01T10:01:01Z", "sure", "z", "y").
		String()

	results := parseTestContent(t, "toolresult-rewind.jsonl", content, 1)

	// Only the live branch remains: a,b,y,z.
	msgs := results[0].Messages
	assertMessageCount(t, len(msgs), 4)
	assertMessage(t, msgs[2], RoleUser, "tell me about the situation")
	assertMessage(t, msgs[3], RoleAssistant, "sure")
}

// claudeToolUseChunkLine builds one tool call of a streamed response:
// Claude Code writes each tool_use block of a response as its own assistant
// record, all sharing the response's message.id.
func claudeToolUseChunkLine(ts, uuid, parentUuid, messageID, toolUseID string) string {
	return `{"type":"assistant","timestamp":"` + ts +
		`","uuid":"` + uuid + `","parentUuid":"` + parentUuid +
		`","message":{"id":"` + messageID +
		`","content":[{"type":"tool_use","id":"` + toolUseID +
		`","name":"Bash","input":{}}]}}`
}

func TestForkDetection_ParallelToolResultsStayOnLivePath(t *testing.T) {
	// Each tool result of a parallel call parents to its own tool_use
	// record, so after the response's records merge, every result hangs
	// off the merged response. Results land in completion order and only
	// the last one written leads on; the others are leaves, not branches
	// a rewind abandoned. A second response interleaves its calls and
	// results, so its records stay unmerged.
	content := testjsonl.NewSessionBuilder().
		AddClaudeUserWithUUID("2024-01-01T10:00:00Z", "check the build", "a", "").
		AddRaw(claudeToolUseChunkLine("2024-01-01T10:00:01Z", "b1", "a", "msg_tools", "tu1")).
		AddRaw(claudeToolUseChunkLine("2024-01-01T10:00:02Z", "b2", "b1", "msg_tools", "tu2")).
		AddRaw(claudeToolUseChunkLine("2024-01-01T10:00:03Z", "b3", "b2", "msg_tools", "tu3")).
		AddRaw(claudeToolResultUserLine("2024-01-01T10:00:04Z", "r2", "b2", "tu2")).
		AddRaw(claudeToolResultUserLine("2024-01-01T10:00:05Z", "r1", "b1", "tu1")).
		AddRaw(claudeToolResultUserLine("2024-01-01T10:00:06Z", "r3", "b3", "tu3")).
		AddRaw(claudeToolUseChunkLine("2024-01-01T10:00:07Z", "c1", "r3", "msg_more", "tu4")).
		AddRaw(claudeToolResultUserLine("2024-01-01T10:00:08Z", "r4", "c1", "tu4")).
		AddRaw(claudeToolUseChunkLine("2024-01-01T10:00:09Z", "c2", "c1", "msg_more", "tu5")).
		AddRaw(claudeToolResultUserLine("2024-01-01T10:00:10Z", "r5", "c2", "tu5")).
		AddClaudeAssistantWithUUID("2024-01-01T10:00:11Z", "all checks passed", "d", "r5").
		String()

	results := parseTestContent(t, "parallel-tools.jsonl", content, 1)

	var resultIDs []string
	for _, m := range results[0].Messages {
		for _, r := range m.ToolResults {
			resultIDs = append(resultIDs, r.ToolUseID)
		}
	}
	assert.ElementsMatch(t, []string{"tu1", "tu2", "tu3", "tu4", "tu5"}, resultIDs)
	require.NotNil(t, results[0].Session.ClaudeLinearParse)
	assert.False(t, *results[0].Session.ClaudeLinearParse, "DAG parse")
	last := results[0].Messages[len(results[0].Messages)-1]
	assertMessage(t, last, RoleAssistant, "all checks passed")
	assert.Equal(t, 1, results[0].Session.UserMessageCount)
}

// claudeForkedFromLine builds a replayed record as written by
// Claude Code's /branch command: a copy of a parent-session entry
// stamped with forkedFrom.
func claudeForkedFromLine(
	entryType, ts, uuid, parentUuid, parentSID, text string,
) string {
	return `{"type":"` + entryType + `","timestamp":"` + ts +
		`","uuid":"` + uuid + `","parentUuid":"` + parentUuid +
		`","sessionId":"branched","forkedFrom":{"sessionId":"` + parentSID +
		`","messageUuid":"` + uuid +
		`"},"message":{"content":[{"type":"text","text":"` + text + `"}]}}`
}

func TestForkDetection_BranchedSessionLinksToParent(t *testing.T) {
	// A /branch session file: the parent's history is replayed at
	// the top with forkedFrom stamps, then the genuine conversation
	// follows (including a small in-file rewind whose parent chain
	// crosses replayed uuids). The replayed prefix belongs to the
	// parent session and must not be stored again; the session must
	// link to its parent as a fork so the session tree shows the
	// branch.
	branchCmd := `{"type":"system","timestamp":"2024-01-01T11:00:00Z",` +
		`"uuid":"bcmd","parentUuid":"p4",` +
		`"content":"<command-name>/branch</command-name>"}`
	content := testjsonl.NewSessionBuilder().
		AddRaw(claudeForkedFromLine("user", "2024-01-01T10:00:00Z", "p1", "", "parent-sess", "old q1")).
		AddRaw(claudeForkedFromLine("assistant", "2024-01-01T10:00:01Z", "p2", "p1", "parent-sess", "old a1")).
		AddRaw(claudeForkedFromLine("user", "2024-01-01T10:00:02Z", "p3", "p2", "parent-sess", "old q2")).
		AddRaw(claudeForkedFromLine("assistant", "2024-01-01T10:00:03Z", "p4", "p3", "parent-sess", "old a2")).
		AddRaw(branchCmd).
		AddClaudeUserWithUUID("2024-01-01T11:00:01Z", "branch q1", "g1", "bcmd").
		AddClaudeAssistantWithUUID("2024-01-01T11:00:02Z", "branch a1", "g2", "g1").
		// Small rewind inside the branched session.
		AddClaudeUserWithUUID("2024-01-01T11:01:00Z", "branch q1 fixed", "g3", "bcmd").
		AddClaudeAssistantWithUUID("2024-01-01T11:01:01Z", "branch a1 fixed", "g4", "g3").
		String()

	results := parseTestContent(t, "branched.jsonl", content, 1)

	sess := results[0].Session
	assert.Equal(t, "parent-sess", sess.ParentSessionID, "ParentSessionID")
	assert.Equal(t, RelFork, sess.RelationshipType, "RelationshipType")
	assert.Equal(t, "branch q1 fixed", sess.FirstMessage, "FirstMessage")
	// The genuine region hangs off the last replayed entry, through the
	// /branch command record.
	require.NotNil(t, sess.ForkPointUUID)
	assert.Equal(t, "p4", *sess.ForkPointUUID, "ForkPointUUID")
	// Bounds come from the genuine region, not replayed timestamps.
	assert.Equal(t, "2024-01-01T11:00:00Z", formatTime(sess.StartedAt), "StartedAt")

	// Only the genuine live branch is stored: the replayed prefix
	// is the parent's content and the rewound first attempt is
	// retry noise.
	msgs := results[0].Messages
	assertMessageCount(t, len(msgs), 2)
	assertMessage(t, msgs[0], RoleUser, "branch q1 fixed")
	assertMessage(t, msgs[1], RoleAssistant, "branch a1 fixed")
}

func TestSessionBoundsDAGMainWidenedNotFork(t *testing.T) {
	t.Parallel()
	// DAG session with a trailing queue-operation after all
	// messages. Main session's EndedAt should be widened;
	// fork session should use only its own message bounds.
	queueLine := `{"type":"queue-operation","operation":"enqueue",` +
		`"timestamp":"2024-01-01T12:00:00Z","content":"{}"}`

	// Abandoned branch from b: c..l (5 user turns, preserved).
	// Live branch after the rewind: i->j.
	content := testjsonl.NewSessionBuilder().
		AddClaudeUserWithUUID("2024-01-01T10:00:00Z", "hello", "a", "").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:01Z", "hi", "b", "a").
		AddClaudeUserWithUUID("2024-01-01T10:00:02Z", "q1", "c", "b").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:03Z", "a1", "d", "c").
		AddClaudeUserWithUUID("2024-01-01T10:00:04Z", "q2", "e", "d").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:05Z", "a2", "f", "e").
		AddClaudeUserWithUUID("2024-01-01T10:00:06Z", "q3", "g", "f").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:07Z", "a3", "h", "g").
		AddClaudeUserWithUUID("2024-01-01T10:00:08Z", "q4", "k", "h").
		AddClaudeAssistantWithUUID("2024-01-01T10:00:09Z", "a4", "l", "k").
		// Fork from b
		AddClaudeUserWithUUID("2024-01-01T10:01:00Z", "fork", "i", "b").
		AddClaudeAssistantWithUUID("2024-01-01T10:01:01Z", "fork-a", "j", "i").
		AddRaw(queueLine).
		String()

	results := parseTestContent(t, "dag-queue.jsonl", content, 2)

	// Main session (live branch a,b,i,j) EndedAt should be widened
	// to the queue timestamp.
	assert.Equal(t, "2024-01-01T12:00:00Z", formatTime(results[0].Session.EndedAt), "main EndedAt")

	// Fork session (abandoned branch c..l) EndedAt should NOT be
	// widened.
	assert.Equal(t, "2024-01-01T10:00:09Z", formatTime(results[1].Session.EndedAt), "fork EndedAt")
}

func TestHasDAGForkFollowsAbsorbedChunks(t *testing.T) {
	// A response split across syncs is re-read from its first chunk. The
	// merged run takes that chunk's parent (u1), and the stored tail (a1)
	// is one of the chunks it absorbed into a2.
	merged := dagEntry{uuid: "a2", parentUuid: "u1"}
	alias := map[string]string{"a1": "a2"}
	tests := []struct {
		name    string
		entries []dagEntry
		last    string
		alias   map[string]string
		want    bool
	}{
		{
			name:    "run absorbing the stored tail continues the chain",
			entries: []dagEntry{merged, {uuid: "r1", parentUuid: "a2"}},
			last:    "a1",
			alias:   alias,
			want:    false,
		},
		{
			name:    "same run without the alias is a fork",
			entries: []dagEntry{merged},
			last:    "a1",
			want:    true,
		},
		{
			name:    "entry branching off an earlier uuid is still a fork",
			entries: []dagEntry{merged, {uuid: "r1", parentUuid: "u1"}},
			last:    "a1",
			alias:   alias,
			want:    true,
		},
		{
			name:    "alias of another chunk does not excuse a stored-tail break",
			entries: []dagEntry{{uuid: "b2", parentUuid: "x"}},
			last:    "a1",
			alias:   map[string]string{"b1": "b2"},
			want:    true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, hasDAGFork(tt.entries, tt.last, tt.alias))
		})
	}
}
