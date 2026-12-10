package parser

import (
	"database/sql"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	agyForkParentID  = "a1a1a1a1-0000-4000-8000-000000000001"
	agyForkChildID   = "c2c2c2c2-0000-4000-8000-000000000002"
	agyForkOtherID   = "e3e3e3e3-0000-4000-8000-000000000003"
	agyForkBaseEpoch = 1795970000
)

// agyForkTestStep is one synthetic steps-table row, such as a user prompt
// (step type 14) or a planner response (15), whose text the heuristic decode
// recovers.
// An empty text writes an empty payload, which does not decode.
type agyForkTestStep struct {
	stepType int
	text     string
	offset   int // seconds after agyForkBaseEpoch
}

func agyForkUser(text string, offset int) agyForkTestStep {
	return agyForkTestStep{stepType: 14, text: text, offset: offset}
}

func agyForkPlanner(text string, offset int) agyForkTestStep {
	return agyForkTestStep{stepType: 15, text: text, offset: offset}
}

// agyForkParentSteps is the parent conversation: two turns, steps 0..3.
func agyForkParentSteps() []agyForkTestStep {
	return []agyForkTestStep{
		agyForkUser("parent first prompt about the build", 0),
		agyForkPlanner("parent first answer about the build", 10),
		agyForkUser("parent second prompt about the tests", 20),
		agyForkPlanner("parent second answer about the tests", 30),
	}
}

// agyForkReference encodes a CortexTrajectoryReference as the CLI writes it:
// trajectory_id, step_index, trajectory_type CASCADE, step_type
// PLANNER_RESPONSE, reference_type, and conversation_id.
func agyForkReference(conversationID string, step int, refType uint64) []byte {
	return encodePB([]pbField{
		{num: 1, wire: pbWireBytes, bytes: []byte("traj-" + conversationID[:8])},
		{num: 2, wire: pbWireVarint, varint: uint64(step)},
		{num: 3, wire: pbWireVarint, varint: 4},
		{num: 4, wire: pbWireVarint, varint: 15},
		{num: 5, wire: pbWireVarint, varint: refType},
		{num: 6, wire: pbWireBytes, bytes: []byte(conversationID)},
	})
}

// agyForkTestGeneration is one gen_metadata row covering the given steps.
type agyForkTestGeneration struct {
	input, output int
	steps         []int
}

// writeAgyForkTestDB writes a CLI conversation database with the given
// steps, parent_references rows (nil skips the table), and generations.
func writeAgyForkTestDB(
	t *testing.T, root, id string,
	steps []agyForkTestStep, refs [][]byte,
	gens []agyForkTestGeneration,
) string {
	t.Helper()
	dir := filepath.Join(root, "conversations")
	mustMkdir(t, dir)
	path := filepath.Join(dir, id+".db")
	db, err := sql.Open("sqlite3", path)
	require.NoError(t, err)
	defer db.Close()
	createAntigravityStepTables(t, db)
	mustExec(t, db, `CREATE TABLE gen_metadata (
		idx integer, data blob, size integer, PRIMARY KEY (idx))`)
	if refs != nil {
		mustExec(t, db, `CREATE TABLE parent_references (
			idx integer, data blob, PRIMARY KEY (idx))`)
		for i, ref := range refs {
			mustExec(t, db,
				`INSERT INTO parent_references (idx, data) VALUES (?, ?)`,
				i, ref)
		}
	}
	for i, step := range steps {
		var payload []byte
		if step.text != "" {
			ts := encodePB([]pbField{{
				num: 1, wire: pbWireVarint,
				varint: uint64(agyForkBaseEpoch + step.offset),
			}})
			payload = encodePB([]pbField{
				{num: 5, wire: pbWireBytes, bytes: ts},
				{num: 17, wire: pbWireBytes, bytes: []byte(step.text)},
			})
		}
		mustExec(t, db,
			`INSERT INTO steps (idx, step_type, step_payload) VALUES (?, ?, ?)`,
			i, step.stepType, payload)
	}
	for i, gen := range gens {
		data := createAntigravityMockGenMetadataForSteps(
			t, gen.input, gen.output, 0, "", agChatModelMetadataModelDisplayNameField,
			gen.steps...,
		)
		mustExec(t, db,
			`INSERT INTO gen_metadata (idx, data, size) VALUES (?, ?, ?)`,
			i, data, len(data))
	}
	return path
}

func agyForkTime(offset int) time.Time {
	return time.Unix(agyForkBaseEpoch+int64(offset), 0)
}

func agyForkSourceUUIDs(msgs []ParsedMessage) []string {
	out := make([]string, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, m.SourceUUID)
	}
	return out
}

func agyForkContents(msgs []ParsedMessage) []string {
	out := make([]string, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, m.Content)
	}
	return out
}

func TestAntigravityCLIForkLinksParentAndKeepsOnlyOwnTurns(t *testing.T) {
	root := t.TempDir()
	parentGens := []agyForkTestGeneration{
		{input: 1000, output: 100, steps: []int{1}},
		{input: 2000, output: 200, steps: []int{3}},
	}
	parentPath := writeAgyForkTestDB(t, root, agyForkParentID,
		agyForkParentSteps(), nil, parentGens)
	childSteps := append(agyForkParentSteps(),
		agyForkUser("child prompt that branches away", 100),
		agyForkPlanner("child answer on the new branch", 110),
	)
	childPath := writeAgyForkTestDB(t, root, agyForkChildID, childSteps,
		[][]byte{agyForkReference(
			agyForkParentID, 3, agTrajectoryReferenceTypeFork,
		)},
		append(parentGens, agyForkTestGeneration{
			input: 3000, output: 300, steps: []int{5},
		}),
	)

	parent, parentMsgs, _, _, err := parseAntigravityCLITestSessionWithStatus(
		t, parentPath, "", "m",
	)
	require.NoError(t, err)
	assert.Empty(t, parent.ParentSessionID)
	assert.Equal(t, RelNone, parent.RelationshipType)
	require.NotNil(t, parent.ForkPointUUID)
	assert.Empty(t, *parent.ForkPointUUID)
	assert.Equal(t, []string{
		agyForkParentID + ":0", agyForkParentID + ":1",
		agyForkParentID + ":2", agyForkParentID + ":3",
	}, agyForkSourceUUIDs(parentMsgs))

	child, childMsgs, childUsage, status, err := parseAntigravityCLITestSessionWithStatus(
		t, childPath, "", "m",
	)
	require.NoError(t, err)
	assert.False(t, status.NeedsRetry)
	assert.Equal(t, "antigravity-cli:"+agyForkParentID, child.ParentSessionID)
	assert.Equal(t, RelFork, child.RelationshipType)
	require.NotNil(t, child.ForkPointUUID)
	assert.Equal(t, agyForkParentID+":3", *child.ForkPointUUID,
		"the fork point names the parent's last copied message")
	assert.Equal(t, parentMsgs[3].SourceUUID, *child.ForkPointUUID)

	assert.Equal(t, []string{
		"child prompt that branches away", "child answer on the new branch",
	}, agyForkContents(childMsgs))
	assert.Equal(t, []string{agyForkChildID + ":4", agyForkChildID + ":5"},
		agyForkSourceUUIDs(childMsgs))
	assert.Equal(t, 2, child.MessageCount)
	assert.Equal(t, 1, child.UserMessageCount)
	assert.Equal(t, "child prompt that branches away", child.FirstMessage)
	assert.True(t, child.StartedAt.Equal(agyForkTime(100)),
		"the fork starts at its own first step, got %s", child.StartedAt)

	require.Len(t, childUsage, 1,
		"generations copied from the parent are the parent's usage")
	assert.Equal(t, 3000, childUsage[0].InputTokens)
	assert.False(t, child.GenMetadataWithoutUsage)
}

func TestAntigravityCLIForkPointSkipsUndecodableCopiedStep(t *testing.T) {
	root := t.TempDir()
	steps := agyForkParentSteps()
	// The fork's step carries no decodable content, so the last copied
	// message is the parent's second prompt.
	steps[3] = agyForkTestStep{stepType: 15}
	steps = append(steps, agyForkUser("child prompt after an empty step", 100))
	childPath := writeAgyForkTestDB(t, root, agyForkChildID, steps,
		[][]byte{agyForkReference(
			agyForkParentID, 3, agTrajectoryReferenceTypeFork,
		)}, nil)

	child, msgs, err := parseAntigravityCLITestSession(t, childPath, "", "m")
	require.NoError(t, err)
	require.NotNil(t, child.ForkPointUUID)
	assert.Equal(t, agyForkParentID+":2", *child.ForkPointUUID)
	assert.Equal(t, []string{"child prompt after an empty step"},
		agyForkContents(msgs))
}

func TestAntigravityCLIForkRewoundIntoCopyKeepsRewrittenSteps(t *testing.T) {
	root := t.TempDir()
	// Forked at step 3, then rewound to step 1: steps 2 and 3 were
	// rewritten by the fork and are its own.
	steps := []agyForkTestStep{
		agyForkUser("parent first prompt about the build", 0),
		agyForkPlanner("parent first answer about the build", 10),
		agyForkUser("rewritten prompt typed in the fork", 100),
		agyForkPlanner("rewritten answer in the fork", 110),
	}
	childPath := writeAgyForkTestDB(t, root, agyForkChildID, steps,
		[][]byte{
			agyForkReference(agyForkParentID, 3, agTrajectoryReferenceTypeFork),
			agyForkReference(agyForkChildID, 1, agTrajectoryReferenceTypeFork),
		},
		[]agyForkTestGeneration{
			{input: 1000, output: 100, steps: []int{1}},
			{input: 4000, output: 400, steps: []int{3}},
		})

	child, msgs, usage, _, err := parseAntigravityCLITestSessionWithStatus(
		t, childPath, "", "m",
	)
	require.NoError(t, err)
	assert.Equal(t, "antigravity-cli:"+agyForkParentID, child.ParentSessionID)
	assert.Equal(t, RelFork, child.RelationshipType)
	require.NotNil(t, child.ForkPointUUID)
	assert.Equal(t, agyForkParentID+":1", *child.ForkPointUUID)
	assert.Equal(t, []string{
		"rewritten prompt typed in the fork", "rewritten answer in the fork",
	}, agyForkContents(msgs))
	require.Len(t, usage, 1)
	assert.Equal(t, 4000, usage[0].InputTokens)
}

func TestAntigravityCLIForkWithoutOwnTurn(t *testing.T) {
	root := t.TempDir()
	childPath := writeAgyForkTestDB(t, root, agyForkChildID,
		agyForkParentSteps(),
		[][]byte{agyForkReference(
			agyForkParentID, 3, agTrajectoryReferenceTypeFork,
		)},
		[]agyForkTestGeneration{{input: 1000, output: 100, steps: []int{1}}})

	child, msgs, usage, status, err := parseAntigravityCLITestSessionWithStatus(
		t, childPath, "", "m",
	)
	require.NoError(t, err)
	assert.False(t, status.NeedsRetry,
		"a fork with nothing of its own decoded fine and is not retried")
	assert.Empty(t, msgs)
	assert.Empty(t, usage)
	assert.Equal(t, 0, child.UserMessageCount)
	assert.Equal(t, "antigravity-cli:"+agyForkParentID, child.ParentSessionID)
	assert.Equal(t, RelFork, child.RelationshipType)
	require.NotNil(t, child.ForkPointUUID)
	assert.Equal(t, agyForkParentID+":3", *child.ForkPointUUID)
	assert.False(t, child.GenMetadataWithoutUsage,
		"copied generations decoded, so gen_metadata is not undecodable")
}

func TestAntigravityCLIForkUsesLatestReferenceToAnotherConversation(t *testing.T) {
	root := t.TempDir()
	steps := append(agyForkParentSteps(),
		agyForkUser("child prompt after a fork of a fork", 100))
	childPath := writeAgyForkTestDB(t, root, agyForkChildID, steps,
		[][]byte{
			agyForkReference(agyForkOtherID, 1, agTrajectoryReferenceTypeFork),
			agyForkReference(agyForkParentID, 3, agTrajectoryReferenceTypeFork),
		}, nil)

	child, msgs, err := parseAntigravityCLITestSession(t, childPath, "", "m")
	require.NoError(t, err)
	assert.Equal(t, "antigravity-cli:"+agyForkParentID, child.ParentSessionID)
	require.NotNil(t, child.ForkPointUUID)
	assert.Equal(t, agyForkParentID+":3", *child.ForkPointUUID)
	assert.Equal(t, []string{"child prompt after a fork of a fork"},
		agyForkContents(msgs))
}

func TestAntigravityCLIForkIgnoresNonForkReferences(t *testing.T) {
	const (
		refTypePrune        = 1
		refTypeSubagentFork = 6
	)
	tests := []struct {
		name string
		refs [][]byte
	}{
		{name: "no parent_references table", refs: nil},
		{name: "empty table", refs: [][]byte{}},
		{
			name: "rewind inside the conversation",
			refs: [][]byte{agyForkReference(
				agyForkChildID, 1, agTrajectoryReferenceTypeFork,
			)},
		},
		{
			name: "prune reference",
			refs: [][]byte{agyForkReference(agyForkParentID, 1, refTypePrune)},
		},
		{
			name: "subagent fork reference",
			refs: [][]byte{agyForkReference(
				agyForkParentID, 1, refTypeSubagentFork,
			)},
		},
		{
			name: "conversation id that is not a uuid",
			refs: [][]byte{encodePB([]pbField{
				{num: 2, wire: pbWireVarint, varint: 1},
				{num: 5, wire: pbWireVarint, varint: agTrajectoryReferenceTypeFork},
				{num: 6, wire: pbWireBytes, bytes: []byte("../../etc/passwd")},
			})},
		},
		{
			name: "step index that is not a varint",
			refs: [][]byte{encodePB([]pbField{
				{num: 2, wire: pbWireBytes, bytes: []byte("3")},
				{num: 5, wire: pbWireVarint, varint: agTrajectoryReferenceTypeFork},
				{num: 6, wire: pbWireBytes, bytes: []byte(agyForkParentID)},
			})},
		},
		{name: "malformed blob", refs: [][]byte{{0xff, 0xff, 0xff}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			path := writeAgyForkTestDB(t, root, agyForkChildID,
				agyForkParentSteps(), tc.refs, nil)

			sess, msgs, err := parseAntigravityCLITestSession(t, path, "", "m")
			require.NoError(t, err)
			assert.Empty(t, sess.ParentSessionID)
			assert.Equal(t, RelNone, sess.RelationshipType)
			require.NotNil(t, sess.ForkPointUUID)
			assert.Empty(t, *sess.ForkPointUUID)
			assert.Len(t, msgs, 4, "nothing is treated as copied history")
		})
	}
}

func TestAntigravityCLIForkStripsCopiedSidecarSteps(t *testing.T) {
	root := t.TempDir()
	childSteps := []agyForkTestStep{
		agyForkUser("parent first prompt about the build", 0),
		agyForkPlanner("parent first answer about the build", 10),
		agyForkUser("child prompt that branches away", 100),
		agyForkPlanner("child answer on the new branch", 110),
	}
	writeAgyForkTestDB(t, root, agyForkChildID, childSteps,
		[][]byte{agyForkReference(
			agyForkParentID, 1, agTrajectoryReferenceTypeFork,
		)}, nil)
	// A covering sidecar wins transcript selection. Its reader pointer
	// names the same parent as a subagent; the conversation's own FORK
	// reference outranks it.
	sidecar := `{"trajectoryId":"traj","cascadeId":"` + agyForkChildID + `",
		"agyReader":{"parentCascadeId":"` + agyForkParentID + `"},
		"steps":[` + strings.Join([]string{
		agySidecarStep("USER_INPUT", "2026-11-29T10:00:00Z",
			`"userInput":{"userResponse":"sidecar parent prompt"}`),
		agySidecarStep("PLANNER_RESPONSE", "2026-11-29T10:00:10Z",
			`"plannerResponse":{"response":"sidecar parent answer"}`),
		agySidecarStep("USER_INPUT", "2026-11-29T10:05:00Z",
			`"userInput":{"userResponse":"sidecar child prompt"}`),
		agySidecarStep("PLANNER_RESPONSE", "2026-11-29T10:05:10Z",
			`"plannerResponse":{"response":"sidecar child answer"}`),
	}, ",") + `],
		"generatorMetadata":[
			{"stepIndices":[1],"chatModel":{"usage":{"inputTokens":"100","outputTokens":"10"}}},
			{"stepIndices":[3],"chatModel":{"usage":{"inputTokens":"300","outputTokens":"30"}}}
		]}`
	mustWrite(t,
		filepath.Join(root, "conversations", agyForkChildID+".trajectory.json"),
		[]byte(sidecar))

	child, msgs, usage, _, err := parseAntigravityCLITestSessionWithStatus(
		t, filepath.Join(root, "conversations", agyForkChildID+".db"), "", "m",
	)
	require.NoError(t, err)
	assert.Equal(t, TranscriptFidelityFull, child.TranscriptFidelity)
	assert.Equal(t, "antigravity-cli:"+agyForkParentID, child.ParentSessionID)
	assert.Equal(t, RelFork, child.RelationshipType)
	require.NotNil(t, child.ForkPointUUID)
	assert.Equal(t, agyForkParentID+":1", *child.ForkPointUUID)
	assert.Equal(t, []string{"sidecar child prompt", "sidecar child answer"},
		agyForkContents(msgs))
	assert.Equal(t, []string{agyForkChildID + ":2", agyForkChildID + ":3"},
		agyForkSourceUUIDs(msgs))
	require.Len(t, usage, 1, "the DB has no generations; sidecar usage fills "+
		"the gap without the copied generation")
	assert.Equal(t, 300, usage[0].InputTokens)
}

// writeAgyForkBrainTranscript writes the plaintext brain transcript of a
// conversation, one line per step from index from on, at the step's own
// index, with each step's text prefixed so a test can tell the brain decode
// from the SQLite one.
func writeAgyForkBrainTranscript(
	t *testing.T, root, id string, steps []agyForkTestStep, from int,
) {
	t.Helper()
	var b strings.Builder
	for i, step := range steps {
		if i < from {
			continue
		}
		source, kind := "USER_EXPLICIT", "USER_INPUT"
		if step.stepType == 15 {
			source, kind = "MODEL", "PLANNER_RESPONSE"
		}
		b.WriteString(`{"step_index":` + strconv.Itoa(i) +
			`,"source":"` + source + `","type":"` + kind +
			`","status":"DONE","created_at":"` +
			agyForkTime(step.offset).UTC().Format(time.RFC3339) +
			`","content":"brain ` + step.text + `"}` + "\n")
	}
	path := antigravityBrainTranscriptPath(root, id)
	mustMkdir(t, filepath.Dir(path))
	mustWrite(t, path, []byte(b.String()))
}

func TestAntigravityCLIForkStripsCopiedBrainTranscriptSteps(t *testing.T) {
	root := t.TempDir()
	parentGens := []agyForkTestGeneration{
		{input: 1000, output: 100, steps: []int{1}},
		{input: 2000, output: 200, steps: []int{3}},
	}
	parentPath := writeAgyForkTestDB(t, root, agyForkParentID,
		agyForkParentSteps(), nil, parentGens)
	writeAgyForkBrainTranscript(t, root, agyForkParentID, agyForkParentSteps(), 0)
	childSteps := append(agyForkParentSteps(),
		agyForkUser("child prompt that branches away", 100),
		agyForkPlanner("child answer on the new branch", 110),
	)
	childPath := writeAgyForkTestDB(t, root, agyForkChildID, childSteps,
		[][]byte{agyForkReference(
			agyForkParentID, 3, agTrajectoryReferenceTypeFork,
		)},
		append(parentGens, agyForkTestGeneration{
			input: 3000, output: 300, steps: []int{5},
		}),
	)
	// The brain transcript covers every SQLite step, so it wins transcript
	// selection; the copy is still dropped by step index.
	writeAgyForkBrainTranscript(t, root, agyForkChildID, childSteps, 0)

	parent, parentMsgs, _, _, err := parseAntigravityCLITestSessionWithStatus(
		t, parentPath, "", "m",
	)
	require.NoError(t, err)
	assert.Equal(t, TranscriptFidelityFull, parent.TranscriptFidelity)
	assert.Equal(t, []string{
		agyForkParentID + ":0", agyForkParentID + ":1",
		agyForkParentID + ":2", agyForkParentID + ":3",
	}, agyForkSourceUUIDs(parentMsgs))

	child, childMsgs, childUsage, status, err := parseAntigravityCLITestSessionWithStatus(
		t, childPath, "", "m",
	)
	require.NoError(t, err)
	assert.False(t, status.NeedsRetry)
	assert.Equal(t, TranscriptFidelityFull, child.TranscriptFidelity)
	assert.Equal(t, "antigravity-cli:"+agyForkParentID, child.ParentSessionID)
	assert.Equal(t, RelFork, child.RelationshipType)
	require.NotNil(t, child.ForkPointUUID)
	assert.Equal(t, parentMsgs[3].SourceUUID, *child.ForkPointUUID,
		"the fork point resolves in the parent's brain decode")
	assert.Equal(t, []string{
		"brain child prompt that branches away",
		"brain child answer on the new branch",
	}, agyForkContents(childMsgs))
	assert.Equal(t, []string{agyForkChildID + ":4", agyForkChildID + ":5"},
		agyForkSourceUUIDs(childMsgs))
	require.Len(t, childUsage, 1,
		"generations copied from the parent are the parent's usage")
	assert.Equal(t, 3000, childUsage[0].InputTokens)
}

// The CLI's /fork copies the parent's steps into the new database, but the
// fork's brain transcript starts at its first own step. Coverage therefore
// asks only for the steps the fork owns.
func TestAntigravityCLIForkBrainTranscriptLogsOnlyOwnSteps(t *testing.T) {
	childSteps := append(agyForkParentSteps(),
		agyForkUser("child prompt that branches away", 100),
		agyForkPlanner("child answer on the new branch", 110),
	)
	tests := []struct {
		name         string
		logged       []agyForkTestStep
		wantFidelity string
		wantContents []string
	}{
		{
			name:         "every own step logged",
			logged:       childSteps,
			wantFidelity: TranscriptFidelityFull,
			wantContents: []string{
				"brain child prompt that branches away",
				"brain child answer on the new branch",
			},
		},
		{
			name:         "an own step missing",
			logged:       childSteps[:5],
			wantFidelity: TranscriptFidelitySummary,
			wantContents: []string{
				"child prompt that branches away",
				"child answer on the new branch",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			childPath := writeAgyForkTestDB(t, root, agyForkChildID, childSteps,
				[][]byte{agyForkReference(
					agyForkParentID, 3, agTrajectoryReferenceTypeFork,
				)},
				nil,
			)
			writeAgyForkBrainTranscript(t, root, agyForkChildID, tt.logged, 4)

			child, msgs, _, status, err := parseAntigravityCLITestSessionWithStatus(
				t, childPath, "", "m",
			)
			require.NoError(t, err)
			assert.False(t, status.NeedsRetry)
			assert.Equal(t, tt.wantFidelity, child.TranscriptFidelity)
			assert.Equal(t, "antigravity-cli:"+agyForkParentID, child.ParentSessionID)
			assert.Equal(t, RelFork, child.RelationshipType)
			require.NotNil(t, child.ForkPointUUID)
			assert.Equal(t, agyForkParentID+":3", *child.ForkPointUUID)
			assert.Equal(t, tt.wantContents, agyForkContents(msgs))
			assert.Equal(t,
				[]string{agyForkChildID + ":4", agyForkChildID + ":5"},
				agyForkSourceUUIDs(msgs))
		})
	}
}

func agySidecarStep(kind, createdAt, body string) string {
	return `{"type":"CORTEX_STEP_TYPE_` + kind + `","status":"STATUS_COMPLETED",` +
		`"metadata":{"createdAt":"` + createdAt + `"},` + body + `}`
}

func TestDecodeAntigravityForkReference(t *testing.T) {
	conversation, step, ok := decodeAntigravityForkReference(
		agyForkReference(strings.ToUpper(agyForkParentID), 211,
			agTrajectoryReferenceTypeFork),
	)
	require.True(t, ok)
	assert.Equal(t, agyForkParentID, conversation,
		"the conversation id is canonicalized to lowercase")
	assert.Equal(t, 211, step)

	// proto3 omits a zero step_index, so its absence is step 0.
	conversation, step, ok = decodeAntigravityForkReference(encodePB([]pbField{
		{num: 5, wire: pbWireVarint, varint: agTrajectoryReferenceTypeFork},
		{num: 6, wire: pbWireBytes, bytes: []byte(agyForkParentID)},
	}))
	require.True(t, ok)
	assert.Equal(t, agyForkParentID, conversation)
	assert.Equal(t, 0, step)

	_, _, ok = decodeAntigravityForkReference(encodePB([]pbField{
		{num: 2, wire: pbWireVarint, varint: 1 << 40},
		{num: 5, wire: pbWireVarint, varint: agTrajectoryReferenceTypeFork},
		{num: 6, wire: pbWireBytes, bytes: []byte(agyForkParentID)},
	}))
	assert.False(t, ok, "a step index beyond int32 is rejected")
}

func TestAntigravityCLIForkRewoundToFirstStepKeepsRewrittenSteps(t *testing.T) {
	root := t.TempDir()
	// A rewind to step 0 writes its self-reference without step_index.
	rewindToStart := encodePB([]pbField{
		{num: 5, wire: pbWireVarint, varint: agTrajectoryReferenceTypeFork},
		{num: 6, wire: pbWireBytes, bytes: []byte(agyForkChildID)},
	})
	steps := []agyForkTestStep{
		agyForkUser("parent first prompt about the build", 0),
		agyForkPlanner("rewritten answer typed in the fork", 100),
		agyForkUser("rewritten prompt typed in the fork", 110),
		agyForkPlanner("second rewritten answer in the fork", 120),
	}
	childPath := writeAgyForkTestDB(t, root, agyForkChildID, steps,
		[][]byte{
			agyForkReference(agyForkParentID, 3, agTrajectoryReferenceTypeFork),
			rewindToStart,
		}, nil)

	child, msgs, err := parseAntigravityCLITestSession(t, childPath, "", "m")
	require.NoError(t, err)
	require.NotNil(t, child.ForkPointUUID)
	assert.Equal(t, agyForkParentID+":0", *child.ForkPointUUID)
	assert.Equal(t, []string{
		"rewritten answer typed in the fork",
		"rewritten prompt typed in the fork",
		"second rewritten answer in the fork",
	}, agyForkContents(msgs))
}

func TestAntigravityCLIForkKeepsOwnHistoryPromptWhenOwnStepsDoNotDecode(
	t *testing.T,
) {
	root := t.TempDir()
	// The fork's own prompt is too short for the heuristic decode, so
	// every decoded step is a copy; history still has the prompt.
	steps := append(agyForkParentSteps(), agyForkUser("yes", 100))
	childPath := writeAgyForkTestDB(t, root, agyForkChildID, steps,
		[][]byte{agyForkReference(
			agyForkParentID, 3, agTrajectoryReferenceTypeFork,
		)}, nil)
	mustWrite(t, filepath.Join(root, "history.jsonl"), []byte(
		`{"display":"parent first prompt about the build",`+
			`"timestamp":1795970000000,"workspace":"/tmp/p",`+
			`"conversationId":"`+agyForkParentID+`"}`+"\n"+
			`{"display":"yes","timestamp":1795970100000,"workspace":"/tmp/p",`+
			`"conversationId":"`+agyForkChildID+`"}`+"\n"))

	child, msgs, err := parseAntigravityCLITestSession(t, childPath, "", "m")
	require.NoError(t, err)
	assert.Equal(t, RelFork, child.RelationshipType)
	assert.Equal(t, []string{"yes"}, agyForkContents(msgs))
	assert.Equal(t, 1, child.UserMessageCount)
	assert.Equal(t, "yes", child.FirstMessage)
}

func TestAntigravityCLIForkPointSkipsCopiedToolResultCarrier(t *testing.T) {
	root := t.TempDir()
	// The copy ends at the tool step that answered the planner's call.
	// Its results travel in a carrier message the parent never stores,
	// so the fork point is the planner message.
	writeAgyForkTestDB(t, root, agyForkChildID, []agyForkTestStep{
		agyForkUser("parent prompt asking to list files", 0),
		agyForkPlanner("parent answer that lists the files", 10),
		agyForkPlanner("tool output standing in for the step", 20),
		agyForkUser("child prompt that branches away", 100),
	}, [][]byte{agyForkReference(
		agyForkParentID, 2, agTrajectoryReferenceTypeFork,
	)}, nil)
	sidecar := `{"trajectoryId":"traj","cascadeId":"` + agyForkChildID + `",
		"steps":[` + strings.Join([]string{
		agySidecarStep("USER_INPUT", "2026-11-29T10:00:00Z",
			`"userInput":{"userResponse":"sidecar parent prompt"}`),
		agySidecarStep("PLANNER_RESPONSE", "2026-11-29T10:00:10Z",
			`"plannerResponse":{"response":"listing","toolCalls":[`+
				`{"name":"run_command","argumentsJson":"{}","id":"tc-1"}]}`),
		`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"STATUS_COMPLETED",` +
			`"metadata":{"createdAt":"2026-11-29T10:00:20Z","executionId":"tc-1"},` +
			`"runCommand":{"commandLine":"ls","combinedOutput":"\"a.txt\""}}`,
		agySidecarStep("USER_INPUT", "2026-11-29T10:05:00Z",
			`"userInput":{"userResponse":"sidecar child prompt"}`),
	}, ",") + `]}`
	mustWrite(t,
		filepath.Join(root, "conversations", agyForkChildID+".trajectory.json"),
		[]byte(sidecar))

	child, msgs, err := parseAntigravityCLITestSession(t,
		filepath.Join(root, "conversations", agyForkChildID+".db"), "", "m")
	require.NoError(t, err)
	require.NotNil(t, child.ForkPointUUID)
	assert.Equal(t, agyForkParentID+":1", *child.ForkPointUUID)
	assert.Equal(t, []string{"sidecar child prompt"}, agyForkContents(msgs))
}

func TestAntigravityCLIForkUnreadableReferencesRetry(t *testing.T) {
	root := t.TempDir()
	path := writeAgyForkTestDB(t, root, agyForkChildID,
		agyForkParentSteps(), nil, nil)
	db, err := sql.Open("sqlite3", path)
	require.NoError(t, err)
	// A table without the data column cannot be read as references.
	mustExec(t, db, `CREATE TABLE parent_references (
		idx integer, payload blob, PRIMARY KEY (idx))`)
	require.NoError(t, db.Close())

	sess, msgs, _, status, err := parseAntigravityCLITestSessionWithStatus(
		t, path, "", "m",
	)
	require.NoError(t, err)
	assert.True(t, status.NeedsRetry,
		"without its lineage a fork would be stored with copied turns")
	assert.Nil(t, sess.RewoundInputs,
		"a retry leaves stored rewound inputs alone")
	assert.Empty(t, sess.ParentSessionID)
	assert.Len(t, msgs, 4)
}

func TestAntigravityCLIImplicitSourceUUIDsAreScopedToImplicitID(t *testing.T) {
	root := t.TempDir()
	mustMkdir(t, filepath.Join(root, "implicit"))
	pbPath := filepath.Join(root, "implicit", agyForkChildID+".pb")
	mustWrite(t, pbPath, []byte("pb-stub"))
	mustWrite(t,
		filepath.Join(root, "implicit", agyForkChildID+".trajectory.json"),
		[]byte(`{"trajectoryId":"traj","steps":[`+agySidecarStep(
			"USER_INPUT", "2026-11-29T10:00:00Z",
			`"userInput":{"userResponse":"implicit prompt"}`,
		)+`]}`))

	sess, msgs, err := parseAntigravityCLITestSession(t, pbPath, "", "m")
	require.NoError(t, err)
	assert.Equal(t, "antigravity-cli:implicit-"+agyForkChildID, sess.ID)
	assert.Equal(t, []string{"implicit-" + agyForkChildID + ":0"},
		agyForkSourceUUIDs(msgs),
		"the regular conversation with this UUID owns the bare identities")
}

// A fork copies its parent's error steps with the rest of the history, and
// its brain transcript logs none of them. Filling error steps from SQLite
// leaves the copy alone, so the fork point stays the last copied step.
func TestAntigravityCLIForkBrainTranscriptLeavesCopiedErrorSteps(t *testing.T) {
	root := t.TempDir()
	childSteps := []agyForkTestStep{
		agyForkUser("parent first prompt about the build", 0),
		{stepType: 17, text: "Individual quota reached.", offset: 5},
		agyForkUser("parent second prompt about the tests", 20),
		agyForkPlanner("parent second answer about the tests", 30),
		agyForkUser("child prompt that branches away", 100),
		agyForkPlanner("child answer on the new branch", 110),
	}
	childPath := writeAgyForkTestDB(t, root, agyForkChildID, childSteps,
		[][]byte{agyForkReference(
			agyForkParentID, 3, agTrajectoryReferenceTypeFork,
		)},
		nil,
	)
	writeAgyForkBrainTranscript(t, root, agyForkChildID, childSteps, 4)

	child, msgs, _, status, err := parseAntigravityCLITestSessionWithStatus(
		t, childPath, "", "m",
	)
	require.NoError(t, err)
	assert.False(t, status.NeedsRetry)
	assert.Equal(t, TranscriptFidelityFull, child.TranscriptFidelity)
	require.NotNil(t, child.ForkPointUUID)
	assert.Equal(t, agyForkParentID+":3", *child.ForkPointUUID)
	assert.Equal(t, []string{
		"brain child prompt that branches away",
		"brain child answer on the new branch",
	}, agyForkContents(msgs))
	assert.Equal(t,
		[]string{agyForkChildID + ":4", agyForkChildID + ":5"},
		agyForkSourceUUIDs(msgs))
}
