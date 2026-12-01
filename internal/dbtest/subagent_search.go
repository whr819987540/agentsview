package dbtest

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/db"
)

// SubagentSearchProject is the project SeedSubagentSearch writes to.
const SubagentSearchProject = "subagent-search"

// The "zebra" sessions SeedSubagentSearch writes, newest first, and the ones
// left once subagents are excluded. The two subagents are the newest, so a
// recency page fills with them unless the exclusion runs before the limit.
var (
	subagentSearchAll  = []string{"sa-sub", "sa-run", "sa-cont", "sa-fork", "sa-top"}
	subagentSearchKept = []string{"sa-cont", "sa-fork", "sa-top"}
)

// SeedSubagentSearch writes five sessions whose one message holds "zebra": a
// top-level session, a Claude Task subagent, an unattended run that a
// launcher link nests under the top-level session (as claude -p and codex
// exec runs are), a fork, and a continuation. Two more sessions match
// "okapi" only by name: one top-level, one subagent. Use
// AssertSubagentSearch after pushing it.
func SeedSubagentSearch(t *testing.T, d *db.DB) {
	t.Helper()
	seed := func(id, name, body, ended string, opts ...func(*db.Session)) {
		t.Helper()
		SeedSession(t, d, id, SubagentSearchProject, append([]func(*db.Session){func(s *db.Session) {
			s.UserMessageCount = 2
			s.SessionName = new(name)
			s.StartedAt = new(ended)
			s.EndedAt = new(ended)
		}}, opts...)...)
		msg := UserMsg(id, 0, body)
		msg.Timestamp = ended
		SeedMessages(t, d, msg)
	}
	child := func(rel string) func(*db.Session) {
		return func(s *db.Session) {
			s.ParentSessionID = new("sa-top")
			s.RelationshipType = rel
		}
	}
	seed("sa-top", "top session", "zebra question at top level", "2026-05-01T12:00:00Z")
	seed("sa-fork", "fork session", "zebra in a fork", "2026-05-02T12:00:00Z", child("fork"))
	seed("sa-cont", "continued session", "zebra after a continuation", "2026-05-03T12:00:00Z", child("continuation"))
	seed("sa-run", "unattended run", "zebra in an unattended run", "2026-05-04T12:00:00Z")
	_, err := d.SetSessionExternalParent(t.Context(), "sa-run", "sa-top")
	require.NoError(t, err)
	run, err := d.GetSession(t.Context(), "sa-run")
	require.NoError(t, err)
	require.NotNil(t, run)
	require.Equal(t, "subagent", run.RelationshipType, "a launcher link nests the run as a subagent")
	seed("sa-sub", "task subagent", "zebra inside the subagent", "2026-05-05T12:00:00Z", child("subagent"))

	seed("sa-named-top", "okapi plan", "plain body", "2026-05-06T12:00:00Z")
	seed("sa-named-sub", "okapi helper", "plain body", "2026-05-07T12:00:00Z", child("subagent"))
}

// AssertSubagentSearch checks that ExcludeSubagents drops Claude Task
// subagents and launched runs, and keeps forks and continuations, in
// full-text search and in keyword content search. The exclusion runs before
// the limit, so pages still fill.
func AssertSubagentSearch(t *testing.T, store db.Store) {
	t.Helper()
	searchIDs := func(page db.SearchPage) []string {
		ids := make([]string, 0, len(page.Results))
		for _, r := range page.Results {
			ids = append(ids, r.SessionID)
		}
		return ids
	}
	for _, tc := range []struct {
		name    string
		filter  db.SearchFilter
		want    []string
		ordered bool
	}{
		{"default keeps subagents", db.SearchFilter{Query: "zebra"}, subagentSearchAll, false},
		{"relevance", db.SearchFilter{Query: "zebra", ExcludeSubagents: true}, subagentSearchKept, false},
		{"recency", db.SearchFilter{Query: "zebra", Sort: "recency", ExcludeSubagents: true}, subagentSearchKept, true},
		{"dates", db.SearchFilter{
			Query: "zebra", DateFrom: "2026-05-02", DateTo: "2026-05-05", ExcludeSubagents: true,
		}, []string{"sa-cont", "sa-fork"}, false},
		{"name match default", db.SearchFilter{Query: "okapi"}, []string{"sa-named-sub", "sa-named-top"}, false},
		{"name match", db.SearchFilter{Query: "okapi", ExcludeSubagents: true}, []string{"sa-named-top"}, false},
	} {
		t.Run("search/"+tc.name, func(t *testing.T) {
			f := tc.filter
			f.Project = SubagentSearchProject
			f.Limit = 20
			page, err := store.Search(t.Context(), f)
			require.NoError(t, err)
			if tc.ordered {
				assert.Equal(t, tc.want, searchIDs(page))
			} else {
				assert.ElementsMatch(t, tc.want, searchIDs(page))
			}
		})
	}
	t.Run("search/pages fill before the limit", func(t *testing.T) {
		f := db.SearchFilter{
			Query: "zebra", Project: SubagentSearchProject, Sort: "recency",
			Limit: 2, ExcludeSubagents: true,
		}
		page, err := store.Search(t.Context(), f)
		require.NoError(t, err)
		assert.Equal(t, []string{"sa-cont", "sa-fork"}, searchIDs(page))
		require.Equal(t, 2, page.NextCursor)
		f.Cursor = page.NextCursor
		page, err = store.Search(t.Context(), f)
		require.NoError(t, err)
		assert.Equal(t, []string{"sa-top"}, searchIDs(page))
		assert.Zero(t, page.NextCursor)
	})

	for _, tc := range []struct {
		name   string
		filter db.ContentSearchFilter
	}{
		// IncludeChildren lets substring search see child sessions, so only
		// the exclusion can drop them.
		{"substring", db.ContentSearchFilter{Mode: "substring", IncludeChildren: true}},
		{"hybrid keyword", db.ContentSearchFilter{Mode: "hybrid", KeywordOnly: true}},
	} {
		for _, exclude := range []bool{false, true} {
			name := "content/" + tc.name + "/default"
			want := subagentSearchAll
			if exclude {
				name = "content/" + tc.name + "/exclude"
				want = subagentSearchKept
			}
			t.Run(name, func(t *testing.T) {
				f := tc.filter
				f.Pattern, f.Project, f.Limit = "zebra", SubagentSearchProject, 50
				f.ExcludeSubagents = exclude
				page, err := store.SearchContent(t.Context(), f)
				require.NoError(t, err)
				seen := make(map[string]bool, len(page.Matches))
				var ids []string
				for _, m := range page.Matches {
					if !seen[m.SessionID] {
						seen[m.SessionID] = true
						ids = append(ids, m.SessionID)
					}
				}
				assert.ElementsMatch(t, want, ids)
			})
		}
	}
}
