package db

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// storedContinuationEdges returns the stored logical links as child ->
// previous.
func storedContinuationEdges(t *testing.T, d *DB) map[string]string {
	t.Helper()
	list, err := d.ListSessionContinuations(t.Context())
	require.NoError(t, err)
	edges := map[string]string{}
	for _, c := range list {
		edges[c.SessionID] = c.PreviousSessionID
	}
	return edges
}

// insertContinuationRaw stores a logical link without validation, the way
// builds before the all-edges cycle check could leave one.
func insertContinuationRaw(t *testing.T, d *DB, sessionID, previousSessionID string) {
	t.Helper()
	_, err := d.getWriter().Exec(t.Context(),
		`INSERT INTO session_continuations (session_id, previous_session_id) VALUES (?, ?)`,
		sessionID, previousSessionID)
	require.NoError(t, err)
}

// formatContinuationTree writes a tree as id(child,child) for comparison.
func formatContinuationTree(node *SessionContinuationNode) string {
	if node == nil {
		return ""
	}
	if len(node.Children) == 0 {
		return node.ID
	}
	parts := make([]string, 0, len(node.Children))
	for i := range node.Children {
		parts = append(parts, formatContinuationTree(&node.Children[i]))
	}
	return node.ID + "(" + strings.Join(parts, ",") + ")"
}

// assertTreePreviousMatchesParent checks that every node of a continuation
// tree names its tree parent as its previous session and the root names
// none, so no node is shown as both the previous and a child of another.
func assertTreePreviousMatchesParent(t *testing.T, node *SessionContinuationNode, parentID string) {
	t.Helper()
	if node == nil {
		return
	}
	assert.Equal(t, parentID, node.PreviousSessionID, "previous of tree node %s", node.ID)
	for i := range node.Children {
		assertTreePreviousMatchesParent(t, &node.Children[i], node.ID)
	}
}

func nodeIDs(nodes []SessionContinuationNode) []string {
	ids := []string{}
	for _, n := range nodes {
		ids = append(ids, n.ID)
	}
	return ids
}

func TestSetSessionContinuationRejectsCycleThroughInactiveLink(t *testing.T) {
	tests := []struct {
		name string
		// links are child -> previous, made before the sync.
		links     [][2]string
		sessionID string
		prevID    string
	}{
		{
			name:      "the inactive link's predecessor continues its child",
			links:     [][2]string{{"b", "a"}},
			sessionID: "a", prevID: "b",
		},
		{
			name:      "the predecessor reaches the child through a logical successor",
			links:     [][2]string{{"b", "a"}, {"c", "b"}},
			sessionID: "a", prevID: "c",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := testDB(t)
			ctx := t.Context()
			for _, id := range []string{"a", "b", "c", "n"} {
				insertSession(t, d, id, "alpha")
			}
			want := map[string]string{}
			for _, link := range tt.links {
				_, err := d.SetSessionContinuation(ctx, link[0], link[1])
				require.NoError(t, err)
				want[link[0]] = link[1]
			}
			// A later sync finds b's native parent. b's logical link to a
			// stays stored but no longer takes effect.
			insertSession(t, d, "b", "alpha", func(s *Session) {
				s.ParentSessionID = new("n")
				s.RelationshipType = "continuation"
			})

			_, err := d.SetSessionContinuation(ctx, tt.sessionID, tt.prevID)
			require.ErrorIs(t, err, ErrSessionContinuationInvalid)
			assert.Equal(t, want, storedContinuationEdges(t, d),
				"a rejected link leaves the stored links unchanged")
		})
	}
}

func TestImportCurationRejectsCycleThroughInactiveLink(t *testing.T) {
	ctx := t.Context()
	src := testDB(t)
	insertSession(t, src, "a", "alpha")
	insertSession(t, src, "b", "alpha")
	_, err := src.SetSessionContinuation(ctx, "a", "b")
	require.NoError(t, err)
	doc, err := src.ExportCuration(ctx)
	require.NoError(t, err)

	dst := testDB(t)
	insertSession(t, dst, "a", "alpha")
	insertSession(t, dst, "b", "alpha")
	insertSession(t, dst, "n", "alpha")
	_, err = dst.SetSessionContinuation(ctx, "b", "a")
	require.NoError(t, err)
	insertSession(t, dst, "b", "alpha", func(s *Session) {
		s.ParentSessionID = new("n")
		s.RelationshipType = "continuation"
	})

	res, err := dst.ImportCuration(ctx, doc, CurationImportOptions{})
	require.NoError(t, err)
	assert.Equal(t, CurationImportCounts{}, res.Continuations)
	assert.Equal(t, map[string]string{"b": "a"}, storedContinuationEdges(t, dst),
		"the import skips a link that closes a loop through an inactive link")
}

func TestSessionContinuationChainLeavesOutInactiveLinks(t *testing.T) {
	tests := []struct {
		name   string
		resync func(*Session)
	}{
		{
			name: "the child gains a native parent",
			resync: func(s *Session) {
				s.ParentSessionID = new("n")
				s.RelationshipType = "continuation"
			},
		},
		{
			name:   "the child becomes a subagent",
			resync: func(s *Session) { s.RelationshipType = "subagent" },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := testDB(t)
			ctx := t.Context()
			for _, id := range []string{"a", "b", "c", "n"} {
				insertSession(t, d, id, "alpha")
			}
			_, err := d.SetSessionContinuation(ctx, "b", "a")
			require.NoError(t, err)
			_, err = d.SetSessionContinuation(ctx, "c", "b")
			require.NoError(t, err)
			insertSession(t, d, "b", "alpha", tt.resync)

			fromA, err := d.GetSessionContinuationChain(ctx, "a")
			require.NoError(t, err)
			require.NotNil(t, fromA)
			assert.Nil(t, fromA.Previous)
			assert.Empty(t, fromA.Next, "a's inactive successor is not its continuation")
			assert.Nil(t, fromA.Root)
			assert.Nil(t, fromA.InactivePrevious)

			fromB, err := d.GetSessionContinuationChain(ctx, "b")
			require.NoError(t, err)
			require.NotNil(t, fromB)
			assert.Nil(t, fromB.Previous, "b's own link is inactive")
			require.NotNil(t, fromB.InactivePrevious, "b still shows its inactive link")
			assert.Equal(t, "a", fromB.InactivePrevious.ID)
			assert.Equal(t, []string{"c"}, nodeIDs(fromB.Next))
			assert.Equal(t, "b(c)", formatContinuationTree(fromB.Root))
			assertTreePreviousMatchesParent(t, fromB.Root, "")

			fromC, err := d.GetSessionContinuationChain(ctx, "c")
			require.NoError(t, err)
			require.NotNil(t, fromC)
			require.NotNil(t, fromC.Previous)
			assert.Equal(t, "b", fromC.Previous.ID)
			assert.Nil(t, fromC.InactivePrevious)
			assert.Equal(t, "b(c)", formatContinuationTree(fromC.Root))

			assert.Equal(t, map[string]string{"b": "a", "c": "b"}, storedContinuationEdges(t, d),
				"the sync keeps the user's links")
		})
	}
}

func TestSessionContinuationChainStaysSaneWithStoredCycle(t *testing.T) {
	type want struct {
		previous string
		next     []string
		tree     string
	}
	tests := []struct {
		name string
		// native maps a session to its native parent.
		native map[string]string
		// links are child -> previous, stored without validation.
		links [][2]string
		want  map[string]want
	}{
		{
			name:   "a cycle closed through an inactive link",
			native: map[string]string{"b": "n"},
			links:  [][2]string{{"b", "a"}, {"a", "b"}},
			want: map[string]want{
				"a": {previous: "b", next: []string{}, tree: "b(a)"},
				"b": {previous: "", next: []string{"a"}, tree: "b(a)"},
			},
		},
		{
			name:  "a two-session cycle",
			links: [][2]string{{"b", "a"}, {"a", "b"}},
			want: map[string]want{
				"a": {previous: "", next: []string{"b"}, tree: "a(b)"},
				"b": {previous: "a", next: []string{}, tree: "a(b)"},
			},
		},
		{
			name:  "a three-session cycle with a tail",
			links: [][2]string{{"b", "a"}, {"c", "b"}, {"a", "c"}, {"d", "c"}},
			want: map[string]want{
				"a": {previous: "", next: []string{"b"}, tree: "a(b(c(d)))"},
				"c": {previous: "b", next: []string{"d"}, tree: "a(b(c(d)))"},
				"d": {previous: "c", next: []string{}, tree: "a(b(c(d)))"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := testDB(t)
			ctx := t.Context()
			for _, id := range []string{"a", "b", "c", "d", "n"} {
				insertSession(t, d, id, "alpha", func(s *Session) {
					if parent := tt.native[id]; parent != "" {
						s.ParentSessionID = new(parent)
						s.RelationshipType = "continuation"
					}
				})
			}
			for _, link := range tt.links {
				insertContinuationRaw(t, d, link[0], link[1])
			}

			for id, w := range tt.want {
				chain, err := d.GetSessionContinuationChain(ctx, id)
				require.NoError(t, err, id)
				require.NotNil(t, chain, id)
				if w.previous == "" {
					assert.Nil(t, chain.Previous, "previous of %s", id)
				} else if assert.NotNil(t, chain.Previous, "previous of %s", id) {
					assert.Equal(t, w.previous, chain.Previous.ID, "previous of %s", id)
					assert.NotContains(t, nodeIDs(chain.Next), chain.Previous.ID,
						"%s's previous is not also its next", id)
				}
				assert.Nil(t, chain.InactivePrevious,
					"%s's inactive predecessor already descends from it", id)
				assert.Equal(t, w.next, nodeIDs(chain.Next), "next of %s", id)
				assert.Equal(t, w.tree, formatContinuationTree(chain.Root), "tree from %s", id)
				assertTreePreviousMatchesParent(t, chain.Root, "")
			}
		})
	}
}

func TestSessionEndMarksIgnoreInactiveLinks(t *testing.T) {
	d := testDB(t)
	ctx := t.Context()
	insertSession(t, d, "plan", "alpha", func(s *Session) {
		s.EndedAt = new("2026-10-01T10:00:00Z")
	})
	insertSession(t, d, "exec", "alpha", func(s *Session) {
		s.EndedAt = new("2026-10-01T11:00:00Z")
	})
	_, err := d.SetSessionContinuation(ctx, "exec", "plan")
	require.NoError(t, err)
	setContinuationLinkedAt(t, d, "exec", "2026-10-01T11:30:00Z")
	mark, ok, err := d.MarkSessionEnded(ctx, "plan", EndMarkRow, EndMarkDone)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "2026-10-01T11:00:00Z", mark.ActivityAt)

	// A later sync makes exec a subagent with no parent it can find, and
	// exec has new activity after the link.
	insertSession(t, d, "exec", "alpha", func(s *Session) {
		s.RelationshipType = "subagent"
		s.EndedAt = new("2026-10-01T12:00:00Z")
	})

	marks, err := d.ListSessionEndMarks(ctx)
	require.NoError(t, err)
	assert.Equal(t, []SessionEndMark{mark}, marks,
		"activity in a session whose link is inactive does not end the mark")
}
