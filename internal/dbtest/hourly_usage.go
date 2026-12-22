package dbtest

import (
	"encoding/json/jsontext"
	"fmt"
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

// SeedHourlyUsageDSTSessions populates usage around local midnights that
// daylight saving time skips. America/Santiago jumps from 00:00 to 01:00 on
// 2026-09-06 (UTC-4 to UTC-3), and Asia/Beirut jumps from 00:00 to 01:00 on
// 2026-03-29 (UTC+2 to UTC+3). Australia/Lord_Howe moves back 30 minutes on
// 2026-04-05 (UTC+11 to UTC+10:30), so that day ends in a half-hour bucket.
// Each message sits in the first or last local hour of a day, so a window that
// is off by one hour at either end moves a message into the wrong day. Input token counts are distinct powers of two
// so every total identifies the messages it counted.
func SeedHourlyUsageDSTSessions(t *testing.T, d *db.DB) {
	t.Helper()
	ctx := t.Context()

	require.NoError(t, d.UpsertModelPricing([]db.ModelPricing{{
		ModelPattern:  "test-model-dst",
		InputPerMTok:  money.Money{Microdollars: 3_000_000},
		OutputPerMTok: money.Money{Microdollars: 15_000_000},
	}}))

	sessions := []struct {
		id      string
		started string
		stamps  []string
		inputs  []int
	}{
		{
			id:      "hourly-dst-santiago",
			started: "2026-09-06T03:30:00Z",
			stamps: []string{
				"2026-09-06T03:30:00Z", // 2026-09-05 23:30 -04
				"2026-09-06T04:30:00Z", // 2026-09-06 01:30 -03
				"2026-09-07T02:30:00Z", // 2026-09-06 23:30 -03
				"2026-09-07T03:30:00Z", // 2026-09-07 00:30 -03
			},
			inputs: []int{1000, 2000, 4000, 8000},
		},
		{
			id:      "hourly-dst-beirut",
			started: "2026-03-28T21:30:00Z",
			stamps: []string{
				"2026-03-28T21:30:00Z", // 2026-03-28 23:30 +02
				"2026-03-28T22:30:00Z", // 2026-03-29 01:30 +03
				"2026-03-29T20:30:00Z", // 2026-03-29 23:30 +03
				"2026-03-29T21:30:00Z", // 2026-03-30 00:30 +03
			},
			inputs: []int{100, 200, 400, 800},
		},
		{
			id:      "hourly-dst-lord-howe",
			started: "2026-04-04T13:20:00Z",
			stamps: []string{
				"2026-04-04T13:20:00Z", // 2026-04-05 00:20 +11
				"2026-04-05T13:10:00Z", // 2026-04-05 23:40 +10:30
				"2026-04-05T13:40:00Z", // 2026-04-06 00:10 +10:30
			},
			inputs: []int{10, 20, 40},
		},
	}
	for _, s := range sessions {
		started := s.started
		require.NoError(t, d.UpsertSession(ctx, db.Session{
			ID: s.id, Project: "dst", Agent: "claude",
			Machine: "host-dst", StartedAt: &started, UserMessageCount: len(s.stamps),
		}))
		messages := make([]db.Message, 0, len(s.stamps))
		for i, stamp := range s.stamps {
			messages = append(messages, db.Message{
				SessionID: s.id, Ordinal: i, Role: "assistant",
				Timestamp: stamp, Model: "test-model-dst",
				TokenUsage: jsontext.Value(fmt.Sprintf(
					`{"input_tokens":%d,"output_tokens":10}`, s.inputs[i])),
			})
		}
		require.NoError(t, d.InsertMessages(ctx, messages))
	}
}

// AssertHourlyUsageDSTParity verifies, against a store seeded with
// SeedHourlyUsageDSTSessions, that the hourly window for a date range runs
// from the first instant of its first day to the first instant of the day
// after its last, that the day limit counts calendar dates, and that hourly
// totals equal daily totals for the same filter.
func AssertHourlyUsageDSTParity(t *testing.T, store db.Store) {
	t.Helper()
	ctx := t.Context()

	tests := []struct {
		name       string
		filter     db.UsageFilter
		wantStart  string
		wantEnd    string
		wantInput  int
		wantBucket []string
	}{
		{
			name: "Santiago day before the skipped midnight keeps its last hour",
			filter: db.UsageFilter{
				From: "2026-09-05", To: "2026-09-05", Timezone: "America/Santiago",
			},
			wantStart:  "2026-09-05T04:00:00Z",
			wantEnd:    "2026-09-06T04:00:00Z",
			wantInput:  1000,
			wantBucket: []string{"2026-09-06T03:00:00Z"},
		},
		{
			name: "Santiago day with the skipped midnight starts at 01:00",
			filter: db.UsageFilter{
				From: "2026-09-06", To: "2026-09-06", Timezone: "America/Santiago",
			},
			wantStart:  "2026-09-06T04:00:00Z",
			wantEnd:    "2026-09-07T03:00:00Z",
			wantInput:  2000 + 4000,
			wantBucket: []string{"2026-09-06T04:00:00Z", "2026-09-07T02:00:00Z"},
		},
		{
			name: "Santiago 31 calendar days from the skipped midnight",
			filter: db.UsageFilter{
				From: "2026-09-06", To: "2026-10-06", Timezone: "America/Santiago",
			},
			wantStart: "2026-09-06T04:00:00Z",
			wantEnd:   "2026-10-07T03:00:00Z",
			wantInput: 2000 + 4000 + 8000,
			wantBucket: []string{
				"2026-09-06T04:00:00Z", "2026-09-07T02:00:00Z", "2026-09-07T03:00:00Z",
			},
		},
		{
			name: "Beirut day with the skipped midnight ends at the next midnight",
			filter: db.UsageFilter{
				From: "2026-03-29", To: "2026-03-29", Timezone: "Asia/Beirut",
			},
			wantStart:  "2026-03-28T22:00:00Z",
			wantEnd:    "2026-03-29T21:00:00Z",
			wantInput:  200 + 400,
			wantBucket: []string{"2026-03-28T22:00:00Z", "2026-03-29T20:00:00Z"},
		},
		{
			name: "Lord Howe day with a 30-minute shift keeps its last half hour",
			filter: db.UsageFilter{
				From: "2026-04-05", To: "2026-04-05", Timezone: "Australia/Lord_Howe",
			},
			wantStart:  "2026-04-04T13:00:00Z",
			wantEnd:    "2026-04-05T13:30:00Z",
			wantInput:  10 + 20,
			wantBucket: []string{"2026-04-04T13:00:00Z", "2026-04-05T13:00:00Z"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			hourly, err := store.GetHourlyUsage(ctx, tc.filter)
			require.NoError(t, err)
			daily, err := store.GetDailyUsage(ctx, tc.filter)
			require.NoError(t, err)

			assert.Equal(t, tc.wantStart, hourly.Start)
			assert.Equal(t, tc.wantEnd, hourly.End)
			assert.Equal(t, tc.wantInput, daily.Totals.InputTokens)
			assert.Equal(t, daily.Totals, hourly.Totals)
			buckets := make([]string, 0, len(hourly.Hourly))
			for _, entry := range hourly.Hourly {
				buckets = append(buckets, entry.Hour)
			}
			assert.Equal(t, tc.wantBucket, buckets)
		})
	}
}
