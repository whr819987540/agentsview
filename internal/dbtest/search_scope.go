package dbtest

import (
	"fmt"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/db"
)

// searchScopeProject is the project SeedSearchScope writes to.
const searchScopeProject = "search-scope"

// searchScopeHiddenRoots hides the directory of SeedSearchScope's hidden
// sessions.
var searchScopeHiddenRoots = []db.SessionSourceRoot{{Agent: "claude", Path: "/roots/ss-hidden"}}

// The sessions SeedSearchScope writes. The hidden, trashed, and subagent ones
// are newer than the kept ones, so a search that applied a session filter
// after a shortlist, a batch, or the limit would lose the kept sessions.
var (
	searchScopeHidden    = []string{"ss-hidden-1", "ss-hidden-2", "ss-hidden-3"}
	searchScopeTrashed   = []string{"ss-trashed-1", "ss-trashed-2", "ss-trashed-3"}
	searchScopeSubagents = []string{"ss-sub-1", "ss-sub-2", "ss-sub-3"}
	searchScopeKept      = []string{"ss-kept-1", "ss-kept-2"}
)

// SeedSearchScope writes eleven sessions whose one prompt holds "quokka
// habitat" and whose name holds "wombat", which no message holds. Three sit in
// a hidden directory, three are trashed, and three are subagents of the newest
// kept session. Use AssertSearchScope after pushing them.
func SeedSearchScope(t *testing.T, d *db.DB) {
	t.Helper()
	hour := 23
	seed := func(id string, opts ...func(*db.Session)) {
		t.Helper()
		at := fmt.Sprintf("2026-05-01T%02d:00:00Z", hour)
		hour--
		SeedSession(t, d, id, searchScopeProject, append([]func(*db.Session){func(s *db.Session) {
			s.SessionName = new("wombat " + id)
			s.MessageCount, s.UserMessageCount = 2, 2
			s.StartedAt, s.EndedAt = new(at), new(at)
			s.FilePath = new("/roots/ss-shown/" + id + ".jsonl")
		}}, opts...)...)
		prompt, reply := UserMsg(id, 0, "map the quokka habitat"), AsstMsg(id, 1, "mapped")
		prompt.Timestamp, reply.Timestamp = at, at
		SeedMessages(t, d, prompt, reply)
	}
	for _, id := range searchScopeHidden {
		seed(id, func(s *db.Session) { s.FilePath = new("/roots/ss-hidden/" + id + ".jsonl") })
	}
	for _, id := range searchScopeTrashed {
		seed(id)
		require.NoError(t, d.SoftDeleteSession(t.Context(), id))
	}
	for _, id := range searchScopeSubagents {
		seed(id, func(s *db.Session) {
			s.ParentSessionID = new(searchScopeKept[0])
			s.RelationshipType = "subagent"
		})
	}
	for _, id := range searchScopeKept {
		seed(id)
	}
}

// AssertSearchScope checks that trash, hidden directories, and the subagent
// exclusion each drop exactly their own sessions before the limit, in session
// search and in every keyword content mode, and that a returned trashed
// session says when it was trashed. terms tells whether the store supports
// mode "terms".
func AssertSearchScope(t *testing.T, store db.Store, terms bool) {
	t.Helper()
	modes := []struct {
		name   string
		filter db.ContentSearchFilter
	}{
		{"substring", db.ContentSearchFilter{Mode: "substring", Pattern: "quokka"}},
		{"ranked words", db.ContentSearchFilter{Mode: "substring", Pattern: "habitat quokka"}},
		{"regex", db.ContentSearchFilter{Mode: "regex", Pattern: "quokka|numbat"}},
		{"literal", db.ContentSearchFilter{Mode: "literal", Pattern: "quokka"}},
		{"fts", db.ContentSearchFilter{Mode: "fts", Pattern: "quokka"}},
		{"fts words", db.ContentSearchFilter{Mode: "fts", Pattern: "habitat quokka"}},
		{"hybrid keyword", db.ContentSearchFilter{Mode: "hybrid", Pattern: "quokka", KeywordOnly: true}},
	}
	if terms {
		modes = append(modes, struct {
			name   string
			filter db.ContentSearchFilter
		}{"terms", db.ContentSearchFilter{Mode: "terms", Pattern: "habitat quokka"}})
	}
	trashed := func(id string) bool { return slices.Contains(searchScopeTrashed, id) }
	for _, tc := range []struct {
		name                                      string
		includeTrashed, showHidden, showSubagents bool
		want                                      []string
	}{
		{
			"everything", true, true, true,
			slices.Concat(searchScopeHidden, searchScopeTrashed, searchScopeSubagents, searchScopeKept),
		},
		{
			"trash excluded", false, true, true,
			slices.Concat(searchScopeHidden, searchScopeSubagents, searchScopeKept),
		},
		{
			"hidden excluded", true, false, true,
			slices.Concat(searchScopeTrashed, searchScopeSubagents, searchScopeKept),
		},
		{
			"subagents excluded", true, true, false,
			slices.Concat(searchScopeHidden, searchScopeTrashed, searchScopeKept),
		},
		{"all excluded", false, false, false, searchScopeKept},
	} {
		var hidden []db.SessionSourceRoot
		if !tc.showHidden {
			hidden = searchScopeHiddenRoots
		}
		// The page has room for exactly the wanted sessions.
		limit := len(tc.want)
		for _, query := range []string{"quokka", "wombat"} {
			for _, sort := range []string{"relevance", "recency"} {
				t.Run("search/"+query+"/"+sort+"/"+tc.name, func(t *testing.T) {
					page, err := store.Search(t.Context(), db.SearchFilter{
						Query: query, Sort: sort, Project: searchScopeProject, Limit: limit,
						IncludeTrashed: tc.includeTrashed, HiddenSources: hidden,
						ExcludeSubagents: !tc.showSubagents,
					})
					require.NoError(t, err)
					var got []string
					for _, r := range page.Results {
						got = append(got, r.SessionID)
						assert.Equal(t, trashed(r.SessionID), r.DeletedAt != nil, "deleted_at on %s", r.SessionID)
					}
					if sort == "recency" {
						assert.Equal(t, tc.want, got)
					} else {
						assert.ElementsMatch(t, tc.want, got)
					}
					assert.Zero(t, page.NextCursor)
				})
			}
		}
		for _, mode := range modes {
			t.Run("content/"+mode.name+"/"+tc.name, func(t *testing.T) {
				f := mode.filter
				f.Project, f.Limit, f.IncludeChildren = searchScopeProject, limit, true
				f.IncludeTrashed, f.HiddenSources = tc.includeTrashed, hidden
				f.ExcludeSubagents = !tc.showSubagents
				page, err := store.SearchContent(t.Context(), f)
				require.NoError(t, err)
				var got []string
				for _, m := range page.Matches {
					got = append(got, m.SessionID)
					assert.Equal(t, trashed(m.SessionID), m.DeletedAt != nil, "deleted_at on %s", m.SessionID)
				}
				assert.ElementsMatch(t, tc.want, got)
				assert.Zero(t, page.NextCursor)
			})
		}
	}
}
