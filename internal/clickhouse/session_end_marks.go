package clickhouse

import (
	"context"

	"go.kenn.io/agentsview/internal/db"
	"go.kenn.io/agentsview/internal/readbase"
)

// Session end marks and the input outline are this fork's additions to the
// shared read surface. The mirror holds the end marks the archive pushed,
// which were only marks still in effect; MirrorStubs refuses edits.

func (s sessionsSQL) SessionEndMarksSQL() (string, []any) {
	return (readbase.SessionQueries{}).SessionEndMarksSQL()
}

// InputOutlineSQL selects real user inputs with the same system-message
// filtering search uses.
func (s sessionsSQL) InputOutlineSQL() string {
	return `
		SELECT ordinal, timestamp, content, source_subtype
		FROM messages
		WHERE session_id = ?
			AND role = 'user'
			AND is_system = false
			AND ` + db.ClickHouseSystemPrefixSQL("content", "role") + `
		ORDER BY ordinal` + systemPrefixSettings
}

// ListSessionEndMarks returns the end marks pushed from the archive.
func (s *Store) ListSessionEndMarks(ctx context.Context) ([]db.SessionEndMark, error) {
	return s.sessions().ListSessionEndMarks(ctx)
}

// GetInputOutline returns real user-input messages for a session, ordered by
// ordinal.
func (s *Store) GetInputOutline(
	ctx context.Context, sessionID string,
) ([]db.InputOutlineMessage, error) {
	return s.sessions().GetInputOutline(ctx, sessionID)
}
