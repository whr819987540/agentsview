package db

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// searchScopeRoots hides the directory of searchScopeFixture's hidden sessions.
var searchScopeRoots = []SessionSourceRoot{{Agent: "claude", Path: "/roots/hidden"}}

// searchScopeFixture writes eleven sessions that hold "alpha", newest first:
// three in a hidden directory, three trashed, three subagents, and two that no
// session filter drops. "alpha" is in the prompt, or only in the opening
// message a title search reads when title is set.
func searchScopeFixture(t *testing.T, title bool) *DB {
	t.Helper()
	d := testDB(t)
	requireFTS(t, d)
	day := 30
	for _, id := range []string{
		"hidden-1", "hidden-2", "hidden-3", "trashed-1", "trashed-2", "trashed-3",
		"sub-1", "sub-2", "sub-3", "kept-1", "kept-2",
	} {
		insertNameBoundSession(t, d, id, day, title)
		day--
	}
	_, err := d.getWriter().ExecContext(t.Context(), `UPDATE sessions SET
		agent = 'claude', user_message_count = 2,
		file_path = CASE WHEN id LIKE 'hidden-%' THEN '/roots/hidden/' ELSE '/roots/shown/' END || id,
		relationship_type = CASE WHEN id LIKE 'sub-%' THEN 'subagent' ELSE '' END,
		parent_session_id = CASE WHEN id LIKE 'sub-%' THEN 'kept-1' END`)
	require.NoError(t, err)
	for i := range 3 {
		require.NoError(t, d.SoftDeleteSession(t.Context(), fmt.Sprintf("trashed-%d", i+1)))
	}
	return d
}

// The newest sessions are the ones the filters drop, so a newest-first
// shortlist that ignored a filter would hold none of the wanted sessions and
// ask for a wider search.
func TestSearchRecencyShortlistAppliesSessionFilters(t *testing.T) {
	shrinkRecencyWalk(t)
	recencySearchSessionLimit = 2
	for _, title := range []bool{false, true} {
		d := searchScopeFixture(t, title)
		for _, tc := range []struct {
			name   string
			filter SearchFilter
			want   []string
		}{
			{"nothing dropped", SearchFilter{IncludeTrashed: true}, []string{"hidden-1"}},
			{"hidden dropped", SearchFilter{IncludeTrashed: true, HiddenSources: searchScopeRoots}, []string{"trashed-1"}},
			{"hidden and trash dropped", SearchFilter{HiddenSources: searchScopeRoots}, []string{"sub-1"}},
			{"all dropped", SearchFilter{HiddenSources: searchScopeRoots, ExcludeSubagents: true}, []string{"kept-1"}},
			{"all dropped in project", SearchFilter{
				Project: "project-a", HiddenSources: searchScopeRoots, ExcludeSubagents: true,
			}, []string{"kept-1"}},
		} {
			t.Run(fmt.Sprintf("title=%t/%s", title, tc.name), func(t *testing.T) {
				f := tc.filter
				f.Query, f.Sort, f.Limit = "alpha", "recency", 1
				want, _, _, err := d.searchAttempt(t.Context(), f, false, 0)
				require.NoError(t, err)
				require.Equal(t, tc.want, searchResultIDs(want.Results))
				got, retry, _, err := d.searchAttempt(t.Context(), f, false, recencySearchSessionLimit)
				require.NoError(t, err)
				assert.False(t, retry, "the shortlist must hold the page")
				assert.Equal(t, want, got)
				assert.Equal(t, strings.HasPrefix(tc.want[0], "trashed-"), got.Results[0].DeletedAt != nil)
			})
		}
	}
}

// The first relevance tier holds the newest eligible matches. A tier filled by
// dropped sessions would leave the kept ones out or rank them in tier two.
func TestSearchRankTierAppliesSessionFilters(t *testing.T) {
	d := searchScopeFixture(t, false)
	old := searchTierMatches
	searchTierMatches = 1
	t.Cleanup(func() { searchTierMatches = old })
	for _, tc := range []struct {
		name   string
		filter SearchFilter
		want   []string
	}{
		{"all dropped", SearchFilter{HiddenSources: searchScopeRoots, ExcludeSubagents: true}, []string{"kept-1", "kept-2"}},
		{
			"trash kept",
			SearchFilter{IncludeTrashed: true, HiddenSources: searchScopeRoots, ExcludeSubagents: true},
			[]string{"kept-1", "kept-2", "trashed-1", "trashed-2", "trashed-3"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := tc.filter
			f.Query, f.Limit = "alpha", len(tc.want)
			page, err := d.Search(t.Context(), f)
			require.NoError(t, err)
			assert.ElementsMatch(t, tc.want, searchResultIDs(page.Results))
			assert.Zero(t, page.NextCursor)
		})
	}
}

// Content searches read sessions newest first in batches. With one-session
// batches the dropped sessions come first, so each mode must skip them and
// still fill the page.
func TestSearchContentWalksApplySessionFilters(t *testing.T) {
	d := searchScopeFixture(t, false)
	batch, page, rare, first := substringWalkFirstBatch, contentSessionPage, termsRareHits, termsWalkFirstBatchSessions
	substringWalkFirstBatch, contentSessionPage, termsRareHits, termsWalkFirstBatchSessions = 1, 1, 0, 1
	t.Cleanup(func() {
		substringWalkFirstBatch, contentSessionPage, termsRareHits, termsWalkFirstBatchSessions = batch, page, rare, first
	})
	for _, mode := range []ContentSearchFilter{
		{Mode: "substring", Pattern: "alpha"},
		{Mode: "substring", Pattern: "message alpha"},
		{Mode: "regex", Pattern: "alpha|omega"},
		{Mode: "literal", Pattern: "alpha"},
		{Mode: "fts", Pattern: "alpha"},
		{Mode: "fts", Pattern: "message alpha"},
		{Mode: "terms", Pattern: "message alpha"},
		{Mode: "hybrid", Pattern: "alpha", KeywordOnly: true},
	} {
		for _, tc := range []struct {
			name   string
			filter ContentSearchFilter
			want   []string
		}{
			{
				"all dropped",
				ContentSearchFilter{HiddenSources: searchScopeRoots, ExcludeSubagents: true},
				[]string{"kept-1", "kept-2"},
			},
			{"only trash kept", ContentSearchFilter{
				HiddenSources: searchScopeRoots, ExcludeSubagents: true, IncludeTrashed: true,
			}, []string{"kept-1", "kept-2", "trashed-1", "trashed-2", "trashed-3"}},
			{
				"only subagents kept",
				ContentSearchFilter{HiddenSources: searchScopeRoots},
				[]string{"kept-1", "kept-2", "sub-1", "sub-2", "sub-3"},
			},
		} {
			t.Run(mode.Mode+"/"+mode.Pattern+"/"+tc.name, func(t *testing.T) {
				f := tc.filter
				f.Mode, f.Pattern, f.KeywordOnly = mode.Mode, mode.Pattern, mode.KeywordOnly
				f.IncludeChildren, f.Limit = true, len(tc.want)
				page, err := d.SearchContent(t.Context(), f)
				require.NoError(t, err)
				ids := matchSessionIDs(page)
				slices.Sort(ids)
				assert.Equal(t, tc.want, ids)
				assert.Zero(t, page.NextCursor)
				for _, m := range page.Matches {
					assert.Equal(t, strings.HasPrefix(m.SessionID, "trashed-"), m.DeletedAt != nil, "deleted_at on %s", m.SessionID)
				}
			})
		}
	}
}
