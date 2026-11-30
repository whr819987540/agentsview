package db

import "go.kenn.io/agentsview/internal/parser"

// IsClaudeHandoff reports whether s is the transcript Claude Code started
// when it moved a session to the background. Claude Code keeps the same
// session going in the new transcript, so its parent is the same session's
// earlier transcript rather than another session, and the transcript says
// so where it leaves that parent.
func IsClaudeHandoff(s Session) bool {
	return s.Agent == string(parser.AgentClaude) &&
		s.RelationshipType == string(parser.RelContinuation) &&
		s.SessionKind == parser.SessionKindBackground
}
