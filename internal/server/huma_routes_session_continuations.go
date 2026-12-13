package server

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"go.kenn.io/agentsview/internal/db"

	"github.com/danielgtaylor/huma/v2"
)

// Session logical continuations link independent sessions (such as a planning
// session followed by an execution window) without modifying parser-derived
// parent_session_id or fork lineage. They live in the local SQLite archive
// only; replicas return an empty list and refuse edits.
func (s *Server) registerSessionContinuationRoutes() {
	// Keep the group prefix at /api/v1 so no route path starts with a path
	// parameter (see huma_routes_session_folders.go).
	group := huma.NewGroup(s.api, "/api/v1")
	configureRouteGroup(group, "SessionContinuations")

	s.get(group, "/session-continuations",
		"List session logical continuations", s.humaListSessionContinuations)
	s.put(group, "/sessions/{id}/continuation",
		"Set session logical predecessor", s.humaSetSessionContinuation)
	s.deleteRoute(group, "/sessions/{id}/continuation",
		"Clear session logical predecessor", s.humaClearSessionContinuation)
	s.get(group, "/sessions/{id}/continuation-chain",
		"Get session logical continuation chain", s.humaGetSessionContinuationChain)
}

type sessionContinuationsResponse struct {
	Continuations []db.SessionContinuation `json:"continuations"`
	// Editable is false when the server reads a replica or a read-only
	// archive, so the UI hides logical continuation editing.
	Editable bool `json:"editable"`
}

type sessionContinuationSetInput struct {
	ID   string `path:"id" required:"true" doc:"Session ID"`
	Body struct {
		PreviousSessionID string `json:"previous_session_id" required:"true" doc:"ID of the session this one logically continues"`
	}
}

type sessionContinuationPathInput struct {
	ID string `path:"id" required:"true" doc:"Session ID"`
}

func sessionContinuationError(action string, err error) error {
	if handled := handleHumaReadOnly(err); handled != nil {
		return handled
	}
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return apiError(http.StatusNotFound, "session not found")
	case errors.Is(err, db.ErrSessionContinuationInvalid):
		return apiError(http.StatusBadRequest, err.Error())
	default:
		return internalError(action, err)
	}
}

func (s *Server) humaListSessionContinuations(
	ctx context.Context,
	_ *emptyInput,
) (*jsonOutput[sessionContinuationsResponse], error) {
	localDB, ok := s.db.(*db.DB)
	if !ok || localDB == nil {
		return &jsonOutput[sessionContinuationsResponse]{
			Body: sessionContinuationsResponse{
				Continuations: []db.SessionContinuation{},
				Editable:      false,
			},
		}, nil
	}
	continuations, err := localDB.ListSessionContinuations(ctx)
	if err != nil {
		return nil, internalError("list session continuations", err)
	}
	return &jsonOutput[sessionContinuationsResponse]{
		Body: sessionContinuationsResponse{
			Continuations: continuations,
			Editable:      !localDB.ReadOnly(),
		},
	}, nil
}

func (s *Server) humaSetSessionContinuation(
	ctx context.Context,
	in *sessionContinuationSetInput,
) (*jsonOutput[db.SessionContinuation], error) {
	localDB, err := s.writableLocalDB()
	if err != nil {
		return nil, err
	}
	saved, err := localDB.SetSessionContinuation(ctx, in.ID, in.Body.PreviousSessionID)
	if err != nil {
		return nil, sessionContinuationError("set session continuation", err)
	}
	if s.broadcaster != nil {
		s.broadcaster.Emit("sessions")
	}
	return &jsonOutput[db.SessionContinuation]{Body: saved}, nil
}

func (s *Server) humaClearSessionContinuation(
	ctx context.Context,
	in *sessionContinuationPathInput,
) (*noContentOutput, error) {
	localDB, err := s.writableLocalDB()
	if err != nil {
		return nil, err
	}
	if err := localDB.ClearSessionContinuation(ctx, in.ID); err != nil {
		return nil, sessionContinuationError("clear session continuation", err)
	}
	if s.broadcaster != nil {
		s.broadcaster.Emit("sessions")
	}
	return &noContentOutput{Status: http.StatusNoContent}, nil
}

func (s *Server) humaGetSessionContinuationChain(
	ctx context.Context,
	in *sessionContinuationPathInput,
) (*jsonOutput[db.SessionContinuationChain], error) {
	localDB, ok := s.db.(*db.DB)
	if !ok || localDB == nil {
		sess, err := s.db.GetSession(ctx, in.ID)
		if err != nil {
			return nil, serverError(err)
		}
		if sess == nil {
			return nil, apiError(http.StatusNotFound, "session not found")
		}
		return &jsonOutput[db.SessionContinuationChain]{
			Body: db.SessionContinuationChain{
				ActiveSessionID: in.ID,
				Next:            []db.SessionContinuationNode{},
			},
		}, nil
	}
	chain, err := localDB.GetSessionContinuationChain(ctx, in.ID)
	if err != nil {
		return nil, internalError("get session continuation chain", err)
	}
	if chain == nil {
		return nil, apiError(http.StatusNotFound, "session not found")
	}
	return &jsonOutput[db.SessionContinuationChain]{Body: *chain}, nil
}
