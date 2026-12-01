package service_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/dbtest"
	"go.kenn.io/agentsview/internal/service"
)

// TestHTTPBackend_SearchExcludeSubagentsRoundtrip sends exclude_subagents
// through the HTTP client, the server route, and the direct backend, for both
// search endpoints. Without the flag, results keep today's subagents.
func TestHTTPBackend_SearchExcludeSubagentsRoundtrip(t *testing.T) {
	t.Parallel()
	env := newHTTPBackendEnv(t)
	if !env.DB.HasFTS(t.Context()) {
		t.Skip("no FTS support")
	}
	dbtest.SeedSubagentSearch(t, env.DB)
	svc := env.Backend("", false)
	all := []string{"sa-sub", "sa-run", "sa-cont", "sa-fork", "sa-top"}
	kept := []string{"sa-cont", "sa-fork", "sa-top"}

	for _, exclude := range []bool{false, true} {
		want := all
		if exclude {
			want = kept
		}
		res, err := svc.Search(t.Context(), service.SearchRequest{
			Query: "zebra", Project: dbtest.SubagentSearchProject,
			ExcludeSubagents: exclude, Limit: 20,
		})
		require.NoError(t, err)
		ids := make([]string, 0, len(res.Results))
		for _, r := range res.Results {
			ids = append(ids, r.SessionID)
		}
		assert.ElementsMatch(t, want, ids, "search exclude=%t", exclude)

		content, err := svc.SearchContent(t.Context(), service.ContentSearchRequest{
			Pattern: "zebra", Mode: "substring", Project: dbtest.SubagentSearchProject,
			IncludeChildren: true, ExcludeSubagents: exclude, Limit: 50,
		})
		require.NoError(t, err)
		ids = ids[:0]
		for _, m := range content.Matches {
			ids = append(ids, m.SessionID)
		}
		assert.ElementsMatch(t, want, ids, "content search exclude=%t", exclude)
	}
}
