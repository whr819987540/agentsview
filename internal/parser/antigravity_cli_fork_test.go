package parser

import (
	"database/sql"
	"path/filepath"
	"slices"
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
// (step type 14), a planner response (15), or an error message (17).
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
			created := uint64(agyForkBaseEpoch + step.offset)
			switch step.stepType {
			case 14:
				payload = agTestUserStep(created, step.text)
			case 17:
				payload = agTestErrorStep(created, step.text)
			default:
				payload = agTestPlannerStep(created, step.text, "")
			}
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
			wantFidelity: TranscriptFidelityFull,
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
	// The fork's own prompt step has no readable payload, so every decoded
	// step is a copy; history still has the prompt.
	steps := append(agyForkParentSteps(), agyForkUser("", 100))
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

func agyStepMetadataPB(offset int, source uint64, execID string, tc *pbChatToolCall) []byte {
	fields := []pbField{
		{
			num: 1, wire: pbWireBytes,
			bytes: encodePB([]pbField{
				{num: 1, wire: pbWireVarint, varint: uint64(agyForkBaseEpoch + offset)},
			}),
		},
	}
	if source != 0 {
		fields = append(fields, pbField{num: 3, wire: pbWireVarint, varint: source})
	}
	if tc != nil {
		fields = append(fields, pbField{
			num: 4, wire: pbWireBytes,
			bytes: agyChatToolCallPB(*tc),
		})
	}
	if execID != "" {
		fields = append(fields, pbField{num: 12, wire: pbWireBytes, bytes: []byte(execID)})
	}
	return encodePB(fields)
}

type pbChatToolCall struct {
	id   string
	name string
	args string
}

func agyChatToolCallPB(tc pbChatToolCall) []byte {
	var fields []pbField
	if tc.id != "" {
		fields = append(fields, pbField{num: 1, wire: pbWireBytes, bytes: []byte(tc.id)})
	}
	if tc.name != "" {
		fields = append(fields, pbField{num: 2, wire: pbWireBytes, bytes: []byte(tc.name)})
	}
	if tc.args != "" {
		fields = append(fields, pbField{num: 3, wire: pbWireBytes, bytes: []byte(tc.args)})
	}
	return encodePB(fields)
}

func agyCustomExtensionsMisalignmentPB() []byte {
	return encodePB([]pbField{{
		num: 113, wire: pbWireBytes,
		bytes: encodePB([]pbField{{
			num: 1, wire: pbWireBytes,
			bytes: encodePB([]pbField{{
				num: 1, wire: pbWireBytes,
				bytes: encodePB([]pbField{
					{num: 1, wire: pbWireBytes, bytes: []byte("agent_misalignment_response_generation")},
					{num: 2, wire: pbWireBytes, bytes: []byte("agent_misalignment_response")},
				}),
			}}),
		}}),
	}})
}

type rawSQLiteStepRow struct {
	idx      int
	stepType int
	status   int
	payload  []byte
}

func writeRawAntigravitySQLiteStepsDB(
	t *testing.T, root, id string,
	rows []rawSQLiteStepRow, refs [][]byte,
) string {
	t.Helper()
	dir := filepath.Join(root, "conversations")
	mustMkdir(t, dir)
	path := filepath.Join(dir, id+".db")
	db, err := sql.Open("sqlite3", path)
	require.NoError(t, err)
	defer db.Close()
	mustExec(t, db, `CREATE TABLE steps (
		idx INTEGER PRIMARY KEY,
		step_type INTEGER NOT NULL DEFAULT 0,
		status INTEGER NOT NULL DEFAULT 0,
		step_payload BLOB
	)`)
	if refs != nil {
		mustExec(t, db, `CREATE TABLE parent_references (
			idx INTEGER PRIMARY KEY, data BLOB
		)`)
		for i, ref := range refs {
			mustExec(t, db,
				`INSERT INTO parent_references (idx, data) VALUES (?, ?)`,
				i, ref)
		}
	}
	for _, row := range rows {
		mustExec(t, db,
			`INSERT INTO steps (idx, step_type, status, step_payload) VALUES (?, ?, ?, ?)`,
			row.idx, row.stepType, row.status, row.payload)
	}
	return path
}

func TestAntigravityCLISideQuestionStructuredDBDecode(t *testing.T) {
	root := t.TempDir()
	const boundaryGuidance = "Above is the conversation history from the parent conversation; what follows is a side question (/btw) branched from that conversation."
	const readArgs = `{"EndLine":20,"Path":"/workspace/alpha/config.env","StartLine":1}`
	const editArgs = `{"Path":"/workspace/alpha/missing.txt","Replacement":"b","Target":"a"}`
	const readOutput = "Showing lines 1-2 of 2\n1: MODE=auto\n2: PORT=8080"

	rows := []rawSQLiteStepRow{
		{
			idx: 0, stepType: 14, status: 3,
			payload: encodePB([]pbField{
				{num: 1, wire: pbWireVarint, varint: 14},
				{num: 4, wire: pbWireVarint, varint: 3},
				{num: 5, wire: pbWireBytes, bytes: agyStepMetadataPB(0, 4, "exec-parent", nil)},
				{num: 19, wire: pbWireBytes, bytes: encodePB([]pbField{
					{num: 2, wire: pbWireBytes, bytes: []byte("parent prompt")},
				})},
			}),
		},
		{
			idx: 1, stepType: 15, status: 3,
			payload: encodePB([]pbField{
				{num: 1, wire: pbWireVarint, varint: 15},
				{num: 4, wire: pbWireVarint, varint: 3},
				{num: 5, wire: pbWireBytes, bytes: agyStepMetadataPB(5, 2, "exec-parent", nil)},
				{num: 20, wire: pbWireBytes, bytes: encodePB([]pbField{
					{num: 1, wire: pbWireBytes, bytes: []byte("parent reply")},
				})},
			}),
		},
		{
			// Step 2: /btw side_question_boundary SYSTEM_MESSAGE.
			idx: 2, stepType: 101, status: 3,
			payload: encodePB([]pbField{
				{num: 1, wire: pbWireVarint, varint: 101},
				{num: 4, wire: pbWireVarint, varint: 3},
				{num: 5, wire: pbWireBytes, bytes: agyStepMetadataPB(10, 5, "", nil)},
				{num: 114, wire: pbWireBytes, bytes: encodePB([]pbField{
					{num: 1, wire: pbWireBytes, bytes: []byte(boundaryGuidance)},
					{num: 2, wire: pbWireBytes, bytes: encodePB([]pbField{
						{num: 1, wire: pbWireVarint, varint: 1},
					})},
					{num: 3, wire: pbWireBytes, bytes: []byte("side_question_boundary")},
				})},
			}),
		},
		{
			// Step 3: user's /btw question.
			idx: 3, stepType: 14, status: 3,
			payload: encodePB([]pbField{
				{num: 1, wire: pbWireVarint, varint: 14},
				{num: 4, wire: pbWireVarint, varint: 3},
				{num: 5, wire: pbWireBytes, bytes: agyStepMetadataPB(11, 4, "exec-btw", nil)},
				{num: 19, wire: pbWireBytes, bytes: encodePB([]pbField{
					{num: 2, wire: pbWireBytes, bytes: []byte("what changed in config.env?")},
				})},
			}),
		},
		{
			// Step 4: PLANNER_RESPONSE with custom_extensions, thinking, and two tool calls.
			idx: 4, stepType: 15, status: 3,
			payload: encodePB([]pbField{
				{num: 1, wire: pbWireVarint, varint: 15},
				{num: 4, wire: pbWireVarint, varint: 3},
				{num: 5, wire: pbWireBytes, bytes: agyStepMetadataPB(12, 2, "exec-btw", nil)},
				{num: 20, wire: pbWireBytes, bytes: encodePB([]pbField{
					{num: 3, wire: pbWireBytes, bytes: []byte("Inspecting config.env and checking missing.txt.")},
					{num: 7, wire: pbWireBytes, bytes: agyChatToolCallPB(pbChatToolCall{
						id: "call_read_1", name: "read_file", args: readArgs,
					})},
					{num: 7, wire: pbWireBytes, bytes: agyChatToolCallPB(pbChatToolCall{
						id: "call_edit_2", name: "edit_file", args: editArgs,
					})},
				})},
				{num: 158, wire: pbWireBytes, bytes: agyCustomExtensionsMisalignmentPB()},
			}),
		},
		{
			// Step 5: GENERIC tool output for call_read_1 (with google.protobuf.Any type URL).
			idx: 5, stepType: 132, status: 3,
			payload: encodePB([]pbField{
				{num: 1, wire: pbWireVarint, varint: 132},
				{num: 4, wire: pbWireVarint, varint: 3},
				{num: 5, wire: pbWireBytes, bytes: agyStepMetadataPB(13, 2, "exec-btw", &pbChatToolCall{
					id: "call_read_1", name: "read_file", args: readArgs,
				})},
				{num: 140, wire: pbWireBytes, bytes: encodePB([]pbField{
					{num: 1, wire: pbWireBytes, bytes: encodePB([]pbField{
						{num: 1, wire: pbWireBytes, bytes: []byte("Path")},
						{num: 2, wire: pbWireBytes, bytes: []byte(`"/workspace/alpha/config.env"`)},
					})},
					{num: 2, wire: pbWireBytes, bytes: encodePB([]pbField{
						{num: 1, wire: pbWireBytes, bytes: []byte(readOutput)},
						{num: 6, wire: pbWireBytes, bytes: encodePB([]pbField{
							{num: 1, wire: pbWireBytes, bytes: []byte("type.googleapis.com/exa.cortex.core.tools.ReadFile")},
							{num: 2, wire: pbWireBytes, bytes: []byte("/workspace/alpha/config.env")},
						})},
					})},
				})},
			}),
		},
		{
			// Step 6: GENERIC errored tool step (status=7) carrying error text in Step.error (field 31).
			idx: 6, stepType: 132, status: 7,
			payload: encodePB([]pbField{
				{num: 1, wire: pbWireVarint, varint: 132},
				{num: 4, wire: pbWireVarint, varint: 7},
				{num: 5, wire: pbWireBytes, bytes: agyStepMetadataPB(14, 2, "exec-btw", &pbChatToolCall{
					id: "call_edit_2", name: "edit_file", args: editArgs,
				})},
				{num: 31, wire: pbWireBytes, bytes: encodePB([]pbField{
					{num: 2, wire: pbWireBytes, bytes: []byte("file does not exist")},
				})},
				{num: 140, wire: pbWireBytes, bytes: encodePB([]pbField{
					{num: 2, wire: pbWireBytes, bytes: encodePB(nil)},
				})},
			}),
		},
		{
			// Step 7: Final PLANNER_RESPONSE with both thinking and prose answer.
			idx: 7, stepType: 15, status: 3,
			payload: encodePB([]pbField{
				{num: 1, wire: pbWireVarint, varint: 15},
				{num: 4, wire: pbWireVarint, varint: 3},
				{num: 5, wire: pbWireBytes, bytes: agyStepMetadataPB(15, 2, "exec-btw", nil)},
				{num: 20, wire: pbWireBytes, bytes: encodePB([]pbField{
					{num: 1, wire: pbWireBytes, bytes: []byte("`MODE=auto` and `PORT=8080` are set.")},
					{num: 3, wire: pbWireBytes, bytes: []byte("Summarizing the config differences concisely.")},
				})},
				{num: 158, wire: pbWireBytes, bytes: agyCustomExtensionsMisalignmentPB()},
			}),
		},
	}

	childPath := writeRawAntigravitySQLiteStepsDB(t, root, agyForkChildID, rows, [][]byte{
		agyForkReference(agyForkParentID, 1, agTrajectoryReferenceTypeFork),
	})

	sess, msgs, _, status, err := parseAntigravityCLITestSessionWithStatus(
		t, childPath, "", "m",
	)
	require.NoError(t, err)
	assert.False(t, status.NeedsRetry)
	assert.Equal(t, TranscriptFidelityFull, sess.TranscriptFidelity)
	assert.Equal(t, 1, sess.UserMessageCount)
	assert.Equal(t, "what changed in config.env?", sess.FirstMessage)
	require.NotNil(t, sess.ForkPointUUID)
	assert.Equal(t, agyForkParentID+":1", *sess.ForkPointUUID)

	// Steps 2..7 produce: system boundary, user prompt, planner tool call, two synthetic tool-result carriers, final planner answer.
	require.Len(t, msgs, 6)

	assert.Equal(t, RoleSystem, msgs[0].Role)
	assert.True(t, msgs[0].IsSystem)
	assert.Equal(t, boundaryGuidance, msgs[0].Content)
	assert.NotContains(t, msgs[0].Content, "side_question_boundary")

	assert.Equal(t, RoleUser, msgs[1].Role)
	assert.False(t, msgs[1].IsSystem)
	assert.Equal(t, "what changed in config.env?", msgs[1].Content)

	assert.Equal(t, RoleAssistant, msgs[2].Role)
	assert.Equal(t, "[Read: config.env]\n[Edit: missing.txt]", msgs[2].Content)
	assert.True(t, msgs[2].HasThinking)
	assert.Equal(t, "Inspecting config.env and checking missing.txt.", msgs[2].ThinkingText)
	assert.NotContains(t, msgs[2].Content, "agent_misalignment")
	assert.NotContains(t, msgs[2].Content, readArgs)
	require.Len(t, msgs[2].ToolCalls, 2)
	assert.Equal(t, "call_read_1", msgs[2].ToolCalls[0].ToolUseID)
	assert.Equal(t, "read_file", msgs[2].ToolCalls[0].ToolName)
	assert.Equal(t, readArgs, msgs[2].ToolCalls[0].InputJSON)
	assert.Equal(t, "call_edit_2", msgs[2].ToolCalls[1].ToolUseID)
	assert.Equal(t, "edit_file", msgs[2].ToolCalls[1].ToolName)
	assert.Equal(t, editArgs, msgs[2].ToolCalls[1].InputJSON)

	assert.True(t, isAntigravityToolResultCarrier(msgs[3]))
	require.Len(t, msgs[3].ToolResults, 1)
	assert.Equal(t, "call_read_1", msgs[3].ToolResults[0].ToolUseID)
	assert.Empty(t, msgs[3].ToolResults[0].Status)
	assert.Equal(t, readOutput, msgs[3].ToolResults[0].DecodedContent())

	assert.True(t, isAntigravityToolResultCarrier(msgs[4]))
	require.Len(t, msgs[4].ToolResults, 1)
	assert.Equal(t, "call_edit_2", msgs[4].ToolResults[0].ToolUseID)
	assert.Equal(t, "errored", msgs[4].ToolResults[0].Status)
	assert.Equal(t, "file does not exist", msgs[4].ToolResults[0].DecodedContent())

	assert.Equal(t, RoleAssistant, msgs[5].Role)
	assert.Equal(t, "`MODE=auto` and `PORT=8080` are set.", msgs[5].Content)
	assert.True(t, msgs[5].HasThinking)
	assert.Equal(t, "Summarizing the config differences concisely.", msgs[5].ThinkingText)
	assert.NotContains(t, msgs[5].Content, "Summarizing the config differences")
	assert.NotContains(t, msgs[5].Content, "agent_misalignment")
}

func TestAntigravityCLISideQuestionBrainTranscriptSkipsBoundaryStep(t *testing.T) {
	root := t.TempDir()
	rows := []rawSQLiteStepRow{
		{
			idx: 0, stepType: 14, status: 3,
			payload: encodePB([]pbField{
				{num: 1, wire: pbWireVarint, varint: 14},
				{num: 4, wire: pbWireVarint, varint: 3},
				{num: 5, wire: pbWireBytes, bytes: agyStepMetadataPB(0, 4, "exec-p", nil)},
				{num: 19, wire: pbWireBytes, bytes: encodePB([]pbField{
					{num: 2, wire: pbWireBytes, bytes: []byte("parent prompt")},
				})},
			}),
		},
		{
			idx: 1, stepType: 15, status: 3,
			payload: encodePB([]pbField{
				{num: 1, wire: pbWireVarint, varint: 15},
				{num: 4, wire: pbWireVarint, varint: 3},
				{num: 5, wire: pbWireBytes, bytes: agyStepMetadataPB(5, 2, "exec-p", nil)},
				{num: 20, wire: pbWireBytes, bytes: encodePB([]pbField{
					{num: 1, wire: pbWireBytes, bytes: []byte("parent reply")},
				})},
			}),
		},
		{
			idx: 2, stepType: 101, status: 3,
			payload: encodePB([]pbField{
				{num: 1, wire: pbWireVarint, varint: 101},
				{num: 4, wire: pbWireVarint, varint: 3},
				{num: 5, wire: pbWireBytes, bytes: agyStepMetadataPB(10, 5, "", nil)},
				{num: 114, wire: pbWireBytes, bytes: encodePB([]pbField{
					{num: 1, wire: pbWireBytes, bytes: []byte("side question system prompt")},
					{num: 3, wire: pbWireBytes, bytes: []byte("side_question_boundary")},
				})},
			}),
		},
		{
			idx: 3, stepType: 14, status: 3,
			payload: encodePB([]pbField{
				{num: 1, wire: pbWireVarint, varint: 14},
				{num: 4, wire: pbWireVarint, varint: 3},
				{num: 5, wire: pbWireBytes, bytes: agyStepMetadataPB(11, 4, "exec-c", nil)},
				{num: 19, wire: pbWireBytes, bytes: encodePB([]pbField{
					{num: 2, wire: pbWireBytes, bytes: []byte("side question")},
				})},
			}),
		},
		{
			idx: 4, stepType: 15, status: 3,
			payload: encodePB([]pbField{
				{num: 1, wire: pbWireVarint, varint: 15},
				{num: 4, wire: pbWireVarint, varint: 3},
				{num: 5, wire: pbWireBytes, bytes: agyStepMetadataPB(12, 2, "exec-c", nil)},
				{num: 20, wire: pbWireBytes, bytes: encodePB([]pbField{
					{num: 1, wire: pbWireBytes, bytes: []byte("sqlite answer")},
				})},
			}),
		},
	}
	childPath := writeRawAntigravitySQLiteStepsDB(t, root, agyForkChildID, rows, [][]byte{
		agyForkReference(agyForkParentID, 1, agTrajectoryReferenceTypeFork),
	})
	brainLines := strings.Join([]string{
		`{"step_index":3,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-10T10:00:11Z","content":"side question"}`,
		`{"step_index":4,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-10T10:00:12Z","content":"brain answer"}`,
	}, "\n") + "\n"
	logsDir := filepath.Join(root, "brain", agyForkChildID, ".system_generated", "logs")
	mustMkdir(t, logsDir)
	mustWrite(t, filepath.Join(logsDir, "transcript_full.jsonl"), []byte(brainLines))

	sess, msgs, _, status, err := parseAntigravityCLITestSessionWithStatus(
		t, childPath, "", "m",
	)
	require.NoError(t, err)
	assert.False(t, status.NeedsRetry)
	assert.Equal(t, TranscriptFidelityFull, sess.TranscriptFidelity)
	require.Len(t, msgs, 2)
	assert.Equal(t, "brain answer", msgs[1].Content)
}

func TestAntigravityStructuredTypedStepsDecode(t *testing.T) {
	root := t.TempDir()
	rows := []rawSQLiteStepRow{
		{
			idx: 0, stepType: 14, status: 3,
			payload: encodePB([]pbField{
				{num: 1, wire: pbWireVarint, varint: 14},
				{num: 4, wire: pbWireVarint, varint: 3},
				{num: 5, wire: pbWireBytes, bytes: agyStepMetadataPB(0, 4, "exec-1", nil)},
				{num: 19, wire: pbWireBytes, bytes: encodePB([]pbField{
					{num: 2, wire: pbWireBytes, bytes: []byte("check files and run tests")},
				})},
			}),
		},
		{
			idx: 1, stepType: 15, status: 3,
			payload: encodePB([]pbField{
				{num: 1, wire: pbWireVarint, varint: 15},
				{num: 4, wire: pbWireVarint, varint: 3},
				{num: 5, wire: pbWireBytes, bytes: agyStepMetadataPB(1, 2, "exec-1", nil)},
				{num: 20, wire: pbWireBytes, bytes: encodePB([]pbField{
					{num: 7, wire: pbWireBytes, bytes: agyChatToolCallPB(pbChatToolCall{
						id: "call_view", name: "view_file", args: `{"AbsolutePathURI":"file:///workspace/app.go"}`,
					})},
					{num: 7, wire: pbWireBytes, bytes: agyChatToolCallPB(pbChatToolCall{
						id: "call_cmd", name: "run_command", args: `{"CommandLine":"go test ./..."}`,
					})},
				})},
			}),
		},
		{
			// Typed VIEW_FILE step (step_type=8, field 14).
			idx: 2, stepType: 8, status: 3,
			payload: encodePB([]pbField{
				{num: 1, wire: pbWireVarint, varint: 8},
				{num: 4, wire: pbWireVarint, varint: 3},
				{num: 5, wire: pbWireBytes, bytes: agyStepMetadataPB(2, 2, "exec-1", &pbChatToolCall{
					id: "call_view", name: "view_file",
				})},
				{num: 14, wire: pbWireBytes, bytes: encodePB([]pbField{
					{num: 1, wire: pbWireBytes, bytes: []byte("file:///workspace/app.go")},
					{num: 4, wire: pbWireBytes, bytes: []byte("package main\n")},
				})},
			}),
		},
		{
			// Typed RUN_COMMAND step (step_type=21, field 28).
			idx: 3, stepType: 21, status: 3,
			payload: encodePB([]pbField{
				{num: 1, wire: pbWireVarint, varint: 21},
				{num: 4, wire: pbWireVarint, varint: 3},
				{num: 5, wire: pbWireBytes, bytes: agyStepMetadataPB(3, 2, "exec-1", &pbChatToolCall{
					id: "call_cmd", name: "run_command",
				})},
				{num: 28, wire: pbWireBytes, bytes: encodePB([]pbField{
					{num: 23, wire: pbWireBytes, bytes: []byte("go test ./...")},
					{num: 4, wire: pbWireBytes, bytes: []byte("ok  \tworkspace/app\t0.1s\n")},
				})},
			}),
		},
		{
			// CHECKPOINT step (step_type=23, field 30) with internal background_tasks blob (field 26).
			idx: 4, stepType: 23, status: 3,
			payload: encodePB([]pbField{
				{num: 1, wire: pbWireVarint, varint: 23},
				{num: 4, wire: pbWireVarint, varint: 3},
				{num: 5, wire: pbWireBytes, bytes: agyStepMetadataPB(4, 5, "exec-1", nil)},
				{num: 30, wire: pbWireBytes, bytes: encodePB([]pbField{
					{num: 5, wire: pbWireBytes, bytes: []byte("Summary of completed work.")},
					{num: 19, wire: pbWireBytes, bytes: []byte("check files and run tests")},
					{num: 26, wire: pbWireBytes, bytes: encodePB([]pbField{
						{num: 1, wire: pbWireBytes, bytes: []byte("background_tasks_internal_section_that_must_not_leak")},
					})},
				})},
			}),
		},
		{
			// EPHEMERAL_MESSAGE step (step_type=90, field 103).
			idx: 5, stepType: 90, status: 3,
			payload: encodePB([]pbField{
				{num: 1, wire: pbWireVarint, varint: 90},
				{num: 4, wire: pbWireVarint, varint: 3},
				{num: 5, wire: pbWireBytes, bytes: agyStepMetadataPB(5, 5, "exec-1", nil)},
				{num: 103, wire: pbWireBytes, bytes: encodePB([]pbField{
					{num: 1, wire: pbWireBytes, bytes: []byte("Reminder: run lint before committing.")},
					{num: 3, wire: pbWireBytes, bytes: []byte("triggered_heuristic_internal_name")},
				})},
			}),
		},
		{
			// Standalone ERROR_MESSAGE step (step_type=17, field 24) with HTTP trace in field 3.
			idx: 6, stepType: 17, status: 3,
			payload: encodePB([]pbField{
				{num: 1, wire: pbWireVarint, varint: 17},
				{num: 4, wire: pbWireVarint, varint: 3},
				{num: 5, wire: pbWireBytes, bytes: agyStepMetadataPB(6, 5, "exec-1", nil)},
				{num: 24, wire: pbWireBytes, bytes: encodePB([]pbField{
					{num: 3, wire: pbWireBytes, bytes: encodePB([]pbField{
						{num: 1, wire: pbWireBytes, bytes: []byte("Individual quota reached.")},
						{num: 2, wire: pbWireBytes, bytes: []byte("RESOURCE_EXHAUSTED (code 429)")},
						{num: 3, wire: pbWireBytes, bytes: []byte("HTTP 429 Too Many Requests\nHeaders: internal-trace")},
						{num: 9, wire: pbWireBytes, bytes: []byte("RESOURCE_EXHAUSTED (code 429)")},
					})},
				})},
			}),
		},
	}

	dbPath := writeRawAntigravitySQLiteStepsDB(t, root, agyForkParentID, rows, nil)
	sess, msgs, _, status, err := parseAntigravityCLITestSessionWithStatus(
		t, dbPath, "", "m",
	)
	require.NoError(t, err)
	assert.False(t, status.NeedsRetry)
	assert.Equal(t, TranscriptFidelityFull, sess.TranscriptFidelity)
	require.Len(t, msgs, 7)

	assert.True(t, isAntigravityToolResultCarrier(msgs[2]))
	require.Len(t, msgs[2].ToolResults, 1)
	assert.Equal(t, "call_view", msgs[2].ToolResults[0].ToolUseID)
	assert.Equal(t, "package main\n", msgs[2].ToolResults[0].DecodedContent())

	assert.True(t, isAntigravityToolResultCarrier(msgs[3]))
	require.Len(t, msgs[3].ToolResults, 1)
	assert.Equal(t, "call_cmd", msgs[3].ToolResults[0].ToolUseID)
	assert.Equal(t, "ok  \tworkspace/app\t0.1s\n", msgs[3].ToolResults[0].DecodedContent())

	assert.Equal(t, RoleSystem, msgs[4].Role)
	assert.True(t, msgs[4].IsSystem)
	assert.Contains(t, msgs[4].Content, "[Checkpoint]")
	assert.Contains(t, msgs[4].Content, "Summary of completed work.")
	assert.NotContains(t, msgs[4].Content, "background_tasks_internal_section")

	assert.Equal(t, RoleSystem, msgs[5].Role)
	assert.True(t, msgs[5].IsSystem)
	assert.Equal(t, "Reminder: run lint before committing.", msgs[5].Content)
	assert.NotContains(t, msgs[5].Content, "triggered_heuristic_internal_name")

	assert.Equal(t, RoleSystem, msgs[6].Role)
	assert.True(t, msgs[6].IsSystem)
	assert.Equal(t, "Individual quota reached.\n\nRESOURCE_EXHAUSTED (code 429)", msgs[6].Content)
	assert.NotContains(t, msgs[6].Content, "Headers: internal-trace")
}

// agyToolStepRow builds one structured steps row that answers tool call tc.
// errText, when set, is recorded as the step's user-facing error.
func agyToolStepRow(
	idx, stepType int, tc pbChatToolCall, typedField int, typed []pbField, errText string,
) rawSQLiteStepRow {
	status := 3
	if errText != "" {
		status = 7
	}
	fields := []pbField{
		{num: 1, wire: pbWireVarint, varint: uint64(stepType)},
		{num: 4, wire: pbWireVarint, varint: uint64(status)},
		{num: 5, wire: pbWireBytes, bytes: agyStepMetadataPB(idx, 2, "exec-1", &tc)},
		{num: typedField, wire: pbWireBytes, bytes: encodePB(typed)},
	}
	if errText != "" {
		fields = append(fields, pbField{num: 31, wire: pbWireBytes, bytes: encodePB([]pbField{
			{num: 1, wire: pbWireBytes, bytes: []byte(errText)},
		})})
	}
	return rawSQLiteStepRow{idx: idx, stepType: stepType, status: status, payload: encodePB(fields)}
}

// agyToolFidelityRows is one conversation whose planner step writes a JSON
// file, lists two directories, and greps twice. The first listing and the
// first grep fail.
func agyToolFidelityRows() []rawSQLiteStepRow {
	calls := []pbChatToolCall{
		{id: "call_write", name: "write_file", args: `{"Path":"/w/package.json","Content":"{\n  \"name\": \"x\"\n}\n","Tag":"123"}`},
		{id: "call_ls_missing", name: "list_dir", args: `{"DirectoryPath":"/missing"}`},
		{id: "call_ls", name: "list_dir", args: `{"DirectoryPath":"/w"}`},
		{id: "call_grep_bad", name: "grep_search", args: `{"Query":"[","SearchPath":"/w"}`},
		{id: "call_grep", name: "grep_search", args: `{"Query":"name","SearchPath":"/w"}`},
	}
	planner := make([]pbField, 0, len(calls))
	for _, tc := range calls {
		planner = append(planner, pbField{num: 7, wire: pbWireBytes, bytes: agyChatToolCallPB(tc)})
	}
	text := func(num int, value string) pbField {
		return pbField{num: num, wire: pbWireBytes, bytes: []byte(value)}
	}
	return []rawSQLiteStepRow{
		{idx: 0, stepType: 14, status: 3, payload: encodePB([]pbField{
			{num: 1, wire: pbWireVarint, varint: 14},
			{num: 4, wire: pbWireVarint, varint: 3},
			{num: 5, wire: pbWireBytes, bytes: agyStepMetadataPB(0, 4, "exec-1", nil)},
			{num: 19, wire: pbWireBytes, bytes: encodePB([]pbField{text(2, "write the package file and look around")})},
		})},
		{idx: 1, stepType: 15, status: 3, payload: encodePB([]pbField{
			{num: 1, wire: pbWireVarint, varint: 15},
			{num: 4, wire: pbWireVarint, varint: 3},
			{num: 5, wire: pbWireBytes, bytes: agyStepMetadataPB(1, 2, "exec-1", nil)},
			{num: 20, wire: pbWireBytes, bytes: encodePB(planner)},
		})},
		agyToolStepRow(2, 9, calls[1], 15, []pbField{text(1, "file:///missing")}, "directory /missing does not exist"),
		agyToolStepRow(3, 9, calls[2], 15, []pbField{text(1, "file:///w")}, ""),
		agyToolStepRow(4, 7, calls[3], 13, []pbField{text(1, "["), text(11, "file:///w")}, "regex parse error: unclosed character class"),
		agyToolStepRow(5, 7, calls[4], 13, []pbField{text(1, "name"), text(3, "package.json:2: \"name\": \"x\""), text(11, "file:///w")}, ""),
	}
}

func TestAntigravityCLIStructuredToolCallsKeepArgsAndErrors(t *testing.T) {
	path := writeRawAntigravitySQLiteStepsDB(
		t, t.TempDir(), agyForkParentID, agyToolFidelityRows(), nil)
	_, msgs, _, _, err := parseAntigravityCLITestSessionWithStatus(t, path, "", "m")
	require.NoError(t, err)
	require.Len(t, msgs, 6)

	require.Len(t, msgs[1].ToolCalls, 5)
	assert.JSONEq(t,
		`{"Path":"/w/package.json","Content":"{\n  \"name\": \"x\"\n}\n","Tag":"123"}`,
		msgs[1].ToolCalls[0].InputJSON)

	results := map[string]string{}
	for _, msg := range msgs[2:] {
		require.Len(t, msg.ToolResults, 1)
		results[msg.ToolResults[0].ToolUseID] = msg.ToolResults[0].DecodedContent()
	}
	assert.Equal(t, map[string]string{
		"call_ls_missing": "directory /missing does not exist",
		"call_ls":         "List directory: file:///w",
		"call_grep_bad":   "regex parse error: unclosed character class",
		"call_grep":       `package.json:2: "name": "x"`,
	}, results)
}

func TestAntigravityCLIForkInheritsParentWorkspace(t *testing.T) {
	root := t.TempDir()
	workspace := filepath.Join(t.TempDir(), "alpha-repo")
	mustMkdir(t, workspace)

	parentSteps := agyForkParentSteps()
	_ = writeAgyForkTestDB(t, root, agyForkParentID, parentSteps, nil, nil)

	// Child is forked from parent; grandchild (/btw) is forked from child.
	childSteps := append(agyForkParentSteps(),
		agyForkUser("child turn", 40),
		agyForkPlanner("child reply", 50),
	)
	childPath := writeAgyForkTestDB(t, root, agyForkChildID, childSteps, [][]byte{
		agyForkReference(agyForkParentID, 3, agTrajectoryReferenceTypeFork),
	}, nil)
	grandchildSteps := slices.Concat(childSteps, []agyForkTestStep{
		agyForkUser("side question turn", 60),
		agyForkPlanner("side question reply", 70),
	})
	grandchildPath := writeAgyForkTestDB(t, root, agyForkOtherID, grandchildSteps, [][]byte{
		agyForkReference(agyForkChildID, 5, agTrajectoryReferenceTypeFork),
	}, nil)

	// Only the root parent has a workspace recorded in history.jsonl (plus a /btw slash command on parent).
	history := strings.Join([]string{
		`{"display":"parent first prompt about the build","timestamp":1795970000000,"workspace":"` + workspace + `","conversationId":"` + agyForkParentID + `"}`,
		`{"display":"/btw side question turn","timestamp":1795970059000,"workspace":"` + workspace + `","conversationId":"` + agyForkChildID + `","type":"slash_command"}`,
	}, "\n") + "\n"
	mustWrite(t, filepath.Join(root, "history.jsonl"), []byte(history))

	// Note: child has a /btw slash_command row in history.jsonl, and even if child had NO row at all,
	// grandchild must resolve workspace across parent_references. Remove child from history to test 2-hop inheritance.
	mustWrite(t, filepath.Join(root, "history.jsonl"),
		[]byte(`{"display":"parent first prompt about the build","timestamp":1795970000000,"workspace":"`+workspace+`","conversationId":"`+agyForkParentID+`"}`+"\n"))

	for _, tc := range []struct {
		name string
		id   string
		path string
	}{
		{name: "direct fork child", id: agyForkChildID, path: childPath},
		{name: "two-hop /btw grandchild", id: agyForkOtherID, path: grandchildPath},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sess, _, _, _, err := parseAntigravityCLITestSessionWithStatus(
				t, tc.path, "", "m",
			)
			require.NoError(t, err)
			assert.Equal(t, workspace, sess.Cwd)
			assert.Equal(t, "alpha_repo", sess.Project)
		})
	}

	factory, ok := ProviderFactoryByType(AgentAntigravityCLI)
	require.True(t, ok)
	provider := factory.NewProvider(ProviderConfig{
		Roots:   []string{root},
		Machine: "m",
	})

	discovered, err := provider.Discover(t.Context())
	require.NoError(t, err)
	require.Len(t, discovered, 3)
	for _, src := range discovered {
		assert.Equal(t, workspace, src.ProjectHint, "source %s", src.Key)
		assert.Equal(t, SourceCwdResolution{
			State: SourceCwdResolved,
			Path:  workspace,
		}, src.CwdResolution, "source %s", src.Key)
	}

	var streamed []SourceRef
	require.NoError(t, provider.(*antigravityCLIProvider).DiscoverEach(t.Context(), func(src SourceRef) error {
		streamed = append(streamed, src)
		return nil
	}))
	require.Len(t, streamed, 3)
	for _, src := range streamed {
		assert.Equal(t, workspace, src.ProjectHint, "streamed %s", src.Key)
		assert.Equal(t, SourceCwdResolution{
			State: SourceCwdResolved,
			Path:  workspace,
		}, src.CwdResolution, "streamed %s", src.Key)
	}

	writeSourceFile(t, grandchildPath+"-wal", walWithFramesFixture)
	changed, err := provider.SourcesForChangedPath(t.Context(), ChangedPathRequest{
		Path: grandchildPath + "-wal",
	})
	require.NoError(t, err)
	require.Len(t, changed, 1)
	assert.Equal(t, workspace, changed[0].ProjectHint)
	assert.Equal(t, SourceCwdResolved, changed[0].CwdResolution.State)
	assert.Equal(t, workspace, changed[0].CwdResolution.Path)

	found, ok, err := provider.FindSource(t.Context(), FindSourceRequest{
		FullSessionID: "antigravity-cli:" + agyForkOtherID,
	})
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, workspace, found.ProjectHint)
	assert.Equal(t, workspace, found.CwdResolution.Path)
}
