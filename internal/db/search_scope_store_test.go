package db_test

import (
	"testing"

	"go.kenn.io/agentsview/internal/dbtest"
)

// TestSearchScopeStore runs the shared session-filter contract on the SQLite
// archive. The PostgreSQL and ClickHouse read stores run it too.
func TestSearchScopeStore(t *testing.T) {
	d := dbtest.OpenTestDB(t)
	if !d.HasFTS(t.Context()) {
		t.Skip("no FTS support")
	}
	dbtest.SeedSearchScope(t, d)
	dbtest.AssertSearchScope(t, d, true)
}
