package server_test

import (
	"encoding/json/v2"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/db"
	"go.kenn.io/agentsview/internal/service"
)

func TestSearchAndSessionLookupIncludeTrashedHTTP(t *testing.T) {
	te := setup(t)
	ctx := t.Context()
	if !te.db.HasFTS(ctx) {
		t.Skip("fts5 not available")
	}

	te.seedSession(t, "codex:trash-live-1", "alpha", 1)
	te.seedMessages(t, "codex:trash-live-1", 1, func(_ int, m *db.Message) {
		m.Content = "zephyr deployment checklist"
		m.ContentLength = len(m.Content)
	})
	te.seedSession(t, "codex:trash-deleted-2", "beta", 1)
	te.seedMessages(t, "codex:trash-deleted-2", 1, func(_ int, m *db.Message) {
		m.Content = "zephyr rollback checklist"
		m.ContentLength = len(m.Content)
	})
	require.NoError(t, te.db.SoftDeleteSession(ctx, "codex:trash-deleted-2"))

	t.Run("search endpoint", func(t *testing.T) {
		w := te.get(t, "/api/v1/search?q=zephyr")
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var page db.SearchPage
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
		require.Len(t, page.Results, 1)
		assert.Equal(t, "codex:trash-live-1", page.Results[0].SessionID)
		assert.Nil(t, page.Results[0].DeletedAt)

		w = te.get(t, "/api/v1/search?q=zephyr&include_trashed=true")
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		page = db.SearchPage{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
		byID := make(map[string]db.SearchResult, len(page.Results))
		for _, r := range page.Results {
			byID[r.SessionID] = r
		}
		require.Len(t, byID, 2)
		assert.Nil(t, byID["codex:trash-live-1"].DeletedAt)
		require.NotNil(t, byID["codex:trash-deleted-2"].DeletedAt)
	})

	t.Run("content search endpoint", func(t *testing.T) {
		for _, mode := range []string{"substring", "fts"} {
			w := te.get(t, "/api/v1/search/content?pattern=zephyr&mode="+mode)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			var page service.ContentSearchResult
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
			require.Len(t, page.Matches, 1)
			assert.Equal(t, "codex:trash-live-1", page.Matches[0].SessionID)
			assert.Nil(t, page.Matches[0].DeletedAt)

			w = te.get(t, "/api/v1/search/content?pattern=zephyr&mode="+mode+"&include_trashed=true")
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			page = service.ContentSearchResult{}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
			byID := make(map[string]db.ContentMatch, len(page.Matches))
			for _, m := range page.Matches {
				byID[m.SessionID] = m
			}
			require.Len(t, byID, 2)
			assert.Nil(t, byID["codex:trash-live-1"].DeletedAt)
			require.NotNil(t, byID["codex:trash-deleted-2"].DeletedAt)
		}
	})

	t.Run("session ids resolve endpoint", func(t *testing.T) {
		var resp struct {
			IDs []string `json:"ids"`
		}
		w := te.get(t, "/api/v1/session-ids/resolve?partial=trash-")
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, []string{"codex:trash-live-1"}, resp.IDs)

		w = te.get(t, "/api/v1/session-ids/resolve?partial=trash-&include_trashed=true")
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		resp.IDs = nil
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.ElementsMatch(t, []string{"codex:trash-live-1", "codex:trash-deleted-2"}, resp.IDs)

		w = te.get(t, "/api/v1/session-ids/resolve?partial=trash-&include_trashed=true&raw_suffix=true")
		assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	})

	t.Run("sessions list and get endpoints", func(t *testing.T) {
		w := te.get(t, "/api/v1/sessions?ids=codex:trash-live-1,codex:trash-deleted-2")
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var page db.SessionPage
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
		require.Len(t, page.Sessions, 1)
		assert.Equal(t, "codex:trash-live-1", page.Sessions[0].ID)

		w = te.get(t, "/api/v1/sessions?ids=codex:trash-live-1,codex:trash-deleted-2&include_trashed=true")
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		page = db.SessionPage{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
		byID := make(map[string]db.Session, len(page.Sessions))
		for _, s := range page.Sessions {
			byID[s.ID] = s
		}
		require.Len(t, byID, 2)
		assert.Nil(t, byID["codex:trash-live-1"].DeletedAt)
		require.NotNil(t, byID["codex:trash-deleted-2"].DeletedAt)

		// Default GET rejects trashed sessions; include_trashed=true returns them.
		w = te.get(t, "/api/v1/sessions/codex:trash-deleted-2")
		assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())

		w = te.get(t, "/api/v1/sessions/codex:trash-deleted-2?include_trashed=true")
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var sess db.Session
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &sess))
		assert.Equal(t, "codex:trash-deleted-2", sess.ID)
		require.NotNil(t, sess.DeletedAt)

		// Permanently deleting makes it 404 even with include_trashed=true.
		w = te.del(t, "/api/v1/sessions/codex:trash-deleted-2/permanent")
		require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
		w = te.get(t, "/api/v1/sessions/codex:trash-deleted-2?include_trashed=true")
		assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	})
}
