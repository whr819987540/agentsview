package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// ErrSessionContinuationInvalid identifies an invalid logical continuation
// request: empty IDs, self-link, cycle across native or logical parents, a
// target that already has a native parent, or a subagent predecessor.
var ErrSessionContinuationInvalid = errors.New("invalid session continuation")

const maxSessionContinuationChainNodes = 200

// SessionContinuation records a user-specified logical continuation edge
// between two independent sessions (for example, a planning session followed
// by a separate execution window).
type SessionContinuation struct {
	SessionID         string `json:"session_id"`
	PreviousSessionID string `json:"previous_session_id"`
	CreatedAt         string `json:"created_at"`
	UpdatedAt         string `json:"updated_at"`
}

// SessionContinuationNode is one session in a logical continuation tree.
type SessionContinuationNode struct {
	ID                string                    `json:"id"`
	Project           string                    `json:"project"`
	Agent             string                    `json:"agent"`
	AgentLabel        string                    `json:"agent_label,omitempty"`
	DisplayName       *string                   `json:"display_name,omitempty"`
	FirstMessage      *string                   `json:"first_message,omitempty"`
	MessageCount      int                       `json:"message_count"`
	StartedAt         *string                   `json:"started_at,omitempty"`
	EndedAt           *string                   `json:"ended_at,omitempty"`
	CreatedAt         string                    `json:"created_at"`
	DeletedAt         *string                   `json:"deleted_at,omitempty"`
	PreviousSessionID string                    `json:"previous_session_id,omitempty"`
	Depth             int                       `json:"depth"`
	IsActive          bool                      `json:"is_active"`
	Children          []SessionContinuationNode `json:"children"`
}

// SessionContinuationChain describes the logical continuation neighborhood and
// full tree around one session.
type SessionContinuationChain struct {
	ActiveSessionID string                    `json:"active_session_id"`
	Root            *SessionContinuationNode  `json:"root,omitempty"`
	Previous        *SessionContinuationNode  `json:"previous,omitempty"`
	Next            []SessionContinuationNode `json:"next"`
	Truncated       bool                      `json:"truncated,omitempty"`
}

// ListSessionContinuations returns all stored logical continuation edges,
// ordered by session_id. Soft-deleted endpoints are included so restored
// sessions recover their relationships without a reload.
func (db *DB) ListSessionContinuations(ctx context.Context) ([]SessionContinuation, error) {
	rows, err := db.getReader().QueryContext(ctx, `
		SELECT session_id, previous_session_id, created_at, updated_at
		FROM session_continuations
		ORDER BY session_id`)
	if err != nil {
		return nil, fmt.Errorf("listing session continuations: %w", err)
	}
	defer rows.Close()

	out := []SessionContinuation{}
	for rows.Next() {
		var c SessionContinuation
		if err := rows.Scan(&c.SessionID, &c.PreviousSessionID, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scanning session continuation: %w", err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing session continuations: %w", err)
	}
	return out, nil
}

// SetSessionContinuation records or replaces the logical predecessor of
// sessionID. It returns sql.ErrNoRows when either session does not exist and
// ErrSessionContinuationInvalid when the edge violates the tree invariants.
func (db *DB) SetSessionContinuation(
	ctx context.Context, sessionID, previousSessionID string,
) (SessionContinuation, error) {
	if err := db.requireWritable(); err != nil {
		return SessionContinuation{}, err
	}
	sessionID = strings.TrimSpace(sessionID)
	previousSessionID = strings.TrimSpace(previousSessionID)
	if err := validateSessionContinuationIDs(sessionID, previousSessionID); err != nil {
		return SessionContinuation{}, err
	}

	db.mu.Lock()
	defer db.mu.Unlock()
	w := db.getWriter()
	tx, err := w.BeginTx(ctx, nil)
	if err != nil {
		return SessionContinuation{}, fmt.Errorf("beginning session continuation write: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := validateSessionContinuationTx(ctx, tx, sessionID, previousSessionID); err != nil {
		return SessionContinuation{}, err
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO session_continuations (session_id, previous_session_id)
		VALUES (?, ?)
		ON CONFLICT(session_id) DO UPDATE SET
			previous_session_id = excluded.previous_session_id,
			updated_at = strftime('%Y-%m-%dT%H:%M:%fZ','now')`,
		sessionID, previousSessionID,
	); err != nil {
		return SessionContinuation{}, fmt.Errorf("saving session continuation: %w", err)
	}

	var saved SessionContinuation
	if err := tx.QueryRowContext(ctx, `
		SELECT session_id, previous_session_id, created_at, updated_at
		FROM session_continuations
		WHERE session_id = ?`, sessionID,
	).Scan(&saved.SessionID, &saved.PreviousSessionID, &saved.CreatedAt, &saved.UpdatedAt); err != nil {
		return SessionContinuation{}, fmt.Errorf("loading saved session continuation: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return SessionContinuation{}, fmt.Errorf("committing session continuation: %w", err)
	}
	return saved, nil
}

// ClearSessionContinuation removes the logical predecessor of sessionID.
// Clearing a session with no logical predecessor succeeds without error.
func (db *DB) ClearSessionContinuation(ctx context.Context, sessionID string) error {
	if err := db.requireWritable(); err != nil {
		return err
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil
	}

	db.mu.Lock()
	defer db.mu.Unlock()
	if _, err := db.getWriter().Exec(ctx,
		`DELETE FROM session_continuations WHERE session_id = ?`, sessionID,
	); err != nil {
		return fmt.Errorf("clearing session continuation %s: %w", sessionID, err)
	}
	return nil
}

// GetSessionContinuationChain returns the logical continuation tree containing
// sessionID along with its direct predecessor and successors. It returns
// (nil, nil) when sessionID does not exist in sessions. When sessionID has no
// logical predecessor or successors, Root and Previous are nil and Next is
// empty.
func (db *DB) GetSessionContinuationChain(
	ctx context.Context, sessionID string,
) (*SessionContinuationChain, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil, nil
	}
	r := db.getReader()

	active, found, err := loadContinuationNode(ctx, r, sessionID)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, nil
	}

	var prevNode *SessionContinuationNode
	if active.PreviousSessionID != "" {
		node, ok, err := loadContinuationNode(ctx, r, active.PreviousSessionID)
		if err != nil {
			return nil, err
		}
		if ok {
			prevNode = &node
		}
	}

	nextNodes, err := loadDirectContinuationChildren(ctx, r, sessionID)
	if err != nil {
		return nil, err
	}

	chain := &SessionContinuationChain{
		ActiveSessionID: sessionID,
		Previous:        prevNode,
		Next:            nextNodes,
	}
	if prevNode == nil && len(nextNodes) == 0 {
		return chain, nil
	}

	rootID, err := findLogicalContinuationRoot(ctx, r, sessionID)
	if err != nil {
		return nil, err
	}

	root, truncated, err := loadLogicalContinuationTree(ctx, r, rootID, sessionID)
	if err != nil {
		return nil, err
	}
	chain.Root = root
	chain.Truncated = truncated
	return chain, nil
}

func validateSessionContinuationIDs(sessionID, previousSessionID string) error {
	switch {
	case sessionID == "":
		return fmt.Errorf("%w: session_id is required", ErrSessionContinuationInvalid)
	case previousSessionID == "":
		return fmt.Errorf("%w: previous_session_id is required", ErrSessionContinuationInvalid)
	case sessionID == previousSessionID:
		return fmt.Errorf("%w: a session cannot continue from itself", ErrSessionContinuationInvalid)
	default:
		return nil
	}
}

// validateSessionContinuationTx enforces the single-parent, non-subagent, and
// combined-graph acyclicity invariants for sessionID -> previousSessionID.
func validateSessionContinuationTx(
	ctx context.Context, tx *sql.Tx, sessionID, previousSessionID string,
) error {
	if err := validateSessionContinuationIDs(sessionID, previousSessionID); err != nil {
		return err
	}

	var childParent, childRel string
	if err := tx.QueryRowContext(ctx, `
		SELECT COALESCE(parent_session_id, ''), relationship_type
		FROM sessions WHERE id = ?`, sessionID,
	).Scan(&childParent, &childRel); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return sql.ErrNoRows
		}
		return fmt.Errorf("loading session %s: %w", sessionID, err)
	}
	if childParent != "" {
		return fmt.Errorf(
			"%w: session %s already has a native parent session",
			ErrSessionContinuationInvalid, sessionID,
		)
	}
	if childRel == "subagent" {
		return fmt.Errorf(
			"%w: subagent session %s cannot be a logical continuation",
			ErrSessionContinuationInvalid, sessionID,
		)
	}

	var prevExists bool
	if err := tx.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM sessions WHERE id = ?)`, previousSessionID,
	).Scan(&prevExists); err != nil {
		return fmt.Errorf("checking previous session %s: %w", previousSessionID, err)
	}
	if !prevExists {
		return sql.ErrNoRows
	}

	// Walk upward from previousSessionID along the combined effective-parent
	// graph (native parent_session_id takes precedence over logical
	// previous_session_id). Reject if the path reaches sessionID (cycle) or
	// passes through any subagent (prevents attaching under a Subagents group).
	var reachesChild, hasSubagent bool
	if err := tx.QueryRowContext(ctx, `
		WITH RECURSIVE ancestors(id, relationship_type, parent_id) AS (
			SELECT s.id, s.relationship_type,
				COALESCE(NULLIF(s.parent_session_id, ''), sc.previous_session_id)
			FROM sessions s
			LEFT JOIN session_continuations sc ON sc.session_id = s.id
			WHERE s.id = ?
			UNION
			SELECT p.id, p.relationship_type,
				COALESCE(NULLIF(p.parent_session_id, ''), psc.previous_session_id)
			FROM ancestors a
			JOIN sessions p ON p.id = a.parent_id
			LEFT JOIN session_continuations psc ON psc.session_id = p.id
			WHERE COALESCE(a.parent_id, '') != ''
		)
		SELECT
			EXISTS (SELECT 1 FROM ancestors WHERE id = ?),
			EXISTS (SELECT 1 FROM ancestors WHERE relationship_type = 'subagent')`,
		previousSessionID, sessionID,
	).Scan(&reachesChild, &hasSubagent); err != nil {
		return fmt.Errorf("validating session continuation ancestry: %w", err)
	}
	if reachesChild {
		return fmt.Errorf(
			"%w: %s is already a descendant of %s",
			ErrSessionContinuationInvalid, previousSessionID, sessionID,
		)
	}
	if hasSubagent {
		return fmt.Errorf(
			"%w: %s belongs to a subagent hierarchy and cannot be a logical predecessor",
			ErrSessionContinuationInvalid, previousSessionID,
		)
	}
	return nil
}

const continuationNodeSelectCols = `
	s.id, s.project, s.agent, s.agent_label,
	COALESCE(s.display_name, s.session_name),
	s.first_message, s.message_count,
	s.started_at, s.ended_at, s.created_at, s.deleted_at,
	COALESCE(sc.previous_session_id, '')`

func scanContinuationNode(rs rowScanner, extraDest ...any) (SessionContinuationNode, error) {
	var (
		n            SessionContinuationNode
		displayName  sql.NullString
		firstMessage sql.NullString
		startedAt    sql.NullString
		endedAt      sql.NullString
		deletedAt    sql.NullString
	)
	dest := []any{
		&n.ID, &n.Project, &n.Agent, &n.AgentLabel,
		&displayName, &firstMessage, &n.MessageCount,
		&startedAt, &endedAt, &n.CreatedAt, &deletedAt,
		&n.PreviousSessionID,
	}
	dest = append(dest, extraDest...)
	if err := rs.Scan(dest...); err != nil {
		return SessionContinuationNode{}, err
	}
	n.DisplayName = nonEmptyNullStringPtr(displayName)
	n.FirstMessage = nonEmptyNullStringPtr(firstMessage)
	n.StartedAt = nonEmptyNullStringPtr(startedAt)
	n.EndedAt = nonEmptyNullStringPtr(endedAt)
	n.DeletedAt = nonEmptyNullStringPtr(deletedAt)
	n.Children = []SessionContinuationNode{}
	return n, nil
}

func loadContinuationNode(
	ctx context.Context, r *readerHandle, id string,
) (SessionContinuationNode, bool, error) {
	row := r.QueryRowContext(ctx, `
		SELECT `+continuationNodeSelectCols+`
		FROM sessions s
		LEFT JOIN session_continuations sc ON sc.session_id = s.id
		WHERE s.id = ?`, id)
	node, err := scanContinuationNode(row)
	if errors.Is(err, sql.ErrNoRows) {
		return SessionContinuationNode{}, false, nil
	}
	if err != nil {
		return SessionContinuationNode{}, false, fmt.Errorf("loading continuation node %s: %w", id, err)
	}
	return node, true, nil
}

func loadDirectContinuationChildren(
	ctx context.Context, r *readerHandle, previousSessionID string,
) ([]SessionContinuationNode, error) {
	rows, err := r.QueryContext(ctx, `
		SELECT `+continuationNodeSelectCols+`
		FROM session_continuations sc
		JOIN sessions s ON s.id = sc.session_id
		WHERE sc.previous_session_id = ?
		ORDER BY `+sidebarActivityExprSQLiteS+` DESC, s.id DESC`, previousSessionID)
	if err != nil {
		return nil, fmt.Errorf("loading continuation children for %s: %w", previousSessionID, err)
	}
	defer rows.Close()

	children := []SessionContinuationNode{}
	for rows.Next() {
		node, err := scanContinuationNode(rows)
		if err != nil {
			return nil, fmt.Errorf("scanning continuation child for %s: %w", previousSessionID, err)
		}
		children = append(children, node)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("loading continuation children for %s: %w", previousSessionID, err)
	}
	return children, nil
}

func findLogicalContinuationRoot(
	ctx context.Context, r *readerHandle, sessionID string,
) (string, error) {
	seen := map[string]bool{sessionID: true}
	cur := sessionID
	for len(seen) <= maxSessionContinuationChainNodes {
		var prev string
		err := r.QueryRowContext(ctx,
			`SELECT previous_session_id FROM session_continuations WHERE session_id = ?`, cur,
		).Scan(&prev)
		if errors.Is(err, sql.ErrNoRows) {
			return cur, nil
		}
		if err != nil {
			return "", fmt.Errorf("walking logical continuation root from %s: %w", cur, err)
		}
		if prev == "" || seen[prev] {
			return cur, nil
		}
		seen[prev] = true
		cur = prev
	}
	return cur, nil
}

func loadLogicalContinuationTree(
	ctx context.Context, r *readerHandle, rootID, activeSessionID string,
) (*SessionContinuationNode, bool, error) {
	rows, err := r.QueryContext(ctx, `
		WITH RECURSIVE tree(id, depth) AS (
			SELECT ?, 0
			UNION ALL
			SELECT sc.session_id, t.depth + 1
			FROM tree t
			JOIN session_continuations sc ON sc.previous_session_id = t.id
			WHERE t.depth < ?
		)
		SELECT `+continuationNodeSelectCols+`, t.depth
		FROM tree t
		JOIN sessions s ON s.id = t.id
		LEFT JOIN session_continuations sc ON sc.session_id = s.id
		ORDER BY t.depth ASC, `+sidebarActivityExprSQLiteS+` DESC, s.id DESC
		LIMIT ?`,
		rootID, maxSessionContinuationChainNodes, maxSessionContinuationChainNodes+1,
	)
	if err != nil {
		return nil, false, fmt.Errorf("loading logical continuation tree from %s: %w", rootID, err)
	}
	defer rows.Close()

	byID := make(map[string]SessionContinuationNode)
	childrenByParent := make(map[string][]string)
	truncated := false
	for rows.Next() {
		var depth int
		node, err := scanContinuationNode(rows, &depth)
		if err != nil {
			return nil, false, fmt.Errorf("scanning logical continuation tree node: %w", err)
		}
		if len(byID) >= maxSessionContinuationChainNodes {
			truncated = true
			continue
		}
		if _, exists := byID[node.ID]; exists {
			continue
		}
		byID[node.ID] = node
		if node.ID != rootID && node.PreviousSessionID != "" {
			childrenByParent[node.PreviousSessionID] = append(
				childrenByParent[node.PreviousSessionID], node.ID,
			)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("loading logical continuation tree from %s: %w", rootID, err)
	}
	if _, ok := byID[rootID]; !ok {
		return nil, truncated, nil
	}

	root := assembleContinuationTree(
		rootID, 0, activeSessionID, byID, childrenByParent, map[string]bool{},
	)
	return &root, truncated, nil
}

func assembleContinuationTree(
	id string,
	depth int,
	activeSessionID string,
	byID map[string]SessionContinuationNode,
	childrenByParent map[string][]string,
	visited map[string]bool,
) SessionContinuationNode {
	node := byID[id]
	node.Depth = depth
	node.IsActive = id == activeSessionID
	node.Children = []SessionContinuationNode{}
	visited[id] = true
	for _, childID := range childrenByParent[id] {
		if visited[childID] {
			continue
		}
		if _, ok := byID[childID]; !ok {
			continue
		}
		node.Children = append(node.Children, assembleContinuationTree(
			childID, depth+1, activeSessionID, byID, childrenByParent, visited,
		))
	}
	return node
}

// copySessionContinuationsTx migrates session_continuations from an attached
// old_db during full archive rebuild, remapping either endpoint through
// _codex_page_metadata when Codex sessions moved to page IDs and skipping any
// edge that no longer satisfies the tree invariants.
func copySessionContinuationsTx(ctx context.Context, tx *sql.Tx) error {
	candidates, err := readOldSessionContinuationsTx(ctx, tx)
	if err != nil {
		return err
	}

	for _, c := range candidates {
		if err := validateSessionContinuationTx(ctx, tx, c.SessionID, c.PreviousSessionID); err != nil {
			if errors.Is(err, ErrSessionContinuationInvalid) || errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return fmt.Errorf("validating copied session continuation %s: %w", c.SessionID, err)
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT OR IGNORE INTO main.session_continuations
				(session_id, previous_session_id, created_at, updated_at)
			VALUES (?, ?, ?, ?)`,
			c.SessionID, c.PreviousSessionID, c.CreatedAt, c.UpdatedAt,
		); err != nil {
			return fmt.Errorf("copying session continuation %s: %w", c.SessionID, err)
		}
	}
	return nil
}

func readOldSessionContinuationsTx(ctx context.Context, tx *sql.Tx) ([]SessionContinuation, error) {
	rows, err := tx.QueryContext(ctx, `
		WITH resolved AS (
			SELECT
				CASE
					WHEN EXISTS (SELECT 1 FROM main.sessions WHERE id = old_c.session_id)
					THEN old_c.session_id
					ELSE COALESCE(mapped_s.target_id, old_c.session_id)
				END AS session_id,
				CASE
					WHEN EXISTS (SELECT 1 FROM main.sessions WHERE id = old_c.previous_session_id)
					THEN old_c.previous_session_id
					ELSE COALESCE(mapped_p.target_id, old_c.previous_session_id)
				END AS previous_session_id,
				old_c.created_at,
				old_c.updated_at
			FROM old_db.session_continuations old_c
			LEFT JOIN _codex_page_metadata mapped_s ON mapped_s.source_id = old_c.session_id
			LEFT JOIN _codex_page_metadata mapped_p ON mapped_p.source_id = old_c.previous_session_id
		)
		SELECT r.session_id, r.previous_session_id, r.created_at, r.updated_at
		FROM resolved r
		JOIN main.sessions s ON s.id = r.session_id
		JOIN main.sessions p ON p.id = r.previous_session_id
		WHERE r.session_id != r.previous_session_id
		ORDER BY r.session_id`)
	if err != nil {
		return nil, fmt.Errorf("reading session continuations from old archive: %w", err)
	}
	defer rows.Close()

	var candidates []SessionContinuation
	for rows.Next() {
		var c SessionContinuation
		if err := rows.Scan(&c.SessionID, &c.PreviousSessionID, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scanning old session continuation: %w", err)
		}
		candidates = append(candidates, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading session continuations from old archive: %w", err)
	}
	return candidates, nil
}
