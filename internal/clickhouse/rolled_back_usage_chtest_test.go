//go:build chtest

package clickhouse

import (
	"testing"

	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/clickhouse/chtest"
	"go.kenn.io/agentsview/internal/dbtest"
	"go.kenn.io/agentsview/internal/storage"
)

// TestClickHouseRolledBackUsage checks that a turn's usage stays the same on
// the mirror when the user goes back past the turn between two pushes.
func TestClickHouseRolledBackUsage(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	local := dbtest.OpenTestDB(t)
	dsn, database := chtest.FreshDatabase(t)
	target := Target{URL: dsn, Database: database}
	syncer := newTestSync(t, local, target, storage.PusherOptions{})
	push := func(rolledBack bool) {
		t.Helper()
		dbtest.WriteRolledBackUsage(t, local, rolledBack)
		_, err := syncer.Push(ctx, false, nil)
		require.NoError(t, err)
		require.NoError(t, syncer.syncModelPricing(ctx))
	}
	push(false)
	store, err := NewStore(ctx, target)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	dbtest.AssertRolledBackUsage(t, store)

	push(true)
	dbtest.AssertRolledBackUsage(t, store)
	messages, err := store.GetAllMessages(ctx, "codex:rolled-back-usage")
	require.NoError(t, err)
	require.Len(t, messages, 4, "the second push replaced the removed turn")
}
