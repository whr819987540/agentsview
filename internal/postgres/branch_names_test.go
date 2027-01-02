package postgres

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"go.kenn.io/agentsview/internal/db"
)

func TestPGSearchBranchNamesSQLHiddenSources(t *testing.T) {
	t.Parallel()
	q, args := pgSearchBranchNamesSQL(db.BranchQuery{
		Projects:        []string{"proj-a"},
		ExcludeProjects: []string{"proj-b"},
		Search:          "feat",
		Limit:           25,
		Scope:           db.BranchScopeRoots,
		HiddenSources: []db.SessionSourceRoot{
			{Agent: "claude", Path: "/roots/hidden"},
		},
	})
	assert.Contains(t, q, "AND project IN ($1)")
	assert.Contains(t, q, "AND project NOT IN ($2)")
	assert.Contains(t, q, `AND git_branch ILIKE $3 ESCAPE '\'`)
	assert.Contains(t, q, "AND NOT ((agent = $4 AND (COALESCE(file_path, '') = $5 OR left(COALESCE(file_path, ''), length($6)) = $7 OR left(COALESCE(file_path, ''), length($8)) = $9)))")
	assert.Contains(t, q, "LIMIT $10")
	assert.Equal(t, []any{
		"proj-a",
		"proj-b",
		"%feat%",
		"claude",
		"/roots/hidden",
		"/roots/hidden/",
		"/roots/hidden/",
		"/roots/hidden#",
		"/roots/hidden#",
		26,
	}, args)
}
