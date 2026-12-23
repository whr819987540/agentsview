package service_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/db"
	"go.kenn.io/agentsview/internal/dbtest"
	"go.kenn.io/agentsview/internal/service"
)

// The web UI reads every fork's transcript and every session's input outline
// with fork context, so a trashed session must read the way it did before it
// went to the trash.
func TestTrashedSessionReadsWithForkContext(t *testing.T) {
	t.Parallel()
	const parentID, childID = "parent-session", "child-session"
	msg := func(sid string, ordinal int, role, content, ts, uuid string) db.Message {
		return db.Message{
			SessionID: sid, Ordinal: ordinal, Role: role,
			Content: content, ContentLength: len(content),
			Timestamp: ts, SourceUUID: uuid,
		}
	}
	for _, transport := range []string{"direct", "http"} {
		t.Run(transport, func(t *testing.T) {
			t.Parallel()
			env := newHTTPBackendEnv(t)
			ctx := t.Context()
			dbtest.SeedSession(t, env.DB, parentID, "p1", dbtest.WithMessageCount(3))
			dbtest.SeedSession(t, env.DB, childID, "p1",
				dbtest.WithMessageCount(2),
				func(s *db.Session) {
					s.ParentSessionID = new(parentID)
					s.RelationshipType = "fork"
					s.StartedAt = new("2026-07-01T11:00:00Z")
					s.ForkPointUUID = new("p-a1")
				})
			for sid, msgs := range map[string][]db.Message{
				parentID: {
					msg(parentID, 0, "user", "shared question", "2026-07-01T10:00:00Z", "p-u0"),
					msg(parentID, 1, "assistant", "shared answer", "2026-07-01T10:01:00Z", "p-a1"),
					// Earlier than the fork's first message, but after its
					// recorded fork point.
					msg(parentID, 2, "user", "parent only", "2026-07-01T10:10:00Z", "p-u2"),
				},
				childID: {
					msg(childID, 0, "user", "child question", "2026-07-01T11:00:00Z", "c-u0"),
					msg(childID, 1, "assistant", "child answer", "2026-07-01T11:01:00Z", "c-a1"),
				},
			} {
				require.NoError(t, env.DB.ReplaceSessionMessages(ctx, sid, msgs))
			}
			svc := service.NewDirectBackend(env.DB, nil)
			if transport == "http" {
				svc = env.Backend("", false)
			}
			read := func(id string) (*service.MessageList, *service.InputOutline) {
				t.Helper()
				list, err := svc.Messages(ctx, id, service.MessageFilter{Limit: 10, IncludeForkContext: true})
				require.NoError(t, err)
				outline, err := svc.InputOutline(ctx, id, true)
				require.NoError(t, err)
				return list, outline
			}
			fork, forkOutline := read(childID)
			require.Equal(t, []string{
				"shared question", "shared answer", parentID, "child question", "child answer",
			}, messageContents(fork.Messages))
			require.Equal(t, 2, forkOutline.Count)
			require.NotEmpty(t, fork.TranscriptRevision)

			require.NoError(t, env.DB.SoftDeleteSession(ctx, childID))
			trashed, trashedOutline := read(childID)
			assert.Equal(t, messageContents(fork.Messages), messageContents(trashed.Messages))
			assert.Equal(t, messageOrdinals(fork.Messages), messageOrdinals(trashed.Messages))
			assert.Equal(t, fork.TranscriptRevision, trashed.TranscriptRevision)
			assert.Equal(t, forkOutline, trashedOutline)

			// The UI binds later pages to the revision of the first one.
			page, err := svc.Messages(ctx, childID, service.MessageFilter{
				Limit: 10, From: new(0), IncludeForkContext: true,
				ExpectedRevision: fork.TranscriptRevision,
			})
			require.NoError(t, err)
			assert.Equal(t, []string{"child question", "child answer"}, messageContents(page.Messages))

			_, parentOutline := read(parentID)
			require.Equal(t, 2, parentOutline.Count)
			require.NoError(t, env.DB.SoftDeleteSession(ctx, parentID))
			_, trashedParentOutline := read(parentID)
			assert.Equal(t, parentOutline, trashedParentOutline, "a session that is no fork has an outline in the trash too")

			// A trashed ancestor stays out of its fork's transcript.
			orphan, _ := read(childID)
			assert.Equal(t, []string{"child question", "child answer"}, messageContents(orphan.Messages))
		})
	}
}
