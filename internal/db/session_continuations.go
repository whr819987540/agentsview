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
	// InactivePrevious is the stored logical predecessor of the active
	// session when that link no longer takes effect, because a sync gave the
	// session a native parent or made it a subagent. It is not part of Root,
	// and it is omitted when the predecessor already descends from the
	// session, so no session is shown as both its predecessor and successor.
	InactivePrevious *SessionContinuationNode `json:"inactive_previous,omitempty"`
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

// activeContinuationChildSQL is the condition under which a stored logical
// link takes effect, for the sessions row alias of the link's child: the
// child has no native parent and is not a subagent. A sync can give a linked
// session a native parent or make it a subagent; its link then stays stored
// but is inactive, and every relationship read leaves it out, the way the
// sidebar lets the native parent win.
func activeContinuationChildSQL(alias string) string {
	return "COALESCE(" + alias + ".parent_session_id, '') = '' AND " +
		alias + ".relationship_type != 'subagent'"
}

// GetSessionContinuationChain returns the logical continuation tree containing
// sessionID along with its direct predecessor and successors. It returns
// (nil, nil) when sessionID does not exist in sessions. When sessionID has no
// logical predecessor or successors, Root and Previous are nil and Next is
// empty.
//
// Only active links count (see activeContinuationChildSQL); an inactive link
// of sessionID itself is reported as InactivePrevious. Archives written
// before every edge was checked can hold a cycle of active links. The tree
// breaks it at the cycle's smallest session ID, which becomes the root and
// loses its own link, so every session appears once and its Previous is its
// parent in the tree.
func (db *DB) GetSessionContinuationChain(
	ctx context.Context, sessionID string,
) (*SessionContinuationChain, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil, nil
	}
	r := db.getReader()

	active, storedPrevID, found, err := loadContinuationNode(ctx, r, sessionID)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, nil
	}

	rootID, err := findLogicalContinuationRoot(ctx, r, sessionID)
	if err != nil {
		return nil, err
	}

	var prevNode *SessionContinuationNode
	if active.PreviousSessionID != "" && sessionID != rootID {
		node, _, ok, err := loadContinuationNode(ctx, r, active.PreviousSessionID)
		if err != nil {
			return nil, err
		}
		if ok {
			if node.ID == rootID {
				node.PreviousSessionID = ""
			}
			prevNode = &node
		}
	}

	nextNodes, err := loadDirectContinuationChildren(ctx, r, sessionID, rootID)
	if err != nil {
		return nil, err
	}

	chain := &SessionContinuationChain{
		ActiveSessionID: sessionID,
		Previous:        prevNode,
		Next:            nextNodes,
	}
	if active.PreviousSessionID == "" && storedPrevID != "" && storedPrevID != sessionID {
		node, _, ok, err := loadContinuationNode(ctx, r, storedPrevID)
		if err != nil {
			return nil, err
		}
		if ok {
			chain.InactivePrevious = &node
		}
	}
	if prevNode == nil && len(nextNodes) == 0 {
		return chain, nil
	}

	root, truncated, err := loadLogicalContinuationTree(ctx, r, rootID, sessionID)
	if err != nil {
		return nil, err
	}
	chain.Root = root
	chain.Truncated = truncated
	if chain.InactivePrevious != nil && continuationTreeHas(root, chain.InactivePrevious.ID) {
		// The inactive link closes a loop through the active ones; the
		// predecessor already shows as a successor.
		chain.InactivePrevious = nil
	}
	return chain, nil
}

// continuationTreeHas reports whether id is a node of the tree under node.
func continuationTreeHas(node *SessionContinuationNode, id string) bool {
	if node == nil {
		return false
	}
	if node.ID == id {
		return true
	}
	for i := range node.Children {
		if continuationTreeHas(&node.Children[i], id) {
			return true
		}
	}
	return false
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
// acyclicity invariants for sessionID -> previousSessionID. Acyclicity covers
// every native and stored logical edge, active or not.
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

	// Walk upward from previousSessionID along every parent edge: the native
	// parent_session_id and the stored logical link, including a link that
	// is inactive because its session also has a native parent or is a
	// subagent. A later sync can drop that native parent and revive the
	// link, so a new link that closes a loop through it is a cycle too.
	// Reject if the walk reaches sessionID.
	//
	// effective marks ancestors reached along the edges the sidebar follows:
	// the native parent, else the logical link. Reject if one of those is a
	// subagent, so the new link cannot attach under a Subagents group.
	var reachesChild, hasSubagent bool
	if err := tx.QueryRowContext(ctx, `
		WITH RECURSIVE ancestors(id, effective) AS (
			SELECT ?, 1
			UNION
			SELECT s.parent_session_id, a.effective
			FROM ancestors a
			JOIN sessions s ON s.id = a.id
			WHERE COALESCE(s.parent_session_id, '') != ''
			UNION
			SELECT sc.previous_session_id,
				a.effective AND COALESCE(s.parent_session_id, '') = ''
			FROM ancestors a
			JOIN session_continuations sc ON sc.session_id = a.id
			JOIN sessions s ON s.id = a.id
		)
		SELECT
			EXISTS (SELECT 1 FROM ancestors WHERE id = ?),
			EXISTS (
				SELECT 1 FROM ancestors a
				JOIN sessions s ON s.id = a.id
				WHERE a.effective AND s.relationship_type = 'subagent'
			)`,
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

// continuationNodeSelectCols selects a SessionContinuationNode from sessions
// s left joined to its stored link sc. The previous session is the active
// link's only.
var continuationNodeSelectCols = `
	s.id, s.project, s.agent, s.agent_label,
	COALESCE(s.display_name, s.session_name),
	s.first_message, s.message_count,
	s.started_at, s.ended_at, s.created_at, s.deleted_at,
	CASE WHEN ` + activeContinuationChildSQL("s") + `
		THEN COALESCE(sc.previous_session_id, '') ELSE '' END`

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

// loadContinuationNode loads session id as a continuation node, along with
// the predecessor its stored link names, whether or not that link is active.
func loadContinuationNode(
	ctx context.Context, r *readerHandle, id string,
) (SessionContinuationNode, string, bool, error) {
	row := r.QueryRowContext(ctx, `
		SELECT `+continuationNodeSelectCols+`, COALESCE(sc.previous_session_id, '')
		FROM sessions s
		LEFT JOIN session_continuations sc ON sc.session_id = s.id
		WHERE s.id = ?`, id)
	var storedPrevID string
	node, err := scanContinuationNode(row, &storedPrevID)
	if errors.Is(err, sql.ErrNoRows) {
		return SessionContinuationNode{}, "", false, nil
	}
	if err != nil {
		return SessionContinuationNode{}, "", false, fmt.Errorf("loading continuation node %s: %w", id, err)
	}
	return node, storedPrevID, true, nil
}

// loadDirectContinuationChildren loads the sessions whose active link names
// previousSessionID, except rootID: in a cycle, the root's link points back
// into its own tree and does not count.
func loadDirectContinuationChildren(
	ctx context.Context, r *readerHandle, previousSessionID, rootID string,
) ([]SessionContinuationNode, error) {
	rows, err := r.QueryContext(ctx, `
		SELECT `+continuationNodeSelectCols+`
		FROM session_continuations sc
		JOIN sessions s ON s.id = sc.session_id
		WHERE sc.previous_session_id = ? AND sc.session_id != ?
			AND `+activeContinuationChildSQL("s")+`
		ORDER BY `+sidebarActivityExprSQLiteS+` DESC, s.id DESC`, previousSessionID, rootID)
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

// findLogicalContinuationRoot walks up the active links from sessionID to
// the top of its tree. When the walk comes back to a session it passed, the
// links form a cycle; the root is then the cycle's smallest session ID, so
// every session on the cycle and below it reads the same tree.
func findLogicalContinuationRoot(
	ctx context.Context, r *readerHandle, sessionID string,
) (string, error) {
	// step records how many links the walk took to reach each session.
	step := map[string]int{sessionID: 0}
	cur := sessionID
	for len(step) <= maxSessionContinuationChainNodes {
		var prev string
		err := r.QueryRowContext(ctx, `
			SELECT sc.previous_session_id
			FROM session_continuations sc
			JOIN sessions s ON s.id = sc.session_id
			WHERE sc.session_id = ? AND `+activeContinuationChildSQL("s"), cur,
		).Scan(&prev)
		if errors.Is(err, sql.ErrNoRows) {
			return cur, nil
		}
		if err != nil {
			return "", fmt.Errorf("walking logical continuation root from %s: %w", cur, err)
		}
		if prev == "" {
			return cur, nil
		}
		if start, seen := step[prev]; seen {
			// The cycle is every session reached from prev's step onward.
			root := prev
			for id, s := range step {
				if s >= start {
					root = min(root, id)
				}
			}
			return root, nil
		}
		step[prev] = len(step)
		cur = prev
	}
	return cur, nil
}

// loadLogicalContinuationTree loads the tree of active links under rootID.
// The walk never steps back into rootID, so a cycle through the root ends
// there; each session has at most one link, so no other cycle can be
// reached from the root.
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
			JOIN sessions c ON c.id = sc.session_id
			WHERE t.depth < ? AND sc.session_id != ?
				AND `+activeContinuationChildSQL("c")+`
		)
		SELECT `+continuationNodeSelectCols+`, t.depth
		FROM tree t
		JOIN sessions s ON s.id = t.id
		LEFT JOIN session_continuations sc ON sc.session_id = s.id
		ORDER BY t.depth ASC, `+sidebarActivityExprSQLiteS+` DESC, s.id DESC
		LIMIT ?`,
		rootID, maxSessionContinuationChainNodes, rootID, maxSessionContinuationChainNodes+1,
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
		rootID, "", 0, activeSessionID, byID, childrenByParent, map[string]bool{},
	)
	return &root, truncated, nil
}

// assembleContinuationTree builds the node id under parentID ("" for the
// root). Each node's PreviousSessionID is its parent in the tree, so the
// root names none even when its stored link closes a cycle.
func assembleContinuationTree(
	id string,
	parentID string,
	depth int,
	activeSessionID string,
	byID map[string]SessionContinuationNode,
	childrenByParent map[string][]string,
	visited map[string]bool,
) SessionContinuationNode {
	node := byID[id]
	node.PreviousSessionID = parentID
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
			childID, id, depth+1, activeSessionID, byID, childrenByParent, visited,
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
