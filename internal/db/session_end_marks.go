package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// End mark kinds say which sessions a mark covers.
const (
	// EndMarkRow covers the marked session's whole sidebar row: its
	// topmost ancestor and every descendant with messages.
	EndMarkRow = "row"
	// EndMarkBranch covers one branch row of the session tree, such as a
	// fork: the marked session and its descendants with messages. It
	// leaves the rest of the row unmarked.
	EndMarkBranch = "branch"
)

// ValidEndMarkKind reports whether kind names an end mark kind.
func ValidEndMarkKind(kind string) bool {
	return kind == EndMarkRow || kind == EndMarkBranch
}

// End mark states say what a mark means. A session holds at most one mark,
// so setting one state replaces the other.
const (
	// EndMarkDone marks the covered sessions as ended. It stops counting
	// once they have activity after it.
	EndMarkDone = "done"
	// EndMarkLater marks the covered sessions as work to come back to. It
	// stays until it is removed or replaced, whatever activity follows.
	EndMarkLater = "later"
)

// ValidEndMarkState reports whether state names an end mark state.
func ValidEndMarkState(state string) bool {
	return state == EndMarkDone || state == EndMarkLater
}

// SessionEndMark records that the user marked a session as ended (state
// done) or as one to come back to (state later). The mark covers the
// sessions its kind names and holds their latest activity when it was set,
// so a done mark stops counting once they have newer activity. A session
// holds at most one mark.
type SessionEndMark struct {
	SessionID  string `json:"session_id"`
	ActivityAt string `json:"activity_at"`
	Kind       string `json:"kind" enum:"row,branch"`
	State      string `json:"state" enum:"done,later" doc:"done: the covered sessions ended, until they have newer activity; later: come back to them, kept until removed"`
}

// endMarkLatestCTE computes, for each session that marked(mark_id, kind)
// yields, the activity of the sessions its mark covers. A row mark covers
// the topmost ancestor reachable through parent_session_id or an active
// session_continuations link (see activeContinuationChildSQL) and every
// descendant with messages; a branch mark covers the marked session and its
// descendants with messages. Trashed sessions count, since their activity
// still happened after any mark made before it. A parent cycle has no top,
// so the marked session seeds its own row.
//
// latest(mark_id, at) holds the newest covered activity time as stored,
// compared by instant rather than by text; a new mark takes it.
// ending(mark_id, jd) holds the newest activity, as a julian day, that ends
// a done mark. A logical continuation link is a user edit the user can undo,
// so activity reached through one ends a mark only once it happened after the
// link was made: sessions above a link the marked session's own tree hangs
// from never end the mark, and a session below a link ends it only with
// activity after the latest link on the way down. Undoing a link then
// leaves the mark as it was, while new work in the linked sessions still ends
// it. Activity reached through parent_session_id alone always counts.
//
// up(mark_id, id, parent_id, logical, above) walks a row mark up: logical
// says the step to parent_id follows a logical link, above that id was
// reached by climbing one. seeds starts the walk down from the top and from
// each session whose step up is logical, so the marked session's own tree
// keeps counting. ends_after is the julian day after which a session's
// activity ends the mark: 0 for any activity, NULL for none.
var endMarkLatestCTE = `
	up(mark_id, id, parent_id, logical, above) AS (
		SELECT m.mark_id, s.id,
			COALESCE(NULLIF(s.parent_session_id, ''), sc.previous_session_id),
			COALESCE(s.parent_session_id, '') = '' AND sc.session_id IS NOT NULL,
			0
		FROM marked m
		JOIN sessions s ON s.id = m.mark_id
		LEFT JOIN session_continuations sc
			ON sc.session_id = s.id AND ` + activeContinuationChildSQL("s") + `
		WHERE m.kind = 'row'
		UNION
		SELECT u.mark_id, p.id,
			COALESCE(NULLIF(p.parent_session_id, ''), psc.previous_session_id),
			COALESCE(p.parent_session_id, '') = '' AND psc.session_id IS NOT NULL,
			u.above OR u.logical
		FROM up u
		JOIN sessions p ON p.id = u.parent_id
		LEFT JOIN session_continuations psc
			ON psc.session_id = p.id AND ` + activeContinuationChildSQL("p") + `
	),
	seeds(mark_id, id, ends_after) AS (
		SELECT mark_id, id, CASE WHEN above THEN NULL ELSE 0 END FROM up
		WHERE logical
		   OR COALESCE(parent_id, '') = ''
		   OR NOT EXISTS (SELECT 1 FROM sessions p WHERE p.id = up.parent_id)
		UNION
		SELECT mark_id, mark_id, 0 FROM marked
	),
	family(mark_id, id, ends_after) AS (
		SELECT mark_id, id, ends_after FROM seeds
		UNION
		SELECT f.mark_id, s.id, f.ends_after
		FROM family f JOIN sessions s ON s.parent_session_id = f.id
		WHERE s.message_count > 0
		UNION
		-- The scalar MAX is NULL when either side is, so activity above a
		-- link stays unable to end the mark on the way back down.
		SELECT f.mark_id, s.id, MAX(f.ends_after, julianday(sc.updated_at))
		FROM family f
		JOIN session_continuations sc ON sc.previous_session_id = f.id
		JOIN sessions s ON s.id = sc.session_id
		WHERE ` + activeContinuationChildSQL("s") + `
		  AND s.message_count > 0
	),
	activity(mark_id, at, ends_after) AS (
		SELECT f.mark_id, ` + sidebarActivityExprSQLiteS + `, f.ends_after
		FROM family f JOIN sessions s ON s.id = f.id
	),
	latest(mark_id, at) AS (
		-- SQLite takes a bare column from the row that holds the MAX.
		SELECT mark_id, at FROM (
			SELECT mark_id, at, MAX(julianday(at)) FROM activity GROUP BY mark_id
		)
	),
	ending(mark_id, jd) AS (
		SELECT mark_id, MAX(julianday(at)) FROM activity
		WHERE julianday(at) > ends_after
		GROUP BY mark_id
	)`

// SessionEndMarksEditable reports whether marks can change: false on a
// read-only archive.
func (db *DB) SessionEndMarksEditable(context.Context) bool { return !db.readOnly }

// ListSessionEndMarks returns the end marks still in effect, ordered by
// session ID. A done mark stops being in effect once the sessions it covers
// have activity after it that ends it (see endMarkLatestCTE), or when it
// holds no readable time; a writable archive deletes those marks, so
// trashing or deleting the newer session does not bring the mark back. A
// later mark stays in effect. A done mark that only activity from before a
// logical continuation link outlived stays listed: undoing the link restores
// its row, and the client compares each mark with the rows it shows.
func (db *DB) ListSessionEndMarks(ctx context.Context) ([]SessionEndMark, error) {
	return db.ListSessionEndMarksForScope(ctx, nil, nil)
}

// ListSessionEndMarksForScope is ListSessionEndMarks restricted to marks on
// sessions in the given project scope (see curationScopeWhere), for mirror
// pushes. Its cost is bounded by the marks and their rows, not the archive.
func (db *DB) ListSessionEndMarksForScope(
	ctx context.Context, projects, excludeProjects []string,
) ([]SessionEndMark, error) {
	where, args := curationScopeWhere("s", projects, excludeProjects)
	rows, err := db.getReader().QueryContext(ctx, `
		WITH RECURSIVE marked(mark_id, kind) AS (
			SELECT m.session_id, m.kind FROM session_end_marks m
			JOIN sessions s ON s.id = m.session_id`+where+`
		),`+endMarkLatestCTE+`
		SELECT m.session_id, m.activity_at, m.kind, m.state,
			m.state = 'done' AND (julianday(m.activity_at) IS NULL
				OR COALESCE(e.jd > julianday(m.activity_at), 0))
		FROM marked k
		JOIN session_end_marks m ON m.session_id = k.mark_id
		LEFT JOIN ending e ON e.mark_id = m.session_id
		ORDER BY m.session_id`, args...)
	if err != nil {
		return nil, fmt.Errorf("listing session end marks: %w", err)
	}
	defer rows.Close()
	marks := []SessionEndMark{}
	var outdated []SessionEndMark
	for rows.Next() {
		var mark SessionEndMark
		var stale bool
		if err := rows.Scan(
			&mark.SessionID, &mark.ActivityAt, &mark.Kind, &mark.State, &stale,
		); err != nil {
			return nil, fmt.Errorf("scanning session end mark: %w", err)
		}
		if stale {
			outdated = append(outdated, mark)
		} else {
			marks = append(marks, mark)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing session end marks: %w", err)
	}
	if len(outdated) > 0 && !db.readOnly {
		// Best effort: an outdated mark never lists, so a failed delete
		// only postpones the cleanup to the next list.
		_ = db.deleteOutdatedSessionEndMarks(ctx, outdated)
	}
	return marks, nil
}

// deleteOutdatedSessionEndMarks deletes done marks that were outdated when
// listed, unless they were set again since, including as later marks.
func (db *DB) deleteOutdatedSessionEndMarks(
	ctx context.Context, marks []SessionEndMark,
) error {
	db.mu.Lock()
	defer db.mu.Unlock()
	tx, err := db.getWriter().BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("deleting outdated session end marks: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, mark := range marks {
		if _, err := tx.ExecContext(ctx, `
			DELETE FROM session_end_marks
			WHERE session_id = ? AND activity_at = ? AND state = 'done'`,
			mark.SessionID, mark.ActivityAt,
		); err != nil {
			return fmt.Errorf("deleting outdated session end mark %s: %w",
				mark.SessionID, err)
		}
	}
	return tx.Commit()
}

// MarkSessionEnded puts a mark of the given kind and state on a session,
// stamped with the covered sessions' latest activity, and replaces an earlier
// mark of either kind or state there. The server reads that activity from
// every covered session, so a client that loaded only some of them still
// marks all of them. It returns false when the session does not exist.
func (db *DB) MarkSessionEnded(
	ctx context.Context, sessionID, kind, state string,
) (SessionEndMark, bool, error) {
	if err := validateEndMark(kind, state); err != nil {
		return SessionEndMark{}, false, err
	}
	if err := db.requireWritable(); err != nil {
		return SessionEndMark{}, false, err
	}

	db.mu.Lock()
	defer db.mu.Unlock()
	mark := SessionEndMark{SessionID: sessionID, Kind: kind, State: state}
	err := db.getWriter().QueryRow(ctx, `
		WITH RECURSIVE marked(mark_id, kind) AS (SELECT ?, ?),`+endMarkLatestCTE+`
		INSERT INTO session_end_marks (session_id, activity_at, kind, state)
		SELECT l.mark_id, l.at, m.kind, ?
		FROM latest l JOIN marked m ON m.mark_id = l.mark_id
		WHERE l.at IS NOT NULL
		ON CONFLICT(session_id) DO UPDATE SET
			activity_at = excluded.activity_at,
			kind = excluded.kind,
			state = excluded.state,
			created_at = strftime('%Y-%m-%dT%H:%M:%fZ','now')
		RETURNING activity_at`,
		sessionID, kind, state,
	).Scan(&mark.ActivityAt)
	if errors.Is(err, sql.ErrNoRows) {
		return SessionEndMark{}, false, nil
	}
	if err != nil {
		return SessionEndMark{}, false,
			fmt.Errorf("marking session %s ended: %w", sessionID, err)
	}
	return mark, true, nil
}

// UnmarkSessionEnded removes a session's end mark when it has the given
// kind and state, and keeps any other mark, so a late request to remove a
// done mark cannot remove the later mark that replaced it. Removing a mark
// that does not exist succeeds.
func (db *DB) UnmarkSessionEnded(ctx context.Context, sessionID, kind, state string) error {
	if err := validateEndMark(kind, state); err != nil {
		return err
	}
	if err := db.requireWritable(); err != nil {
		return err
	}

	db.mu.Lock()
	defer db.mu.Unlock()
	if _, err := db.getWriter().Exec(ctx,
		`DELETE FROM session_end_marks
		 WHERE session_id = ? AND kind = ? AND state = ?`,
		sessionID, kind, state,
	); err != nil {
		return fmt.Errorf("unmarking session %s ended: %w", sessionID, err)
	}
	return nil
}

// validateEndMark checks an end mark's kind and state.
func validateEndMark(kind, state string) error {
	if !ValidEndMarkKind(kind) {
		return fmt.Errorf("unknown end mark kind %q", kind)
	}
	if !ValidEndMarkState(state) {
		return fmt.Errorf("unknown end mark state %q", state)
	}
	return nil
}
