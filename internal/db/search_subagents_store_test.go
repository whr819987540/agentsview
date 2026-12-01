package db_test

import (
	"testing"

	"go.kenn.io/agentsview/internal/dbtest"
)

// TestSubagentSearchStore runs the shared subagent-exclusion contract on the
// SQLite archive. The PostgreSQL and ClickHouse read stores run it too.
func TestSubagentSearchStore(t *testing.T) {
	d := dbtest.OpenTestDB(t)
	if !d.HasFTS(t.Context()) {
		t.Skip("no FTS support")
	}
	dbtest.SeedSubagentSearch(t, d)
	dbtest.AssertSubagentSearch(t, d)
}
