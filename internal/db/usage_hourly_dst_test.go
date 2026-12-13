package db_test

import (
	"testing"

	"go.kenn.io/agentsview/internal/dbtest"
)

// TestHourlyUsageDSTParity runs the shared skipped-midnight hourly contract on
// the SQLite archive. The PostgreSQL and ClickHouse read stores run it too.
func TestHourlyUsageDSTParity(t *testing.T) {
	t.Parallel()
	d := dbtest.OpenTestDB(t)
	dbtest.SeedHourlyUsageDSTSessions(t, d)
	dbtest.AssertHourlyUsageDSTParity(t, d)
}
