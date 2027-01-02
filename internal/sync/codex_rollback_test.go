package sync_test

import (
	"database/sql"
	"fmt"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.kenn.io/agentsview/internal/db"
	"go.kenn.io/agentsview/internal/money"
	"go.kenn.io/agentsview/internal/testjsonl"
)

const (
	rollbackThread = "019f329b-a65a-7a61-ae6d-9eea81fc4e18"
	rollbackParent = "019f328a-9b2b-7592-bba5-49045a177ca9"
	rollbackFile   = "rollout-2026-07-05T14-08-11-" + rollbackThread + ".jsonl"
	rollbackTime   = "2026-07-05T14:09:00Z"
)

func rollbackAppend(t *testing.T, path string, lines ...string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	_, err = f.WriteString(testjsonl.JoinJSONL(lines...))
	require.NoError(t, err)
	require.NoError(t, f.Close())
}

func rollbackCall(id string) string {
	return testjsonl.CodexFunctionCallWithCallIDJSON("exec_command", id, map[string]any{"cmd": "ls"}, rollbackTime)
}

func rollbackOutput(id, text string) string {
	return testjsonl.CodexFunctionCallOutputJSON(id, text, rollbackTime)
}

// rollbackResults maps each stored call to its result.
func rollbackResults(t *testing.T, database *db.DB) map[string]string {
	t.Helper()
	results := make(map[string]string)
	for _, m := range fetchMessages(t, database, "codex:"+rollbackThread) {
		for _, call := range m.ToolCalls {
			result := call.ResultContent
			if result == "" && len(call.ResultEvents) == 1 {
				result = call.ResultEvents[0].Content
			}
			results[call.ToolUseID] = result
		}
	}
	return results
}

// A command that is still running when the file is first read gets its output
// later. The records a rollback removed hold no stored message, so they must
// not shift where that output goes.
func TestCodexOutputAfterRollbackReachesItsCall(t *testing.T) {
	t.Parallel()
	env := setupTestEnv(t)
	path := env.writeCodexSession(t, "2026/07/05", rollbackFile, testjsonl.JoinJSONL(
		testjsonl.CodexSessionMetaJSON(rollbackThread, "/tmp", "user", rollbackTime),
		testjsonl.CodexMsgJSON("user", "keep question", rollbackTime),
		testjsonl.CodexMsgJSON("assistant", "keep answer", rollbackTime),
		testjsonl.CodexMsgJSON("user", "wrong question", rollbackTime),
		testjsonl.CodexMsgJSON("assistant", "wrong answer", rollbackTime),
		testjsonl.CodexThreadRolledBackJSON(rollbackTime, 1),
		testjsonl.CodexMsgJSON("user", "right question", rollbackTime),
		rollbackCall("c1"), rollbackCall("c2"), rollbackCall("c3"),
	))
	env.engine.SyncAll(t.Context(), nil)

	rollbackAppend(t, path, rollbackOutput("c1", "first output"), rollbackOutput("c2", "second output"))
	env.engine.SyncPaths([]string{path})
	assert.Equal(t, map[string]string{
		"c1": "first output", "c2": "second output", "c3": "",
	}, rollbackResults(t, env.db))

	rollbackAppend(t, path, rollbackOutput("c3", "third output"))
	env.engine.SyncPaths([]string{path})
	assert.Equal(t, map[string]string{
		"c1": "first output", "c2": "second output", "c3": "third output",
	}, rollbackResults(t, env.db))
}

// An output whose call is not stored where the parser expects it is read
// again with the whole file, once, instead of being dropped.
func TestCodexOutputForMissingCallReparsesOnce(t *testing.T) {
	t.Parallel()
	env := setupTestEnv(t)
	path := env.writeCodexSession(t, "2026/07/05", rollbackFile, testjsonl.JoinJSONL(
		testjsonl.CodexSessionMetaJSON(rollbackThread, "/tmp", "user", rollbackTime),
		testjsonl.CodexMsgJSON("user", "question", rollbackTime),
		rollbackCall("c1"),
	))
	env.engine.SyncAll(t.Context(), nil)
	require.NoError(t, env.db.Update(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), "UPDATE tool_calls SET call_index = call_index + 1")
		return err
	}))

	rollbackAppend(t, path, rollbackOutput("c1", "late output"))
	env.engine.SyncPaths([]string{path})
	assert.Equal(t, map[string]string{"c1": "late output"}, rollbackResults(t, env.db))

	revision, err := env.db.TranscriptRevision(t.Context(), "codex:"+rollbackThread)
	require.NoError(t, err)
	env.engine.SyncPaths([]string{path})
	assert.Zero(t, env.engine.SyncAll(t.Context(), nil).Synced, "an unchanged file needs no further parse")
	after, err := env.db.TranscriptRevision(t.Context(), "codex:"+rollbackThread)
	require.NoError(t, err)
	assert.Equal(t, revision, after)
}

// A fork whose parent is gone keeps saved messages its source no longer
// yields. A rollback removes messages on purpose, so those must go.
func TestCodexForkWithoutParentAppliesRollback(t *testing.T) {
	t.Parallel()
	env := setupTestEnv(t)
	turn := func(id, text string) []string {
		return []string{
			testjsonl.CodexTurnContextWithIDJSON("gpt-5.4", id, rollbackTime),
			testjsonl.CodexMsgJSON("user", text+" question", rollbackTime),
			testjsonl.CodexMsgJSON("assistant", text+" answer", rollbackTime),
		}
	}
	lines := append([]string{
		testjsonl.CodexForkedSessionMetaJSON(rollbackThread, rollbackParent, "/tmp", "user", rollbackTime),
	}, turn("019f329c-1116-71e3-8642-dd342794a025", "keep")...)
	lines = append(lines, turn("019f329d-1116-71e3-8642-dd342794a025", "wrong")...)
	path := env.writeCodexSession(t, "2026/07/05", rollbackFile, testjsonl.JoinJSONL(lines...))
	env.engine.SyncAll(t.Context(), nil)

	rollbackAppend(t, path, append(
		[]string{testjsonl.CodexThreadRolledBackJSON(rollbackTime, 1)},
		turn("019f329e-1116-71e3-8642-dd342794a025", "right")...,
	)...)
	env.engine.SyncPaths([]string{path})

	var contents []string
	for _, m := range fetchMessages(t, env.db, "codex:"+rollbackThread) {
		contents = append(contents, m.Content)
	}
	assert.Equal(t, []string{"keep question", "keep answer", "right question", "right answer"}, contents)
}

// The tokens of a turn stay counted when the user goes back past it, whether
// the turn was synced before the rollback or the whole file is read at once.
func TestCodexRollbackKeepsUsage(t *testing.T) {
	t.Parallel()
	const model = "rollback-model"
	count := func(ts string, input, output, total int) string {
		return fmt.Sprintf(`{"type":"event_msg","timestamp":"%s","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":%d,"output_tokens":%d,"total_tokens":%d},"total_token_usage":{"total_tokens":%d}}}}`,
			ts, input, output, input+output, total)
	}
	turn := func(id, text, ts string, usage string) []string {
		return []string{
			testjsonl.CodexTurnContextWithIDJSON(model, id, ts),
			testjsonl.CodexMsgJSON("user", text+" question", ts),
			testjsonl.CodexMsgJSON("assistant", text+" answer", ts),
			usage,
		}
	}
	type spent struct {
		Session, SessionUsage int
		Cost                  int64
		Daily, Hourly         map[string]int
		Shown                 []string
		Prompts               int
	}
	read := func(env *testEnv) spent {
		t.Helper()
		id := "codex:" + rollbackThread
		sess, err := env.db.GetSessionFull(t.Context(), id)
		require.NoError(t, err)
		require.NotNil(t, sess)
		usage, err := env.db.GetSessionUsage(t.Context(), id, false)
		require.NoError(t, err)
		got := spent{
			Session: sess.TotalOutputTokens, SessionUsage: usage.TotalOutputTokens,
			Cost: usage.Cost.Microdollars, Prompts: sess.UserMessageCount,
			Daily: map[string]int{}, Hourly: map[string]int{},
		}
		filter := db.UsageFilter{From: "2026-07-05", To: "2026-07-07", Timezone: "UTC"}
		daily, err := env.db.GetDailyUsage(t.Context(), filter)
		require.NoError(t, err)
		for _, day := range daily.Daily {
			got.Daily[day.Date] = day.OutputTokens
		}
		hourly, err := env.db.GetHourlyUsage(t.Context(), filter)
		require.NoError(t, err)
		for _, hour := range hourly.Hourly {
			got.Hourly[hour.Hour] = hour.OutputTokens
		}
		assert.Equal(t, got.Cost, daily.Totals.TotalCost.Microdollars)
		assert.Equal(t, got.Cost, hourly.Totals.TotalCost.Microdollars)
		for _, m := range fetchMessages(t, env.db, id) {
			if !m.IsSystem {
				got.Shown = append(got.Shown, m.Content)
			}
		}
		return got
	}
	newEnv := func() *testEnv {
		env := setupTestEnv(t)
		require.NoError(t, env.db.UpsertModelPricing([]db.ModelPricing{{
			ModelPattern: model, InputPerMTok: money.MustParseDollars("1"), OutputPerMTok: money.MustParseDollars("10"),
		}}))
		return env
	}

	steps := []struct {
		lines []string
		want  spent
	}{
		{
			append([]string{testjsonl.CodexSessionMetaJSON(rollbackThread, "/tmp", "user", "2026-07-05T10:00:00Z")},
				turn("t1", "keep", "2026-07-05T10:00:00Z", count("2026-07-05T10:00:01Z", 100, 10, 110))...),
			spent{
				Session: 10, SessionUsage: 10, Cost: 200, Prompts: 1,
				Daily: map[string]int{"2026-07-05": 10}, Hourly: map[string]int{"2026-07-05T10:00:00Z": 10},
				Shown: []string{"keep question", "keep answer"},
			},
		},
		{
			turn("t2", "wrong", "2026-07-06T11:00:00Z", count("2026-07-06T11:00:01Z", 200, 20, 330)),
			spent{
				Session: 30, SessionUsage: 30, Cost: 600, Prompts: 2,
				Daily:  map[string]int{"2026-07-05": 10, "2026-07-06": 20},
				Hourly: map[string]int{"2026-07-05T10:00:00Z": 10, "2026-07-06T11:00:00Z": 20},
				Shown:  []string{"keep question", "keep answer", "wrong question", "wrong answer"},
			},
		},
		{
			[]string{testjsonl.CodexThreadRolledBackJSON("2026-07-07T12:00:00Z", 1)},
			spent{
				Session: 30, SessionUsage: 30, Cost: 600, Prompts: 1,
				Daily:  map[string]int{"2026-07-05": 10, "2026-07-06": 20},
				Hourly: map[string]int{"2026-07-05T10:00:00Z": 10, "2026-07-06T11:00:00Z": 20},
				Shown:  []string{"keep question", "keep answer"},
			},
		},
		{
			turn("t3", "right", "2026-07-07T13:00:00Z", count("2026-07-07T13:00:01Z", 300, 30, 660)),
			spent{
				Session: 60, SessionUsage: 60, Cost: 1200, Prompts: 2,
				Daily:  map[string]int{"2026-07-05": 10, "2026-07-06": 20, "2026-07-07": 30},
				Hourly: map[string]int{"2026-07-05T10:00:00Z": 10, "2026-07-06T11:00:00Z": 20, "2026-07-07T13:00:00Z": 30},
				Shown:  []string{"keep question", "keep answer", "right question", "right answer"},
			},
		},
	}
	appended := newEnv()
	var path string
	var written []string
	for i, step := range steps {
		written = append(written, step.lines...)
		if i == 0 {
			path = appended.writeCodexSession(t, "2026/07/05", rollbackFile, testjsonl.JoinJSONL(step.lines...))
			appended.engine.SyncAll(t.Context(), nil)
		} else {
			rollbackAppend(t, path, step.lines...)
			appended.engine.SyncPaths([]string{path})
		}
		assert.Equal(t, step.want, read(appended), "appended, step %d", i)

		clean := newEnv()
		clean.writeCodexSession(t, "2026/07/05", rollbackFile, testjsonl.JoinJSONL(written...))
		clean.engine.SyncAll(t.Context(), nil)
		assert.Equal(t, step.want, read(clean), "full parse, step %d", i)
	}
}

// While a fork's parent is missing, the usage of its rolled-back turns waits
// with the rest: those turns may be copies the parent already counts.
func TestCodexForkRollbackUsageWaitsForParent(t *testing.T) {
	t.Parallel()
	env := setupTestEnv(t)
	const parentTurn, childTurn = "019f3289-1116-71e3-8642-dd342794a025", "019f329c-1116-71e3-8642-dd342794a025"
	turn := func(id, text string, output int) []string {
		return []string{
			testjsonl.CodexTurnContextWithIDJSON("gpt-5.4", id, rollbackTime),
			testjsonl.CodexMsgJSON("user", text+" question", rollbackTime),
			testjsonl.CodexMsgJSON("assistant", text+" answer", rollbackTime),
			testjsonl.CodexTokenCountJSON(rollbackTime, 100, output, 0),
		}
	}
	parent := append([]string{testjsonl.CodexSessionMetaJSON(rollbackParent, "/tmp", "user", rollbackTime)},
		turn(parentTurn, "copied", 1)...)
	lines := append([]string{testjsonl.CodexForkedSessionMetaJSON(rollbackThread, rollbackParent, "/tmp", "user", rollbackTime)}, parent...)
	lines = append(lines, turn(childTurn, "wrong", 4)...)
	path := env.writeCodexSession(t, "2026/07/05", rollbackFile, testjsonl.JoinJSONL(lines...))
	env.engine.SyncAll(t.Context(), nil)
	rollbackAppend(t, path, append(
		[]string{testjsonl.CodexThreadRolledBackJSON(rollbackTime, 2)},
		turn("019f329e-1116-71e3-8642-dd342794a025", "right", 8)...,
	)...)
	env.engine.SyncPaths([]string{path})
	id := "codex:" + rollbackThread
	output := func() int {
		t.Helper()
		sess, err := env.db.GetSessionFull(t.Context(), id)
		require.NoError(t, err)
		require.NotNil(t, sess)
		usage, err := env.db.GetSessionUsage(t.Context(), id, false)
		require.NoError(t, err)
		assert.Equal(t, sess.TotalOutputTokens, usage.TotalOutputTokens)
		return sess.TotalOutputTokens
	}
	assert.Zero(t, output())

	env.writeCodexSession(t, "2026/07/05", "rollout-2026-07-05T13-49-32-"+rollbackParent+".jsonl", testjsonl.JoinJSONL(parent...))
	env.engine.SyncAll(t.Context(), nil)
	require.NoError(t, env.engine.TrySyncSessionWithSubagentsContext(t.Context(), id))
	assert.Equal(t, 12, output(), "the fork's own two turns")
	var shown []string
	for _, m := range fetchMessages(t, env.db, id) {
		if !m.IsSystem {
			shown = append(shown, m.Content)
		}
	}
	assert.Equal(t, []string{"right question", "right answer"}, shown)
}

// A rolled-back child turn that spent tokens emits a hidden usage-only row at
// that record's origin. Subsequent fork reconciliation must recognize the
// archived hidden row as the fork's own rather than dropping it as rolled back,
// keeping usage events attached to its ordinal.
func TestCodexForkRollbackRetainsUsageEventsOnHiddenRow(t *testing.T) {
	t.Parallel()
	env := setupTestEnv(t)
	const (
		parentTurn = "019f3289-1116-71e3-8642-dd342794a025"
		rolledTurn = "019f329c-1116-71e3-8642-dd342794a025"
		keptTurn   = "019f329e-1116-71e3-8642-dd342794a025"
		laterTurn  = "019f329f-1116-71e3-8642-dd342794a025"
	)
	turn := func(id, text string, output int) []string {
		return []string{
			testjsonl.CodexTurnContextWithIDJSON("gpt-5.4", id, rollbackTime),
			testjsonl.CodexMsgJSON("user", text+" question", rollbackTime),
			testjsonl.CodexMsgJSON("assistant", text+" answer", rollbackTime),
			testjsonl.CodexTokenCountJSON(rollbackTime, 100, output, 0),
		}
	}
	parent := append(
		[]string{testjsonl.CodexSessionMetaJSON(rollbackParent, "/tmp", "user", rollbackTime)},
		turn(parentTurn, "copied", 1)...,
	)
	env.writeCodexSession(t, "2026/07/05", "rollout-2026-07-05T13-49-32-"+rollbackParent+".jsonl", testjsonl.JoinJSONL(parent...))

	lines := append([]string{testjsonl.CodexForkedSessionMetaJSON(rollbackThread, rollbackParent, "/tmp", "user", rollbackTime)}, parent...)
	lines = append(lines, turn(rolledTurn, "wrong", 4)...)
	lines = append(lines, testjsonl.CodexThreadRolledBackJSON(rollbackTime, 1))
	lines = append(lines, turn(keptTurn, "right", 8)...)
	path := env.writeCodexSession(t, "2026/07/05", rollbackFile, testjsonl.JoinJSONL(lines...))

	env.engine.SyncAll(t.Context(), nil)
	id := "codex:" + rollbackThread
	initial := fetchMessages(t, env.db, id)
	require.Len(t, initial, 3)
	require.True(t, initial[0].IsSystem)
	require.Empty(t, initial[0].Content)
	require.Equal(t, 4, initial[0].OutputTokens)

	// Attach an independently imported usage event to the hidden usage-only
	// row's ordinal, then resync after appending a new turn.
	require.NoError(t, env.db.ReplaceSessionUsageEvents(t.Context(), id, []db.UsageEvent{{
		SessionID:      id,
		MessageOrdinal: new(0),
		Source:         "turn",
		Model:          "gpt-5.4",
		InputTokens:    50,
		OutputTokens:   5,
		OccurredAt:     rollbackTime,
		DedupKey:       "imported-rolled-back-usage",
	}}))

	rollbackAppend(t, path, turn(laterTurn, "later", 6)...)
	env.engine.SyncPaths([]string{path})

	events, err := env.db.GetUsageEvents(t.Context(), id)
	require.NoError(t, err)
	require.Len(t, events, 1, "reconcileCodexFork must not drop retained usage events bound to a rolled-back hidden usage row")
	assert.Equal(t, "imported-rolled-back-usage", events[0].DedupKey)
	require.NotNil(t, events[0].MessageOrdinal)
	assert.Zero(t, *events[0].MessageOrdinal)
}

// When a resolved fork has a rolled-back idless child turn whose hidden
// usage-only row already confirmed its usage, deleting the parent file and
// resyncing must keep that hidden row's confirmed usage and attached usage
// events instead of dropping it as rolled back.
func TestCodexForkRollbackIdlessTurnPreservesConfirmedUsageWhenParentRemoved(t *testing.T) {
	t.Parallel()
	env := setupTestEnv(t)
	const (
		parentTurn = "019f3289-1116-71e3-8642-dd342794a025"
		keptTurn   = "019f329e-1116-71e3-8642-dd342794a025"
		laterTurn  = "019f329f-1116-71e3-8642-dd342794a025"
	)
	turn := func(id, text string, output int) []string {
		var ctxLine string
		if id == "" {
			ctxLine = `{"timestamp":"` + rollbackTime + `","type":"turn_context","payload":{"model":"gpt-5.4"}}`
		} else {
			ctxLine = testjsonl.CodexTurnContextWithIDJSON("gpt-5.4", id, rollbackTime)
		}
		return []string{
			ctxLine,
			testjsonl.CodexMsgJSON("user", text+" question", rollbackTime),
			testjsonl.CodexMsgJSON("assistant", text+" answer", rollbackTime),
			testjsonl.CodexTokenCountJSON(rollbackTime, 100, output, 0),
		}
	}
	parent := append(
		[]string{testjsonl.CodexSessionMetaJSON(rollbackParent, "/tmp", "user", rollbackTime)},
		turn(parentTurn, "copied", 1)...,
	)
	parentPath := env.writeCodexSession(t, "2026/07/05", "rollout-2026-07-05T13-49-32-"+rollbackParent+".jsonl", testjsonl.JoinJSONL(parent...))

	lines := append([]string{testjsonl.CodexForkedSessionMetaJSON(rollbackThread, rollbackParent, "/tmp", "user", rollbackTime)}, parent...)
	lines = append(lines, turn("", "idless-wrong", 4)...)
	lines = append(lines, testjsonl.CodexThreadRolledBackJSON(rollbackTime, 1))
	lines = append(lines, turn(keptTurn, "right", 8)...)
	path := env.writeCodexSession(t, "2026/07/05", rollbackFile, testjsonl.JoinJSONL(lines...))

	env.engine.SyncAll(t.Context(), nil)
	id := "codex:" + rollbackThread
	initial := fetchMessages(t, env.db, id)
	require.Len(t, initial, 3)
	require.True(t, initial[0].IsSystem)
	require.Equal(t, 4, initial[0].OutputTokens)

	require.NoError(t, env.db.ReplaceSessionUsageEvents(t.Context(), id, []db.UsageEvent{{
		SessionID:      id,
		MessageOrdinal: new(0),
		Source:         "turn",
		Model:          "gpt-5.4",
		InputTokens:    50,
		OutputTokens:   5,
		OccurredAt:     rollbackTime,
		DedupKey:       "imported-idless-rolled-back-usage",
	}}))

	// Remove the parent file so the next parse runs unresolved
	// (retainMessages == true) and reconciles the archived idless hidden row.
	require.NoError(t, os.Remove(parentPath))
	rollbackAppend(t, path, turn(laterTurn, "later", 6)...)
	env.engine.SyncPaths([]string{path})

	msgs := fetchMessages(t, env.db, id)
	require.Len(t, msgs, 5)
	assert.True(t, msgs[0].IsSystem)
	assert.Empty(t, msgs[0].Content)
	assert.Equal(t, 4, msgs[0].OutputTokens)
	assert.NotEmpty(t, msgs[0].TokenUsage)
	sess, err := env.db.GetSessionFull(t.Context(), id)
	require.NoError(t, err)
	require.NotNil(t, sess)
	// 4 (rolled-back hidden row) + 8 (kept) + 6 (later) + 5 (retained usage event).
	assert.Equal(t, 23, sess.TotalOutputTokens)

	events, err := env.db.GetUsageEvents(t.Context(), id)
	require.NoError(t, err)
	require.Len(t, events, 1)
	assert.Equal(t, "imported-idless-rolled-back-usage", events[0].DedupKey)
	require.NotNil(t, events[0].MessageOrdinal)
	assert.Zero(t, *events[0].MessageOrdinal)
}
