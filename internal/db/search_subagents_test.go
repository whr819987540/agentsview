package db

import (
	"fmt"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The sessions seedSubagentSearch writes and the ones left once subagents
// are excluded. dbtest.AssertSubagentSearch covers full-text search and
// paging on every backend; these tests cover every content mode on SQLite,
// including semantic search, which needs an internal fake vector searcher.
var (
	subagentSearchAll  = []string{"sub", "run", "cont", "fork", "top"}
	subagentSearchKept = []string{"cont", "fork", "top"}
)

// seedSubagentSearch writes five sessions whose one message holds "zebra": a
// top-level session, a Claude Task subagent, an unattended run that a
// launcher link nests under the top-level session (as claude -p or codex exec
// runs are), a fork, and a continuation. It returns a vector searcher with
// one hit per session, best first in subagentSearchAll order.
func seedSubagentSearch(t *testing.T, d *DB) *fakeVectorSearcher {
	t.Helper()
	seed := func(id, body string, opts ...func(*Session)) {
		t.Helper()
		insertSession(t, d, id, "proj", append([]func(*Session){func(s *Session) {
			s.Agent = "claude"
			s.UserMessageCount = 2
		}}, opts...)...)
		insertMessages(t, d, userMsg(id, 0, body))
	}
	child := func(rel string) func(*Session) {
		return func(s *Session) {
			s.ParentSessionID = new("top")
			s.RelationshipType = rel
		}
	}
	seed("top", "zebra question at top level")
	seed("fork", "zebra in a fork", child("fork"))
	seed("cont", "zebra after a continuation", child("continuation"))
	seed("sub", "zebra inside the subagent", child("subagent"))
	seed("run", "zebra in an unattended run")
	_, err := d.SetSessionExternalParent(t.Context(), "run", "top")
	require.NoError(t, err)
	run, err := d.GetSession(t.Context(), "run")
	require.NoError(t, err)
	require.NotNil(t, run)
	require.Equal(t, "subagent", run.RelationshipType, "a launcher link nests the run as a subagent")

	hits := make([]VectorHit, 0, len(subagentSearchAll))
	for i, id := range subagentSearchAll {
		hits = append(hits, VectorHit{
			SessionID: id, Ordinal: 0, Score: float32(len(subagentSearchAll) - i),
			Subordinate: id != "top" && id != "cont", Snippet: "zebra",
		})
	}
	return &fakeVectorSearcher{hits: hits}
}

func TestSearchContentExcludeSubagents(t *testing.T) {
	for _, mode := range []string{"substring", "regex", "fts", "terms", "semantic", "hybrid"} {
		t.Run(mode, func(t *testing.T) {
			d := testDB(t)
			if mode == "fts" || mode == "hybrid" {
				requireFTS(t, d)
			}
			d.SetVectorSearcher(seedSubagentSearch(t, d))
			for _, exclude := range []bool{false, true} {
				t.Run(fmt.Sprintf("exclude=%t", exclude), func(t *testing.T) {
					// IncludeChildren lets the lexical modes see child
					// sessions, so only the exclusion can drop them.
					page, err := d.SearchContent(t.Context(), ContentSearchFilter{
						Pattern: "zebra", Mode: mode, Limit: 50,
						IncludeChildren: true, ExcludeSubagents: exclude,
					})
					require.NoError(t, err)
					ids := matchSessionIDs(page)
					slices.Sort(ids)
					ids = slices.Compact(ids)
					want := subagentSearchAll
					if exclude {
						want = subagentSearchKept
					}
					assert.ElementsMatch(t, want, ids)
				})
			}
		})
	}
}

// TestSearchContentExcludeSubagentsFillsLimit pins that the vector leg fetches
// more candidates when the exclusion drops every hit of the first fetch,
// instead of returning a short page.
func TestSearchContentExcludeSubagentsFillsLimit(t *testing.T) {
	d := testDB(t)
	seedSearchSession(t, d, "top", "proj", [][2]string{{"user", "zebra question at top level"}})
	seedSubagentSession(t, d, "sub", "top", "proj", [][2]string{{"user", "zebra inside the subagent"}})
	hits := make([]VectorHit, 0, 2*SemanticOverfetchMin+1)
	for i := range 2 * SemanticOverfetchMin {
		hits = append(hits, VectorHit{
			SessionID: "sub", Ordinal: i, OrdinalStart: i, OrdinalEnd: i,
			Subordinate: true, Score: 0.9, Snippet: "zebra",
		})
	}
	hits = append(hits, VectorHit{SessionID: "top", Ordinal: 0, Score: 0.5, Snippet: "zebra"})
	searcher := &fakeVectorSearcher{hits: hits}
	d.SetVectorSearcher(searcher)

	page, err := d.SearchContent(t.Context(), ContentSearchFilter{
		Pattern: "zebra", Mode: "semantic", Limit: 1, ExcludeSubagents: true,
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"top"}, matchSessionIDs(page))
	assert.Greater(t, searcher.calls, 1, "the first fetch held only subagent hits")
}
