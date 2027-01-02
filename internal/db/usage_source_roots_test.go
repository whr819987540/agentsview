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

	seed := func(id, agent, path, branch, ts string, inputTokens int) {
		require.NoError(t, database.UpsertSession(ctx, Session{
			ID:               id,
			Project:          "demo",
			Machine:          "local",
			Agent:            agent,
			GitBranch:        branch,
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

	seed("agy-1", "antigravity-cli", filepath.Join(acc1, "conversations", "s1.db"), "feat/branch-a", "2026-08-10T10:00:00Z", 100)
	seed("agy-10", "antigravity-cli", filepath.Join(acc10, "conversations", "s10.db"), "feat/branch-10", "2026-08-10T10:15:00Z", 150)
	seed("agy-2", "antigravity-cli", filepath.Join(acc2, "conversations", "s2.db"), "feat/branch-b", "2026-08-10T11:00:00Z", 300)
	seed("codex-a1", "codex", filepath.Join(codexASessions, "2026", "s1.jsonl"), "main", "2026-08-10T12:00:00Z", 200)
	seed("codex-a2", "codex", filepath.Join(codexAArchived, "s2.jsonl"), "release/v1", "2026-08-10T13:00:00Z", 400)
	seed("codex-b1", "codex", filepath.Join(codexBSessions, "2026", "s3.jsonl"), "feat/codex-b", "2026-08-10T14:00:00Z", 500)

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
		From:             "2026-08-10",
		To:               "2026-08-10",
		Timezone:         "UTC",
		Breakdowns:       true,
		BranchBreakdowns: true,
	}

	// Warm the UTC timezone first so it is registered for backfill, then run
	// background backfill to steady-state coverage so filtered reads execute
	// the narrow-window journaled path (instead of falling back to unjournaled).
	unfiltered, err := database.GetDailyUsage(ctx, base)
	require.NoError(t, err)
	assert.Equal(t, 100+150+300+200+400+500+900, unfiltered.Totals.InputTokens)
	require.NoError(t, database.StartUsageCacheBackfill(ctx))
	require.NoError(t, database.WaitUsageCacheBackfill(ctx))

	// Prefix boundary: /profiles/acc1 must not match /profiles/acc10, and the
	// narrow journaled window must preserve s.git_branch for branch breakdowns.
	acc1Filter := base
	acc1Filter.SourceRoots = []SessionSourceRoot{{Agent: "antigravity-cli", Path: acc1}}
	gotAcc1, err := database.GetDailyUsage(ctx, acc1Filter)
	require.NoError(t, err)
	wantAcc1, err := database.getDailyUsageLegacy(ctx, acc1Filter)
	require.NoError(t, err)
	assert.Equal(t, 100, gotAcc1.Totals.InputTokens)
	assert.Equal(t, 1, gotAcc1.SessionCounts.Total)
	require.Len(t, gotAcc1.Daily, 1)
	require.Len(t, gotAcc1.Daily[0].BranchBreakdowns, 1)
	assert.Equal(t, "feat/branch-a", gotAcc1.Daily[0].BranchBreakdowns[0].Branch)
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

func TestUsageSourceRootsVirtualDBContainersAndCrossOS(t *testing.T) {
	t.Parallel()
	database := testDB(t)
	ctx := t.Context()

	seed := func(id, agent, path string, inputTokens int) {
		ts := "2026-08-11T10:00:00Z"
		require.NoError(t, database.UpsertSession(ctx, Session{
			ID:               id,
			Project:          "demo",
			Machine:          "remote",
			Agent:            agent,
			GitBranch:        "main",
			FilePath:         new(path),
			StartedAt:        new(ts),
			EndedAt:          new(ts),
			MessageCount:     2,
			UserMessageCount: 2,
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

	// Virtual container DB sessions (<dbPath>#<id>) and lookalike paths that must not match.
	seed("hermes-db", "hermes", "/profiles/work/.hermes/state.db#sess-1", 110)
	seed("hermes-lookalike", "hermes", "/profiles/work/.hermes/state.db2#sess-2", 999)
	seed("augure-db", "augure-desktop", "/profiles/work/state.db#sess-3", 120)
	seed("goose-db", "goose", "/profiles/work/sessions.db#sess-4", 130)
	seed("crush-db", "crush", "/workspace/.crush/crush.db#sess-5", 140)

	// Cross-OS paths (Windows drive, Windows UNC, POSIX) stored in one archive.
	seed("win-codex-1", "codex", `C:\profiles\work\.codex-work\sessions\rollout-1.jsonl`, 210)
	seed("win-codex-2", "codex", `C:\profiles\work\.codex-work2\sessions\rollout-2.jsonl`, 220)
	seed("unc-codex", "codex", `\\fileserver\share\codex\sessions\rollout-3.jsonl`, 230)
	seed("posix-codex", "codex", `/profiles/work/.codex-work/sessions/rollout-4.jsonl`, 240)
	seed("win-hermes-db", "hermes", `C:\profiles\work\.hermes\state.db#sess-win`, 250)

	groups := []SourceRootGroup{
		{
			Agent: "hermes",
			Path:  "/profiles/work/.hermes/sessions",
			Dirs:  []string{"/profiles/work/.hermes/sessions", "/profiles/work/.hermes/state.db"},
		},
		{Agent: "augure-desktop", Path: "/profiles/work/state.db", Dirs: []string{"/profiles/work/state.db"}},
		{Agent: "goose", Path: "/profiles/work/sessions.db", Dirs: []string{"/profiles/work/sessions.db"}},
		{Agent: "crush", Path: "/workspace/.crush/crush.db", Dirs: []string{"/workspace/.crush/crush.db"}},
		{Agent: "codex", Path: `C:\profiles\work\.codex-work`, Dirs: []string{`C:\profiles\work\.codex-work\sessions`}},
		{Agent: "codex", Path: `\\fileserver\share\codex`, Dirs: []string{`\\fileserver\share\codex\sessions`}},
		{Agent: "codex", Path: `/profiles/work/.codex-work`, Dirs: []string{`/profiles/work/.codex-work/sessions`}},
		{Agent: "hermes", Path: `C:\profiles\work\.hermes\state.db`, Dirs: []string{`C:\profiles\work\.hermes\state.db`}},
	}
	counts, err := database.CountSessionsBySourceGroups(ctx, groups, false, true)
	require.NoError(t, err)
	assert.Equal(t, []SourceRootCount{
		{Agent: "hermes", Path: "/profiles/work/.hermes/sessions", SessionCount: 1},
		{Agent: "augure-desktop", Path: "/profiles/work/state.db", SessionCount: 1},
		{Agent: "goose", Path: "/profiles/work/sessions.db", SessionCount: 1},
		{Agent: "crush", Path: "/workspace/.crush/crush.db", SessionCount: 1},
		{Agent: "codex", Path: `C:\profiles\work\.codex-work`, SessionCount: 1},
		{Agent: "codex", Path: `\\fileserver\share\codex`, SessionCount: 1},
		{Agent: "codex", Path: `/profiles/work/.codex-work`, SessionCount: 1},
		{Agent: "hermes", Path: `C:\profiles\work\.hermes\state.db`, SessionCount: 1},
	}, counts)

	base := UsageFilter{
		From:             "2026-08-11",
		To:               "2026-08-11",
		Timezone:         "UTC",
		Breakdowns:       true,
		BranchBreakdowns: true,
	}
	for _, tc := range []struct {
		name  string
		roots []SessionSourceRoot
		want  int
	}{
		{
			name: "hermes default sessions + sibling state.db",
			roots: []SessionSourceRoot{
				{Agent: "hermes", Path: "/profiles/work/.hermes/sessions"},
				{Agent: "hermes", Path: "/profiles/work/.hermes/state.db"},
			},
			want: 110,
		},
		{
			name:  "augure-desktop RootDBFile",
			roots: []SessionSourceRoot{{Agent: "augure-desktop", Path: "/profiles/work/state.db"}},
			want:  120,
		},
		{
			name:  "goose RootDBFile",
			roots: []SessionSourceRoot{{Agent: "goose", Path: "/profiles/work/sessions.db"}},
			want:  130,
		},
		{
			name:  "crush RootDBFile",
			roots: []SessionSourceRoot{{Agent: "crush", Path: "/workspace/.crush/crush.db"}},
			want:  140,
		},
		{
			name:  "windows drive codex",
			roots: []SessionSourceRoot{{Agent: "codex", Path: `C:\profiles\work\.codex-work\sessions`}},
			want:  210,
		},
		{
			name:  "windows unc codex",
			roots: []SessionSourceRoot{{Agent: "codex", Path: `\\fileserver\share\codex\sessions`}},
			want:  230,
		},
		{
			name:  "posix codex",
			roots: []SessionSourceRoot{{Agent: "codex", Path: `/profiles/work/.codex-work/sessions`}},
			want:  240,
		},
		{
			name:  "windows hermes state.db virtual container",
			roots: []SessionSourceRoot{{Agent: "hermes", Path: `C:\profiles\work\.hermes\state.db`}},
			want:  250,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := base
			f.SourceRoots = tc.roots
			got, err := database.GetDailyUsage(t.Context(), f)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got.Totals.InputTokens)
			assert.Equal(t, 1, got.SessionCounts.Total)
		})
	}
}

func TestLoadUsageQuerySessionRecordsHonorsSQLiteVarLimit(t *testing.T) {
	t.Parallel()
	database := testDB(t)
	ctx := t.Context()

	const (
		numRoots    = 26
		numSessions = 905
	)
	ts := "2026-08-12T10:00:00Z"
	roots := make([]SessionSourceRoot, 0, numRoots)
	for i := range numRoots {
		roots = append(roots, SessionSourceRoot{
			Agent: "codex",
			Path:  "/profiles/home-" + strconv.Itoa(i) + "/sessions",
		})
	}
	writes := make([]SessionBatchWrite, 0, numSessions)
	for i := range numSessions {
		id := "varlimit-" + strconv.Itoa(i)
		rootPath := roots[i%numRoots].Path
		writes = append(writes, SessionBatchWrite{
			Session: Session{
				ID:               id,
				Project:          "demo",
				Machine:          "local",
				Agent:            "codex",
				GitBranch:        "main",
				FilePath:         new(rootPath + "/s-" + strconv.Itoa(i) + ".jsonl"),
				StartedAt:        new(ts),
				EndedAt:          new(ts),
				MessageCount:     2,
				UserMessageCount: 2,
			},
			Messages: []Message{
				{SessionID: id, Ordinal: 0, Role: "user", Content: "hi", Timestamp: ts},
				{
					SessionID:  id,
					Ordinal:    1,
					Role:       "assistant",
					Content:    "ok",
					Timestamp:  ts,
					Model:      "claude-sonnet-4-20250514",
					TokenUsage: jsontext.Value(`{"input_tokens":10,"output_tokens":2}`),
				},
			},
			ReplaceMessages: true,
			DataVersion:     1,
		})
	}
	_, err := database.WriteSessionBatchAtomic(ctx, writes)
	require.NoError(t, err)

	// Register UTC for backfill first, then backfill to steady-state so the
	// filtered query runs the narrow journaled path under the 999-variable cap.
	_, err = database.GetDailyUsage(ctx, UsageFilter{
		From:     "2026-08-12",
		To:       "2026-08-12",
		Timezone: "UTC",
	})
	require.NoError(t, err)
	require.NoError(t, database.StartUsageCacheBackfill(ctx))
	require.NoError(t, database.WaitUsageCacheBackfill(ctx))

	// Enforce SQLite's historical 999 bind-variable cap so a fixed batch size
	// of 900 plus 26 source-root predicates (> 100 filter args) fails with
	// "too many SQL variables".
	forceReaderVarLimit(t, database, 999)

	got, err := database.GetDailyUsage(ctx, UsageFilter{
		From:             "2026-08-12",
		To:               "2026-08-12",
		Timezone:         "UTC",
		Breakdowns:       true,
		BranchBreakdowns: true,
		SourceRoots:      roots,
	})
	require.NoError(t, err)
	assert.Equal(t, numSessions*10, got.Totals.InputTokens)
	assert.Equal(t, numSessions, got.SessionCounts.Total)

	// Verify CountSessionsBySourceGroups also chunks safely under the 999 cap
	// when groups carry multiple directories (6 SQLite bind args per dir).
	groups := make([]SourceRootGroup, 0, 100)
	for i := range 100 {
		dir := "/profiles/home-" + strconv.Itoa(i) + "/sessions"
		arch := "/profiles/home-" + strconv.Itoa(i) + "/archived_sessions"
		groups = append(groups, SourceRootGroup{
			Agent: "codex",
			Path:  "/profiles/home-" + strconv.Itoa(i),
			Dirs:  []string{dir, arch},
		})
	}
	counts, err := database.CountSessionsBySourceGroups(ctx, groups, false, true)
	require.NoError(t, err)
	require.Len(t, counts, 100)
	totalCounted := 0
	for _, c := range counts {
		totalCounted += c.SessionCount
	}
	assert.Equal(t, numSessions, totalCounted)
}
