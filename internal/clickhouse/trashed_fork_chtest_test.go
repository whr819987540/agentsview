//go:build chtest

package clickhouse

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/clickhouse/chtest"
	"go.kenn.io/agentsview/internal/db"
	"go.kenn.io/agentsview/internal/dbtest"
	"go.kenn.io/agentsview/internal/service"
	"go.kenn.io/agentsview/internal/storage"
)

func TestTrashedForkReadsWithForkContext(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	local := dbtest.OpenTestDB(t)
	dbtest.SeedSession(t, local, "parent", "proj", dbtest.WithMessageCounts(1, 1))
	dbtest.SeedSession(t, local, "fork", "proj", dbtest.WithMessageCounts(1, 1), func(s *db.Session) {
		s.ParentSessionID, s.RelationshipType = new("parent"), "fork"
		s.StartedAt = new("2026-07-01T11:00:00Z")
	})
	dbtest.SeedMessages(t, local,
		db.Message{SessionID: "parent", Role: "user", Content: "shared question", ContentLength: 15, Timestamp: "2026-07-01T10:00:00Z"},
		db.Message{SessionID: "fork", Role: "user", Content: "fork question", ContentLength: 13, Timestamp: "2026-07-01T11:00:00Z"},
	)
	require.NoError(t, local.SoftDeleteSession(ctx, "fork"))
	dsn, database := chtest.FreshDatabase(t)
	target := Target{URL: dsn, Database: database}
	_, err := newTestSync(t, local, target, storage.PusherOptions{}).Push(ctx, false, nil)
	require.NoError(t, err)
	store, err := NewStore(ctx, target)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	svc := service.NewReadOnlyBackend(store)

	list, err := svc.Messages(ctx, "fork", service.MessageFilter{Limit: 10, IncludeForkContext: true})
	require.NoError(t, err)
	contents := make([]string, len(list.Messages))
	for i, m := range list.Messages {
		contents[i] = m.Content
	}
	assert.Equal(t, []string{"shared question", "parent", "fork question"}, contents)
	outline, err := svc.InputOutline(ctx, "fork", true)
	require.NoError(t, err)
	assert.Equal(t, 2, outline.Count)
}
