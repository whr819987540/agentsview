package server_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.kenn.io/agentsview/internal/db"
)

type sessionContinuationsBody struct {
	Continuations []db.SessionContinuation `json:"continuations"`
	Editable      bool                     `json:"editable"`
}

func TestSessionContinuationHandlers(t *testing.T) {
	te := setup(t)
	te.seedSession(t, "plan", "alpha", 4)
	te.seedSession(t, "exec-1", "alpha", 4)
	te.seedSession(t, "exec-2", "beta", 4)
	te.seedSession(t, "native-fork", "alpha", 2, func(s *db.Session) {
		s.ParentSessionID = new("plan")
		s.RelationshipType = "fork"
	})

	// Initially empty and editable.
	w := te.get(t, "/api/v1/session-continuations")
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	list := decode[sessionContinuationsBody](t, w)
	assert.Empty(t, list.Continuations)
	assert.True(t, list.Editable)

	// Isolated session chain returns empty root and next.
	w = te.get(t, "/api/v1/sessions/plan/continuation-chain")
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	chain := decode[db.SessionContinuationChain](t, w)
	assert.Equal(t, "plan", chain.ActiveSessionID)
	assert.Nil(t, chain.Root)
	assert.Nil(t, chain.Previous)
	assert.Empty(t, chain.Next)

	// Missing session chain returns 404.
	w = te.get(t, "/api/v1/sessions/missing/continuation-chain")
	require.Equal(t, http.StatusNotFound, w.Code, "body: %s", w.Body.String())

	// Link exec-1 -> plan and exec-2 -> exec-1.
	w = te.put(t, "/api/v1/sessions/exec-1/continuation", `{"previous_session_id":"plan"}`)
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	saved := decode[db.SessionContinuation](t, w)
	assert.Equal(t, "exec-1", saved.SessionID)
	assert.Equal(t, "plan", saved.PreviousSessionID)

	w = te.put(t, "/api/v1/sessions/exec-2/continuation", `{"previous_session_id":"exec-1"}`)
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	// List returns both edges.
	w = te.get(t, "/api/v1/session-continuations")
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	list = decode[sessionContinuationsBody](t, w)
	require.Len(t, list.Continuations, 2)

	// Chain for exec-1 shows Root=plan, Previous=plan, Next=[exec-2].
	w = te.get(t, "/api/v1/sessions/exec-1/continuation-chain")
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	chain = decode[db.SessionContinuationChain](t, w)
	require.NotNil(t, chain.Root)
	assert.Equal(t, "plan", chain.Root.ID)
	require.NotNil(t, chain.Previous)
	assert.Equal(t, "plan", chain.Previous.ID)
	require.Len(t, chain.Next, 1)
	assert.Equal(t, "exec-2", chain.Next[0].ID)

	// Invalid writes return 400 or 404.
	w = te.put(t, "/api/v1/sessions/plan/continuation", `{"previous_session_id":"exec-2"}`)
	require.Equal(t, http.StatusBadRequest, w.Code, "cycle rejected: %s", w.Body.String())
	w = te.put(t, "/api/v1/sessions/native-fork/continuation", `{"previous_session_id":"exec-1"}`)
	require.Equal(t, http.StatusBadRequest, w.Code, "native fork cannot have logical predecessor: %s", w.Body.String())
	w = te.put(t, "/api/v1/sessions/exec-1/continuation", `{"previous_session_id":"missing"}`)
	require.Equal(t, http.StatusNotFound, w.Code, "missing predecessor: %s", w.Body.String())

	// Clear continuation is 204 and idempotent.
	w = te.del(t, "/api/v1/sessions/exec-1/continuation")
	require.Equal(t, http.StatusNoContent, w.Code, "body: %s", w.Body.String())
	w = te.del(t, "/api/v1/sessions/exec-1/continuation")
	require.Equal(t, http.StatusNoContent, w.Code, "body: %s", w.Body.String())

	w = te.get(t, "/api/v1/session-continuations")
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	list = decode[sessionContinuationsBody](t, w)
	require.Len(t, list.Continuations, 1)
	assert.Equal(t, "exec-2", list.Continuations[0].SessionID)
}

func TestSessionContinuationMutationsEmitSSE(t *testing.T) {
	te := setup(t)
	te.seedSession(t, "plan", "alpha", 4)
	te.seedSession(t, "exec-1", "alpha", 4)

	eventsCh, unsub := te.broadcaster.Subscribe()
	defer unsub()

	// Invalid writes must not emit refresh events.
	w := te.put(t, "/api/v1/sessions/exec-1/continuation", `{"previous_session_id":"missing"}`)
	require.Equal(t, http.StatusNotFound, w.Code, "body: %s", w.Body.String())
	assert.Empty(t, eventsCh)

	// Setting a logical continuation emits a sessions refresh event.
	w = te.put(t, "/api/v1/sessions/exec-1/continuation", `{"previous_session_id":"plan"}`)
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	require.Len(t, eventsCh, 1)
	assert.Equal(t, "sessions", (<-eventsCh).Scope)

	// Clearing a logical continuation emits a sessions refresh event.
	w = te.del(t, "/api/v1/sessions/exec-1/continuation")
	require.Equal(t, http.StatusNoContent, w.Code, "body: %s", w.Body.String())
	require.Len(t, eventsCh, 1)
	assert.Equal(t, "sessions", (<-eventsCh).Scope)
}

func TestSessionContinuationWriteReturns503WhileWriterClosed(t *testing.T) {
	te := setup(t)
	te.seedSession(t, "a", "alpha", 2)
	te.seedSession(t, "b", "alpha", 2)
	require.NoError(t, te.db.CloseWriter())
	defer func() { assert.NoError(t, te.db.ReopenWriter()) }()

	w := te.put(t, "/api/v1/sessions/b/continuation", `{"previous_session_id":"a"}`)
	require.Equal(t, http.StatusServiceUnavailable, w.Code, "body: %s", w.Body.String())
}

func TestSessionContinuationsOnReplicaAreEmptyAndReadOnly(t *testing.T) {
	te := setupPGMode(t)
	te.seedSession(t, "a1", "alpha", 2)

	w := te.get(t, "/api/v1/session-continuations")
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	list := decode[sessionContinuationsBody](t, w)
	assert.Empty(t, list.Continuations)
	assert.False(t, list.Editable)

	w = te.get(t, "/api/v1/sessions/a1/continuation-chain")
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	chain := decode[db.SessionContinuationChain](t, w)
	assert.Equal(t, "a1", chain.ActiveSessionID)
	assert.Nil(t, chain.Root)
	assert.Empty(t, chain.Next)

	w = te.get(t, "/api/v1/sessions/missing/continuation-chain")
	require.Equal(t, http.StatusNotFound, w.Code, "body: %s", w.Body.String())

	w = te.put(t, "/api/v1/sessions/a1/continuation", `{"previous_session_id":"a2"}`)
	require.Equal(t, http.StatusNotImplemented, w.Code, "body: %s", w.Body.String())
	assertErrorResponse(t, w, "not available in remote mode")

	w = te.del(t, "/api/v1/sessions/a1/continuation")
	require.Equal(t, http.StatusNotImplemented, w.Code, "body: %s", w.Body.String())
	assertErrorResponse(t, w, "not available in remote mode")
}

func TestSidebarIndexAgentTreeExemptHTTP(t *testing.T) {
	te := setup(t)
	te.seedSession(t, "agy-root", "alpha", 4, func(s *db.Session) {
		s.Agent = "antigravity-cli"
		s.UserMessageCount = 2
	})
	te.seedSession(t, "claude-child", "alpha", 4, func(s *db.Session) {
		s.Agent = "claude"
		s.UserMessageCount = 2
	})
	te.seedSession(t, "solo-claude", "alpha", 4, func(s *db.Session) {
		s.Agent = "claude"
		s.UserMessageCount = 2
	})

	w := te.put(t, "/api/v1/sessions/claude-child/continuation", `{"previous_session_id":"agy-root"}`)
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	// Without agent_tree_exempt, only the matching agent row is returned.
	w = te.get(t, "/api/v1/sessions/sidebar-index?agent=antigravity-cli&limit=10")
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	strict := decode[db.SidebarSessionIndex](t, w)
	require.Len(t, strict.Sessions, 1)
	assert.Equal(t, "agy-root", strict.Sessions[0].ID)

	// With agent_tree_exempt=true, the full tree (including its claude child) is returned.
	w = te.get(t, "/api/v1/sessions/sidebar-index?agent=antigravity-cli&agent_tree_exempt=true&limit=10")
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	exemptAgy := decode[db.SidebarSessionIndex](t, w)
	assert.Equal(t, 1, exemptAgy.Total)
	gotIDs := make([]string, 0, len(exemptAgy.Sessions))
	for _, s := range exemptAgy.Sessions {
		gotIDs = append(gotIDs, s.ID)
	}
	assert.ElementsMatch(t, []string{"agy-root", "claude-child"}, gotIDs)

	// Filtering by claude with agent_tree_exempt=true also keeps agy-root with its claude child.
	w = te.get(t, "/api/v1/sessions/sidebar-index?agent=claude&agent_tree_exempt=true&limit=10")
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	exemptClaude := decode[db.SidebarSessionIndex](t, w)
	assert.Equal(t, 2, exemptClaude.Total)
	gotClaudeIDs := make([]string, 0, len(exemptClaude.Sessions))
	for _, s := range exemptClaude.Sessions {
		gotClaudeIDs = append(gotClaudeIDs, s.ID)
	}
	assert.ElementsMatch(t, []string{"agy-root", "claude-child", "solo-claude"}, gotClaudeIDs)
}
