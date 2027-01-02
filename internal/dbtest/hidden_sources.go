package dbtest

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/db"
)

// HiddenSourceRoots hides two Claude directories and one root that is itself
// a file. "/roots/a_b" holds an underscore, so a LIKE-based prefix test would
// also hide "/roots/axb".
var HiddenSourceRoots = []db.SessionSourceRoot{
	{Agent: "claude", Path: "/roots/hidden"},
	{Agent: "claude", Path: "/roots/a_b"},
	{Agent: "claude", Path: "/roots/store.db"},
}

// The sessions SeedHiddenSources writes, and the ones left once
// HiddenSourceRoots is hidden.
var (
	hiddenSourcesAll = []string{
		"hs-hidden-only", "hs-hidden-root", "hs-no-path", "hs-other-agent",
		"hs-root-db-member", "hs-root-file", "hs-shown", "hs-sibling",
		"hs-underscore-hidden", "hs-underscore-lookalike",
	}
	hiddenSourcesVisible = []string{
		"hs-no-path", "hs-other-agent", "hs-shown", "hs-sibling",
		"hs-underscore-lookalike",
	}
)

// SeedHiddenSources writes sessions inside, beside, and outside
// HiddenSourceRoots: a sibling directory sharing the hidden root's name as a
// prefix, a Codex session under a hidden Claude root, and a session without a
// source path. Every session's messages hold "hsneedle", and every session
// name holds "hstitled", which no message holds, so a search for it reaches
// only the session-name branch. Use AssertHiddenSources after pushing it.
func SeedHiddenSources(t *testing.T, d *db.DB) {
	t.Helper()
	for _, f := range []struct {
		id, agent, project, path string
	}{
		{"hs-hidden-root", "claude", "hs-shared", "/roots/hidden/p/a.jsonl"},
		{"hs-hidden-only", "claude", "hs-hidden-only", "/roots/hidden/q/g.jsonl"},
		{"hs-shown", "claude", "hs-shared", "/roots/shown/p/c.jsonl"},
		{"hs-sibling", "claude", "hs-sibling", "/roots/hidden-sibling/p/b.jsonl"},
		{"hs-other-agent", "codex", "hs-codex", "/roots/hidden/p/d.jsonl"},
		{"hs-no-path", "claude", "hs-nopath", ""},
		{"hs-underscore-hidden", "claude", "hs-underscore", "/roots/a_b/p/f.jsonl"},
		{"hs-underscore-lookalike", "claude", "hs-underscore", "/roots/axb/p/e.jsonl"},
		{"hs-root-file", "claude", "hs-rootfile", "/roots/store.db"},
		{"hs-root-db-member", "claude", "hs-rootfile", "/roots/store.db#sess-1"},
	} {
		SeedSession(t, d, f.id, f.project, func(s *db.Session) {
			s.Agent = f.agent
			s.GitBranch = "hs-branch-" + strings.TrimPrefix(f.id, "hs-")
			if f.path != "" {
				s.FilePath = new(f.path)
			}
			s.SessionName = new("hstitled " + f.id)
			s.FirstMessage = new("find the hsneedle")
			s.MessageCount = 2
			s.UserMessageCount = 2
			s.StartedAt = new("2026-05-01T10:00:00Z")
			s.EndedAt = new("2026-05-01T11:00:00Z")
		})
		first := UserMsg(f.id, 0, "find the hsneedle")
		second := UserMsg(f.id, 1, "second question")
		first.Timestamp, second.Timestamp = "2026-05-01T10:00:00Z", "2026-05-01T10:30:00Z"
		SeedMessages(t, d, first, second)
	}
}

// fixtureIDs keeps the sorted, distinct IDs of SeedHiddenSources sessions.
func fixtureIDs(ids []string) []string {
	ids = slices.DeleteFunc(slices.Clone(ids), func(id string) bool {
		return !strings.HasPrefix(id, "hs-")
	})
	slices.Sort(ids)
	return slices.Compact(ids)
}

// AssertHiddenSources checks that hidden roots leave their sessions out of the
// sidebar, the project list, session search, and content search, and keep
// sessions beside them, under other providers, and without a source path.
func AssertHiddenSources(t *testing.T, store db.Store) {
	t.Helper()
	cases := []struct {
		name   string
		hidden []db.SessionSourceRoot
		want   []string
	}{
		{"nothing hidden", nil, hiddenSourcesAll},
		{"hidden roots", HiddenSourceRoots, hiddenSourcesVisible},
	}
	for _, tc := range cases {
		// The unpaged index and the paged one build their filters apart.
		for _, limit := range []int{0, 50} {
			t.Run(fmt.Sprintf("sidebar/limit %d/%s", limit, tc.name), func(t *testing.T) {
				index, err := store.GetSidebarSessionIndex(t.Context(), db.SessionFilter{
					HiddenSources: tc.hidden, Limit: limit,
				})
				require.NoError(t, err)
				ids := make([]string, 0, len(index.Sessions))
				for _, row := range index.Sessions {
					ids = append(ids, row.ID)
				}
				assert.Equal(t, tc.want, fixtureIDs(ids))
			})
		}
		// The unfiltered search runs first, so a cache keyed without the
		// hidden roots would hand its page to the filtered search.
		for _, query := range []string{"hsneedle", "hstitled"} {
			t.Run("search/"+query+"/"+tc.name, func(t *testing.T) {
				page, err := store.Search(t.Context(), db.SearchFilter{
					Query: query, HiddenSources: tc.hidden, Limit: 50,
				})
				require.NoError(t, err)
				ids := make([]string, 0, len(page.Results))
				for _, r := range page.Results {
					ids = append(ids, r.SessionID)
				}
				assert.Equal(t, tc.want, fixtureIDs(ids))
			})
		}
		for _, mode := range []db.ContentSearchFilter{
			{Mode: "substring"},
			{Mode: "hybrid", KeywordOnly: true},
		} {
			t.Run("content/"+mode.Mode+"/"+tc.name, func(t *testing.T) {
				f := mode
				f.Pattern, f.HiddenSources, f.Limit = "hsneedle", tc.hidden, 50
				page, err := store.SearchContent(t.Context(), f)
				require.NoError(t, err)
				ids := make([]string, 0, len(page.Matches))
				for _, m := range page.Matches {
					ids = append(ids, m.SessionID)
				}
				assert.Equal(t, tc.want, fixtureIDs(ids))
			})
		}
	}
	t.Run("projects", func(t *testing.T) {
		projects, err := store.GetProjects(t.Context(), false, false, HiddenSourceRoots)
		require.NoError(t, err)
		got := slices.DeleteFunc(slices.Clone(projects), func(p db.ProjectInfo) bool {
			return !strings.HasPrefix(p.Name, "hs-")
		})
		assert.Equal(t, []db.ProjectInfo{
			{Name: "hs-codex", SessionCount: 1},
			{Name: "hs-nopath", SessionCount: 1},
			{Name: "hs-shared", SessionCount: 1},
			{Name: "hs-sibling", SessionCount: 1},
			{Name: "hs-underscore", SessionCount: 1},
		}, got)
	})
	for _, scope := range []struct {
		name  string
		scope db.BranchScope
	}{
		{"roots", db.BranchScopeRoots},
		{"all", db.BranchScopeAll},
	} {
		for _, tc := range cases {
			t.Run("branch-names/"+scope.name+"/"+tc.name, func(t *testing.T) {
				res, err := store.SearchBranchNames(t.Context(), db.BranchQuery{
					Search:        "hs-branch-",
					Scope:         scope.scope,
					HiddenSources: tc.hidden,
					Limit:         50,
				})
				require.NoError(t, err)
				got := make([]string, 0, len(res.Branches))
				for _, b := range res.Branches {
					if strings.HasPrefix(b.Branch, "hs-branch-") {
						got = append(got, "hs-"+strings.TrimPrefix(b.Branch, "hs-branch-"))
					}
				}
				slices.Sort(got)
				assert.Equal(t, tc.want, got)
			})
		}
	}
}
