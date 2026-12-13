package db

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSearchIncludeTrashed(t *testing.T) {
	d := testDB(t)
	ctx := t.Context()
	if !d.HasFTS(ctx) {
		t.Skip("fts5 not available")
	}

	seedSearchSession(t, d, "live-msg", "proj", [][2]string{
		{"user", "quasar nebula investigation"},
	})
	seedSearchSession(t, d, "trashed-msg", "proj", [][2]string{
		{"user", "quasar nebula archived notes"},
	})
	// Name-only sessions: query matches display_name, not message content.
	seedSearchSession(t, d, "live-name", "proj", [][2]string{
		{"user", "unrelated body text"},
	})
	seedSearchSession(t, d, "trashed-name", "proj", [][2]string{
		{"user", "another unrelated body text"},
	})
	nameVal := "Solstice Milestone"
	require.NoError(t, d.RenameSession(ctx, "live-name", &nameVal))
	require.NoError(t, d.RenameSession(ctx, "trashed-name", &nameVal))

	require.NoError(t, d.SoftDeleteSession(ctx, "trashed-msg"))
	require.NoError(t, d.SoftDeleteSession(ctx, "trashed-name"))

	for _, sortMode := range []string{"relevance", "recency"} {
		t.Run("fts_"+sortMode, func(t *testing.T) {
			excluded, err := d.Search(ctx, SearchFilter{
				Query: `"quasar"`,
				Sort:  sortMode,
				Limit: 20,
			})
			require.NoError(t, err)
			require.Len(t, excluded.Results, 1)
			assert.Equal(t, "live-msg", excluded.Results[0].SessionID)
			assert.Nil(t, excluded.Results[0].DeletedAt)

			included, err := d.Search(ctx, SearchFilter{
				Query:          `"quasar"`,
				Sort:           sortMode,
				Limit:          20,
				IncludeTrashed: true,
			})
			require.NoError(t, err)
			byID := make(map[string]SearchResult, len(included.Results))
			for _, r := range included.Results {
				byID[r.SessionID] = r
			}
			require.Len(t, byID, 2)
			assert.Nil(t, byID["live-msg"].DeletedAt)
			require.NotNil(t, byID["trashed-msg"].DeletedAt)
			assert.NotEmpty(t, *byID["trashed-msg"].DeletedAt)
		})

		t.Run("name_"+sortMode, func(t *testing.T) {
			excluded, err := d.Search(ctx, SearchFilter{
				Query: `"Solstice"`,
				Sort:  sortMode,
				Limit: 20,
			})
			require.NoError(t, err)
			require.Len(t, excluded.Results, 1)
			assert.Equal(t, "live-name", excluded.Results[0].SessionID)
			assert.Nil(t, excluded.Results[0].DeletedAt)

			included, err := d.Search(ctx, SearchFilter{
				Query:          `"Solstice"`,
				Sort:           sortMode,
				Limit:          20,
				IncludeTrashed: true,
			})
			require.NoError(t, err)
			byID := make(map[string]SearchResult, len(included.Results))
			for _, r := range included.Results {
				byID[r.SessionID] = r
			}
			require.Len(t, byID, 2)
			assert.Nil(t, byID["live-name"].DeletedAt)
			require.NotNil(t, byID["trashed-name"].DeletedAt)
			assert.NotEmpty(t, *byID["trashed-name"].DeletedAt)
		})
	}
}

func TestSearchContentIncludeTrashed(t *testing.T) {
	d := testDB(t)
	ctx := t.Context()
	if !d.HasFTS(ctx) {
		t.Skip("fts5 not available")
	}

	seedSearchSession(t, d, "live-content", "proj", [][2]string{
		{"user", "helios telemetry pipeline"},
	})
	seedSearchSession(t, d, "trashed-content", "proj", [][2]string{
		{"user", "helios telemetry archive"},
	})
	require.NoError(t, d.SoftDeleteSession(ctx, "trashed-content"))

	d.SetVectorSearcher(&fakeVectorSearcher{
		hits: []VectorHit{
			{SessionID: "live-content", Ordinal: 0, Score: 0.9, Snippet: "helios telemetry pipeline"},
			{SessionID: "trashed-content", Ordinal: 0, Score: 0.85, Snippet: "helios telemetry archive"},
		},
	})

	modes := []string{"substring", "fts", "terms", "semantic", "hybrid"}
	for _, mode := range modes {
		t.Run(mode, func(t *testing.T) {
			excluded, err := d.SearchContent(ctx, ContentSearchFilter{
				Pattern: "helios",
				Mode:    mode,
				Limit:   20,
			})
			require.NoError(t, err)
			require.Len(t, excluded.Matches, 1)
			assert.Equal(t, "live-content", excluded.Matches[0].SessionID)
			assert.Nil(t, excluded.Matches[0].DeletedAt)

			included, err := d.SearchContent(ctx, ContentSearchFilter{
				Pattern:        "helios",
				Mode:           mode,
				Limit:          20,
				IncludeTrashed: true,
			})
			require.NoError(t, err)
			byID := make(map[string]ContentMatch, len(included.Matches))
			for _, m := range included.Matches {
				byID[m.SessionID] = m
			}
			require.Len(t, byID, 2)
			assert.Nil(t, byID["live-content"].DeletedAt)
			require.NotNil(t, byID["trashed-content"].DeletedAt)
			assert.NotEmpty(t, *byID["trashed-content"].DeletedAt)
		})
	}
}

// TestSearchContentVectorWidensPastTrashedHits covers the vector index keeping
// trashed sessions' units until permanent deletion. Trashed near-duplicates
// that outrank every live unit fill the first candidate window; a search that
// leaves trash out must fetch past them to fill its limit, and a search that
// includes trash must still return them.
func TestSearchContentVectorWidensPastTrashedHits(t *testing.T) {
	d := testDB(t)
	ctx := t.Context()
	const trashedSessions, messagesPerSession = 4, 60
	var hits []VectorHit
	for s := range trashedSessions {
		id := fmt.Sprintf("trashed-retry-%d", s)
		msgs := make([]Message, 0, messagesPerSession)
		for i := range messagesPerSession {
			role, content := "user", fmt.Sprintf("retry the staging deploy, attempt %d", i)
			if i%2 == 1 {
				role, content = "assistant", fmt.Sprintf("Rolled the staging deploy back after attempt %d failed its health check.", i-1)
			}
			msgs = append(msgs, Message{Ordinal: i, Role: role, Content: content})
			hits = append(hits, VectorHit{
				SessionID: id, Ordinal: i, OrdinalStart: i, OrdinalEnd: i,
				Score: 0.95, Snippet: content,
			})
		}
		seedUnitSession(t, d, id, nil, msgs)
		require.NoError(t, d.SoftDeleteSession(ctx, id))
	}
	type unit struct {
		session string
		ordinal int
	}
	live := []unit{{"live-deploy", 0}, {"live-deploy", 1}, {"live-rollback", 0}}
	seedUnitSession(t, d, "live-deploy", nil, []Message{
		{Ordinal: 0, Role: "user", Content: "deploy staging with the new health check"},
		{Ordinal: 1, Role: "assistant", Content: "Staging deploy finished; the health check passed."},
	})
	seedUnitSession(t, d, "live-rollback", nil, []Message{
		{Ordinal: 0, Role: "user", Content: "how do I roll back a staging deploy?"},
		{Ordinal: 1, Role: "assistant", Content: "Redeploy the previous release tag."},
	})
	for _, u := range live {
		hits = append(hits, VectorHit{
			SessionID: u.session, Ordinal: u.ordinal,
			OrdinalStart: u.ordinal, OrdinalEnd: u.ordinal, Score: 0.8,
		})
	}
	require.Greater(t, len(hits)-len(live), SemanticOverfetchMin,
		"trashed hits must fill the first candidate window")

	for _, tc := range []struct {
		name           string
		includeTrashed bool
		want           []unit
		wantTrashed    bool
		wantLimits     []int
	}{
		{"trash excluded", false, live, false, []int{200, 400}},
		{"trash included", true, []unit{{"trashed-retry-0", 0}, {"trashed-retry-0", 1}, {"trashed-retry-0", 2}}, true, []int{200}},
	} {
		for _, mode := range []string{"semantic", "hybrid"} {
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				searcher := &activityVectorSearcher{hits: hits}
				d.SetVectorSearcher(searcher)
				page, err := d.SearchContent(ctx, ContentSearchFilter{
					Pattern: "absent keyword", Mode: mode, Limit: len(live),
					IncludeTrashed: tc.includeTrashed,
				})
				require.NoError(t, err)
				got := make([]unit, 0, len(page.Matches))
				for _, m := range page.Matches {
					got = append(got, unit{m.SessionID, m.Ordinal})
					assert.Equal(t, tc.wantTrashed, m.DeletedAt != nil, "deleted_at on %s", m.SessionID)
				}
				assert.ElementsMatch(t, tc.want, got)
				assert.Equal(t, tc.wantLimits, searcher.limits)
			})
		}
	}
}

func TestFindSessionIDsByPartialAndListIncludeTrashed(t *testing.T) {
	d := testDB(t)
	ctx := t.Context()

	seedSearchSession(t, d, "codex:shared-live-111", "proj", [][2]string{
		{"user", "active work"},
	})
	seedSearchSession(t, d, "codex:shared-trashed-222", "proj", [][2]string{
		{"user", "finished work"},
	})
	require.NoError(t, d.SoftDeleteSession(ctx, "codex:shared-trashed-222"))

	activeIDs, err := d.FindSessionIDsByPartial(ctx, "shared-", 10)
	require.NoError(t, err)
	assert.Equal(t, []string{"codex:shared-live-111"}, activeIDs)

	allIDs, err := d.FindSessionIDsByPartialIncludingTrashed(ctx, "shared-", 10)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"codex:shared-live-111", "codex:shared-trashed-222"}, allIDs)

	// ListSessions by explicit IDs respects IncludeTrashed.
	activePage, err := d.ListSessions(ctx, SessionFilter{
		IDs: []string{"codex:shared-live-111", "codex:shared-trashed-222"},
	})
	require.NoError(t, err)
	require.Len(t, activePage.Sessions, 1)
	assert.Equal(t, "codex:shared-live-111", activePage.Sessions[0].ID)

	allPage, err := d.ListSessions(ctx, SessionFilter{
		IDs:            []string{"codex:shared-live-111", "codex:shared-trashed-222"},
		IncludeTrashed: true,
	})
	require.NoError(t, err)
	byID := make(map[string]Session, len(allPage.Sessions))
	for _, s := range allPage.Sessions {
		byID[s.ID] = s
	}
	require.Len(t, byID, 2)
	assert.Nil(t, byID["codex:shared-live-111"].DeletedAt)
	require.NotNil(t, byID["codex:shared-trashed-222"].DeletedAt)

	// Unfiltered ListSessions with IncludeTrashed exercises the empty-predicate branch.
	unfiltered, err := d.ListSessions(ctx, SessionFilter{
		IncludeTrashed:  true,
		IncludeChildren: true,
	})
	require.NoError(t, err)
	var ids []string
	for _, s := range unfiltered.Sessions {
		ids = append(ids, s.ID)
	}
	assert.ElementsMatch(t, []string{"codex:shared-live-111", "codex:shared-trashed-222"}, ids)
}
