package servicehttp

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/service"
)

func TestUsageHourlyForwardsReportOptions(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		req  service.UsageRequest
		want map[string]string
	}{
		{"defaults", service.UsageRequest{From: "2026-12-10"}, map[string]string{"from": "2026-12-10"}},
		{
			"options",
			service.UsageRequest{
				From: "2026-12-10", SelectedGitBranch: "main", GroupModels: true, NoDefaultRange: true, Breakdowns: new(false),
			},
			map[string]string{
				"from": "2026-12-10", "selected_git_branch": "main",
				"group_models": "true", "no_default_range": "true", "breakdowns": "false",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got := map[string]string{}
				for key := range r.URL.Query() {
					got[key] = r.URL.Query().Get(key)
				}
				// Always sent, because the server's defaults differ.
				delete(got, "include_one_shot")
				delete(got, "include_automated")
				assert.Equal(t, tc.want, got)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"start":"2026-12-10T00:00:00Z","hourly":[{"hour":"2026-12-10T05:00:00Z","inputTokens":7}],"model_aliases":{"model-a":"group"}}`))
			}))
			t.Cleanup(srv.Close)
			backend := NewHTTPBackendForServer(srv.URL, "", HTTPServerCapabilities{APIVersion: service.UsageHourlyAPIVersion})
			got, err := backend.UsageHourly(t.Context(), tc.req)
			require.NoError(t, err)
			assert.Equal(t, "2026-12-10T00:00:00Z", got.Start)
			assert.Equal(t, map[string]string{"model-a": "group"}, got.ModelAliases)
			require.Len(t, got.Hourly, 1)
			assert.Equal(t, "2026-12-10T05:00:00Z", got.Hourly[0].Hour)
			assert.Equal(t, 7, got.Hourly[0].InputTokens)
		})
	}
}
