package dbtest

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/db"
	"go.kenn.io/agentsview/internal/money"
)

const rolledBackUsageID = "codex:rolled-back-usage"

// WriteRolledBackUsage writes a session whose second turn spent tokens across
// midnight. With rolledBack, the user went back past that turn: its messages
// are gone and hidden usage-only rows hold what it spent.
func WriteRolledBackUsage(t *testing.T, d *db.DB, rolledBack bool) {
	t.Helper()
	require.NoError(t, d.UpsertModelPricing([]db.ModelPricing{{
		ModelPattern:  usagePinModel,
		InputPerMTok:  money.MustParseDollars("3"),
		OutputPerMTok: money.MustParseDollars("15"),
	}}))
	session := usagePinSession(rolledBackUsageID, "codex", "2026-03-01T10:00:00Z", 0)
	session.TotalOutputTokens, session.HasTotalOutputTokens = 600, true
	session.PeakContextTokens, session.HasPeakContextTokens = 3000, true
	var messages []db.Message
	add := func(role, content, ts string, input, output int) {
		m := db.Message{
			SessionID: rolledBackUsageID, Ordinal: len(messages), Role: role,
			Content: content, ContentLength: len(content), Timestamp: ts,
		}
		if output > 0 {
			m.IsSystem = content == ""
			m.Model = usagePinModel
			m.TokenUsage = fmt.Appendf(nil, `{"input_tokens":%d,"output_tokens":%d}`, input, output)
			m.ContextTokens, m.HasContextTokens = input, true
			m.OutputTokens, m.HasOutputTokens = output, true
		}
		messages = append(messages, m)
	}
	shown := func(text string) string {
		if rolledBack {
			return ""
		}
		return text
	}
	add("user", "first question", "2026-03-01T10:00:00Z", 0, 0)
	add("assistant", "first answer", "2026-03-01T10:00:05Z", 1000, 100)
	if !rolledBack {
		add("user", "second question", "2026-03-01T23:59:00Z", 0, 0)
	}
	add("assistant", shown("second answer"), "2026-03-01T23:59:30Z", 2000, 200)
	add("assistant", shown("second answer, continued"), "2026-03-02T00:00:30Z", 3000, 300)
	session.MessageCount = len(messages)
	if !rolledBack {
		session.UserMessageCount = 2
	}
	usagePinWrite(t, d, db.SessionBatchWrite{Session: session, Messages: messages})
}

// AssertRolledBackUsage checks that session, daily, and hourly usage of the
// session WriteRolledBackUsage wrote agree and count the second turn.
func AssertRolledBackUsage(t *testing.T, store db.Store) {
	t.Helper()
	usage, err := store.GetSessionUsage(t.Context(), rolledBackUsageID, true)
	require.NoError(t, err)
	require.NotNil(t, usage)
	assert.Equal(t, 600, usage.TotalOutputTokens)
	assert.Equal(t, int64(27_000), usage.Cost.Microdollars)
	assert.Len(t, usage.Breakdown, 3)

	filter := db.UsageFilter{From: "2026-03-01", To: "2026-03-02", Timezone: "UTC", Breakdowns: true}
	daily, err := store.GetDailyUsage(t.Context(), filter)
	require.NoError(t, err)
	byDay := make(map[string]int)
	for _, day := range daily.Daily {
		byDay[day.Date] = day.OutputTokens
	}
	assert.Equal(t, map[string]int{"2026-03-01": 300, "2026-03-02": 300}, byDay)
	assert.Equal(t, int64(27_000), daily.Totals.TotalCost.Microdollars)

	hourly, err := store.GetHourlyUsage(t.Context(), filter)
	require.NoError(t, err)
	byHour := make(map[string]int)
	for _, hour := range hourly.Hourly {
		byHour[hour.Hour] = hour.OutputTokens
	}
	assert.Equal(t, map[string]int{
		"2026-03-01T10:00:00Z": 100, "2026-03-01T23:00:00Z": 200, "2026-03-02T00:00:00Z": 300,
	}, byHour)
	assert.Equal(t, daily.Totals, hourly.Totals)
}
