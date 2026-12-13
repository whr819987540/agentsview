package service_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/db"
	"go.kenn.io/agentsview/internal/dbtest"
	"go.kenn.io/agentsview/internal/service"
)

func TestHTTPBackend_IncludeTrashedRoundtrip(t *testing.T) {
	t.Parallel()
	env := newHTTPBackendEnv(t)
	ctx := t.Context()
	if !env.DB.HasFTS(ctx) {
		t.Skip("no FTS support")
	}

	dbtest.SeedSessionWithMessages(t, env.DB, "codex:rt-live", "proj", []db.Message{
		dbtest.UserMsg("codex:rt-live", 0, "cobalt reactor active"),
	}, dbtest.WithMessageCounts(2, 2))
	dbtest.SeedSessionWithMessages(t, env.DB, "codex:rt-trashed", "proj", []db.Message{
		dbtest.UserMsg("codex:rt-trashed", 0, "cobalt reactor archived"),
	}, dbtest.WithMessageCounts(2, 2))
	require.NoError(t, env.DB.SoftDeleteSession(ctx, "codex:rt-trashed"))

	svc := env.Backend("", false)

	// Search
	for _, includeTrashed := range []bool{false, true} {
		want := []string{"codex:rt-live"}
		if includeTrashed {
			want = append(want, "codex:rt-trashed")
		}
		res, err := svc.Search(ctx, service.SearchRequest{
			Query: "cobalt", IncludeTrashed: includeTrashed, Limit: 20,
		})
		require.NoError(t, err)
		got := make([]string, 0, len(res.Results))
		for _, r := range res.Results {
			got = append(got, r.SessionID)
			if r.SessionID == "codex:rt-trashed" {
				assert.NotNil(t, r.DeletedAt)
			}
		}
		assert.ElementsMatch(t, want, got, "search includeTrashed=%t", includeTrashed)

		content, err := svc.SearchContent(ctx, service.ContentSearchRequest{
			Pattern: "cobalt", Mode: "substring", IncludeTrashed: includeTrashed, Limit: 20,
		})
		require.NoError(t, err)
		got = got[:0]
		for _, m := range content.Matches {
			got = append(got, m.SessionID)
			if m.SessionID == "codex:rt-trashed" {
				assert.NotNil(t, m.DeletedAt)
			}
		}
		assert.ElementsMatch(t, want, got, "content search includeTrashed=%t", includeTrashed)

		page, err := svc.List(ctx, service.ListFilter{
			IDs:            []string{"codex:rt-live", "codex:rt-trashed"},
			IncludeTrashed: includeTrashed,
		})
		require.NoError(t, err)
		got = got[:0]
		for _, s := range page.Sessions {
			got = append(got, s.ID)
		}
		assert.ElementsMatch(t, want, got, "list includeTrashed=%t", includeTrashed)
	}

	// Get vs GetIncludingTrashed
	missing, err := svc.Get(ctx, "codex:rt-trashed")
	require.NoError(t, err)
	assert.Nil(t, missing)

	reader, ok := svc.(service.TrashedSessionReader)
	require.True(t, ok, "HTTPBackend must implement TrashedSessionReader")

	trashed, err := reader.GetIncludingTrashed(ctx, "codex:rt-trashed")
	require.NoError(t, err)
	require.NotNil(t, trashed)
	assert.Equal(t, "codex:rt-trashed", trashed.ID)
	require.NotNil(t, trashed.DeletedAt)

	// FindSessionIDsByPartial vs FindSessionIDsByPartialIncludingTrashed
	activeIDs, err := svc.FindSessionIDsByPartial(ctx, "rt-", 10)
	require.NoError(t, err)
	assert.Equal(t, []string{"codex:rt-live"}, activeIDs)

	allIDs, err := reader.FindSessionIDsByPartialIncludingTrashed(ctx, "rt-", 10)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"codex:rt-live", "codex:rt-trashed"}, allIDs)
}
