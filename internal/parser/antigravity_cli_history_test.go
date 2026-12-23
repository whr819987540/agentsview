package parser

import (
	"database/sql"
	"encoding/json/v2"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	agyHistoryConvID = "d4d4d4d4-0000-4000-8000-000000000004"
	agyHistoryEpoch  = 1796000000
)

// agyHistoryStep is one steps-table row. A user step records its prompt in
// user_input.user_response, next to a configuration string that is not part of
// the prompt. A planner step records its reply in planner_response.response.
type agyHistoryStep struct {
	user   bool
	text   string
	offset int // seconds after agyHistoryEpoch
	// undated omits the step's created_at.
	undated bool
}

func agyHistoryUser(text string, offset int) agyHistoryStep {
	return agyHistoryStep{user: true, text: text, offset: offset}
}

func agyHistoryPlanner(text string, offset int) agyHistoryStep {
	return agyHistoryStep{text: text, offset: offset}
}

// agyHistoryMetadata encodes CortexStepMetadata with created_at (field 1)
// as the CLI writes it at step field 5.
func agyHistoryMetadata(step agyHistoryStep) []pbField {
	if step.undated {
		return nil
	}
	createdAt := encodePB([]pbField{{
		num: 1, wire: pbWireVarint,
		varint: uint64(agyHistoryEpoch + step.offset),
	}})
	return []pbField{{
		num: 5, wire: pbWireBytes,
		bytes: encodePB([]pbField{{num: 1, wire: pbWireBytes, bytes: createdAt}}),
	}}
}

func agyHistoryPayload(step agyHistoryStep) []byte {
	if !step.user {
		return encodePB(append(agyHistoryMetadata(step), pbField{
			num: agCortexStepPlannerResponseField, wire: pbWireBytes,
			bytes: encodePB([]pbField{{
				num: agPlannerResponseTextField, wire: pbWireBytes, bytes: []byte(step.text),
			}}),
		}))
	}
	userConfig := encodePB([]pbField{{
		num: 1, wire: pbWireBytes,
		bytes: []byte("max_generator_invocations_check"),
	}})
	userInput := encodePB([]pbField{
		{
			num: agCortexStepUserInputUserResponseField, wire: pbWireBytes,
			bytes: []byte(step.text),
		},
		{num: 12, wire: pbWireBytes, bytes: userConfig},
	})
	return encodePB(append(agyHistoryMetadata(step), pbField{
		num: agCortexStepUserInputField, wire: pbWireBytes, bytes: userInput,
	}))
}

// writeAgyHistoryTestDB writes the conversation's database with the given
// steps and parent_references rows (nil skips the table).
func writeAgyHistoryTestDB(
	t *testing.T, root, id string, steps []agyHistoryStep, refs [][]byte,
) string {
	t.Helper()
	dir := filepath.Join(root, "conversations")
	mustMkdir(t, dir)
	path := filepath.Join(dir, id+".db")
	db, err := sql.Open("sqlite3", path)
	require.NoError(t, err)
	defer db.Close()
	createAntigravityStepTables(t, db)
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
		stepType := 15
		if step.user {
			stepType = 14
		}
		mustExec(t, db,
			`INSERT INTO steps (idx, step_type, step_payload) VALUES (?, ?, ?)`,
			i, stepType, agyHistoryPayload(step))
	}
	return path
}

// agyHistoryRowLine is one history.jsonl row. An empty conversation ID
// writes the untagged row the CLI logs for a conversation's first prompt.
type agyHistoryRowLine struct {
	conversation string
	display      string
	offset       int
	slash        bool
}

func writeAgyHistoryRows(t *testing.T, root string, rows []agyHistoryRowLine) {
	t.Helper()
	var b strings.Builder
	for _, r := range rows {
		row := map[string]any{
			"display":   r.display,
			"timestamp": int64(agyHistoryEpoch+r.offset) * 1000,
			"workspace": "/tmp/agy-history",
		}
		if r.conversation != "" {
			row["conversationId"] = r.conversation
		}
		if r.slash {
			row["type"] = "slash_command"
		}
		line, err := json.Marshal(row)
		require.NoError(t, err)
		b.Write(line)
		b.WriteByte('\n')
	}
	mustWrite(t, filepath.Join(root, "history.jsonl"), []byte(b.String()))
}

func agyHistoryRewind(step int) []byte {
	return agyForkReference(agyHistoryConvID, step, agTrajectoryReferenceTypeFork)
}

func agyHistoryUUID(step string) string {
	return agyHistoryConvID + ":" + step
}

func TestAntigravityCLIDecodesShortPromptExactly(t *testing.T) {
	root := t.TempDir()
	path := writeAgyHistoryTestDB(t, root, agyHistoryConvID, []agyHistoryStep{
		agyHistoryUser("短问题", 0),
		agyHistoryPlanner("an answer from the planner step", 10),
	}, nil)
	// The conversation's first prompt is logged before the conversation
	// has an ID.
	writeAgyHistoryRows(t, root, []agyHistoryRowLine{
		{display: "短问题", offset: 0},
	})

	sess, msgs, err := parseAntigravityCLITestSession(t, path, "", "m")
	require.NoError(t, err)
	require.Len(t, msgs, 2)
	assert.Equal(t, RoleUser, msgs[0].Role)
	assert.Equal(t, "短问题", msgs[0].Content,
		"the prompt comes from user_input, not a configuration string")
	assert.Equal(t, RoleAssistant, msgs[1].Role)
	assert.Equal(t, "短问题", sess.FirstMessage)
	assert.Equal(t, 1, sess.UserMessageCount)
}

func TestAntigravityCLIOrdersPromptsAndSlashCommandsByTime(t *testing.T) {
	root := t.TempDir()
	path := writeAgyHistoryTestDB(t, root, agyHistoryConvID, []agyHistoryStep{
		agyHistoryUser("first prompt", 0),
		agyHistoryPlanner("first answer from the planner step", 10),
		agyHistoryUser("second prompt", 60),
		agyHistoryPlanner("second answer from the planner step", 70),
	}, nil)
	writeAgyHistoryRows(t, root, []agyHistoryRowLine{
		{display: "first prompt", offset: 0},
		{conversation: agyHistoryConvID, display: "/model", offset: 30, slash: true},
		{conversation: agyHistoryConvID, display: "second prompt", offset: 60},
		{conversation: agyHistoryConvID, display: "/fork", offset: 100, slash: true},
	})

	sess, msgs, err := parseAntigravityCLITestSession(t, path, "", "m")
	require.NoError(t, err)
	assert.Equal(t, []string{
		"first prompt",
		"first answer from the planner step",
		"/model",
		"second prompt",
		"second answer from the planner step",
		"/fork",
	}, agyForkContents(msgs))
	assert.Equal(t, "first prompt", sess.FirstMessage)
	assert.Empty(t, sess.RewoundInputs)
	require.NotNil(t, sess.RewoundInputs, "a full parse reports rewound inputs")
}

func TestAntigravityCLIRewoundPromptsBecomeRewoundInputs(t *testing.T) {
	root := t.TempDir()
	path := writeAgyHistoryTestDB(t, root, agyHistoryConvID, []agyHistoryStep{
		agyHistoryUser("check the router logs", 0),
		agyHistoryPlanner("the router logs show a dropped route", 10),
		agyHistoryUser("resend this prompt", 100),
		agyHistoryPlanner("answer to the resent prompt in full", 110),
	}, [][]byte{agyHistoryRewind(1), agyHistoryRewind(3)})
	writeAgyHistoryRows(t, root, []agyHistoryRowLine{
		{display: "check the router logs", offset: 0},
		// Sent, then abandoned by the rewind to step 1 and resent.
		{conversation: agyHistoryConvID, display: "resend this prompt", offset: 50},
		{conversation: agyHistoryConvID, display: "resend this prompt", offset: 100},
		// Sent after the last step, then abandoned by the rewind to step 3.
		{conversation: agyHistoryConvID, display: "abandoned at the end", offset: 200},
	})

	sess, msgs, err := parseAntigravityCLITestSession(t, path, "", "m")
	require.NoError(t, err)
	assert.Equal(t, []string{
		"check the router logs",
		"the router logs show a dropped route",
		"resend this prompt",
		"answer to the resent prompt in full",
	}, agyForkContents(msgs), "abandoned prompts leave the transcript")
	assert.Equal(t, 2, sess.UserMessageCount)

	require.Len(t, sess.RewoundInputs, 2)
	first := sess.RewoundInputs[0]
	assert.Equal(t, "resend this prompt", first.Content)
	assert.Equal(t, agyHistoryUUID("1"), first.AfterUUID)
	assert.True(t, first.Timestamp.Equal(time.Unix(agyHistoryEpoch+50, 0)))
	last := sess.RewoundInputs[1]
	assert.Equal(t, "abandoned at the end", last.Content)
	assert.Equal(t, agyHistoryUUID("3"), last.AfterUUID)
	assert.NotEqual(t, first.SourceUUID, last.SourceUUID)
	assert.True(t, strings.HasPrefix(first.SourceUUID, agyHistoryConvID+":prompt:"))
}

func TestAntigravityCLIRewoundPromptsChainWithinOneRewind(t *testing.T) {
	steps := []agyHistoryStep{
		agyHistoryUser("start the investigation now", 0),
		agyHistoryPlanner("investigation answer from the planner", 10),
		agyHistoryUser("kept prompt after the rewind", 300),
	}
	rows := []agyHistoryRowLine{
		{display: "start the investigation now", offset: 0},
		{conversation: agyHistoryConvID, display: "abandoned one", offset: 100},
		{conversation: agyHistoryConvID, display: "abandoned two", offset: 200},
		{conversation: agyHistoryConvID, display: "kept prompt after the rewind", offset: 300},
	}
	tests := []struct {
		name        string
		rewinds     [][]byte
		secondAfter func(first ParsedRewoundInput) string
	}{
		{
			name:    "one rewind abandoned one branch",
			rewinds: [][]byte{agyHistoryRewind(1)},
			secondAfter: func(first ParsedRewoundInput) string {
				return first.SourceUUID
			},
		},
		{
			name:    "two rewinds left two siblings",
			rewinds: [][]byte{agyHistoryRewind(1), agyHistoryRewind(1)},
			secondAfter: func(ParsedRewoundInput) string {
				return agyHistoryUUID("1")
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			path := writeAgyHistoryTestDB(t, root, agyHistoryConvID, steps, tc.rewinds)
			writeAgyHistoryRows(t, root, rows)

			sess, _, err := parseAntigravityCLITestSession(t, path, "", "m")
			require.NoError(t, err)
			require.Len(t, sess.RewoundInputs, 2)
			assert.Equal(t, agyHistoryUUID("1"), sess.RewoundInputs[0].AfterUUID)
			assert.Equal(t, tc.secondAfter(sess.RewoundInputs[0]),
				sess.RewoundInputs[1].AfterUUID)
		})
	}
}

// writeAgyHistoryBrainTranscript writes the plaintext brain transcript of the
// conversation, one line per step at the step's own index, dated in whole
// seconds as the CLI logs it.
func writeAgyHistoryBrainTranscript(
	t *testing.T, root string, steps []agyHistoryStep,
) {
	t.Helper()
	var b strings.Builder
	for i, step := range steps {
		source, kind := "USER_EXPLICIT", "USER_INPUT"
		if !step.user {
			source, kind = "MODEL", "PLANNER_RESPONSE"
		}
		line, err := json.Marshal(map[string]any{
			"step_index": i,
			"source":     source,
			"type":       kind,
			"status":     "DONE",
			"created_at": time.Unix(agyHistoryEpoch+int64(step.offset), 0).
				UTC().Format(time.RFC3339),
			"content": step.text,
		})
		require.NoError(t, err)
		b.Write(line)
		b.WriteByte('\n')
	}
	path := antigravityBrainTranscriptPath(root, agyHistoryConvID)
	mustMkdir(t, filepath.Dir(path))
	mustWrite(t, path, []byte(b.String()))
}

func TestAntigravityCLIBrainTranscriptKeepsRewoundPromptsOut(t *testing.T) {
	root := t.TempDir()
	steps := []agyHistoryStep{
		agyHistoryUser("check the router logs", 0),
		agyHistoryPlanner("the router logs show a dropped route", 10),
		agyHistoryUser("resend this prompt", 100),
		agyHistoryPlanner("answer to the resent prompt in full", 110),
	}
	path := writeAgyHistoryTestDB(t, root, agyHistoryConvID, steps,
		[][]byte{agyHistoryRewind(1)})
	// The brain transcript logs every kept step, so it supplies the
	// transcript in place of the SQLite decode.
	writeAgyHistoryBrainTranscript(t, root, steps)
	writeAgyHistoryRows(t, root, []agyHistoryRowLine{
		{display: "check the router logs", offset: 0},
		// Sent, then abandoned by the rewind to step 1 and resent.
		{conversation: agyHistoryConvID, display: "resend this prompt", offset: 50},
		{conversation: agyHistoryConvID, display: "resend this prompt", offset: 100},
	})

	sess, msgs, err := parseAntigravityCLITestSession(t, path, "", "m")
	require.NoError(t, err)
	assert.Equal(t, TranscriptFidelityFull, sess.TranscriptFidelity)
	assert.Equal(t, []string{
		"check the router logs",
		"the router logs show a dropped route",
		"resend this prompt",
		"answer to the resent prompt in full",
	}, agyForkContents(msgs), "the abandoned prompt leaves the transcript")
	require.Len(t, sess.RewoundInputs, 1)
	assert.Equal(t, "resend this prompt", sess.RewoundInputs[0].Content)
	assert.Equal(t, agyHistoryUUID("1"), sess.RewoundInputs[0].AfterUUID)
	assert.True(t, sess.RewoundInputs[0].Timestamp.Equal(
		time.Unix(agyHistoryEpoch+50, 0),
	))
}

func TestAntigravityCLIUnrecordedPromptWithoutRewindStaysInline(t *testing.T) {
	root := t.TempDir()
	path := writeAgyHistoryTestDB(t, root, agyHistoryConvID, []agyHistoryStep{
		agyHistoryUser("first prompt", 0),
		agyHistoryPlanner("first answer from the planner step", 10),
	}, nil)
	writeAgyHistoryRows(t, root, []agyHistoryRowLine{
		{display: "first prompt", offset: 0},
		{conversation: agyHistoryConvID, display: "typed but never recorded", offset: 50},
	})

	sess, msgs, err := parseAntigravityCLITestSession(t, path, "", "m")
	require.NoError(t, err)
	assert.Equal(t, []string{
		"first prompt",
		"first answer from the planner step",
		"typed but never recorded",
	}, agyForkContents(msgs), "without a recorded rewind nothing is dropped")
	assert.Empty(t, sess.RewoundInputs)
}

func TestAntigravityCLIPairsRewrittenMentionByTime(t *testing.T) {
	root := t.TempDir()
	path := writeAgyHistoryTestDB(t, root, agyHistoryConvID, []agyHistoryStep{
		agyHistoryUser("first prompt", 0),
		agyHistoryPlanner("first answer from the planner step", 10),
		agyHistoryUser("@[AGENTS.md] polish this paragraph", 60),
	}, nil)
	// The CLI stores an expanded @-mention; history keeps what was typed.
	writeAgyHistoryRows(t, root, []agyHistoryRowLine{
		{display: "first prompt", offset: 0},
		{conversation: agyHistoryConvID, display: "@AGENTS.md polish this paragraph", offset: 57},
	})

	_, msgs, err := parseAntigravityCLITestSession(t, path, "", "m")
	require.NoError(t, err)
	assert.Equal(t, []string{
		"first prompt",
		"first answer from the planner step",
		"@[AGENTS.md] polish this paragraph",
	}, agyForkContents(msgs), "paired once, keeping the prompt as recorded")
}

func TestAntigravityCLIForkRewoundAtForkPointHasNoAnchor(t *testing.T) {
	root := t.TempDir()
	// Forked after step 1, then rewound to the fork point and resent.
	path := writeAgyHistoryTestDB(t, root, agyHistoryConvID, []agyHistoryStep{
		agyHistoryUser("parent prompt copied by the fork", 0),
		agyHistoryPlanner("parent answer copied by the fork", 10),
		agyHistoryUser("resent after the fork", 100),
		agyHistoryPlanner("answer in the fork after the resend", 110),
	}, [][]byte{
		agyForkReference(agyForkParentID, 1, agTrajectoryReferenceTypeFork),
		agyHistoryRewind(1),
	})
	writeAgyHistoryRows(t, root, []agyHistoryRowLine{
		{conversation: agyHistoryConvID, display: "resent after the fork", offset: 50},
		{conversation: agyHistoryConvID, display: "resent after the fork", offset: 100},
	})

	sess, msgs, err := parseAntigravityCLITestSession(t, path, "", "m")
	require.NoError(t, err)
	assert.Equal(t, RelFork, sess.RelationshipType)
	assert.Equal(t, []string{
		"resent after the fork", "answer in the fork after the resend",
	}, agyForkContents(msgs))
	require.Len(t, sess.RewoundInputs, 1)
	assert.Empty(t, sess.RewoundInputs[0].AfterUUID,
		"no own message precedes it, so it attaches at the fork's start")
}

func TestCollectAntigravityHistoryRowsReadsSlashCommands(t *testing.T) {
	root := t.TempDir()
	writeAgyHistoryRows(t, root, []agyHistoryRowLine{
		{conversation: agyHistoryConvID, display: "a prompt", offset: 0},
		{conversation: agyHistoryConvID, display: "   ", offset: 1},
		{conversation: agyHistoryConvID, display: "/exit", offset: 2, slash: true},
		{conversation: "other", display: "not this conversation", offset: 3},
		{display: "untagged first prompt", offset: 4},
	})

	rows := collectAntigravityHistoryRows(
		filepath.Join(root, "history.jsonl"), agyHistoryConvID, false,
	)
	require.Len(t, rows, 2)
	assert.Equal(t, "a prompt", rows[0].content)
	assert.False(t, rows[0].slash)
	assert.Equal(t, "/exit", rows[1].content)
	assert.True(t, rows[1].slash)

	rows = collectAntigravityHistoryRows(
		filepath.Join(root, "history.jsonl"), agyHistoryConvID, true,
	)
	require.Len(t, rows, 3)
	assert.Equal(t, "untagged first prompt", rows[2].content)
	assert.True(t, rows[2].untagged)
}

func TestAntigravityCLIFirstPromptIsNotClaimedByALaterRow(t *testing.T) {
	root := t.TempDir()
	path := writeAgyHistoryTestDB(t, root, agyHistoryConvID, []agyHistoryStep{
		agyHistoryUser("hi", 0),
		agyHistoryPlanner("hello, what should we look at today", 2),
		agyHistoryUser("explain Y", 40),
	}, [][]byte{agyHistoryRewind(1)})
	writeAgyHistoryRows(t, root, []agyHistoryRowLine{
		{display: "hi", offset: 0},
		// Sent 7 s after the first prompt, then abandoned by the rewind.
		{conversation: agyHistoryConvID, display: "explain X", offset: 7},
		{conversation: agyHistoryConvID, display: "explain Y", offset: 40},
	})

	sess, msgs, err := parseAntigravityCLITestSession(t, path, "", "m")
	require.NoError(t, err)
	assert.Equal(t, []string{
		"hi", "hello, what should we look at today", "explain Y",
	}, agyForkContents(msgs))
	assert.Equal(t, "hi", sess.FirstMessage)
	require.Len(t, sess.RewoundInputs, 1)
	assert.Equal(t, "explain X", sess.RewoundInputs[0].Content)
	assert.Equal(t, agyHistoryUUID("1"), sess.RewoundInputs[0].AfterUUID)
}

func TestAntigravityCLIResendClaimsItsStepOverAQuickAbandonedCopy(t *testing.T) {
	root := t.TempDir()
	// The abandoned copy was sent 3 s before the resend, and the resend's
	// step is dated 3 s after its row: both rows are within 6 s of it.
	path := writeAgyHistoryTestDB(t, root, agyHistoryConvID, []agyHistoryStep{
		agyHistoryUser("first prompt", 0),
		agyHistoryPlanner("first answer from the planner step", 10),
		agyHistoryUser("same words twice", 36),
	}, [][]byte{agyHistoryRewind(1)})
	writeAgyHistoryRows(t, root, []agyHistoryRowLine{
		{display: "first prompt", offset: 0},
		{conversation: agyHistoryConvID, display: "same words twice", offset: 30},
		{conversation: agyHistoryConvID, display: "same words twice", offset: 33},
	})

	sess, msgs, err := parseAntigravityCLITestSession(t, path, "", "m")
	require.NoError(t, err)
	assert.Len(t, msgs, 3, "the resend appears once")
	require.Len(t, sess.RewoundInputs, 1)
	assert.True(t, sess.RewoundInputs[0].Timestamp.Equal(
		time.Unix(agyHistoryEpoch+30, 0),
	), "the earlier copy is the abandoned one")
}

func TestAntigravityCLIQueuedPromptPairsWithItsLaterStep(t *testing.T) {
	root := t.TempDir()
	// Typed while the agent worked; the step was written 90 s later.
	path := writeAgyHistoryTestDB(t, root, agyHistoryConvID, []agyHistoryStep{
		agyHistoryUser("first prompt", 0),
		agyHistoryPlanner("first answer from the planner step", 100),
		agyHistoryUser("queued follow-up", 110),
	}, nil)
	writeAgyHistoryRows(t, root, []agyHistoryRowLine{
		{display: "first prompt", offset: 0},
		{conversation: agyHistoryConvID, display: "queued follow-up", offset: 20},
	})

	_, msgs, err := parseAntigravityCLITestSession(t, path, "", "m")
	require.NoError(t, err)
	assert.Equal(t, []string{
		"first prompt", "first answer from the planner step", "queued follow-up",
	}, agyForkContents(msgs))
}

func TestAntigravityCLIRewindGapSpansAnUndatedKeptStep(t *testing.T) {
	root := t.TempDir()
	path := writeAgyHistoryTestDB(t, root, agyHistoryConvID, []agyHistoryStep{
		agyHistoryUser("first prompt", 0),
		{text: "an answer step that carries no date", undated: true},
		agyHistoryUser("prompt after the rewind", 100),
	}, [][]byte{agyHistoryRewind(1)})
	writeAgyHistoryRows(t, root, []agyHistoryRowLine{
		{display: "first prompt", offset: 0},
		{conversation: agyHistoryConvID, display: "abandoned prompt", offset: 50},
		{conversation: agyHistoryConvID, display: "prompt after the rewind", offset: 100},
	})

	sess, _, err := parseAntigravityCLITestSession(t, path, "", "m")
	require.NoError(t, err)
	require.Len(t, sess.RewoundInputs, 1)
	assert.Equal(t, agyHistoryUUID("1"), sess.RewoundInputs[0].AfterUUID,
		"the gap is bounded by step order, not by the undated step's time")
}

func TestAntigravityCLIFirstMessageSkipsSlashCommands(t *testing.T) {
	tests := []struct {
		name             string
		steps            []agyHistoryStep
		refs             [][]byte
		history          []agyHistoryRowLine
		wantFirstMessage string
		wantContents     []string
	}{
		{
			name: "fork leading /model slash command before first prompt",
			steps: []agyHistoryStep{
				agyHistoryUser("parent prompt", 0),
				agyHistoryPlanner("parent reply from before the fork", 10),
				agyHistoryUser("why is local_steps fixed to 5?", 100),
				agyHistoryPlanner("because fixed steps bound per-round drift", 110),
			},
			refs: [][]byte{
				agyForkReference(agyForkParentID, 1, agTrajectoryReferenceTypeFork),
			},
			history: []agyHistoryRowLine{
				{conversation: agyHistoryConvID, display: "/model", offset: 80, slash: true},
				{conversation: agyHistoryConvID, display: "why is local_steps fixed to 5?", offset: 100},
			},
			wantFirstMessage: "why is local_steps fixed to 5?",
			wantContents: []string{
				"/model",
				"why is local_steps fixed to 5?",
				"because fixed steps bound per-round drift",
			},
		},
		{
			name: "multiple slash commands with arguments before first prompt",
			steps: []agyHistoryStep{
				agyHistoryUser("check the cache eviction metrics", 60),
				agyHistoryPlanner("the eviction rate stayed below 1 percent", 70),
			},
			history: []agyHistoryRowLine{
				{conversation: agyHistoryConvID, display: "/model", offset: 10, slash: true},
				{conversation: agyHistoryConvID, display: "/effort xhigh", offset: 20, slash: true},
				{conversation: agyHistoryConvID, display: "/resume 11111111-2222-3333-4444-555555555555", offset: 30, slash: true},
				{conversation: agyHistoryConvID, display: "check the cache eviction metrics", offset: 60},
			},
			wantFirstMessage: "check the cache eviction metrics",
			wantContents: []string{
				"/model",
				"/effort xhigh",
				"/resume 11111111-2222-3333-4444-555555555555",
				"check the cache eviction metrics",
				"the eviction rate stayed below 1 percent",
			},
		},
		{
			name: "untyped bare /compact command before first prompt",
			steps: []agyHistoryStep{
				agyHistoryUser("summarize open issues", 40),
				agyHistoryPlanner("three open issues remain in the queue", 50),
			},
			history: []agyHistoryRowLine{
				{conversation: agyHistoryConvID, display: "/compact", offset: 10},
				{conversation: agyHistoryConvID, display: "summarize open issues", offset: 40},
			},
			wantFirstMessage: "summarize open issues",
			wantContents: []string{
				"/compact",
				"summarize open issues",
				"three open issues remain in the queue",
			},
		},
		{
			name: "prompt-carrying slash invocation is kept",
			steps: []agyHistoryStep{
				agyHistoryUser("/boost audit the retry loop", 10),
				agyHistoryPlanner("found one unbounded retry path", 20),
			},
			history: []agyHistoryRowLine{
				{conversation: agyHistoryConvID, display: "/model", offset: 5, slash: true},
				{conversation: agyHistoryConvID, display: "/boost audit the retry loop", offset: 10},
			},
			wantFirstMessage: "/boost audit the retry loop",
			wantContents: []string{
				"/model",
				"/boost audit the retry loop",
				"found one unbounded retry path",
			},
		},
		{
			name: "file path starting with slash is kept",
			steps: []agyHistoryStep{
				agyHistoryUser("/tmp/capture.png inspect this screenshot", 10),
				agyHistoryPlanner("the sidebar row shows the wrong title", 20),
			},
			history: []agyHistoryRowLine{
				{display: "/tmp/capture.png inspect this screenshot", offset: 10},
			},
			wantFirstMessage: "/tmp/capture.png inspect this screenshot",
			wantContents: []string{
				"/tmp/capture.png inspect this screenshot",
				"the sidebar row shows the wrong title",
			},
		},
		{
			name: "slash-only session leaves FirstMessage empty",
			steps: []agyHistoryStep{
				agyHistoryUser("parent prompt", 0),
				agyHistoryPlanner("parent reply from before the fork", 10),
			},
			refs: [][]byte{
				agyForkReference(agyForkParentID, 1, agTrajectoryReferenceTypeFork),
			},
			history: []agyHistoryRowLine{
				{conversation: agyHistoryConvID, display: "/model", offset: 30, slash: true},
				{conversation: agyHistoryConvID, display: "/effort xhigh", offset: 40, slash: true},
			},
			wantFirstMessage: "",
			wantContents: []string{
				"/model",
				"/effort xhigh",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			path := writeAgyHistoryTestDB(t, root, agyHistoryConvID, tc.steps, tc.refs)
			writeAgyHistoryRows(t, root, tc.history)

			sess, msgs, err := parseAntigravityCLITestSession(t, path, "", "m")
			require.NoError(t, err)
			assert.Equal(t, tc.wantFirstMessage, sess.FirstMessage)
			assert.Equal(t, tc.wantContents, agyForkContents(msgs))
		})
	}
}
