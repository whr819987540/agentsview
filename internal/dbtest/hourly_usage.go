package dbtest

import (
	"encoding/json/jsontext"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/db"
	"go.kenn.io/agentsview/internal/money"
)

// SeedHourlyUsageSessions populates pricing, sessions, and messages spanning
// multiple local hours across a two-day Asia/Shanghai window, including a
// Claude duplicate snapshot and an out-of-window message right before local
// midnight.
func SeedHourlyUsageSessions(t *testing.T, d *db.DB) {
	t.Helper()
	ctx := t.Context()

	require.NoError(t, d.UpsertModelPricing([]db.ModelPricing{
		{
			ModelPattern:  "test-model-a",
			InputPerMTok:  money.Money{Microdollars: 3_000_000},
			OutputPerMTok: money.Money{Microdollars: 15_000_000},
		},
		{
			ModelPattern:  "test-model-b",
			InputPerMTok:  money.Money{Microdollars: 2_000_000},
			OutputPerMTok: money.Money{Microdollars: 10_000_000},
		},
	}))

	s1Start := "2026-12-09T16:15:00Z" // 2026-12-10 00:15 +08:00
	s2Start := "2026-12-10T01:10:00Z" // 2026-12-10 09:10 +08:00
	sOutStart := "2026-12-09T15:55:00Z"

	require.NoError(t, d.UpsertSession(ctx, db.Session{
		ID: "hourly-alpha", Project: "alpha", Agent: "claude",
		Machine: "host-a", StartedAt: &s1Start, UserMessageCount: 2,
	}))
	require.NoError(t, d.UpsertSession(ctx, db.Session{
		ID: "hourly-beta", Project: "beta", Agent: "codex",
		Machine: "host-b", StartedAt: &s2Start, UserMessageCount: 2,
	}))
	require.NoError(t, d.UpsertSession(ctx, db.Session{
		ID: "hourly-outside", Project: "alpha", Agent: "claude",
		Machine: "host-a", StartedAt: &sOutStart, UserMessageCount: 2,
	}))

	require.NoError(t, d.InsertMessages(ctx, []db.Message{
		{
			SessionID: "hourly-alpha", Ordinal: 0, Role: "assistant",
			Timestamp: "2026-12-09T16:15:00Z", Model: "test-model-a",
			TokenUsage:      jsontext.Value(`{"input_tokens":1000,"output_tokens":100}`),
			ClaudeMessageID: "h-msg-1", ClaudeRequestID: "h-req-1",
		},
		{
			SessionID: "hourly-alpha", Ordinal: 1, Role: "assistant",
			Timestamp: "2026-12-09T16:20:00Z", Model: "test-model-a",
			TokenUsage:      jsontext.Value(`{"input_tokens":1000,"output_tokens":500}`),
			ClaudeMessageID: "h-msg-1", ClaudeRequestID: "h-req-1",
		},
		{
			SessionID: "hourly-alpha", Ordinal: 2, Role: "assistant",
			Timestamp: "2026-12-10T01:40:00Z", Model: "test-model-a",
			TokenUsage: jsontext.Value(`{"input_tokens":2000,"output_tokens":200}`),
		},
		{
			SessionID: "hourly-beta", Ordinal: 0, Role: "assistant",
			Timestamp: "2026-12-10T01:10:00Z", Model: "test-model-b",
			TokenUsage: jsontext.Value(`{"input_tokens":5000,"output_tokens":400}`),
		},
		{
			SessionID: "hourly-outside", Ordinal: 0, Role: "assistant",
			Timestamp: "2026-12-09T15:55:00Z", Model: "test-model-a",
			TokenUsage: jsontext.Value(`{"input_tokens":9999,"output_tokens":999}`),
		},
	}))
}

// AssertHourlyUsageParity verifies the hourly usage contract against a store
// seeded with SeedHourlyUsageSessions.
func AssertHourlyUsageParity(t *testing.T, store db.Store) {
	t.Helper()
	ctx := t.Context()

	filter := db.UsageFilter{
		From:       "2026-12-10",
		To:         "2026-12-11",
		Timezone:   "Asia/Shanghai",
		Breakdowns: true,
	}
	hourly, err := store.GetHourlyUsage(ctx, filter)
	require.NoError(t, err)
	daily, err := store.GetDailyUsage(ctx, filter)
	require.NoError(t, err)

	assert.Equal(t, "2026-12-10", hourly.From)
	assert.Equal(t, "2026-12-11", hourly.To)
	assert.Equal(t, "Asia/Shanghai", hourly.Timezone)
	assert.Equal(t, "2026-12-09T16:00:00Z", hourly.Start)
	assert.Equal(t, "2026-12-11T16:00:00Z", hourly.End)
	assert.Equal(t, daily.Totals, hourly.Totals)

	require.Len(t, hourly.Hourly, 2)
	assert.Equal(t, "2026-12-09T16:00:00Z", hourly.Hourly[0].Hour)
	assert.Equal(t, 1000, hourly.Hourly[0].InputTokens)
	assert.Equal(t, 500, hourly.Hourly[0].OutputTokens)
	assert.Equal(t, int64(10_500), hourly.Hourly[0].TotalCost.Microdollars)

	assert.Equal(t, "2026-12-10T01:00:00Z", hourly.Hourly[1].Hour)
	assert.Equal(t, 7000, hourly.Hourly[1].InputTokens)
	assert.Equal(t, 600, hourly.Hourly[1].OutputTokens)
	assert.Equal(t, int64(23_000), hourly.Hourly[1].TotalCost.Microdollars)
	require.Len(t, hourly.Hourly[1].ProjectBreakdowns, 2)
	require.Len(t, hourly.Hourly[1].AgentBreakdowns, 2)
	require.Len(t, hourly.Hourly[1].ModelBreakdowns, 2)

	// Filtering by agent narrows hourly buckets consistently.
	codexOnly := filter
	codexOnly.Agent = "codex"
	filtered, err := store.GetHourlyUsage(ctx, codexOnly)
	require.NoError(t, err)
	require.Len(t, filtered.Hourly, 1)
	assert.Equal(t, "2026-12-10T01:00:00Z", filtered.Hourly[0].Hour)
	assert.Equal(t, int64(14_000), filtered.Totals.TotalCost.Microdollars)

	// Range exceeding 31 days is rejected.
	tooWide := filter
	tooWide.From = "2026-11-01"
	_, err = store.GetHourlyUsage(ctx, tooWide)
	require.ErrorContains(t, err, "at most 31 days")
}
