//go:build fts5

package db_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/db"
	"go.kenn.io/agentsview/internal/dbtest"
)

// TestUsageSourceRootsStore runs the shared source-directory counting and usage
// filtering parity suite against SQLite in its steady-state journaled cache
// mode. PostgreSQL (Store and HostedStore) and ClickHouse run the same suite.
func TestUsageSourceRootsStore(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d := dbtest.OpenTestDB(t)
	dbtest.SeedUsageSourceRoots(t, d)

	// Register UTC and run background backfill to steady-state coverage so
	// AssertUsageSourceRoots exercises the journaled narrow-window cache path.
	_, err := d.GetDailyUsage(ctx, db.UsageFilter{
		From:     "2026-08-15",
		To:       "2026-08-15",
		Timezone: "UTC",
	})
	require.NoError(t, err)
	require.NoError(t, d.StartUsageCacheBackfill(ctx))
	require.NoError(t, d.WaitUsageCacheBackfill(ctx))

	dbtest.AssertUsageSourceRoots(t, d)
}
