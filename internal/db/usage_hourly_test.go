package db

import (
	"encoding/json/jsontext"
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

func TestHourlyBucketForTimestamp(t *testing.T) {
	t.Parallel()

	losAngeles, err := time.LoadLocation("America/Los_Angeles")
	require.NoError(t, err)
	kolkata, err := time.LoadLocation("Asia/Kolkata")
	require.NoError(t, err)

	fallStart, fallEnd, _, err := HourlyUsageWindow("2026-11-01", "2026-11-01", losAngeles)
	require.NoError(t, err)

	// Two distinct 1:30 AM local instants on fall-back day must map to distinct buckets.
	b1, ok := HourlyBucketForTimestamp("2026-11-01T01:30:00-07:00", losAngeles, fallStart, fallEnd)
	require.True(t, ok)
	assert.Equal(t, "2026-11-01T08:00:00Z", b1)

	b2, ok := HourlyBucketForTimestamp("2026-11-01T01:30:00-08:00", losAngeles, fallStart, fallEnd)
	require.True(t, ok)
	assert.Equal(t, "2026-11-01T09:00:00Z", b2)

	// Half-hour timezone aligns buckets to :30 UTC (local :00).
	kolStart, kolEnd, _, err := HourlyUsageWindow("2026-12-10", "2026-12-10", kolkata)
	require.NoError(t, err)
	k1, ok := HourlyBucketForTimestamp("2026-12-09T19:15:00Z", kolkata, kolStart, kolEnd)
	require.True(t, ok)
	assert.Equal(t, "2026-12-09T18:30:00Z", k1)

	k2, ok := HourlyBucketForTimestamp("2026-12-09T19:45:00Z", kolkata, kolStart, kolEnd)
	require.True(t, ok)
	assert.Equal(t, "2026-12-09T19:30:00Z", k2)

	// Out-of-range instants return false.
	_, ok = HourlyBucketForTimestamp("2026-12-09T18:29:59Z", kolkata, kolStart, kolEnd)
	assert.False(t, ok)
	_, ok = HourlyBucketForTimestamp("2026-12-10T18:30:00Z", kolkata, kolStart, kolEnd)
	assert.False(t, ok)

	// Date-only fallback lands at local midnight.
	d1, ok := HourlyBucketForTimestamp("2026-12-10", kolkata, kolStart, kolEnd)
	require.True(t, ok)
	assert.Equal(t, "2026-12-09T18:30:00Z", d1)

	// When daylight saving time skips local midnight, a date-only value
	// lands in the first hour that date has (01:00 local), not in the
	// previous day.
	santiago, err := time.LoadLocation("America/Santiago")
	require.NoError(t, err)
	gapStart, gapEnd, _, err := HourlyUsageWindow("2026-09-06", "2026-09-06", santiago)
	require.NoError(t, err)
	g1, ok := HourlyBucketForTimestamp("2026-09-06", santiago, gapStart, gapEnd)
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
