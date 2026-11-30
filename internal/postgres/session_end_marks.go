package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"go.kenn.io/agentsview/internal/db"
)

// pgEndMarkLatestCTE computes, for each session that marked(mark_id, kind)
// yields, the latest activity of the sessions its mark covers, as the SQLite
// archive does (see db.ListSessionEndMarks). A row mark covers the topmost
// ancestor through parent_session_id and every descendant with messages; a
// branch mark covers the marked session and its descendants with messages.
// Trashed sessions count. A parent cycle has no top, so the marked session
// seeds its own row.
const pgEndMarkLatestCTE = `
	up(mark_id, id, parent_id) AS (
		SELECT m.mark_id, s.id, s.parent_session_id
		FROM marked m JOIN sessions s ON s.id = m.mark_id
		WHERE m.kind = 'row'
		UNION
		SELECT u.mark_id, p.id, p.parent_session_id
		FROM up u JOIN sessions p ON p.id = u.parent_id
	),
	seeds(mark_id, id) AS (
		SELECT mark_id, id FROM up
		WHERE COALESCE(parent_id, '') = ''
		   OR NOT EXISTS (SELECT 1 FROM sessions p WHERE p.id = up.parent_id)
		UNION
		SELECT mark_id, mark_id FROM marked
	),
	family(mark_id, id) AS (
		SELECT mark_id, id FROM seeds
		UNION
		SELECT f.mark_id, s.id
		FROM family f JOIN sessions s ON s.parent_session_id = f.id
		WHERE s.message_count > 0
	),
	latest(mark_id, at) AS (
		SELECT f.mark_id, MAX(` + pgSidebarActivityExprS + `)
		FROM family f JOIN sessions s ON s.id = f.id
		GROUP BY f.mark_id
	)`

// SessionEndMarksEditable reports whether the serving role may change
// marks. Like stars, end marks are shared PG dashboard metadata that pg
// serve writes; a schema the role could not migrate has no marks table, or
// a marks table without kinds or states, which stays read-only.
func (s *Store) SessionEndMarksEditable(ctx context.Context) bool {
	var editable bool
	err := s.pg.QueryRowContext(ctx, `
		SELECT COALESCE(has_table_privilege(
			to_regclass('session_end_marks'), 'INSERT, DELETE'), false)`,
	).Scan(&editable)
	return err == nil && editable &&
		s.endMarksHaveColumn(ctx, "kind") && s.endMarksHaveColumn(ctx, "state")
}

// endMarksHaveColumn reports whether the marks table has the named column.
// A schema the role could not migrate predates branch marks (kind) or later
// marks (state).
func (s *Store) endMarksHaveColumn(ctx context.Context, column string) bool {
	var n int
	err := s.pg.QueryRowContext(ctx, `
		SELECT 1 FROM information_schema.columns
		WHERE table_schema = current_schema()
		  AND table_name = 'session_end_marks' AND column_name = $1`,
		column,
	).Scan(&n)
	return err == nil && n == 1
}

// ListSessionEndMarks returns the end marks still in effect, ordered by
// session ID, and deletes the done marks whose covered sessions have newer
// activity, as the SQLite archive does. A later mark stays in effect. A
// schema without the marks table lists none; one whose table predates kinds
// lists every mark as a row mark, and one that predates states lists every
// mark as done.
func (s *Store) ListSessionEndMarks(ctx context.Context) ([]db.SessionEndMark, error) {
	if !pgHasTable(ctx, s.pg, "session_end_marks") {
		return []db.SessionEndMark{}, nil
	}
	kind := "kind"
	if !s.endMarksHaveColumn(ctx, "kind") {
		kind = "'row'"
	}
	state := "m.state"
	if !s.endMarksHaveColumn(ctx, "state") {
		state = "'done'"
	}
	rows, err := s.pg.QueryContext(ctx, `
		WITH RECURSIVE marked(mark_id, kind) AS (
			SELECT session_id, `+kind+` FROM session_end_marks
		),`+pgEndMarkLatestCTE+`
		SELECT m.session_id, m.activity_at, k.kind, `+state+`,
			`+state+` = 'done' AND COALESCE(l.at > m.activity_at, false)
		FROM session_end_marks m
		JOIN marked k ON k.mark_id = m.session_id
		LEFT JOIN latest l ON l.mark_id = m.session_id
		ORDER BY m.session_id`)
	if err != nil {
		return nil, fmt.Errorf("listing session end marks: %w", err)
	}
	defer rows.Close()
	marks := []db.SessionEndMark{}
	type outdatedMark struct {
		id string
		at time.Time
	}
	var outdated []outdatedMark
	for rows.Next() {
		var id, kind, markState string
		var at time.Time
		var stale bool
		if err := rows.Scan(&id, &at, &kind, &markState, &stale); err != nil {
			return nil, fmt.Errorf("scanning session end mark: %w", err)
		}
		if stale {
			outdated = append(outdated, outdatedMark{id: id, at: at})
			continue
		}
		marks = append(marks, db.SessionEndMark{
			SessionID: id, ActivityAt: FormatISO8601(at), Kind: kind, State: markState,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing session end marks: %w", err)
	}
	// Best effort: an outdated mark never lists, so a failed delete, such
	// as under a read-only role, only postpones the cleanup. A mark set
	// again since, including as a later mark, stays.
	stateFilter := ""
	if state != "'done'" {
		stateFilter = " AND state = 'done'"
	}
	for _, mark := range outdated {
		_, _ = s.pg.ExecContext(ctx, `
			DELETE FROM session_end_marks
			WHERE session_id = $1 AND activity_at = $2`+stateFilter,
			mark.id, mark.at)
	}
	return marks, nil
}

// MarkSessionEnded puts a mark of the given kind and state on a session,
// stamped with the covered sessions' latest activity, and replaces an
// earlier mark of either kind or state there. It returns false when the
// session does not exist.
func (s *Store) MarkSessionEnded(
	ctx context.Context, sessionID, kind, state string,
) (db.SessionEndMark, bool, error) {
	if !db.ValidEndMarkKind(kind) {
		return db.SessionEndMark{}, false, fmt.Errorf("unknown end mark kind %q", kind)
	}
	if !db.ValidEndMarkState(state) {
		return db.SessionEndMark{}, false, fmt.Errorf("unknown end mark state %q", state)
	}
	var at time.Time
	err := s.pg.QueryRowContext(ctx, `
		WITH RECURSIVE marked(mark_id, kind) AS (SELECT $1::text, $2::text),`+pgEndMarkLatestCTE+`
		INSERT INTO session_end_marks (session_id, activity_at, kind, state)
		SELECT l.mark_id, l.at, m.kind, $3::text
		FROM latest l JOIN marked m ON m.mark_id = l.mark_id
		WHERE l.at IS NOT NULL
		ON CONFLICT (session_id) DO UPDATE SET
			activity_at = EXCLUDED.activity_at,
			kind = EXCLUDED.kind,
			state = EXCLUDED.state,
			created_at = NOW()
		RETURNING activity_at`,
		sessionID, kind, state,
	).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return db.SessionEndMark{}, false, nil
	}
	if err != nil {
		return db.SessionEndMark{}, false,
			fmt.Errorf("marking session %s ended: %w", sessionID, err)
	}
	return db.SessionEndMark{
		SessionID: sessionID, ActivityAt: FormatISO8601(at), Kind: kind, State: state,
	}, true, nil
}

// UnmarkSessionEnded removes a session's end mark when it has the given
// kind and state, and keeps any other mark. Removing a mark that does not
// exist succeeds.
func (s *Store) UnmarkSessionEnded(ctx context.Context, sessionID, kind, state string) error {
	if !db.ValidEndMarkKind(kind) {
		return fmt.Errorf("unknown end mark kind %q", kind)
	}
	if !db.ValidEndMarkState(state) {
		return fmt.Errorf("unknown end mark state %q", state)
	}
	if _, err := s.pg.ExecContext(ctx,
		`DELETE FROM session_end_marks
		 WHERE session_id = $1 AND kind = $2 AND state = $3`,
		sessionID, kind, state,
	); err != nil {
		return fmt.Errorf("unmarking session %s ended: %w", sessionID, err)
	}
	return nil
}
