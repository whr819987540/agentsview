//go:build pgtest

package postgres

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/service"
)

func TestPGTrashedForkReadsWithForkContext(t *testing.T) {
	pgURL := testPGURL(t)
	pg := mwEnsureSchema(t, pgURL)
	t.Cleanup(func() { assert.NoError(t, pg.Close()) })
	ctx := t.Context()
	_, err := pg.ExecContext(ctx, `
		INSERT INTO sessions
			(id, machine, project, agent, message_count, user_message_count,
			 parent_session_id, relationship_type, started_at, deleted_at)
		VALUES
			('parent', 'test', 'proj', 'claude', 1, 1,
			 NULL, '', '2026-07-01T10:00:00Z', NULL),
			('fork', 'test', 'proj', 'claude', 1, 1,
			 'parent', 'fork', '2026-07-01T11:00:00Z', NOW())
	`)
	require.NoError(t, err)
	_, err = pg.ExecContext(ctx, `
		INSERT INTO messages (session_id, ordinal, role, content, content_length, timestamp)
		VALUES
			('parent', 0, 'user', 'shared question', 15, '2026-07-01T10:00:00Z'),
			('fork', 0, 'user', 'fork question', 13, '2026-07-01T11:00:00Z')
	`)
	require.NoError(t, err)
	store := mwNewStore(t, pgURL)
	t.Cleanup(func() { assert.NoError(t, store.Close()) })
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
