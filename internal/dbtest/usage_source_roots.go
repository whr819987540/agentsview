package dbtest

import (
	"encoding/json/jsontext"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/db"
	"go.kenn.io/agentsview/internal/money"
)

// UsageSourceRootsFixtureSession describes one seeded session and its token
// usage for cross-backend source-directory parity tests.
type UsageSourceRootsFixtureSession struct {
	Session     db.Session
	Messages    []db.Message
	InputTokens int
}

// UsageSourceRootsModel is the deterministic model name seeded by
// SeedUsageSourceRoots across SQLite, PostgreSQL, and ClickHouse.
const UsageSourceRootsModel = "test-source-roots-model"

// UsageSourceRootsPricing returns the model pricing rows required by
// SeedUsageSourceRoots.
func UsageSourceRootsPricing() []db.ModelPricing {
	return []db.ModelPricing{{
		ModelPattern:  UsageSourceRootsModel,
		InputPerMTok:  money.Money{Microdollars: 3_000_000},
		OutputPerMTok: money.Money{Microdollars: 15_000_000},
	}}
}

// UsageSourceRootsFixtures returns the canonical multi-root fixture covering
// sibling prefix boundaries, multi-directory homes, virtual DB containers
// (<db>#<id>), cross-OS Windows/POSIX paths, and visibility flags.
func UsageSourceRootsFixtures() []UsageSourceRootsFixtureSession {
	const ts = "2026-08-15T10:00:00Z"
	makeRow := func(id, agent, branch, path string, inputTokens, userMsgs int, automated bool, relType string) UsageSourceRootsFixtureSession {
		sess := db.Session{
			ID:               id,
			Project:          "sr-demo",
			Machine:          "sr-host",
			Agent:            agent,
			GitBranch:        branch,
			FilePath:         new(path),
			CreatedAt:        ts,
			StartedAt:        new(ts),
			EndedAt:          new(ts),
			MessageCount:     2,
			UserMessageCount: userMsgs,
			IsAutomated:      automated,
			RelationshipType: relType,
		}
		msgs := []db.Message{
			{
				SessionID:     id,
				Ordinal:       0,
				Role:          "user",
				Content:       "hi",
				ContentLength: 2,
				Timestamp:     ts,
			},
			{
				SessionID:     id,
				Ordinal:       1,
				Role:          "assistant",
				Content:       "ok",
				ContentLength: 2,
				Timestamp:     ts,
				Model:         UsageSourceRootsModel,
				TokenUsage:    jsontext.Value(`{"input_tokens":` + strconv.Itoa(inputTokens) + `,"output_tokens":10}`),
			},
		}
		return UsageSourceRootsFixtureSession{
			Session:     sess,
			Messages:    msgs,
			InputTokens: inputTokens,
		}
	}
	return []UsageSourceRootsFixtureSession{
		makeRow("sr-agy-1", "antigravity-cli", "feat/acc1", "/profiles/acc1/conversations/s1.db", 100, 2, false, ""),
		makeRow("sr-agy-1-oneshot", "antigravity-cli", "feat/acc1", "/profiles/acc1/conversations/s2.db", 50, 1, false, ""),
		makeRow("sr-agy-1-auto", "antigravity-cli", "feat/acc1", "/profiles/acc1/conversations/s3.db", 40, 1, true, ""),
		makeRow("sr-agy-1-sub", "antigravity-cli", "feat/acc1", "/profiles/acc1/conversations/s4.db", 30, 2, false, "subagent"),
		makeRow("sr-agy-10", "antigravity-cli", "feat/acc10", "/profiles/acc10/conversations/s10.db", 150, 2, false, ""),
		makeRow("sr-codex-live", "codex", "main", "/codex-a/sessions/2026/s1.jsonl", 200, 2, false, ""),
		makeRow("sr-codex-arch", "codex", "release/v1", "/codex-a/archived_sessions/s2.jsonl", 400, 2, false, ""),
		makeRow("sr-hermes-db", "hermes", "feat/hermes", "/profiles/work/.hermes/state.db#sess-1", 110, 2, false, ""),
		makeRow("sr-hermes-lookalike", "hermes", "feat/other", "/profiles/work/.hermes/state.db2#sess-2", 777, 2, false, ""),
		makeRow("sr-crush-db", "crush", "feat/crush", "/workspace/.crush/crush.db#sess-3", 140, 2, false, ""),
		makeRow("sr-win-codex", "codex", "feat/win", `C:\profiles\work\.codex-work\sessions\rollout-1.jsonl`, 210, 2, false, ""),
		makeRow("sr-win-codex2", "codex", "feat/win2", `C:\profiles\work\.codex-work2\sessions\rollout-2.jsonl`, 220, 2, false, ""),
	}
}

// SeedUsageSourceRoots writes UsageSourceRootsPricing and
// UsageSourceRootsFixtures into a SQLite archive.
func SeedUsageSourceRoots(t *testing.T, d *db.DB) {
	t.Helper()
	ctx := t.Context()
	require.NoError(t, d.UpsertModelPricing(UsageSourceRootsPricing()))
	for _, row := range UsageSourceRootsFixtures() {
		require.NoError(t, d.UpsertSession(ctx, row.Session))
		require.NoError(t, d.InsertMessages(ctx, row.Messages))
	}
}

// AssertUsageSourceRoots verifies CountSessionsBySourceGroups and
// UsageFilter.SourceRoots parity across SQLite, PostgreSQL (Store and
// HostedStore), and ClickHouse.
func AssertUsageSourceRoots(t *testing.T, store db.Store) {
	t.Helper()
	ctx := t.Context()

	groups := []db.SourceRootGroup{
		{Agent: "antigravity-cli", Path: "/profiles/acc1", Dirs: []string{"/profiles/acc1"}},
		{Agent: "codex", Path: "/codex-a", Dirs: []string{"/codex-a/sessions", "/codex-a/archived_sessions"}},
		{Agent: "hermes", Path: "/profiles/work/.hermes/sessions", Dirs: []string{"/profiles/work/.hermes/sessions", "/profiles/work/.hermes/state.db"}},
		{Agent: "crush", Path: "/workspace/.crush/crush.db", Dirs: []string{"/workspace/.crush/crush.db"}},
		{Agent: "codex", Path: `C:\profiles\work\.codex-work`, Dirs: []string{`C:\profiles\work\.codex-work\sessions`}},
		{Agent: "claude", Path: "/empty", Dirs: []string{"/empty/projects"}},
	}

	t.Run("count groups default visibility", func(t *testing.T) {
		got, err := store.CountSessionsBySourceGroups(ctx, groups, false, true)
		require.NoError(t, err)
		assert.Equal(t, []db.SourceRootCount{
			{Agent: "antigravity-cli", Path: "/profiles/acc1", SessionCount: 2},
			{Agent: "codex", Path: "/codex-a", SessionCount: 2},
			{Agent: "hermes", Path: "/profiles/work/.hermes/sessions", SessionCount: 1},
			{Agent: "crush", Path: "/workspace/.crush/crush.db", SessionCount: 1},
			{Agent: "codex", Path: `C:\profiles\work\.codex-work`, SessionCount: 1},
			{Agent: "claude", Path: "/empty", SessionCount: 0},
		}, got)
	})

	t.Run("count groups exclude one-shot", func(t *testing.T) {
		got, err := store.CountSessionsBySourceGroups(ctx, groups, true, true)
		require.NoError(t, err)
		assert.Equal(t, 1, got[0].SessionCount)
		assert.Equal(t, 2, got[1].SessionCount)
		assert.Equal(t, 1, got[2].SessionCount)
	})

	t.Run("count groups include automated", func(t *testing.T) {
		got, err := store.CountSessionsBySourceGroups(ctx, groups, false, false)
		require.NoError(t, err)
		assert.Equal(t, 3, got[0].SessionCount)
	})

	base := db.UsageFilter{
		From:             "2026-08-15",
		To:               "2026-08-15",
		Timezone:         "UTC",
		ExcludeAutomated: true,
		Breakdowns:       true,
		BranchBreakdowns: true,
	}

	for _, tc := range []struct {
		name         string
		roots        []db.SessionSourceRoot
		wantInput    int
		wantSessions int
		wantBranches []string
		wantTopIDs   []string
	}{
		{
			name:         "posix prefix boundary excludes acc10 and automated",
			roots:        []db.SessionSourceRoot{{Agent: "antigravity-cli", Path: "/profiles/acc1"}},
			wantInput:    100 + 50 + 30,
			wantSessions: 3,
			wantBranches: []string{"feat/acc1"},
			wantTopIDs:   []string{"sr-agy-1", "sr-agy-1-oneshot", "sr-agy-1-sub"},
		},
		{
			name: "multi-dir codex home",
			roots: []db.SessionSourceRoot{
				{Agent: "codex", Path: "/codex-a/sessions"},
				{Agent: "codex", Path: "/codex-a/archived_sessions"},
			},
			wantInput:    600,
			wantSessions: 2,
			wantBranches: []string{"main", "release/v1"},
			wantTopIDs:   []string{"sr-codex-arch", "sr-codex-live"},
		},
		{
			name: "hermes sessions + sibling state.db virtual container",
			roots: []db.SessionSourceRoot{
				{Agent: "hermes", Path: "/profiles/work/.hermes/sessions"},
				{Agent: "hermes", Path: "/profiles/work/.hermes/state.db"},
			},
			wantInput:    110,
			wantSessions: 1,
			wantBranches: []string{"feat/hermes"},
			wantTopIDs:   []string{"sr-hermes-db"},
		},
		{
			name:         "crush RootDBFile virtual container",
			roots:        []db.SessionSourceRoot{{Agent: "crush", Path: "/workspace/.crush/crush.db"}},
			wantInput:    140,
			wantSessions: 1,
			wantBranches: []string{"feat/crush"},
			wantTopIDs:   []string{"sr-crush-db"},
		},
		{
			name:         "windows drive path boundary excludes codex-work2",
			roots:        []db.SessionSourceRoot{{Agent: "codex", Path: `C:\profiles\work\.codex-work\sessions`}},
			wantInput:    210,
			wantSessions: 1,
			wantBranches: []string{"feat/win"},
			wantTopIDs:   []string{"sr-win-codex"},
		},
	} {
		t.Run("usage/"+tc.name, func(t *testing.T) {
			f := base
			f.SourceRoots = tc.roots

			daily, err := store.GetDailyUsage(ctx, f)
			require.NoError(t, err)
			assert.Equal(t, tc.wantInput, daily.Totals.InputTokens)
			assert.Equal(t, tc.wantSessions, daily.SessionCounts.Total)
			require.Len(t, daily.Daily, 1)
			gotBranches := make([]string, 0, len(daily.Daily[0].BranchBreakdowns))
			for _, bb := range daily.Daily[0].BranchBreakdowns {
				gotBranches = append(gotBranches, bb.Branch)
			}
			assert.ElementsMatch(t, tc.wantBranches, gotBranches)

			hourly, err := store.GetHourlyUsage(ctx, f)
			require.NoError(t, err)
			assert.Equal(t, tc.wantInput, hourly.Totals.InputTokens)

			top, err := store.GetTopSessionsByCost(ctx, f, 10)
			require.NoError(t, err)
			gotTopIDs := make([]string, 0, len(top))
			for _, entry := range top {
				gotTopIDs = append(gotTopIDs, entry.SessionID)
			}
			assert.ElementsMatch(t, tc.wantTopIDs, gotTopIDs)
		})
	}
}
