package db

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// seedLogicalSidebarTrees stores trees joined by logical links: a chain, a
// link from a fork, a link into another project, a link whose predecessor is
// trashed, a cycle from before links were checked, and trees without links.
func seedLogicalSidebarTrees(t *testing.T, d *DB) {
	t.Helper()
	ctx := t.Context()
	for _, item := range []struct {
		id, parent, relation, project, date, path string
		automated                                 bool
	}{
		{id: "plan", project: "alpha", date: "01"},
		{id: "plan-sub", parent: "plan", relation: "subagent", project: "alpha", date: "02"},
		{id: "exec", project: "alpha", date: "05"},
		{id: "exec-fork", parent: "exec", relation: "fork", project: "alpha", date: "06"},
		{id: "review", project: "alpha", date: "20"},
		{id: "beta-plan", project: "beta", date: "03"},
		{id: "alpha-exec", project: "alpha", date: "18"},
		{id: "trashed-plan", project: "alpha", date: "04"},
		{id: "after-trashed", project: "alpha", date: "17"},
		{id: "cycle-a", project: "alpha", date: "07"},
		{id: "cycle-b", project: "alpha", date: "16"},
		{id: "cycle-tail", project: "alpha", date: "08"},
		{id: "hidden-plan", project: "alpha", date: "09", path: "/hidden/plan.jsonl"},
		{id: "visible-exec", project: "alpha", date: "15"},
		{id: "hidden-alone", project: "alpha", date: "21", path: "/hidden/alone.jsonl"},
		{id: "automated-plan", project: "alpha", date: "10", automated: true},
		{id: "after-automated", project: "alpha", date: "14"},
		{id: "tie-a", project: "alpha", date: "12"},
		{id: "tie-b", project: "beta", date: "12"},
		{id: "tie-c", project: "alpha", date: "12"},
		{id: "single", project: "alpha", date: "13"},
	} {
		insertSession(t, d, item.id, item.project, func(s *Session) {
			s.EndedAt = new("2026-01-" + item.date + "T00:00:00Z")
			s.UserMessageCount = 2
			if item.parent != "" {
				s.ParentSessionID, s.RelationshipType = new(item.parent), item.relation
			}
			if item.path != "" {
				s.FilePath = new(item.path)
			}
			if item.automated {
				s.IsAutomated = true
			}
		})
	}
	for _, link := range [][2]string{
		{"exec", "plan"},
		{"review", "exec-fork"},
		{"alpha-exec", "beta-plan"},
		{"after-trashed", "trashed-plan"},
		{"visible-exec", "hidden-plan"},
		{"after-automated", "automated-plan"},
	} {
		_, err := d.SetSessionContinuation(ctx, link[0], link[1])
		require.NoError(t, err)
	}
	_, err := d.getWriter().Exec(ctx, `
		INSERT INTO session_continuations (session_id, previous_session_id)
		VALUES ('cycle-a', 'cycle-b'), ('cycle-b', 'cycle-a'), ('cycle-tail', 'cycle-b')`)
	require.NoError(t, err)
	require.NoError(t, d.SoftDeleteSession(ctx, "trashed-plan"))
}

func readSidebarPages(t *testing.T, d *DB, filter SessionFilter) []SidebarSessionIndex {
	t.Helper()
	var pages []SidebarSessionIndex
	for {
		page, err := d.GetSidebarSessionIndex(t.Context(), filter)
		require.NoError(t, err)
		pages = append(pages, page)
		if page.NextCursor == "" {
			return pages
		}
		require.Less(t, len(pages), 50, "the cursor must advance")
		filter.Cursor = page.NextCursor
	}
}

// Pages read from the most recent sessions must hold the same trees, in the
// same order, as pages read from every session.
func TestSidebarLogicalTreePagesFromRecentSessionsMatchFullRead(t *testing.T) {
	t.Parallel()
	d := testDB(t)
	seedLogicalSidebarTrees(t, d)
	for _, filter := range []SessionFilter{
		{},
		{ExcludeAutomated: true},
		{HiddenSources: []SessionSourceRoot{{Agent: defaultAgent, Path: "/hidden"}}},
	} {
		for limit := 1; limit <= 4; limit++ {
			filter.Limit = limit
			require.True(t, sidebarUseRecentRoots(filter))
			full := filter
			full.ExcludeProject = "not-in-fixture"
			require.False(t, sidebarUseRecentRoots(full))
			assert.Equal(t, readSidebarPages(t, d, full), readSidebarPages(t, d, filter),
				"filter=%+v", filter)
		}
	}
}

func TestSidebarLogicalTreePageJoinsLinkedTrees(t *testing.T) {
	t.Parallel()
	d := testDB(t)
	seedLogicalSidebarTrees(t, d)
	pages := readSidebarPages(t, d, SessionFilter{
		Limit: 1, HiddenSources: []SessionSourceRoot{{Agent: defaultAgent, Path: "/hidden"}},
	})
	var trees [][]string
	for _, page := range pages {
		var ids []string
		for _, row := range page.Sessions {
			ids = append(ids, row.ID)
		}
		trees = append(trees, ids)
		assert.Equal(t, len(pages), page.Total)
	}
	assert.Equal(t, [][]string{
		{"review", "exec-fork", "exec", "plan-sub", "plan"},
		{"alpha-exec", "beta-plan"},
		{"after-trashed"},
		{"cycle-b", "cycle-tail", "cycle-a"},
		{"visible-exec"},
		{"after-automated", "automated-plan"},
		{"single"},
		{"tie-c"},
		{"tie-b"},
		{"tie-a"},
	}, trees)
}

// The first page of an archive with links must not read every session: the
// recent sessions come from the activity index and everything else by ID.
func TestSidebarLogicalFirstPageSeeksSessions(t *testing.T) {
	t.Parallel()
	d := testDB(t)
	_, err := d.getWriter().ExecContext(t.Context(), `
		WITH RECURSIVE seq(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM seq WHERE n < 400)
		INSERT INTO sessions (id, project, machine, agent, message_count, user_message_count, started_at)
		SELECT printf('session-%04d', n), 'project', 'local', 'claude', 4, 2, '2026-01-01T00:00:00Z' FROM seq`)
	require.NoError(t, err)
	_, err = d.SetSessionContinuation(t.Context(), "session-0002", "session-0001")
	require.NoError(t, err)
	_, err = d.getWriter().ExecContext(t.Context(), `ANALYZE`)
	require.NoError(t, err)

	f := SessionFilter{Limit: 1, IncludeOrphans: true, SidebarTree: true, ExcludeAutomated: true}
	predicates := buildSidebarPredicates(f)
	parts := buildLogicalTreeParts(f, "root_candidates")
	plan := queryPlanOf(t, d, sidebarRecentLogicalRootsQuery(f, predicates, parts, 8),
		append(append([]any{}, predicates.rootArgs...), parts.fullArgs...)...)
	// SQLite calls the walk down the activity index a scan, although the
	// query's LIMIT ends it after one window of recent sessions.
	const recentWalk = "SCAN sessions USING INDEX idx_sessions_recent_utc"
	assert.Contains(t, plan, recentWalk)
	assert.Contains(t, sidebarRecentLogicalRootsQuery(f, predicates, parts, 8), "LIMIT 8")
	for line := range strings.SplitSeq(plan, "\n") {
		if line == recentWalk {
			continue
		}
		for _, alias := range []string{"sessions", "s", "p", "c", "gp"} {
			assert.False(t, strings.HasPrefix(line, fmt.Sprintf("SCAN %s ", alias)) || line == "SCAN "+alias,
				"%q reads every session\n%s", line, plan)
		}
	}
}
