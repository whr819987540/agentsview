package db_test

import (
	"testing"

	"go.kenn.io/agentsview/internal/dbtest"
)

// A turn's usage stays the same when the user goes back past the turn.
func TestRolledBackUsage(t *testing.T) {
	t.Parallel()
	local := dbtest.OpenTestDB(t)
	dbtest.WriteRolledBackUsage(t, local, false)
	dbtest.AssertRolledBackUsage(t, local)
	dbtest.WriteRolledBackUsage(t, local, true)
	dbtest.AssertRolledBackUsage(t, local)
}
