//go:build fts5

package db

import (
	"encoding/json/jsontext"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/money"
)

func TestHourlyUsageWindow(t *testing.T) {
	t.Parallel()

	shanghai, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	losAngeles, err := time.LoadLocation("America/Los_Angeles")
	require.NoError(t, err)
	kolkata, err := time.LoadLocation("Asia/Kolkata")
	require.NoError(t, err)
	// Santiago skips 00:00-01:00 on 2026-09-06 and Beirut on 2026-03-29.
	// Go resolves the missing midnight an hour early in Santiago and at
	// 01:00 in Beirut, so the two zones shift a naive window in opposite
	// directions.
	santiago, err := time.LoadLocation("America/Santiago")
	require.NoError(t, err)
	beirut, err := time.LoadLocation("Asia/Beirut")
	require.NoError(t, err)

	tests := []struct {
		name      string
		from, to  string
		loc       *time.Location
		wantStart string
		wantEnd   string
		wantDays  int
		wantHours int
		wantErr   string
	}{
		{
			name:      "single UTC day",
			from:      "2026-12-10",
			to:        "2026-12-10",
			loc:       time.UTC,
			wantStart: "2026-12-10T00:00:00Z",
			wantEnd:   "2026-12-11T00:00:00Z",
			wantDays:  1,
			wantHours: 24,
		},
		{
			name:      "two Shanghai days",
			from:      "2026-12-10",
			to:        "2026-12-11",
			loc:       shanghai,
			wantStart: "2026-12-09T16:00:00Z",
			wantEnd:   "2026-12-11T16:00:00Z",
			wantDays:  2,
			wantHours: 48,
		},
		{
			name:      "DST spring forward day has 23 hours",
			from:      "2026-03-08",
			to:        "2026-03-08",
			loc:       losAngeles,
			wantStart: "2026-03-08T08:00:00Z",
			wantEnd:   "2026-03-09T07:00:00Z",
			wantDays:  1,
			wantHours: 23,
		},
		{
			name:      "DST fall back day has 25 hours",
			from:      "2026-11-01",
			to:        "2026-11-01",
			loc:       losAngeles,
			wantStart: "2026-11-01T07:00:00Z",
			wantEnd:   "2026-11-02T08:00:00Z",
			wantDays:  1,
			wantHours: 25,
		},
		{
			name:      "skipped midnight starts at 01:00 in Santiago",
			from:      "2026-09-06",
			to:        "2026-09-06",
			loc:       santiago,
			wantStart: "2026-09-06T04:00:00Z",
			wantEnd:   "2026-09-07T03:00:00Z",
			wantDays:  1,
			wantHours: 23,
		},
		{
			name:      "day before a skipped midnight keeps its last hour in Santiago",
			from:      "2026-09-05",
			to:        "2026-09-05",
			loc:       santiago,
			wantStart: "2026-09-05T04:00:00Z",
			wantEnd:   "2026-09-06T04:00:00Z",
			wantDays:  1,
			wantHours: 24,
		},
		{
			name:      "skipped midnight ends at the next midnight in Beirut",
			from:      "2026-03-29",
			to:        "2026-03-29",
			loc:       beirut,
			wantStart: "2026-03-28T22:00:00Z",
			wantEnd:   "2026-03-29T21:00:00Z",
			wantDays:  1,
			wantHours: 23,
		},
		{
			name:      "31 calendar days from a skipped midnight allowed",
			from:      "2026-09-06",
			to:        "2026-10-06",
			loc:       santiago,
			wantStart: "2026-09-06T04:00:00Z",
			wantEnd:   "2026-10-07T03:00:00Z",
			wantDays:  31,
			wantHours: 31*24 - 1,
		},
		{
			name:    "32 calendar days across a skipped midnight rejected",
			from:    "2026-09-05",
			to:      "2026-10-06",
			loc:     santiago,
			wantErr: "at most 31 days",
		},
		{
			name:      "half-hour timezone anchors at local midnight",
			from:      "2026-12-10",
			to:        "2026-12-10",
			loc:       kolkata,
			wantStart: "2026-12-09T18:30:00Z",
			wantEnd:   "2026-12-10T18:30:00Z",
			wantDays:  1,
			wantHours: 24,
		},
		{
			name:      "maximum 31-day span allowed",
			from:      "2026-12-01",
			to:        "2026-12-31",
			loc:       time.UTC,
			wantStart: "2026-12-01T00:00:00Z",
			wantEnd:   "2027-01-01T00:00:00Z",
			wantDays:  31,
			wantHours: 31 * 24,
		},
		{
			name:    "32-day span rejected",
			from:    "2026-11-30",
			to:      "2026-12-31",
			loc:     time.UTC,
			wantErr: "at most 31 days",
		},
		{
			name:    "empty bounds rejected",
			from:    "",
			to:      "2026-12-10",
			loc:     time.UTC,
			wantErr: "requires from and to",
		},
		{
			name:    "reversed bounds rejected",
			from:    "2026-12-11",
			to:      "2026-12-10",
			loc:     time.UTC,
			wantErr: "from must not be after to",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			start, end, days, err := HourlyUsageWindow(tc.from, tc.to, tc.loc)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantStart, start.Format(time.RFC3339))
			assert.Equal(t, tc.wantEnd, end.Format(time.RFC3339))
			assert.Equal(t, tc.wantDays, days)
			assert.Equal(t, tc.wantHours, int(end.Sub(start)/time.Hour))
		})
	}
}

// hourlyBucketForTimestamp maps a stored timestamp to its bucket the way the
// SQLite reader does and formats the bucket's start.
func hourlyBucketForTimestamp(ts string, loc *time.Location, start, end time.Time) (string, bool) {
	instant, ok := hourlyUsageInstant(ts, loc)
	if !ok {
		return "", false
	}
	bucket, ok := HourlyBucketForTime(instant, start, end)
	return bucket.Format(time.RFC3339), ok
}

func TestHourlyBucketForTimestamp(t *testing.T) {
	t.Parallel()

	losAngeles, err := time.LoadLocation("America/Los_Angeles")
	require.NoError(t, err)
	kolkata, err := time.LoadLocation("Asia/Kolkata")
	require.NoError(t, err)

	fallStart, fallEnd, _, err := HourlyUsageWindow("2026-11-01", "2026-11-01", losAngeles)
	require.NoError(t, err)

	// Two distinct 1:30 AM local instants on fall-back day must map to distinct buckets.
	b1, ok := hourlyBucketForTimestamp("2026-11-01T01:30:00-07:00", losAngeles, fallStart, fallEnd)
	require.True(t, ok)
	assert.Equal(t, "2026-11-01T08:00:00Z", b1)

	b2, ok := hourlyBucketForTimestamp("2026-11-01T01:30:00-08:00", losAngeles, fallStart, fallEnd)
	require.True(t, ok)
	assert.Equal(t, "2026-11-01T09:00:00Z", b2)

	// Half-hour timezone aligns buckets to :30 UTC (local :00).
	kolStart, kolEnd, _, err := HourlyUsageWindow("2026-12-10", "2026-12-10", kolkata)
	require.NoError(t, err)
	k1, ok := hourlyBucketForTimestamp("2026-12-09T19:15:00Z", kolkata, kolStart, kolEnd)
	require.True(t, ok)
	assert.Equal(t, "2026-12-09T18:30:00Z", k1)

	k2, ok := hourlyBucketForTimestamp("2026-12-09T19:45:00Z", kolkata, kolStart, kolEnd)
	require.True(t, ok)
	assert.Equal(t, "2026-12-09T19:30:00Z", k2)

	// Out-of-range instants return false.
	_, ok = hourlyBucketForTimestamp("2026-12-09T18:29:59Z", kolkata, kolStart, kolEnd)
	assert.False(t, ok)
	_, ok = hourlyBucketForTimestamp("2026-12-10T18:30:00Z", kolkata, kolStart, kolEnd)
	assert.False(t, ok)

	// Date-only fallback lands at local midnight.
	d1, ok := hourlyBucketForTimestamp("2026-12-10", kolkata, kolStart, kolEnd)
	require.True(t, ok)
	assert.Equal(t, "2026-12-09T18:30:00Z", d1)

	// When daylight saving time skips local midnight, a date-only value
	// lands in the first hour that date has (01:00 local), not in the
	// previous day.
	santiago, err := time.LoadLocation("America/Santiago")
	require.NoError(t, err)
	gapStart, gapEnd, _, err := HourlyUsageWindow("2026-09-06", "2026-09-06", santiago)
	require.NoError(t, err)
	g1, ok := hourlyBucketForTimestamp("2026-09-06", santiago, gapStart, gapEnd)
	require.True(t, ok)
	assert.Equal(t, "2026-09-06T04:00:00Z", g1)
}

func TestGetHourlyUsageBucketsBreakdownsAndDailyParity(t *testing.T) {
	t.Parallel()

	d := testDB(t)
	ctx := t.Context()

	require.NoError(t, d.UpsertModelPricing([]ModelPricing{
		{
			ModelPattern:         "test-model-a",
			InputPerMTok:         money.Money{Microdollars: 3_000_000},
			OutputPerMTok:        money.Money{Microdollars: 15_000_000},
			CacheCreationPerMTok: money.Money{Microdollars: 3_750_000},
			CacheReadPerMTok:     money.Money{Microdollars: 300_000},
		},
		{
			ModelPattern:  "test-model-b",
			InputPerMTok:  money.Money{Microdollars: 2_000_000},
			OutputPerMTok: money.Money{Microdollars: 10_000_000},
		},
	}))

	s1Start := "2026-12-09T16:15:00Z"   // 2026-12-10 00:15 +08:00
	s2Start := "2026-12-10T01:10:00Z"   // 2026-12-10 09:10 +08:00
	sOutStart := "2026-12-09T15:55:00Z" // 2026-12-09 23:55 +08:00 (before window)

	require.NoError(t, d.UpsertSession(ctx, Session{
		ID: "s-alpha", Project: "alpha", Agent: "claude",
		Machine: "host-a", StartedAt: &s1Start, UserMessageCount: 2,
	}))
	require.NoError(t, d.UpsertSession(ctx, Session{
		ID: "s-beta", Project: "beta", Agent: "codex",
		Machine: "host-b", StartedAt: &s2Start, UserMessageCount: 2,
	}))
	require.NoError(t, d.UpsertSession(ctx, Session{
		ID: "s-outside", Project: "alpha", Agent: "claude",
		Machine: "host-a", StartedAt: &sOutStart, UserMessageCount: 2,
	}))

	// Include a Claude duplicate snapshot in s-alpha to verify deduplication.
	require.NoError(t, d.InsertMessages(ctx, []Message{
		{
			SessionID: "s-alpha", Ordinal: 0, Role: "assistant",
			Timestamp: "2026-12-09T16:15:00Z", Model: "test-model-a",
			TokenUsage:      jsontext.Value(`{"input_tokens":1000,"output_tokens":100}`),
			ClaudeMessageID: "msg-dup", ClaudeRequestID: "req-dup",
		},
		{
			SessionID: "s-alpha", Ordinal: 1, Role: "assistant",
			Timestamp: "2026-12-09T16:20:00Z", Model: "test-model-a",
			TokenUsage:      jsontext.Value(`{"input_tokens":1000,"output_tokens":500}`),
			ClaudeMessageID: "msg-dup", ClaudeRequestID: "req-dup",
		},
		{
			SessionID: "s-alpha", Ordinal: 2, Role: "assistant",
			Timestamp: "2026-12-10T01:40:00Z", Model: "test-model-a",
			TokenUsage: jsontext.Value(`{"input_tokens":2000,"output_tokens":200}`),
		},
		{
			SessionID: "s-beta", Ordinal: 0, Role: "assistant",
			Timestamp: "2026-12-10T01:10:00Z", Model: "test-model-b",
			TokenUsage: jsontext.Value(`{"input_tokens":5000,"output_tokens":400}`),
		},
		{
			SessionID: "s-outside", Ordinal: 0, Role: "assistant",
			Timestamp: "2026-12-09T15:55:00Z", Model: "test-model-a",
			TokenUsage: jsontext.Value(`{"input_tokens":9999,"output_tokens":999}`),
		},
	}))

	filter := UsageFilter{
		From:       "2026-12-10",
		To:         "2026-12-11",
		Timezone:   "Asia/Shanghai",
		Breakdowns: true,
	}
	hourly, err := d.GetHourlyUsage(ctx, filter)
	require.NoError(t, err)
	daily, err := d.GetDailyUsage(ctx, filter)
	require.NoError(t, err)

	assert.Equal(t, "2026-12-10", hourly.From)
	assert.Equal(t, "2026-12-11", hourly.To)
	assert.Equal(t, "Asia/Shanghai", hourly.Timezone)
	assert.Equal(t, "2026-12-09T16:00:00Z", hourly.Start)
	assert.Equal(t, "2026-12-11T16:00:00Z", hourly.End)

	// Exact parity between hourly totals and daily totals.
	assert.Equal(t, daily.Totals, hourly.Totals)

	// Two populated hours: 00:00+08 (16:00Z) and 09:00+08 (01:00Z).
	require.Len(t, hourly.Hourly, 2)

	h0 := hourly.Hourly[0]
	assert.Equal(t, "2026-12-09T16:00:00Z", h0.Hour)
	// Deduplicated Claude snapshot keeps output=500 (not 100+500).
	assert.Equal(t, 1000, h0.InputTokens)
	assert.Equal(t, 500, h0.OutputTokens)
	assert.Equal(t, int64(10_500), h0.TotalCost.Microdollars)
	require.Len(t, h0.ProjectBreakdowns, 1)
	assert.Equal(t, "alpha", h0.ProjectBreakdowns[0].Project)
	assert.NotEmpty(t, h0.ProjectBreakdowns[0].ProjectKey)

	h1 := hourly.Hourly[1]
	assert.Equal(t, "2026-12-10T01:00:00Z", h1.Hour)
	assert.Equal(t, 7000, h1.InputTokens)
	assert.Equal(t, 600, h1.OutputTokens)
	assert.Equal(t, int64(23_000), h1.TotalCost.Microdollars)
	require.Len(t, h1.ProjectBreakdowns, 2)
	require.Len(t, h1.AgentBreakdowns, 2)
	require.Len(t, h1.ModelBreakdowns, 2)

	// Adding a new message invalidates the kept hourly cache via usage change revision.
	require.NoError(t, d.InsertMessages(ctx, []Message{
		{
			SessionID: "s-beta", Ordinal: 1, Role: "assistant",
			Timestamp: "2026-12-10T18:25:00Z", Model: "test-model-b",
			TokenUsage: jsontext.Value(`{"input_tokens":1000,"output_tokens":100}`),
		},
	}))
	updated, err := d.GetHourlyUsage(ctx, filter)
	require.NoError(t, err)
	require.Len(t, updated.Hourly, 3)
	assert.Equal(t, "2026-12-10T18:00:00Z", updated.Hourly[2].Hour)
	assert.Equal(t, int64(3_000), updated.Hourly[2].TotalCost.Microdollars)
}

func seedHourlyUsageArchive(t *testing.T, database *DB) {
	t.Helper()
	require.NoError(t, database.UpsertModelPricing([]ModelPricing{
		{
			ModelPattern:           "hourly-model-a",
			InputPerMTok:           money.Money{Microdollars: 3_000_000},
			OutputPerMTok:          money.Money{Microdollars: 15_000_000},
			CacheCreationPerMTok:   money.Money{Microdollars: 3_750_000},
			CacheCreation1hPerMTok: money.Money{Microdollars: 6_000_000},
			CacheReadPerMTok:       money.Money{Microdollars: 300_000},
		},
		{
			ModelPattern:  "hourly-model-b",
			InputPerMTok:  money.Money{Microdollars: 1_000_000},
			OutputPerMTok: money.Money{Microdollars: 4_000_000},
		},
	}))

	s1Start := "2026-08-10T09:00:00Z"
	s2Start := "2026-08-10T09:30:00Z"
	s3Start := "2026-08-10T10:00:00Z"
	s4Start := "2026-08-10T11:00:00Z"
	s5Start := "2026-08-11T08:00:00Z"
	sAutoStart := "2026-08-10T12:00:00Z"

	insertSession(t, database, "claude-primary", "proj-alpha", func(s *Session) {
		s.Agent = "claude"
		s.Machine = "machine-a"
		s.StartedAt = &s1Start
		s.UserMessageCount = 3
	})
	insertSession(t, database, "claude-fork", "proj-beta", func(s *Session) {
		s.Agent = "claude"
		s.Machine = "machine-a"
		s.StartedAt = &s2Start
		s.UserMessageCount = 2
	})
	insertSession(t, database, "codex-main", "proj-alpha", func(s *Session) {
		s.Agent = "codex"
		s.Machine = "machine-b"
		s.StartedAt = &s3Start
		s.UserMessageCount = 4
	})
	insertSession(t, database, "copilot-auth", "proj-alpha", func(s *Session) {
		s.Agent = "copilot"
		s.Machine = "machine-a"
		s.StartedAt = &s4Start
		s.UserMessageCount = 2
	})
	insertSession(t, database, "codex-day2", "proj-beta", func(s *Session) {
		s.Agent = "codex"
		s.Machine = "machine-b"
		s.StartedAt = &s5Start
		s.UserMessageCount = 1
	})
	insertSession(t, database, "claude-auto", "proj-alpha", func(s *Session) {
		s.Agent = "claude"
		s.Machine = "machine-a"
		s.StartedAt = &sAutoStart
		s.IsAutomated = true
		s.UserMessageCount = 2
	})

	require.NoError(t, database.InsertMessages(t.Context(), []Message{
		// Hour 09:00Z: claude-primary message with 5m + 1h cache write and web search.
		{
			SessionID: "claude-primary", Ordinal: 0, Role: "assistant",
			Timestamp: "2026-08-10T09:15:00Z", Model: "hourly-model-a",
			TokenUsage:      []byte(`{"input_tokens":1000,"output_tokens":500,"cache_creation_input_tokens":400,"cache_creation":{"ephemeral_1h_input_tokens":100},"cache_read_input_tokens":2000,"server_tool_use":{"web_search_requests":1}}`),
			ClaudeMessageID: "msg-1", ClaudeRequestID: "req-1",
		},
		// Cross-session Claude snapshot duplicate: claude-primary has earlier timestamp
		// (wins attribution), claude-fork has larger output_tokens (wins token payload).
		{
			SessionID: "claude-primary", Ordinal: 1, Role: "assistant",
			Timestamp: "2026-08-10T09:40:00Z", Model: "hourly-model-a",
			TokenUsage:      []byte(`{"input_tokens":500,"output_tokens":100}`),
			ClaudeMessageID: "msg-shared", ClaudeRequestID: "req-shared",
		},
		{
			SessionID: "claude-fork", Ordinal: 0, Role: "assistant",
			Timestamp: "2026-08-10T09:41:00Z", Model: "hourly-model-a",
			TokenUsage:      []byte(`{"input_tokens":500,"output_tokens":250}`),
			ClaudeMessageID: "msg-shared", ClaudeRequestID: "req-shared",
		},
		// Hour 10:00Z: codex-main.
		{
			SessionID: "codex-main", Ordinal: 0, Role: "assistant",
			Timestamp: "2026-08-10T10:20:00Z", Model: "hourly-model-b",
			TokenUsage: []byte(`{"input_tokens":2000,"output_tokens":800}`),
		},
		// Day 2 hour 08:00Z: one-shot codex session.
		{
			SessionID: "codex-day2", Ordinal: 0, Role: "assistant",
			Timestamp: "2026-08-11T08:10:00Z", Model: "hourly-model-b",
			TokenUsage: []byte(`{"input_tokens":1500,"output_tokens":300}`),
		},
		// Hour 12:00Z: automated session.
		{
			SessionID: "claude-auto", Ordinal: 0, Role: "assistant",
			Timestamp: "2026-08-10T12:05:00Z", Model: "hourly-model-a",
			TokenUsage: []byte(`{"input_tokens":800,"output_tokens":200}`),
		},
	}))

	// Copilot session with authoritative shutdown cost spanning two hours (11:00Z & 12:00Z).
	authCost := money.Money{Microdollars: 90_000}
	require.NoError(t, database.ReplaceSessionUsageEvents(t.Context(), "copilot-auth", []UsageEvent{
		{
			Source: "turn", Model: "hourly-model-b",
			InputTokens: 1000, OutputTokens: 200,
			OccurredAt: "2026-08-10T11:15:00Z", DedupKey: "copilot-turn-1",
		},
		{
			Source: "shutdown", Model: "hourly-model-b",
			InputTokens: 2000, OutputTokens: 400,
			Cost: &authCost, CostStatus: "exact", CostSource: CopilotReportedCostSource,
			OccurredAt: "2026-08-10T12:30:00Z", DedupKey: "copilot-shutdown-1",
		},
	}))

	// Cursor account usage events (interactive + headless).
	require.NoError(t, database.InsertCursorUsageEvents(t.Context(), []CursorUsageEvent{
		{
			OccurredAt: "2026-08-10T10:45:00Z", Model: "hourly-model-b",
			InputTokens: 300, OutputTokens: 100,
			Charged: money.MustParseDollars("0.15"), DedupKey: "cursor-interactive-1",
		},
		{
			OccurredAt: "2026-08-10T12:45:00Z", Model: "hourly-model-b",
			InputTokens: 400, OutputTokens: 150,
			Charged: money.MustParseDollars("0.25"), DedupKey: "cursor-headless-1",
			IsHeadless: true,
		},
	}))
}

func assertHourlyMatchesDaily(t *testing.T, daily DailyUsageResult, hourly HourlyUsageResult) {
	t.Helper()
	assert.Equal(t, daily.Totals.InputTokens, hourly.Totals.InputTokens)
	assert.Equal(t, daily.Totals.OutputTokens, hourly.Totals.OutputTokens)
	assert.Equal(t, daily.Totals.CacheCreationTokens, hourly.Totals.CacheCreationTokens)
	assert.Equal(t, daily.Totals.CacheReadTokens, hourly.Totals.CacheReadTokens)
	assert.Equal(t, daily.Totals.TotalCost, hourly.Totals.TotalCost)
	assert.Equal(t, daily.Totals.CacheSavings, hourly.Totals.CacheSavings)
	assert.InDelta(t, daily.Totals.CopilotAICredits, hourly.Totals.CopilotAICredits, 1e-12)

	type breakdownKey struct{ date, kind, name string }
	dailyTotals := make(map[string]UsageTotals)
	dailyCosts := make(map[breakdownKey]money.Money)
	for _, d := range daily.Daily {
		dailyTotals[d.Date] = UsageTotals{
			InputTokens:         d.InputTokens,
			OutputTokens:        d.OutputTokens,
			CacheCreationTokens: d.CacheCreationTokens,
			CacheReadTokens:     d.CacheReadTokens,
			TotalCost:           d.TotalCost,
		}
		for _, row := range d.AgentBreakdowns {
			dailyCosts[breakdownKey{d.Date, "agent", row.Agent}] = row.Cost
		}
		for _, row := range d.ModelBreakdowns {
			dailyCosts[breakdownKey{d.Date, "model", row.ModelName}] = row.Cost
		}
		for _, row := range d.ProjectBreakdowns {
			dailyCosts[breakdownKey{d.Date, "project", row.ProjectKey + row.Project}] = row.Cost
		}
		for _, row := range d.MachineBreakdowns {
			dailyCosts[breakdownKey{d.Date, "machine", row.MachineName}] = row.Cost
		}
	}

	hourlyTotals := make(map[string]UsageTotals)
	hourlyCosts := make(map[breakdownKey]money.Money)
	for _, h := range hourly.Hourly {
		cur := hourlyTotals[h.Date]
		cur.InputTokens += h.InputTokens
		cur.OutputTokens += h.OutputTokens
		cur.CacheCreationTokens += h.CacheCreationTokens
		cur.CacheReadTokens += h.CacheReadTokens
		var err error
		cur.TotalCost, err = money.Add(cur.TotalCost, h.TotalCost)
		require.NoError(t, err)
		hourlyTotals[h.Date] = cur
		add := func(kind, name string, cost money.Money) {
			k := breakdownKey{h.Date, kind, name}
			hourlyCosts[k], err = money.Add(hourlyCosts[k], cost)
			require.NoError(t, err)
		}
		for _, row := range h.AgentBreakdowns {
			add("agent", row.Agent, row.Cost)
		}
		for _, row := range h.ModelBreakdowns {
			add("model", row.ModelName, row.Cost)
		}
		for _, row := range h.ProjectBreakdowns {
			add("project", row.ProjectKey+row.Project, row.Cost)
		}
		for _, row := range h.MachineBreakdowns {
			add("machine", row.MachineName, row.Cost)
		}
	}
	assert.Equal(t, dailyTotals, hourlyTotals)
	assert.Equal(t, dailyCosts, hourlyCosts)
}

func requireHourlyMatchesDaily(t *testing.T, database *DB, f UsageFilter) HourlyUsageResult {
	t.Helper()
	daily, err := database.GetDailyUsage(t.Context(), f)
	require.NoError(t, err)
	hourly, err := database.GetHourlyUsage(t.Context(), f)
	require.NoError(t, err)
	require.NotNil(t, hourly.Hourly)
	assertHourlyMatchesDaily(t, daily, hourly)
	return hourly
}

func TestGetHourlyUsageMatchesDailyUsage(t *testing.T) {
	database := testDB(t)
	seedHourlyUsageArchive(t, database)

	cases := []struct {
		name   string
		filter UsageFilter
	}{
		{"single day all agents", UsageFilter{From: "2026-08-10", To: "2026-08-10", Timezone: "UTC", Breakdowns: true}},
		{"multi day all agents", UsageFilter{From: "2026-08-10", To: "2026-08-11", Timezone: "UTC", Breakdowns: true}},
		{"exclude automated", UsageFilter{From: "2026-08-10", To: "2026-08-11", Timezone: "UTC", ExcludeAutomated: true, Breakdowns: true}},
		{"automated only", UsageFilter{From: "2026-08-10", To: "2026-08-11", Timezone: "UTC", AutomatedScope: "automated", Breakdowns: true}},
		{"exclude one shot", UsageFilter{From: "2026-08-10", To: "2026-08-11", Timezone: "UTC", ExcludeOneShot: true, Breakdowns: true}},
		{"agent filter claude", UsageFilter{From: "2026-08-10", To: "2026-08-11", Timezone: "UTC", Agent: "claude", Breakdowns: true}},
		{"agent filter cursor", UsageFilter{From: "2026-08-10", To: "2026-08-10", Timezone: "UTC", Agent: "cursor", Breakdowns: true}},
		{"project filter drops cursor", UsageFilter{From: "2026-08-10", To: "2026-08-10", Timezone: "UTC", Project: "proj-alpha", Breakdowns: true}},
		{"model filter disables authoritative override", UsageFilter{From: "2026-08-10", To: "2026-08-10", Timezone: "UTC", Model: "hourly-model-b", Breakdowns: true}},
		{"non-journaled active_since path", UsageFilter{From: "2026-08-10", To: "2026-08-11", Timezone: "UTC", ActiveSince: "2026-08-10T09:50:00Z", Breakdowns: true}},
		{"empty day", UsageFilter{From: "2026-08-15", To: "2026-08-15", Timezone: "UTC", Breakdowns: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			requireHourlyMatchesDaily(t, database, tc.filter)
		})
	}
}

func TestGetHourlyUsageDSTAndHalfHourTimezones(t *testing.T) {
	database := testDB(t)
	require.NoError(t, database.UpsertModelPricing([]ModelPricing{
		{
			ModelPattern:  "dst-model",
			InputPerMTok:  money.Money{Microdollars: 1_000_000},
			OutputPerMTok: money.Money{Microdollars: 2_000_000},
		},
	}))
	start := "2026-03-08T00:00:00Z"
	insertSession(t, database, "dst-session", "proj-dst", func(s *Session) {
		s.Agent = "claude"
		s.StartedAt = &start
		s.UserMessageCount = 4
	})
	require.NoError(t, database.InsertMessages(t.Context(), []Message{
		// Fall-back day in America/New_York (2026-11-01):
		// 05:30Z = 01:30 EDT (-04:00), 06:30Z = 01:30 EST (-05:00).
		{
			SessionID: "dst-session", Ordinal: 0, Role: "assistant",
			Timestamp: "2026-11-01T05:30:00Z", Model: "dst-model",
			TokenUsage: []byte(`{"input_tokens":1000,"output_tokens":100}`),
		},
		{
			SessionID: "dst-session", Ordinal: 1, Role: "assistant",
			Timestamp: "2026-11-01T06:30:00Z", Model: "dst-model",
			TokenUsage: []byte(`{"input_tokens":2000,"output_tokens":200}`),
		},
		// Spring-forward day in America/New_York (2026-03-08):
		// 06:30Z = 01:30 EST (-05:00), 07:30Z = 03:30 EDT (-04:00); 02:00 is skipped.
		{
			SessionID: "dst-session", Ordinal: 2, Role: "assistant",
			Timestamp: "2026-03-08T06:30:00Z", Model: "dst-model",
			TokenUsage: []byte(`{"input_tokens":3000,"output_tokens":300}`),
		},
		{
			SessionID: "dst-session", Ordinal: 3, Role: "assistant",
			Timestamp: "2026-03-08T07:30:00Z", Model: "dst-model",
			TokenUsage: []byte(`{"input_tokens":4000,"output_tokens":400}`),
		},
		// Half-hour offset Asia/Kolkata (+05:30):
		// 2026-08-10T04:15:00Z = 2026-08-10T09:45:00+05:30.
		{
			SessionID: "dst-session", Ordinal: 4, Role: "assistant",
			Timestamp: "2026-08-10T04:15:00Z", Model: "dst-model",
			TokenUsage: []byte(`{"input_tokens":5000,"output_tokens":500}`),
		},
	}))

	t.Run("fall-back keeps both 01:00 hours distinct", func(t *testing.T) {
		hourly := requireHourlyMatchesDaily(t, database, UsageFilter{From: "2026-11-01", To: "2026-11-01", Timezone: "America/New_York", Breakdowns: true})
		require.Len(t, hourly.Hourly, 2)
		assert.Equal(t, "2026-11-01T01:00:00-04:00", hourly.Hourly[0].Start)
		assert.Equal(t, "2026-11-01T01:00:00-05:00", hourly.Hourly[0].End)
		assert.Equal(t, "2026-11-01", hourly.Hourly[0].Date)
		assert.Equal(t, 1000, hourly.Hourly[0].InputTokens)
		assert.Equal(t, "2026-11-01T01:00:00-05:00", hourly.Hourly[1].Start)
		assert.Equal(t, "2026-11-01T02:00:00-05:00", hourly.Hourly[1].End)
		assert.Equal(t, "2026-11-01", hourly.Hourly[1].Date)
		assert.Equal(t, 2000, hourly.Hourly[1].InputTokens)
	})

	t.Run("spring-forward skips nonexistent 02:00 hour", func(t *testing.T) {
		hourly := requireHourlyMatchesDaily(t, database, UsageFilter{From: "2026-03-08", To: "2026-03-08", Timezone: "America/New_York", Breakdowns: true})
		require.Len(t, hourly.Hourly, 2)
		assert.Equal(t, "2026-03-08T01:00:00-05:00", hourly.Hourly[0].Start)
		assert.Equal(t, "2026-03-08T03:00:00-04:00", hourly.Hourly[0].End)
		assert.Equal(t, "2026-03-08T03:00:00-04:00", hourly.Hourly[1].Start)
		assert.Equal(t, "2026-03-08T04:00:00-04:00", hourly.Hourly[1].End)
	})

	t.Run("half-hour timezone aligns to local clock hour", func(t *testing.T) {
		hourly := requireHourlyMatchesDaily(t, database, UsageFilter{From: "2026-08-10", To: "2026-08-10", Timezone: "Asia/Kolkata", Breakdowns: true})
		require.Len(t, hourly.Hourly, 1)
		assert.Equal(t, "2026-08-10T09:00:00+05:30", hourly.Hourly[0].Start)
		assert.Equal(t, "2026-08-10T10:00:00+05:30", hourly.Hourly[0].End)
		assert.Equal(t, "2026-08-10", hourly.Hourly[0].Date)
	})

	t.Run("30-minute DST fall-back keeps whole-hour buckets (Australia/Lord_Howe)", func(t *testing.T) {
		// On 2026-04-05 in Australia/Lord_Howe, 02:00+11:00 falls back to 01:30+10:30.
		// 2026-04-04T14:15:00Z = 2026-04-05T01:15:00+11:00
		// 2026-04-04T15:15:00Z = 2026-04-05T01:45:00+10:30
		require.NoError(t, database.InsertMessages(t.Context(), []Message{
			{SessionID: "dst-session", Ordinal: 5, Role: "assistant", Timestamp: "2026-04-04T14:15:00Z", Model: "dst-model", TokenUsage: []byte(`{"input_tokens":1100,"output_tokens":110}`)},
			{SessionID: "dst-session", Ordinal: 6, Role: "assistant", Timestamp: "2026-04-04T15:15:00Z", Model: "dst-model", TokenUsage: []byte(`{"input_tokens":2200,"output_tokens":220}`)},
		}))
		hourly := requireHourlyMatchesDaily(t, database, UsageFilter{From: "2026-04-05", To: "2026-04-05", Timezone: "Australia/Lord_Howe", Breakdowns: true})
		require.Len(t, hourly.Hourly, 2)
		assert.Equal(t, "2026-04-05T01:00:00+11:00", hourly.Hourly[0].Start)
		assert.Equal(t, "2026-04-05T01:30:00+10:30", hourly.Hourly[0].End)
		// The hourly chart steps from local midnight by exact hours, so the
		// buckets after the shift keep their length and start at half past.
		assert.Equal(t, "2026-04-05T01:30:00+10:30", hourly.Hourly[1].Start)
		assert.Equal(t, "2026-04-05T02:30:00+10:30", hourly.Hourly[1].End)
	})

	t.Run("30-minute DST spring-forward keeps whole-hour buckets (Australia/Lord_Howe)", func(t *testing.T) {
		// On 2026-10-04 in Australia/Lord_Howe, 02:00+10:30 springs forward to 02:30+11:00.
		// 2026-10-03T15:15:00Z = 2026-10-04T01:45:00+10:30
		// 2026-10-03T15:45:00Z = 2026-10-04T02:45:00+11:00
		require.NoError(t, database.InsertMessages(t.Context(), []Message{
			{SessionID: "dst-session", Ordinal: 7, Role: "assistant", Timestamp: "2026-10-03T15:15:00Z", Model: "dst-model", TokenUsage: []byte(`{"input_tokens":3300,"output_tokens":330}`)},
			{SessionID: "dst-session", Ordinal: 8, Role: "assistant", Timestamp: "2026-10-03T15:45:00Z", Model: "dst-model", TokenUsage: []byte(`{"input_tokens":4400,"output_tokens":440}`)},
		}))
		hourly := requireHourlyMatchesDaily(t, database, UsageFilter{From: "2026-10-04", To: "2026-10-04", Timezone: "Australia/Lord_Howe", Breakdowns: true})
		require.Len(t, hourly.Hourly, 2)
		assert.Equal(t, "2026-10-04T01:00:00+10:30", hourly.Hourly[0].Start)
		assert.Equal(t, "2026-10-04T02:30:00+11:00", hourly.Hourly[0].End)
		assert.Equal(t, "2026-10-04T02:30:00+11:00", hourly.Hourly[1].Start)
		assert.Equal(t, "2026-10-04T03:30:00+11:00", hourly.Hourly[1].End)
	})
}

func TestGetHourlyUsageCrossMidnightClaudeSnapshotsMatchDaily(t *testing.T) {
	database := testDB(t)
	require.NoError(t, database.UpsertModelPricing([]ModelPricing{
		{
			ModelPattern:  "midnight-model",
			InputPerMTok:  money.Money{Microdollars: 3_000_000},
			OutputPerMTok: money.Money{Microdollars: 15_000_000},
		},
	}))
	start := "2026-08-10T23:50:00Z"
	insertSession(t, database, "midnight-session", "proj-midnight", func(s *Session) {
		s.Agent = "claude"
		s.StartedAt = &start
		s.UserMessageCount = 2
	})
	require.NoError(t, database.InsertMessages(t.Context(), []Message{
		{
			SessionID: "midnight-session", Ordinal: 0, Role: "assistant",
			Timestamp: "2026-08-10T23:59:59Z", Model: "midnight-model",
			TokenUsage:      []byte(`{"input_tokens":500,"output_tokens":100}`),
			ClaudeMessageID: "msg-midnight", ClaudeRequestID: "req-midnight",
		},
		{
			SessionID: "midnight-session", Ordinal: 1, Role: "assistant",
			Timestamp: "2026-08-11T00:00:01Z", Model: "midnight-model",
			TokenUsage:      []byte(`{"input_tokens":500,"output_tokens":250}`),
			ClaudeMessageID: "msg-midnight", ClaudeRequestID: "req-midnight",
		},
	}))

	for _, tc := range []struct {
		name     string
		from, to string
	}{
		{"day 1 only retains earlier snapshot", "2026-08-10", "2026-08-10"},
		{"day 2 only retains later snapshot", "2026-08-11", "2026-08-11"},
		{"two-day span deduplicates across midnight", "2026-08-10", "2026-08-11"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hourly := requireHourlyMatchesDaily(t, database, UsageFilter{From: tc.from, To: tc.to, Timezone: "UTC", Breakdowns: true})
			assert.NotEmpty(t, hourly.Hourly)
		})
	}
}

func TestGetHourlyUsageMultiDayAuthoritativeCostParity(t *testing.T) {
	t.Parallel()
	database := testDB(t)
	require.NoError(t, database.UpsertModelPricing([]ModelPricing{
		{
			ModelPattern:  "copilot-model",
			InputPerMTok:  money.Money{Microdollars: 1_000_000},
			OutputPerMTok: money.Money{Microdollars: 3_000_000},
		},
	}))
	start := "2026-08-10T21:00:00Z"
	insertSession(t, database, "copilot-multi-day", "proj-copilot", func(s *Session) {
		s.Agent = "copilot"
		s.StartedAt = &start
		s.UserMessageCount = 3
	})
	// Non-divisible authoritative total spanning 2 days and 3 hours with
	// different positive estimated weights: daily-first allocation yields
	// 57,578 / 42,426 microdollars across the two days whereas naive flat
	// hourly allocation yields 57,577 / 42,427.
	authCost := money.Money{Microdollars: 100_004}
	require.NoError(t, database.ReplaceSessionUsageEvents(t.Context(), "copilot-multi-day", []UsageEvent{
		{
			Source: "turn", Model: "copilot-model",
			InputTokens: 333, OutputTokens: 111,
			OccurredAt: "2026-08-10T21:10:00Z", DedupKey: "c-1",
		},
		{
			Source: "turn", Model: "copilot-model",
			InputTokens: 777, OutputTokens: 222,
			OccurredAt: "2026-08-10T22:20:00Z", DedupKey: "c-2",
		},
		{
			Source: "shutdown", Model: "copilot-model",
			InputTokens: 555, OutputTokens: 333,
			Cost: &authCost, CostStatus: "exact", CostSource: CopilotReportedCostSource,
			OccurredAt: "2026-08-11T01:30:00Z", DedupKey: "c-3",
		},
	}))

	hourly := requireHourlyMatchesDaily(t, database, UsageFilter{From: "2026-08-10", To: "2026-08-11", Timezone: "UTC", Breakdowns: true})
	require.Len(t, hourly.Hourly, 3)
	assert.Equal(t, int64(57_578), hourly.Hourly[0].TotalCost.Microdollars+hourly.Hourly[1].TotalCost.Microdollars)
	assert.Equal(t, int64(42_426), hourly.Hourly[2].TotalCost.Microdollars)
}

func TestHourlyCursorFactsQuerySeeksTimestampIndex(t *testing.T) {
	t.Parallel()
	database := testDB(t)
	seedHourlyUsageArchive(t, database)
	filter := UsageFilter{From: "2026-08-10", To: "2026-08-10", Timezone: "UTC", Breakdowns: true}
	cache := warmJournaledUsage(t, database, filter)

	// Populate sqlite_stat1 with realistic multi-month account-usage row counts
	// so SQLite does not short-circuit to a full scan on the 2-row unit fixture.
	_, err := cache.writeDB().ExecContext(t.Context(), `
		UPDATE sqlite_stat1 SET stat = '50000 1 1' WHERE tbl = 'cursor_usage_facts' AND idx = 'cursor_usage_facts_timestamp';
		UPDATE sqlite_stat1 SET stat = '50000 1' WHERE tbl = 'cursor_usage_facts' AND idx = 'cursor_usage_facts_dedup_key';
		UPDATE sqlite_stat1 SET stat = '50000' WHERE tbl = 'cursor_usage_facts' AND idx IS NULL;
		ANALYZE sqlite_master;`)
	require.NoError(t, err)
	// Refresh reader connection schema/stat cache.
	_, err = cache.db.ExecContext(t.Context(), `ANALYZE sqlite_master`)
	require.NoError(t, err)

	minPadMs, maxPadMs, ok := hourlyPaddedMillisBounds("2026-08-10", "2026-08-10", time.UTC)
	require.True(t, ok)
	for _, exact := range []bool{true, false} {
		func() {
			query, args := buildHourlyCursorFactsSQL(
				usageQuerySnapshot{CursorHighWater: 100, exactAccountRevision: exact},
				minPadMs, maxPadMs, true,
			)
			rows, err := cache.db.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+query, args...)
			require.NoError(t, err)
			defer rows.Close()
			plan := strings.Join(explainQueryPlanDetails(t, rows), "\n")
			assert.Contains(t, plan, "SEARCH cursor_usage_facts USING INDEX cursor_usage_facts_timestamp")
			assert.NotContains(t, plan, "SCAN cursor_usage_facts")
		}()
	}
}

func TestHourlyWindowSessionsDetectsStaleFactRevisions(t *testing.T) {
	t.Parallel()
	database := testDB(t)
	seedHourlyUsageArchive(t, database)
	filter := UsageFilter{From: "2026-08-10", To: "2026-08-10", Timezone: "UTC", Breakdowns: true}
	cache := warmJournaledUsage(t, database, filter)

	conn, err := cache.db.Conn(t.Context())
	require.NoError(t, err)
	defer conn.Close()

	var tzID int64
	require.NoError(t, conn.QueryRowContext(t.Context(),
		`SELECT timezone_id FROM usage_rollup_installs WHERE session_id = 'claude-primary'`,
	).Scan(&tzID))

	_, ids, err := readHourlyWindowSessions(t.Context(), conn, tzID, "2026-08-10", "2026-08-10", filter, nil)
	require.NoError(t, err)
	require.Contains(t, ids, "claude-primary")

	_, err = cache.writeDB().ExecContext(t.Context(),
		`UPDATE usage_cached_sessions SET install_revision = install_revision + 1 WHERE session_id = 'claude-primary'`,
	)
	require.NoError(t, err)

	_, _, err = readHourlyWindowSessions(t.Context(), conn, tzID, "2026-08-10", "2026-08-10", filter, nil)
	require.ErrorIs(t, err, errUsageCacheSourceChanged)
}

func TestGetHourlyUsageWarmCacheActiveSinceAndTerminationFilters(t *testing.T) {
	database := testDB(t)
	require.NoError(t, database.UpsertModelPricing([]ModelPricing{
		{
			ModelPattern:  "hourly-filter-model",
			InputPerMTok:  money.Money{Microdollars: 1_000_000},
			OutputPerMTok: money.Money{Microdollars: 2_000_000},
		},
	}))

	// Session 1: active early (09:00..09:30), clean termination.
	earlyStart := "2026-08-10T09:00:00Z"
	earlyEnd := "2026-08-10T09:30:00Z"
	insertSession(t, database, "sess-early-clean", "proj-a", func(s *Session) {
		s.Agent = "claude"
		s.StartedAt = &earlyStart
		s.EndedAt = &earlyEnd
		s.TerminationStatus = new("clean")
		s.UserMessageCount = 2
	})
	insertMessages(t, database,
		Message{
			SessionID: "sess-early-clean", Ordinal: 0, Role: "assistant",
			Timestamp: "2026-08-10T09:15:00Z", Model: "hourly-filter-model",
			TokenUsage: []byte(`{"input_tokens":1000,"output_tokens":100}`),
		},
	)

	// Session 2: active later (14:00..14:30), unclean termination.
	lateStart := "2026-08-10T14:00:00Z"
	insertSession(t, database, "sess-late-open", "proj-a", func(s *Session) {
		s.Agent = "codex"
		s.StartedAt = &lateStart
		s.TerminationStatus = new("tool_call_pending")
		s.UserMessageCount = 2
	})
	insertMessages(t, database,
		Message{
			SessionID: "sess-late-open", Ordinal: 0, Role: "assistant",
			Timestamp: "2026-08-10T14:15:00Z", Model: "hourly-filter-model",
			TokenUsage: []byte(`{"input_tokens":2000,"output_tokens":300}`),
		},
	)

	// Explicitly warm journaled usage cache coverage before issuing token-kind
	// filters (active_since, termination) that rely on archive-only session columns.
	warmJournaledUsage(t, database, UsageFilter{
		From: "2026-08-10", To: "2026-08-10", Timezone: "UTC", Breakdowns: true,
	})

	t.Run("active_since excludes earlier session on warm cache", func(t *testing.T) {
		hourly := requireHourlyMatchesDaily(t, database, UsageFilter{
			From: "2026-08-10", To: "2026-08-10", Timezone: "UTC",
			ActiveSince: "2026-08-10T12:00:00Z", Breakdowns: true,
		})
		require.Len(t, hourly.Hourly, 1)
		assert.Equal(t, "2026-08-10T14:00:00Z", hourly.Hourly[0].Start)
		assert.Equal(t, 2000, hourly.Totals.InputTokens)
	})

	t.Run("termination=clean excludes open session on warm cache", func(t *testing.T) {
		hourly := requireHourlyMatchesDaily(t, database, UsageFilter{
			From: "2026-08-10", To: "2026-08-10", Timezone: "UTC",
			Termination: "clean", Breakdowns: true,
		})
		require.Len(t, hourly.Hourly, 1)
		assert.Equal(t, "2026-08-10T09:00:00Z", hourly.Hourly[0].Start)
		assert.Equal(t, 1000, hourly.Totals.InputTokens)
	})
}

func TestGetHourlyUsageWarmReadUsesCacheWithoutExtracting(t *testing.T) {
	t.Parallel()
	database := testDB(t)
	seedHourlyUsageArchive(t, database)
	filter := UsageFilter{From: "2026-08-10", To: "2026-08-10", Timezone: "UTC", Breakdowns: true}
	cache := warmJournaledUsage(t, database, filter)

	var extracted []usageSourceVersion
	cache.fill.observer.beforeExtract = func(versions []usageSourceVersion) {
		extracted = append(extracted, versions...)
	}

	got, err := database.GetHourlyUsage(t.Context(), filter)
	require.NoError(t, err)
	assert.NotEmpty(t, got.Hourly)
	assert.Empty(t, extracted, "warm hourly read must use cached facts without re-extracting from messages")
}

// Lord Howe's 30-minute shift leaves later midnights in the middle of a bucket.
// An authoritative total must still split by the local date of each row, as
// daily usage does, before it splits by hour.
func TestGetHourlyUsageSplitsAuthoritativeCostAtMidnightInsideBucket(t *testing.T) {
	t.Parallel()
	database := testDB(t)
	require.NoError(t, database.UpsertModelPricing([]ModelPricing{
		{
			ModelPattern:  "copilot-model",
			InputPerMTok:  money.Money{Microdollars: 1_000_000},
			OutputPerMTok: money.Money{Microdollars: 3_000_000},
		},
	}))
	start := "2026-04-05T13:05:00Z"
	insertSession(t, database, "copilot-midnight", "proj-copilot", func(s *Session) {
		s.Agent = "copilot"
		s.StartedAt = &start
		s.UserMessageCount = 3
	})
	authCost := money.Money{Microdollars: 100_004}
	require.NoError(t, database.ReplaceSessionUsageEvents(t.Context(), "copilot-midnight", []UsageEvent{
		{ // 2026-04-05 23:40 +10:30
			Source: "turn", Model: "copilot-model", InputTokens: 333, OutputTokens: 111,
			OccurredAt: "2026-04-05T13:10:00Z", DedupKey: "m-1",
		},
		{ // 2026-04-06 00:10 +10:30, in the same bucket
			Source: "turn", Model: "copilot-model", InputTokens: 777, OutputTokens: 222,
			OccurredAt: "2026-04-05T13:40:00Z", DedupKey: "m-2",
		},
		{ // 2026-04-06 00:40 +10:30
			Source: "shutdown", Model: "copilot-model", InputTokens: 555, OutputTokens: 333,
			Cost: &authCost, CostStatus: "exact", CostSource: CopilotReportedCostSource,
			OccurredAt: "2026-04-05T14:10:00Z", DedupKey: "m-3",
		},
	}))
	filter := UsageFilter{From: "2026-04-05", To: "2026-04-06", Timezone: "Australia/Lord_Howe", Breakdowns: true}
	daily, err := database.GetDailyUsage(t.Context(), filter)
	require.NoError(t, err)
	hourly, err := database.GetHourlyUsage(t.Context(), filter)
	require.NoError(t, err)
	assert.Equal(t, daily.Totals.TotalCost, hourly.Totals.TotalCost)
	require.Len(t, hourly.Hourly, 2)
	assert.Equal(t, "2026-04-05T13:00:00Z", hourly.Hourly[0].Hour)
	assert.Equal(t, "2026-04-05", hourly.Hourly[0].Date)
	assert.Equal(t, 1110, hourly.Hourly[0].InputTokens)
	assert.Equal(t, "2026-04-05T14:00:00Z", hourly.Hourly[1].Hour)
	assert.Equal(t, "2026-04-06", hourly.Hourly[1].Date)
	assert.Equal(t, 555, hourly.Hourly[1].InputTokens)
}

// Daily usage counts a date-only timestamp under its date, so hourly usage
// keeps it too, in the first hour of that date.
func TestGetHourlyUsageKeepsDateOnlyTimestamps(t *testing.T) {
	t.Parallel()
	database := testDB(t)
	require.NoError(t, database.UpsertModelPricing([]ModelPricing{
		{ModelPattern: "date-model", InputPerMTok: money.Money{Microdollars: 1_000_000}},
	}))
	insertSession(t, database, "date-only", "proj-date", func(s *Session) {
		s.Agent = "codex"
		s.StartedAt = new("2026-09-06T12:00:00Z")
		s.UserMessageCount = 1
	})
	require.NoError(t, database.InsertMessages(t.Context(), []Message{{
		SessionID: "date-only", Ordinal: 0, Role: "assistant",
		Timestamp: "2026-09-06", Model: "date-model",
		TokenUsage: []byte(`{"input_tokens":700,"output_tokens":7}`),
	}}))
	// Santiago skips 00:00-01:00 on this date.
	hourly := requireHourlyMatchesDaily(t, database, UsageFilter{
		From: "2026-09-06", To: "2026-09-06", Timezone: "America/Santiago", Breakdowns: true,
	})
	require.Len(t, hourly.Hourly, 1)
	assert.Equal(t, "2026-09-06T04:00:00Z", hourly.Hourly[0].Hour)
	assert.Equal(t, 700, hourly.Totals.InputTokens)
}

func TestGetHourlyUsageWithoutBreakdownsKeepsTotals(t *testing.T) {
	t.Parallel()
	database := testDB(t)
	seedHourlyUsageArchive(t, database)
	filter := UsageFilter{From: "2026-08-10", To: "2026-08-11", Timezone: "UTC", Breakdowns: true}
	full, err := database.GetHourlyUsage(t.Context(), filter)
	require.NoError(t, err)
	filter.Breakdowns = false
	bare, err := database.GetHourlyUsage(t.Context(), filter)
	require.NoError(t, err)

	assert.Equal(t, full.Totals, bare.Totals)
	require.Len(t, bare.Hourly, len(full.Hourly))
	for i, entry := range bare.Hourly {
		assert.Equal(t, full.Hourly[i].TotalCost, entry.TotalCost)
		assert.Equal(t, full.Hourly[i].ModelBreakdowns, entry.ModelBreakdowns)
		assert.Empty(t, entry.ProjectBreakdowns)
		assert.Empty(t, entry.AgentBreakdowns)
		assert.Empty(t, entry.MachineBreakdowns)
	}
}
