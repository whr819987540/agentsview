package service

import (
	"context"
	"strings"
	"time"

	"go.kenn.io/agentsview/internal/db"
	"go.kenn.io/agentsview/internal/parser"
)

// forkContextLink follows forks to the parents they branched from. A Codex-format
// rollout can also name the rollout its history continues, which decides both
// the session to read next and where that history ends in it.
func (b *directBackend) forkContextLink(src forkMessageSource) ancestorLink {
	forks := parentLink(isForkWithParent, b.forkPoint)
	return func(
		ctx context.Context, session *db.Session, msgs []db.Message,
	) (string, forkBoundary, bool, error) {
		if !parser.IsCodexFormatAgent(parser.AgentType(session.Agent)) ||
			!isForkWithParent(session) && session.RelationshipType != "continuation" {
			return forks(ctx, session, msgs)
		}
		origin, found := b.codexForkOrigin(ctx, session)
		if !found {
			return forks(ctx, session, msgs)
		}
		boundary := sessionLeaveBoundary(ctx, session, msgs, b.forkPoint)
		if !origin.CreatedAt.IsZero() {
			// A fork cannot inherit what its parent did after the fork was
			// made, however long the fork waited for its first message.
			boundary = boundary.notAfter(origin.CreatedAt)
		}
		if origin.BaseRolloutID != "" {
			base, err := codexRolloutSession(ctx, src, session, origin.BaseRolloutID)
			if err != nil {
				return "", forkBoundary{}, false, err
			}
			if base != nil {
				if end, found := b.codexRecordTime(ctx, base, origin.BaseEndOrdinal); found {
					boundary = boundary.notAfter(end)
				}
				return base.ID, boundary, true, nil
			}
		}
		if !isForkWithParent(session) {
			return "", forkBoundary{}, false, nil
		}
		return *session.ParentSessionID, boundary, true, nil
	}
}

// notAfter moves the time that ends the boundary back to t when it is later.
func (fb forkBoundary) notAfter(t time.Time) forkBoundary {
	if !fb.hasBefore || t.Before(fb.before) {
		fb.before, fb.hasBefore = t, true
	}
	return fb
}

// codexRolloutSession finds the session that holds a rollout which session's
// history continues: a thread's first rollout, or a thread/revert page of the
// thread that session belongs to or was forked from.
func codexRolloutSession(
	ctx context.Context, src forkMessageSource, session *db.Session, rolloutID string,
) (*db.Session, error) {
	def, ok := parser.AgentByType(parser.AgentType(session.Agent))
	if !ok || def.IDPrefix == "" {
		return nil, nil
	}
	prefix := def.IDPrefix
	host, _ := parser.StripHostPrefix(session.ID)
	if host != "" {
		host += "~"
	}
	keys := []string{rolloutID}
	related := []string{session.ID}
	if session.ParentSessionID != nil {
		related = append(related, *session.ParentSessionID)
	}
	for _, id := range related {
		_, key := parser.StripHostPrefix(id)
		thread := parser.CodexThreadIDFromSessionKey(strings.TrimPrefix(key, prefix))
		keys = append(keys, thread+"_"+rolloutID)
	}
	for _, key := range keys {
		found, err := src.GetSession(ctx, host+prefix+key)
		if err != nil || found != nil {
			return found, err
		}
	}
	return nil, nil
}

// codexForkOrigin reads where a Codex session's history comes from. ok is
// false when its rollout cannot be read, which only costs precision.
func (b *directBackend) codexForkOrigin(
	ctx context.Context, session *db.Session,
) (parser.CodexForkOrigin, bool) {
	path := b.sessionFilePath(ctx, session)
	if path == "" {
		return parser.CodexForkOrigin{}, false
	}
	origin, ok, err := parser.ReadCodexForkOrigin(ctx, path)
	return origin, ok && err == nil
}

// codexRecordTime returns when a paginated rollout reached a record. ok is
// false when the rollout ends before it or cannot be read.
func (b *directBackend) codexRecordTime(
	ctx context.Context, session *db.Session, ordinal int64,
) (time.Time, bool) {
	path := b.sessionFilePath(ctx, session)
	if path == "" {
		return time.Time{}, false
	}
	at, ok, err := parser.CodexRolloutRecordTime(ctx, path, ordinal)
	return at, ok && err == nil
}

// codexForkReplayMessages returns the parent messages a Codex fork copied to
// the top of its own rollout. ok is false when the copy cannot be told apart
// from the fork's own messages, or when the fork copied nothing.
func (b *directBackend) codexForkReplayMessages(
	ctx context.Context, session *db.Session,
) ([]parser.ParsedMessage, bool) {
	agent := parser.AgentType(session.Agent)
	if !parser.IsCodexFormatAgent(agent) {
		return nil, false
	}
	path := b.sessionFilePath(ctx, session)
	if path == "" {
		return nil, false
	}
	msgs, ok, err := parser.CodexForkReplayMessagesForAgent(ctx, path, agent)
	return msgs, ok && err == nil
}

// sessionFilePath returns the source file recorded for a session.
func (b *directBackend) sessionFilePath(ctx context.Context, session *db.Session) string {
	if b.local != nil {
		return b.local.GetSessionFilePath(ctx, session.ID)
	}
	if session.FilePath == nil {
		return ""
	}
	return *session.FilePath
}
