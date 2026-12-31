//go:build fts5

package db

import (
	"encoding/json/jsontext"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/money"
)

func TestUsageSourceRootsFiltering(t *testing.T) {
	t.Parallel()
	database := testDB(t)
	ctx := t.Context()

	acc1 := filepath.FromSlash("/profiles/acc1")
	acc10 := filepath.FromSlash("/profiles/acc10")
	acc2 := filepath.FromSlash("/profiles/acc2")
	codexASessions := filepath.FromSlash("/codex-a/sessions")
	codexAArchived := filepath.FromSlash("/codex-a/archived_sessions")
	codexBSessions := filepath.FromSlash("/codex-b/sessions")

	seed := func(id, agent, path, ts string, inputTokens int) {
		require.NoError(t, database.UpsertSession(ctx, Session{
			ID:               id,
			Project:          "demo",
			Machine:          "local",
			Agent:            agent,
			FilePath:         new(path),
			StartedAt:        new(ts),
			EndedAt:          new(ts),
			MessageCount:     2,
			UserMessageCount: 1,
		}))
		require.NoError(t, database.InsertMessages(ctx, []Message{
			{SessionID: id, Ordinal: 0, Role: "user", Content: "hi", Timestamp: ts},
			{
				SessionID:  id,
				Ordinal:    1,
				Role:       "assistant",
				Content:    "ok",
				Timestamp:  ts,
				Model:      "claude-sonnet-4-20250514",
				TokenUsage: jsontext.Value(`{"input_tokens":` + strconv.Itoa(inputTokens) + `,"output_tokens":10}`),
			},
		}))
	}

	seed("agy-1", "antigravity-cli", filepath.Join(acc1, "conversations", "s1.db"), "2026-08-10T10:00:00Z", 100)
	seed("agy-10", "antigravity-cli", filepath.Join(acc10, "conversations", "s10.db"), "2026-08-10T10:15:00Z", 150)
	seed("agy-2", "antigravity-cli", filepath.Join(acc2, "conversations", "s2.db"), "2026-08-10T11:00:00Z", 300)
	seed("codex-a1", "codex", filepath.Join(codexASessions, "2026", "s1.jsonl"), "2026-08-10T12:00:00Z", 200)
	seed("codex-a2", "codex", filepath.Join(codexAArchived, "s2.jsonl"), "2026-08-10T13:00:00Z", 400)
	seed("codex-b1", "codex", filepath.Join(codexBSessions, "2026", "s3.jsonl"), "2026-08-10T14:00:00Z", 500)

	// Cursor account usage has no session file_path and must drop out under SourceRoots.
	require.NoError(t, database.InsertCursorUsageEvents(ctx, []CursorUsageEvent{
		{
			OccurredAt:  "2026-08-10T15:00:00Z",
			Model:       "claude-sonnet-4-20250514",
			InputTokens: 900,
			Charged:     money.MustParseDollars("0.50"),
			DedupKey:    "cursor-account-event",
		},
	}))

	base := UsageFilter{
		From:       "2026-08-10",
		To:         "2026-08-10",
		Timezone:   "UTC",
		Breakdowns: true,
	}

	// Warm the journaled usage cache first so filtered reads prove they do not
	// mistakenly reuse unfiltered usage_day_totals rows.
	unfiltered, err := database.GetDailyUsage(ctx, base)
	require.NoError(t, err)
	assert.Equal(t, 100+150+300+200+400+500+900, unfiltered.Totals.InputTokens)

	// Prefix boundary: /profiles/acc1 must not match /profiles/acc10.
	acc1Filter := base
	acc1Filter.SourceRoots = []SessionSourceRoot{{Agent: "antigravity-cli", Path: acc1}}
	gotAcc1, err := database.GetDailyUsage(ctx, acc1Filter)
	require.NoError(t, err)
	wantAcc1, err := database.getDailyUsageLegacy(ctx, acc1Filter)
	require.NoError(t, err)
	assert.Equal(t, 100, gotAcc1.Totals.InputTokens)
	assert.Equal(t, 1, gotAcc1.SessionCounts.Total)
	assert.Equal(t, mustUsageJSON(t, wantAcc1), mustUsageJSON(t, gotAcc1))

	hourlyAcc1, err := database.GetHourlyUsage(ctx, acc1Filter)
	require.NoError(t, err)
	assert.Equal(t, 100, hourlyAcc1.Totals.InputTokens)

	topAcc1, err := database.GetTopSessionsByCost(ctx, acc1Filter, 10)
	require.NoError(t, err)
	require.Len(t, topAcc1, 1)
	assert.Equal(t, "agy-1", topAcc1[0].SessionID)

	// Different source root must produce a distinct UsageSlot and results.
	acc2Filter := base
	acc2Filter.SourceRoots = []SessionSourceRoot{{Agent: "antigravity-cli", Path: acc2}}
	assert.NotEqual(t, UsageSlot(acc1Filter, true), UsageSlot(acc2Filter, true))
	gotAcc2, err := database.GetDailyUsage(ctx, acc2Filter)
	require.NoError(t, err)
	assert.Equal(t, 300, gotAcc2.Totals.InputTokens)
	assert.Equal(t, 1, gotAcc2.SessionCounts.Total)

	// Merged Codex home covering sessions + archived_sessions.
	codexAFilter := base
	codexAFilter.SourceRoots = []SessionSourceRoot{
		{Agent: "codex", Path: codexASessions},
		{Agent: "codex", Path: codexAArchived},
	}
	gotCodexA, err := database.GetDailyUsage(ctx, codexAFilter)
	require.NoError(t, err)
	assert.Equal(t, 600, gotCodexA.Totals.InputTokens)
	assert.Equal(t, 2, gotCodexA.SessionCounts.Total)

	// Multi-select across two different agents.
	multiFilter := base
	multiFilter.SourceRoots = []SessionSourceRoot{
		{Agent: "antigravity-cli", Path: acc1},
		{Agent: "codex", Path: codexBSessions},
	}
	gotMulti, err := database.GetDailyUsage(ctx, multiFilter)
	require.NoError(t, err)
	assert.Equal(t, 600, gotMulti.Totals.InputTokens)
	assert.Equal(t, 2, gotMulti.SessionCounts.Total)
}

func TestCountSessionsBySourceGroups(t *testing.T) {
	t.Parallel()
	database := testDB(t)
	ctx := t.Context()

	acc1 := filepath.FromSlash("/profiles/acc1")
	acc10 := filepath.FromSlash("/profiles/acc10")
	codexHome := filepath.FromSlash("/codex-home")
	codexSessions := filepath.Join(codexHome, "sessions")
	codexArchived := filepath.Join(codexHome, "archived_sessions")

	insert := func(s Session) {
		s.Project = "demo"
		s.Machine = "local"
		require.NoError(t, database.UpsertSession(ctx, s))
	}
	// Normal multi-turn session in acc1.
	insert(Session{ID: "a1", Agent: "antigravity-cli", FilePath: new(filepath.Join(acc1, "conversations", "1.db")), MessageCount: 4, UserMessageCount: 2})
	// One-shot session in acc1.
	insert(Session{ID: "a2", Agent: "antigravity-cli", FilePath: new(filepath.Join(acc1, "conversations", "2.db")), MessageCount: 2, UserMessageCount: 1})
	// Automated session in acc1.
	insert(Session{ID: "a3", Agent: "antigravity-cli", FilePath: new(filepath.Join(acc1, "conversations", "3.db")), MessageCount: 2, UserMessageCount: 1, IsAutomated: true})
	// Subagent in acc1 (must not count, matching GetAgents).
	insert(Session{ID: "a4", Agent: "antigravity-cli", FilePath: new(filepath.Join(acc1, "conversations", "4.db")), MessageCount: 2, UserMessageCount: 1, RelationshipType: "subagent"})
	// Session in sibling prefix acc10 (must not count in acc1).
	insert(Session{ID: "a10", Agent: "antigravity-cli", FilePath: new(filepath.Join(acc10, "conversations", "10.db")), MessageCount: 4, UserMessageCount: 2})
	// Codex sessions split across sessions and archived_sessions under one home.
	insert(Session{ID: "c1", Agent: "codex", FilePath: new(filepath.Join(codexSessions, "1.jsonl")), MessageCount: 4, UserMessageCount: 2})
	insert(Session{ID: "c2", Agent: "codex", FilePath: new(filepath.Join(codexArchived, "2.jsonl")), MessageCount: 4, UserMessageCount: 2})

	groups := []SourceRootGroup{
		{Agent: "antigravity-cli", Path: acc1, Dirs: []string{acc1}},
		{Agent: "codex", Path: codexHome, Dirs: []string{codexSessions, codexArchived}},
		{Agent: "claude", Path: filepath.FromSlash("/empty"), Dirs: []string{filepath.FromSlash("/empty/projects")}},
	}

	// Default usage visibility: include one-shot, exclude automated.
	got, err := database.CountSessionsBySourceGroups(ctx, groups, false, true)
	require.NoError(t, err)
	assert.Equal(t, []SourceRootCount{
		{Agent: "antigravity-cli", Path: acc1, SessionCount: 2},
		{Agent: "codex", Path: codexHome, SessionCount: 2},
		{Agent: "claude", Path: filepath.FromSlash("/empty"), SessionCount: 0},
	}, got)

	// Exclude one-shot, exclude automated.
	got, err = database.CountSessionsBySourceGroups(ctx, groups, true, true)
	require.NoError(t, err)
	assert.Equal(t, 1, got[0].SessionCount)
	assert.Equal(t, 2, got[1].SessionCount)

	// Include one-shot, include automated.
	got, err = database.CountSessionsBySourceGroups(ctx, groups, false, false)
	require.NoError(t, err)
	assert.Equal(t, 3, got[0].SessionCount)
}
