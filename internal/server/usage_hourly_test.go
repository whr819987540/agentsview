package server_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/db"
	"go.kenn.io/agentsview/internal/money"
	"go.kenn.io/agentsview/internal/server"
	"go.kenn.io/agentsview/internal/service"
)

func TestUsageHourlyEndpoint(t *testing.T) {
	te := setup(t)
	require.NoError(t, te.db.UpsertModelPricing([]db.ModelPricing{
		{
			ModelPattern:  "claude-sonnet-4-20250514",
			InputPerMTok:  money.Money{Microdollars: 3_000_000},
			OutputPerMTok: money.Money{Microdollars: 15_000_000},
		},
	}))

	te.seedSession(t, "hourly-s1", "proj-a", 2, func(sess *db.Session) {
		ts := "2026-12-10T02:00:00Z"
		sess.Agent = "claude"
		sess.StartedAt = &ts
		sess.EndedAt = &ts
		sess.UserMessageCount = 2
	})
	te.seedMessages(t, "hourly-s1", 2, func(i int, m *db.Message) {
		m.Role = "assistant"
		m.Model = "claude-sonnet-4-20250514"
		m.TokenUsage = tokenUsageJSON
		if i == 0 {
			m.Timestamp = "2026-12-10T02:15:00Z"
		} else {
			m.Timestamp = "2026-12-11T05:45:00Z"
		}
	})

	params := map[string]string{
		"from":     "2026-12-10",
		"to":       "2026-12-11",
		"timezone": "Asia/Shanghai",
	}
	w := te.get(t, buildPathURL("/api/v1/usage/hourly", params))
	assertStatus(t, w, http.StatusOK)

	hourly := decode[server.HourlyUsageResponse](t, w)
	assert.Equal(t, "2026-12-10", hourly.From)
	assert.Equal(t, "2026-12-11", hourly.To)
	assert.Equal(t, "Asia/Shanghai", hourly.Timezone)
	assert.Equal(t, "2026-12-09T16:00:00Z", hourly.Start)
	assert.Equal(t, "2026-12-11T16:00:00Z", hourly.End)
	require.Len(t, hourly.Hourly, 2)
	assert.Equal(t, "2026-12-10T02:00:00Z", hourly.Hourly[0].Hour)
	assert.Equal(t, "2026-12-11T05:00:00Z", hourly.Hourly[1].Hour)
	require.Len(t, hourly.Hourly[0].ProjectBreakdowns, 1)
	assert.Equal(t, "proj-a", hourly.Hourly[0].ProjectBreakdowns[0].Project)
	assert.NotEmpty(t, hourly.Hourly[0].ProjectBreakdowns[0].ProjectKey)

	// Hourly totals match daily summary totals for the exact same filter.
	sw := te.get(t, buildPathURL("/api/v1/usage/summary", params))
	assertStatus(t, sw, http.StatusOK)
	summary := decode[service.UsageSummaryResult](t, sw)
	assert.Equal(t, summary.Totals.TotalCost, hourly.Totals.TotalCost)
	assert.Equal(t, summary.Totals.InputTokens, hourly.Totals.InputTokens)
	assert.Equal(t, summary.Totals.OutputTokens, hourly.Totals.OutputTokens)
}

func TestUsageHourlyEndpointValidation(t *testing.T) {
	te := setup(t)

	t.Run("rejects range over 31 days", func(t *testing.T) {
		w := te.get(t, buildPathURL("/api/v1/usage/hourly", map[string]string{
			"from":     "2026-11-01",
			"to":       "2026-12-11",
			"timezone": "UTC",
		}))
		assertStatus(t, w, http.StatusBadRequest)
		assert.Contains(t, w.Body.String(), "at most 31 days")
	})

	// The UI counts calendar dates, so 31 days that start on a skipped local
	// midnight must not be rejected as 32.
	t.Run("accepts 31 calendar days from a skipped midnight", func(t *testing.T) {
		w := te.get(t, buildPathURL("/api/v1/usage/hourly", map[string]string{
			"from":     "2026-09-06",
			"to":       "2026-10-06",
			"timezone": "America/Santiago",
		}))
		assertStatus(t, w, http.StatusOK)
		hourly := decode[server.HourlyUsageResponse](t, w)
		assert.Equal(t, "2026-09-06T04:00:00Z", hourly.Start)
		assert.Equal(t, "2026-10-07T03:00:00Z", hourly.End)
	})

	t.Run("rejects omitted range with no_default_range", func(t *testing.T) {
		w := te.get(t, buildPathURL("/api/v1/usage/hourly", map[string]string{
			"no_default_range": "true",
		}))
		assertStatus(t, w, http.StatusBadRequest)
		assert.Contains(t, w.Body.String(), "requires from and to")
	})

	t.Run("rejects invalid timezone", func(t *testing.T) {
		w := te.get(t, buildPathURL("/api/v1/usage/hourly", map[string]string{
			"from":     "2026-12-10",
			"to":       "2026-12-11",
			"timezone": "Invalid/Zone",
		}))
		assertStatus(t, w, http.StatusBadRequest)
	})

	t.Run("rejects unknown project key with stable code", func(t *testing.T) {
		w := te.get(t, buildPathURL("/api/v1/usage/hourly", map[string]string{
			"from":        "2026-12-10",
			"to":          "2026-12-11",
			"timezone":    "UTC",
			"project_key": "pl1:sha256:nonexistent",
		}))
		assertStatus(t, w, http.StatusBadRequest)
		assert.Contains(t, w.Body.String(), "unknown_project_key")
	})
}
