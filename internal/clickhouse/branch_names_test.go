package clickhouse

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"go.kenn.io/agentsview/internal/db"
)

func TestClickHouseSearchBranchNamesSQLHiddenSources(t *testing.T) {
	t.Parallel()
	q, args := clickhouseSearchBranchNamesSQL(db.BranchQuery{
		Projects:        []string{"proj-a"},
		ExcludeProjects: []string{"proj-b"},
		Search:          "feat",
		Limit:           25,
		Scope:           db.BranchScopeRoots,
		HiddenSources: []db.SessionSourceRoot{
			{Agent: "claude", Path: "/roots/hidden"},
		},
	})
	assert.Contains(t, q, "AND project IN (?)")
	assert.Contains(t, q, "AND project NOT IN (?)")
	assert.Contains(t, q, "AND git_branch ILIKE ?")
	assert.Contains(t, q, "AND NOT ((agent = ? AND (COALESCE(file_path, '') = ? OR startsWith(COALESCE(file_path, ''), ?) OR startsWith(COALESCE(file_path, ''), ?))))")
	assert.Contains(t, q, "LIMIT ?")
	assert.Equal(t, []any{
		"proj-a",
		"proj-b",
		"%feat%",
		"claude",
		"/roots/hidden",
		"/roots/hidden/",
		"/roots/hidden#",
		26,
	}, args)
}
