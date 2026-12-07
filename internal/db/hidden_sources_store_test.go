package db_test

import (
	"testing"

	"go.kenn.io/agentsview/internal/dbtest"
)

// TestHiddenSourcesStore runs the shared hidden-root contract on the SQLite
// archive. The PostgreSQL and ClickHouse read stores run it too.
func TestHiddenSourcesStore(t *testing.T) {
	d := dbtest.OpenTestDB(t)
	if !d.HasFTS(t.Context()) {
		t.Skip("no FTS support")
	}
	dbtest.SeedHiddenSources(t, d)
	dbtest.AssertHiddenSources(t, d)
}
