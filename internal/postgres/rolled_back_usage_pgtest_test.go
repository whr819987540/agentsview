//go:build pgtest

package postgres

import (
	"testing"

	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/dbtest"
)

// TestPGRolledBackUsage checks that a turn's usage stays the same on the
// replica when the user goes back past the turn between two pushes.
func TestPGRolledBackUsage(t *testing.T) {
	t.Parallel()
	syncer, local, _, ctx := newSessionProvenancePushSync(t, pgPushTestSchema)
	dbtest.WriteRolledBackUsage(t, local, false)
	_, err := syncer.Push(ctx, true, nil)
	require.NoError(t, err)
	store, err := NewStore(ctx, testPGURL(t), syncer.schema, true)
	require.NoError(t, err)
	t.Cleanup(func() { store.Close() })
	dbtest.AssertRolledBackUsage(t, store)

	dbtest.WriteRolledBackUsage(t, local, true)
	_, err = syncer.Push(ctx, false, nil)
	require.NoError(t, err)
	dbtest.AssertRolledBackUsage(t, store)
	messages, err := store.GetAllMessages(ctx, "codex:rolled-back-usage")
	require.NoError(t, err)
	require.Len(t, messages, 4, "the second push replaced the removed turn")
}
