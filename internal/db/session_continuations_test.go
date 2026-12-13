package db

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSessionContinuationLifecycle(t *testing.T) {
	d := testDB(t)
	ctx := t.Context()

	insertSession(t, d, "plan-a", "alpha", func(s *Session) {
		s.EndedAt = new("2026-10-01T10:00:00Z")
	})
	insertSession(t, d, "plan-b", "alpha", func(s *Session) {
		s.EndedAt = new("2026-10-01T10:30:00Z")
	})
	insertSession(t, d, "exec-1", "alpha", func(s *Session) {
		s.EndedAt = new("2026-10-01T11:00:00Z")
	})

	list, err := d.ListSessionContinuations(ctx)
	require.NoError(t, err)
	assert.Empty(t, list)
	assert.NotNil(t, list, "empty list encodes as [] for the API")

	saved, err := d.SetSessionContinuation(ctx, " exec-1 ", " plan-a ")
	require.NoError(t, err)
	assert.Equal(t, "exec-1", saved.SessionID)
	assert.Equal(t, "plan-a", saved.PreviousSessionID)
	assert.NotEmpty(t, saved.CreatedAt)
	assert.NotEmpty(t, saved.UpdatedAt)

	list, err = d.ListSessionContinuations(ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, saved, list[0])

	// Overwrite with a different predecessor.
	updated, err := d.SetSessionContinuation(ctx, "exec-1", "plan-b")
	require.NoError(t, err)
	assert.Equal(t, "exec-1", updated.SessionID)
	assert.Equal(t, "plan-b", updated.PreviousSessionID)
	assert.Equal(t, saved.CreatedAt, updated.CreatedAt)

	list, err = d.ListSessionContinuations(ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, "plan-b", list[0].PreviousSessionID)

	// Clear is idempotent.
	require.NoError(t, d.ClearSessionContinuation(ctx, "exec-1"))
	require.NoError(t, d.ClearSessionContinuation(ctx, "exec-1"))
	require.NoError(t, d.ClearSessionContinuation(ctx, "nonexistent"))

	list, err = d.ListSessionContinuations(ctx)
	require.NoError(t, err)
	assert.Empty(t, list)
}

func TestSetSessionContinuationValidation(t *testing.T) {
	d := testDB(t)
	ctx := t.Context()

	insertSession(t, d, "root", "alpha")
	insertSession(t, d, "fork-1", "alpha", func(s *Session) {
		s.ParentSessionID = new("root")
		s.RelationshipType = "fork"
	})
	insertSession(t, d, "native-cont", "alpha", func(s *Session) {
		s.ParentSessionID = new("root")
		s.RelationshipType = "continuation"
	})
	insertSession(t, d, "sub-1", "alpha", func(s *Session) {
		s.ParentSessionID = new("root")
		s.RelationshipType = "subagent"
	})
	insertSession(t, d, "sub-fork", "alpha", func(s *Session) {
		s.ParentSessionID = new("sub-1")
		s.RelationshipType = "fork"
	})
	insertSession(t, d, "orphan-sub", "alpha", func(s *Session) {
		s.RelationshipType = "subagent"
	})
	insertSession(t, d, "exec-1", "beta")
	insertSession(t, d, "exec-2", "beta")
	insertSession(t, d, "exec-3", "beta")
	insertSession(t, d, "exec-with-child", "beta")
	insertSession(t, d, "exec-child-sub", "beta", func(s *Session) {
		s.ParentSessionID = new("exec-with-child")
		s.RelationshipType = "subagent"
	})

	// Valid links: cross-project, predecessor is a native fork, target already
	// has its own native subagent, and multi-step logical chain.
	_, err := d.SetSessionContinuation(ctx, "exec-1", "fork-1")
	require.NoError(t, err, "a native fork can be a logical predecessor")
	_, err = d.SetSessionContinuation(ctx, "exec-2", "exec-1")
	require.NoError(t, err)
	_, err = d.SetSessionContinuation(ctx, "exec-3", "exec-2")
	require.NoError(t, err)
	_, err = d.SetSessionContinuation(ctx, "exec-with-child", "root")
	require.NoError(t, err, "a top-level session with its own native subagents can continue logically")

	tests := []struct {
		name      string
		sessionID string
		prevID    string
		wantErr   error
	}{
		{name: "empty session id", sessionID: "  ", prevID: "root", wantErr: ErrSessionContinuationInvalid},
		{name: "empty previous id", sessionID: "root", prevID: "", wantErr: ErrSessionContinuationInvalid},
		{name: "self link", sessionID: "root", prevID: "root", wantErr: ErrSessionContinuationInvalid},
		{name: "missing session", sessionID: "missing", prevID: "root", wantErr: sql.ErrNoRows},
		{name: "missing previous", sessionID: "root", prevID: "missing", wantErr: sql.ErrNoRows},
		{name: "target is native fork", sessionID: "fork-1", prevID: "exec-1", wantErr: ErrSessionContinuationInvalid},
		{name: "target is native continuation", sessionID: "native-cont", prevID: "exec-1", wantErr: ErrSessionContinuationInvalid},
		{name: "target is native subagent", sessionID: "sub-1", prevID: "root", wantErr: ErrSessionContinuationInvalid},
		{name: "target is parentless subagent", sessionID: "orphan-sub", prevID: "root", wantErr: ErrSessionContinuationInvalid},
		{name: "previous is subagent", sessionID: "exec-with-child", prevID: "sub-1", wantErr: ErrSessionContinuationInvalid},
		{name: "previous is fork of subagent", sessionID: "exec-with-child", prevID: "sub-fork", wantErr: ErrSessionContinuationInvalid},
		{name: "direct logical cycle", sessionID: "exec-1", prevID: "exec-2", wantErr: ErrSessionContinuationInvalid},
		{name: "multi-hop logical cycle", sessionID: "exec-1", prevID: "exec-3", wantErr: ErrSessionContinuationInvalid},
		// Mixed native + logical cycle: root -> fork-1 (native) -> exec-1 -> exec-2 (logical) -> root.
		{name: "mixed native and logical cycle", sessionID: "root", prevID: "exec-2", wantErr: ErrSessionContinuationInvalid},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := d.SetSessionContinuation(ctx, tt.sessionID, tt.prevID)
			require.ErrorIs(t, err, tt.wantErr)
		})
	}
}

func TestSessionContinuationSoftAndHardDelete(t *testing.T) {
	d := testDB(t)
	ctx := t.Context()

	for _, id := range []string{"a", "b", "c"} {
		insertSession(t, d, id, "alpha")
	}
	_, err := d.SetSessionContinuation(ctx, "b", "a")
	require.NoError(t, err)
	_, err = d.SetSessionContinuation(ctx, "c", "b")
	require.NoError(t, err)

	// Soft-deleting b preserves relationships and reports deleted_at on the chain node.
	require.NoError(t, d.SoftDeleteSession(ctx, "b"))
	list, err := d.ListSessionContinuations(ctx)
	require.NoError(t, err)
	require.Len(t, list, 2)

	chain, err := d.GetSessionContinuationChain(ctx, "c")
	require.NoError(t, err)
	require.NotNil(t, chain)
	require.NotNil(t, chain.Previous)
	assert.Equal(t, "b", chain.Previous.ID)
	assert.NotNil(t, chain.Previous.DeletedAt)

	_, err = d.RestoreSession(ctx, "b")
	require.NoError(t, err)
	chain, err = d.GetSessionContinuationChain(ctx, "c")
	require.NoError(t, err)
	require.NotNil(t, chain.Previous)
	assert.Nil(t, chain.Previous.DeletedAt)

	// Permanently deleting middle node b cascades both edges without relinking c -> a.
	require.NoError(t, d.DeleteSession(ctx, "b"))
	list, err = d.ListSessionContinuations(ctx)
	require.NoError(t, err)
	assert.Empty(t, list)
}

func TestGetSessionContinuationChainTreeAndOrder(t *testing.T) {
	d := testDB(t)
	ctx := t.Context()

	insertSession(t, d, "isolated", "alpha")
	insertSession(t, d, "plan", "alpha", func(s *Session) {
		s.Agent = "claude"
		s.DisplayName = new("Architecture plan")
		s.MessageCount = 8
		s.EndedAt = new("2026-10-01T10:00:00Z")
	})
	insertSession(t, d, "exec-old", "alpha", func(s *Session) {
		s.Agent = "codex"
		s.FirstMessage = new("Run phase 1")
		s.MessageCount = 5
		s.EndedAt = new("2026-10-01T11:00:00Z")
	})
	insertSession(t, d, "exec-new", "beta", func(s *Session) {
		s.Agent = "gemini"
		s.DisplayName = new("Phase 2")
		s.MessageCount = 12
		s.EndedAt = new("2026-10-01T12:00:00Z")
	})
	insertSession(t, d, "exec-old-followup", "alpha", func(s *Session) {
		s.Agent = "codex"
		s.MessageCount = 3
		s.EndedAt = new("2026-10-01T13:00:00Z")
	})

	_, err := d.SetSessionContinuation(ctx, "exec-old", "plan")
	require.NoError(t, err)
	_, err = d.SetSessionContinuation(ctx, "exec-new", "plan")
	require.NoError(t, err)
	_, err = d.SetSessionContinuation(ctx, "exec-old-followup", "exec-old")
	require.NoError(t, err)

	// Missing session returns nil.
	missing, err := d.GetSessionContinuationChain(ctx, "does-not-exist")
	require.NoError(t, err)
	assert.Nil(t, missing)

	// Isolated session returns an empty chain (Root == nil, Next == []).
	iso, err := d.GetSessionContinuationChain(ctx, "isolated")
	require.NoError(t, err)
	require.NotNil(t, iso)
	assert.Equal(t, "isolated", iso.ActiveSessionID)
	assert.Nil(t, iso.Root)
	assert.Nil(t, iso.Previous)
	assert.NotNil(t, iso.Next)
	assert.Empty(t, iso.Next)

	// Query from root: direct next sorted newest-first, full tree depth-tagged.
	fromRoot, err := d.GetSessionContinuationChain(ctx, "plan")
	require.NoError(t, err)
	require.NotNil(t, fromRoot)
	assert.Nil(t, fromRoot.Previous)
	require.Len(t, fromRoot.Next, 2)
	assert.Equal(t, "exec-new", fromRoot.Next[0].ID)
	assert.Equal(t, "exec-old", fromRoot.Next[1].ID)
	require.NotNil(t, fromRoot.Root)
	assert.Equal(t, "plan", fromRoot.Root.ID)
	assert.True(t, fromRoot.Root.IsActive)
	assert.Equal(t, 0, fromRoot.Root.Depth)
	require.Len(t, fromRoot.Root.Children, 2)
	assert.Equal(t, "exec-new", fromRoot.Root.Children[0].ID)
	assert.Equal(t, 1, fromRoot.Root.Children[0].Depth)
	assert.Equal(t, "beta", fromRoot.Root.Children[0].Project)
	assert.Equal(t, "gemini", fromRoot.Root.Children[0].Agent)
	assert.Equal(t, "exec-old", fromRoot.Root.Children[1].ID)
	require.Len(t, fromRoot.Root.Children[1].Children, 1)
	assert.Equal(t, "exec-old-followup", fromRoot.Root.Children[1].Children[0].ID)
	assert.Equal(t, 2, fromRoot.Root.Children[1].Children[0].Depth)

	// Query from middle node: Root stays plan, Previous is plan, Next is exec-old-followup.
	fromMid, err := d.GetSessionContinuationChain(ctx, "exec-old")
	require.NoError(t, err)
	require.NotNil(t, fromMid)
	require.NotNil(t, fromMid.Previous)
	assert.Equal(t, "plan", fromMid.Previous.ID)
	require.Len(t, fromMid.Next, 1)
	assert.Equal(t, "exec-old-followup", fromMid.Next[0].ID)
	require.NotNil(t, fromMid.Root)
	assert.Equal(t, "plan", fromMid.Root.ID)
	assert.False(t, fromMid.Root.IsActive)
	assert.True(t, fromMid.Root.Children[1].IsActive)
}

func TestCopySessionMetadataCopiesAndRemapsContinuations(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "src.db")

	oldPrev := "codex:" + legacyRoll1
	oldChild := "codex:" + legacyRoll2
	newPrev := "codex:" + legacyThread + "_" + legacyRoll1
	newChild := "codex:" + legacyThread + "_" + legacyRoll2

	src, err := Open(ctx, srcPath)
	require.NoError(t, err)
	insertSession(t, src, "plain-a", "alpha")
	insertSession(t, src, "plain-b", "alpha")
	insertSession(t, src, "dropped", "alpha")
	insertSession(t, src, oldPrev, "alpha", func(s *Session) {
		s.Agent = "codex"
		s.FilePath = legacyPageFile(legacyRoll1)
	})
	insertSession(t, src, oldChild, "alpha", func(s *Session) {
		s.Agent = "codex"
		s.FilePath = legacyPageFile(legacyRoll2)
	})
	_, err = src.SetSessionContinuation(ctx, "plain-b", "plain-a")
	require.NoError(t, err)
	_, err = src.SetSessionContinuation(ctx, "dropped", "plain-a")
	require.NoError(t, err)
	_, err = src.SetSessionContinuation(ctx, oldChild, oldPrev)
	require.NoError(t, err)
	require.NoError(t, src.Close())
	// Shape as pre-134 archive so both Codex rollout pages remap via _codex_page_metadata.
	execRawSQLite(t, srcPath, "PRAGMA user_version = 133")

	dst, err := Open(ctx, filepath.Join(dir, "dst.db"))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, dst.Close()) })
	insertSession(t, dst, "plain-a", "alpha")
	insertSession(t, dst, "plain-b", "alpha")
	insertSession(t, dst, "codex:"+legacyThread, "alpha", func(s *Session) { s.Agent = "codex" })
	insertSession(t, dst, newPrev, "alpha", func(s *Session) { s.Agent = "codex" })
	insertSession(t, dst, newChild, "alpha", func(s *Session) { s.Agent = "codex" })

	require.NoError(t, dst.CopySessionMetadataFrom(ctx, srcPath))

	got, err := dst.ListSessionContinuations(ctx)
	require.NoError(t, err)
	edges := map[string]string{}
	for _, c := range got {
		edges[c.SessionID] = c.PreviousSessionID
	}
	assert.Equal(t, map[string]string{
		"plain-b": "plain-a",
		newChild:  newPrev,
	}, edges, "plain links survive, missing endpoints drop, and both Codex endpoints remap")
}

func TestCurationTransferRoundtripWithContinuations(t *testing.T) {
	src := testDB(t)
	ctx := t.Context()
	require.NoError(t, src.SetSyncState(ctx, "artifact_origin_id", "origin-a"))

	// plan has no curation of its own; exec-1 continues plan; exec-2 continues exec-1.
	insertSession(t, src, "plan", "alpha", func(s *Session) { s.Agent = "claude" })
	insertSession(t, src, "exec-1", "alpha", func(s *Session) { s.Agent = "codex" })
	insertSession(t, src, "exec-2", "beta", func(s *Session) { s.Agent = "codex" })
	_, err := src.SetSessionContinuation(ctx, "exec-1", "plan")
	require.NoError(t, err)
	_, err = src.SetSessionContinuation(ctx, "exec-2", "exec-1")
	require.NoError(t, err)

	doc, err := src.ExportCuration(ctx)
	require.NoError(t, err)
	assert.Equal(t, CurationExportVersion, doc.Version)
	assert.Equal(t, []CurationExportSession{
		{ID: "exec-1", Agent: "codex", Project: "alpha", ContinuedFrom: "plan"},
		{ID: "exec-2", Agent: "codex", Project: "beta", ContinuedFrom: "exec-1"},
	}, doc.Sessions)

	// Target archive carries origin-prefixed session IDs.
	dst := testDB(t)
	insertSession(t, dst, "origin-a~plan", "alpha", func(s *Session) { s.Agent = "claude" })
	insertSession(t, dst, "origin-a~exec-1", "alpha", func(s *Session) { s.Agent = "codex" })
	insertSession(t, dst, "origin-a~exec-2", "beta", func(s *Session) { s.Agent = "codex" })
	insertSession(t, dst, "other", "alpha", func(s *Session) { s.Agent = "claude" })

	// Dry run reports additions without writing.
	dry, err := dst.ImportCuration(ctx, doc, CurationImportOptions{DryRun: true})
	require.NoError(t, err)
	assert.Equal(t, CurationImportCounts{Added: 2}, dry.Continuations)
	list, err := dst.ListSessionContinuations(ctx)
	require.NoError(t, err)
	assert.Empty(t, list)

	// Real import resolves both prefixed endpoints even though plan was not in doc.Sessions.
	res, err := dst.ImportCuration(ctx, doc, CurationImportOptions{})
	require.NoError(t, err)
	assert.Equal(t, CurationImportCounts{Added: 2}, res.Continuations)
	list, err = dst.ListSessionContinuations(ctx)
	require.NoError(t, err)
	require.Len(t, list, 2)
	assert.Equal(t, "origin-a~plan", list[0].PreviousSessionID)
	assert.Equal(t, "origin-a~exec-1", list[1].PreviousSessionID)

	// Second import reports unchanged.
	again, err := dst.ImportCuration(ctx, doc, CurationImportOptions{})
	require.NoError(t, err)
	assert.Equal(t, CurationImportCounts{Unchanged: 2}, again.Continuations)

	// If target already has a different link on exec-1, import keeps it.
	_, err = dst.SetSessionContinuation(ctx, "origin-a~exec-1", "other")
	require.NoError(t, err)
	kept, err := dst.ImportCuration(ctx, doc, CurationImportOptions{})
	require.NoError(t, err)
	assert.Equal(t, CurationImportCounts{Unchanged: 1, Kept: 1}, kept.Continuations)

	// Self-continuation in export is rejected at validation time.
	bad := doc
	bad.Sessions = []CurationExportSession{{ID: "x", ContinuedFrom: "x"}}
	require.ErrorIs(t, ValidateCurationExport(&bad), ErrCurationImportInvalid)
}

func TestSessionEndMarksCoverLogicalContinuations(t *testing.T) {
	d := testDB(t)
	ctx := t.Context()

	insertSession(t, d, "plan", "alpha", func(s *Session) {
		s.MessageCount = 4
		s.EndedAt = new("2026-10-01T10:00:00Z")
	})
	insertSession(t, d, "exec-1", "alpha", func(s *Session) {
		s.MessageCount = 4
		s.EndedAt = new("2026-10-01T11:00:00Z")
	})
	insertSession(t, d, "exec-1-sub", "alpha", func(s *Session) {
		s.ParentSessionID = new("exec-1")
		s.RelationshipType = "subagent"
		s.MessageCount = 2
		s.EndedAt = new("2026-10-01T11:30:00Z")
	})
	insertSession(t, d, "exec-2", "alpha", func(s *Session) {
		s.MessageCount = 4
		s.EndedAt = new("2026-10-01T10:30:00Z")
	})

	_, err := d.SetSessionContinuation(ctx, "exec-1", "plan")
	require.NoError(t, err)
	_, err = d.SetSessionContinuation(ctx, "exec-2", "plan")
	require.NoError(t, err)
	// The links come after the seeded activity and before exec-2 resumes.
	setContinuationLinkedAt(t, d, "exec-1", "2026-10-01T11:45:00Z")
	setContinuationLinkedAt(t, d, "exec-2", "2026-10-01T11:45:00Z")

	// Marking plan as row done captures the latest activity across logical
	// continuations and their native subagents.
	mark, ok, err := d.MarkSessionEnded(ctx, "plan", EndMarkRow, EndMarkDone)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "2026-10-01T11:30:00Z", mark.ActivityAt)

	// New activity on exec-2 expires plan's row done mark.
	insertSession(t, d, "exec-2", "alpha", func(s *Session) {
		s.MessageCount = 6
		s.EndedAt = new("2026-10-01T12:00:00Z")
	})
	marks, err := d.ListSessionEndMarks(ctx)
	require.NoError(t, err)
	assert.Empty(t, marks, "newer activity in a logical continuation expires the group's done mark")

	// A row mark on exec-1 walks up to plan and covers sibling exec-2.
	mark, ok, err = d.MarkSessionEnded(ctx, "exec-1", EndMarkRow, EndMarkDone)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "2026-10-01T12:00:00Z", mark.ActivityAt)

	// A branch mark on exec-1 covers exec-1 and its subagent, not sibling exec-2.
	require.NoError(t, d.UnmarkSessionEnded(ctx, "exec-1", EndMarkRow, EndMarkDone))
	branchMark, ok, err := d.MarkSessionEnded(ctx, "exec-1", EndMarkBranch, EndMarkDone)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "2026-10-01T11:30:00Z", branchMark.ActivityAt)
}

// linkedAt dates the logical continuation links in these tests. The seeded
// activity comes before it and resumed activity after it, as when a user
// links sessions and then works on.
const linkedAt = "2026-10-01T23:00:00Z"

// setContinuationLinkedAt dates the link that makes sessionID a logical
// continuation, as if the user made it at that time.
func setContinuationLinkedAt(t *testing.T, d *DB, sessionID, at string) {
	t.Helper()
	res, err := d.getWriter().Exec(t.Context(),
		`UPDATE session_continuations SET updated_at = ? WHERE session_id = ?`,
		at, sessionID)
	require.NoError(t, err)
	n, err := res.RowsAffected()
	require.NoError(t, err)
	require.Equal(t, int64(1), n, "session %s has a link to date", sessionID)
}

func TestLinkingAContinuationKeepsEndMarks(t *testing.T) {
	tests := []struct {
		name string
		// next becomes the logical continuation of previous.
		next, previous string
		marked, kind   string
		// resume, when set, has new activity after the mark: after the
		// link, or just before it when resumeBeforeLink is set.
		resume           string
		resumeBeforeLink bool
		kept             bool
	}{
		{
			name: "a mark on a session linked under a newer one",
			next: "early", previous: "late",
			marked: "early", kind: EndMarkRow,
			kept: true,
		},
		{
			name: "a mark on a session linked under one that resumes",
			next: "early", previous: "late",
			marked: "early", kind: EndMarkRow,
			resume: "late",
			kept:   true,
		},
		{
			name: "a row mark on a session that gains a newer continuation",
			next: "late", previous: "early",
			marked: "early", kind: EndMarkRow,
			kept: true,
		},
		{
			name: "a branch mark on a session that gains a newer continuation",
			next: "late", previous: "early",
			marked: "early", kind: EndMarkBranch,
			kept: true,
		},
		{
			name: "a continuation that resumes after the link ends the mark",
			next: "late", previous: "early",
			marked: "early", kind: EndMarkRow,
			resume: "late",
		},
		{
			name: "the marked session resuming after the link ends its mark",
			next: "early", previous: "late",
			marked: "early", kind: EndMarkRow,
			resume: "early",
		},
		{
			name: "a mark below a linked session ends with that session's activity",
			next: "late", previous: "early",
			marked: "late-sub", kind: EndMarkRow,
			resume: "late", resumeBeforeLink: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := testDB(t)
			ctx := t.Context()
			insertSession(t, d, "early", "alpha", func(s *Session) {
				s.StartedAt = new("2026-10-01T09:00:00Z")
				s.EndedAt = new("2026-10-01T10:00:00Z")
			})
			insertSession(t, d, "late", "alpha", func(s *Session) {
				s.StartedAt = new("2026-10-01T11:00:00Z")
				s.EndedAt = new("2026-10-01T12:00:00Z")
			})
			insertSession(t, d, "late-sub", "alpha", func(s *Session) {
				s.ParentSessionID = new("late")
				s.RelationshipType = "subagent"
				s.StartedAt = new("2026-10-01T11:10:00Z")
				s.EndedAt = new("2026-10-01T12:30:00Z")
			})

			mark, ok, err := d.MarkSessionEnded(ctx, tt.marked, tt.kind, EndMarkDone)
			require.NoError(t, err)
			require.True(t, ok)
			resume := func(at string) {
				t.Helper()
				_, err := d.getWriter().Exec(ctx,
					`UPDATE sessions SET ended_at = ? WHERE id = ?`, at, tt.resume)
				require.NoError(t, err)
			}
			if tt.resumeBeforeLink {
				resume("2026-10-01T13:00:00Z")
			}

			_, err = d.SetSessionContinuation(ctx, tt.next, tt.previous)
			require.NoError(t, err)
			setContinuationLinkedAt(t, d, tt.next, linkedAt)
			if tt.kept {
				marks, err := d.ListSessionEndMarks(ctx)
				require.NoError(t, err)
				assert.Equal(t, []SessionEndMark{mark}, marks,
					"activity from before the link keeps the mark")
			}

			if tt.resume != "" && !tt.resumeBeforeLink {
				resume("2026-10-02T09:00:00Z")
			}
			marks, err := d.ListSessionEndMarks(ctx)
			require.NoError(t, err)
			if !tt.kept {
				assert.Empty(t, marks, "the new activity ends the mark")
				assert.Empty(t, storedEndMarkIDs(t, d),
					"listing deletes the ended mark while the link stands")
			}

			require.NoError(t, d.ClearSessionContinuation(ctx, tt.next))
			marks, err = d.ListSessionEndMarks(ctx)
			require.NoError(t, err)
			if tt.kept {
				assert.Equal(t, []SessionEndMark{mark}, marks,
					"unlinking leaves the mark as it was")
			} else {
				assert.Empty(t, marks, "unlinking does not bring an ended mark back")
			}
		})
	}
}
