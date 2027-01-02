package server_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/config"
	"go.kenn.io/agentsview/internal/db"
	"go.kenn.io/agentsview/internal/parser"
)

// TestHiddenSessionDirs hides one of two Claude roots through Settings and
// checks every route the web UI lists or searches sessions with.
func TestHiddenSessionDirs(t *testing.T) {
	t.Parallel()
	hiddenRoot := filepath.FromSlash("/roots/hidden")
	shownRoot := filepath.FromSlash("/roots/shown")
	te := setup(t, func(cfg *config.Config) {
		cfg.AgentDirs = map[parser.AgentType][]string{
			parser.AgentClaude: {hiddenRoot, shownRoot},
		}
	})
	te.requireFTS(t)
	for _, s := range []struct{ id, project, branch, path string }{
		{"srv-hidden", "srv-hidden-project", "srv-hidden-branch", filepath.Join(hiddenRoot, "p", "a.jsonl")},
		{"srv-shown", "srv-shown-project", "srv-shown-branch", filepath.Join(shownRoot, "p", "b.jsonl")},
	} {
		te.seedSession(t, s.id, s.project, 2, func(sess *db.Session) {
			sess.GitBranch = s.branch
			sess.FilePath = new(s.path)
		})
		te.seedMessages(t, s.id, 2, func(i int, m *db.Message) {
			if i == 0 {
				m.Content = "find the srvneedle"
				m.ContentLength = len(m.Content)
			}
		})
	}
	putHiddenDirs := func(dirs ...string) *httptest.ResponseRecorder {
		body, err := json.Marshal(map[string]map[string][]string{
			"agent_hidden_dirs": {"claude": append([]string{}, dirs...)},
		})
		require.NoError(t, err)
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/api/v1/settings",
			strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		te.handler.ServeHTTP(w, req)
		return w
	}
	claudeHiddenDirs := func(w *httptest.ResponseRecorder) []string {
		var got struct {
			SessionProviders []struct {
				ID         parser.AgentType `json:"id"`
				HiddenDirs []string         `json:"hidden_dirs"`
			} `json:"session_providers"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
		for _, provider := range got.SessionProviders {
			if provider.ID == parser.AgentClaude {
				return provider.HiddenDirs
			}
		}
		require.FailNow(t, "settings response lists no claude provider")
		return nil
	}
	ids := func(path, list, field string) []string {
		w := te.get(t, path)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var body map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		var rows []map[string]any
		require.NoError(t, json.Unmarshal(body[list], &rows), "%s.%s", path, list)
		var out []string
		for _, row := range rows {
			if id, _ := row[field].(string); strings.HasPrefix(id, "srv-") {
				out = append(out, id)
			}
		}
		slices.Sort(out)
		return slices.Compact(out)
	}
	both := []string{"srv-hidden", "srv-shown"}
	shown := []string{"srv-shown"}

	w := te.get(t, "/api/v1/settings")
	assertStatus(t, w, http.StatusOK)
	assert.Equal(t, []string{}, claudeHiddenDirs(w))
	assert.Equal(t, both, ids("/api/v1/sessions/sidebar-index", "sessions", "id"))

	w = putHiddenDirs(hiddenRoot)
	assertStatus(t, w, http.StatusOK)
	assert.Equal(t, []string{hiddenRoot}, claudeHiddenDirs(w))
	var persisted struct {
		Agents map[string]config.AgentDirectoryConfig `toml:"agents"`
	}
	_, err := toml.DecodeFile(filepath.Join(te.dataDir, "config.toml"), &persisted)
	require.NoError(t, err)
	assert.Equal(t, []string{hiddenRoot}, persisted.Agents["claude"].HiddenDirs)

	// The sidebar and project list always leave hidden roots out.
	assert.Equal(t, shown, ids("/api/v1/sessions/sidebar-index", "sessions", "id"))
	assert.Equal(t, []string{"srv-shown-project"}, projectNames(t, te.get(t, "/api/v1/projects")))

	// Searches and branch pickers leave hidden roots out only when the caller
	// asks, so CLI, MCP, usage, and activity pickers keep their results.
	assert.Equal(t, both, ids("/api/v1/search?q=srvneedle", "results", "session_id"))
	assert.Equal(t, shown, ids("/api/v1/search?q=srvneedle&apply_hidden_dirs=true", "results", "session_id"))
	assert.Equal(t, both, ids("/api/v1/search/content?pattern=srvneedle", "matches", "session_id"))
	assert.Equal(t, shown, ids("/api/v1/search/content?pattern=srvneedle&apply_hidden_dirs=true", "matches", "session_id"))
	assert.Equal(t, []string{"srv-hidden-branch", "srv-shown-branch"},
		branchNames(t, te.get(t, "/api/v1/branch-names?scope=roots&search=srv-")))
	assert.Equal(t, []string{"srv-shown-branch"},
		branchNames(t, te.get(t, "/api/v1/branch-names?scope=roots&search=srv-&apply_hidden_dirs=true")))

	// A direct link still opens a hidden session.
	assertStatus(t, te.get(t, "/api/v1/sessions/srv-hidden"), http.StatusOK)

	w = putHiddenDirs(filepath.FromSlash("/roots/other"))
	assertStatus(t, w, http.StatusBadRequest)
	assertBodyContains(t, w, "is not a claude session directory")

	w = putHiddenDirs()
	assertStatus(t, w, http.StatusOK)
	assert.Equal(t, []string{}, claudeHiddenDirs(w))
	assert.Equal(t, both, ids("/api/v1/sessions/sidebar-index", "sessions", "id"))
	raw, err := os.ReadFile(filepath.Join(te.dataDir, "config.toml"))
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "hidden_dirs")
}

func projectNames(t *testing.T, w *httptest.ResponseRecorder) []string {
	t.Helper()
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var body struct {
		Projects []db.ProjectInfo `json:"projects"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	var names []string
	for _, p := range body.Projects {
		if strings.HasPrefix(p.Name, "srv-") {
			names = append(names, p.Name)
		}
	}
	return names
}

func branchNames(t *testing.T, w *httptest.ResponseRecorder) []string {
	t.Helper()
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var body struct {
		Branches []db.BranchOption `json:"branches"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	var names []string
	for _, b := range body.Branches {
		if strings.HasPrefix(b.Branch, "srv-") {
			names = append(names, b.Branch)
		}
	}
	slices.Sort(names)
	return names
}

func TestSettingsReturnsResolvedScanDirs(t *testing.T) {
	base := t.TempDir()
	realBase, err := filepath.EvalSymlinks(base)
	require.NoError(t, err)
	homeDir := filepath.Join(realBase, "home")
	t.Setenv("HOME", homeDir)
	t.Setenv("USERPROFILE", homeDir)
	tildeDir := filepath.Join(homeDir, "custom-claude")
	trailingDir := filepath.Join(realBase, "trailing-claude")
	realTarget := filepath.Join(realBase, "real-claude")
	linkDir := filepath.Join(realBase, "link-claude")
	for _, dir := range []string{tildeDir, trailingDir, realTarget} {
		require.NoError(t, os.MkdirAll(dir, 0o755))
	}
	require.NoError(t, os.Symlink(realTarget, linkDir))

	te := setup(t, func(cfg *config.Config) {
		cfg.AgentDirs = map[parser.AgentType][]string{
			parser.AgentClaude: {tildeDir, trailingDir, realTarget},
		}
	})
	body, err := json.Marshal(map[string]any{
		"scan_dirs": map[string][]string{
			"claude": {"~/custom-claude", trailingDir + string(filepath.Separator), linkDir},
		},
	})
	require.NoError(t, err)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/api/v1/settings",
		strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	te.handler.ServeHTTP(w, req)
	assertStatus(t, w, http.StatusOK)

	var resp struct {
		SessionProviders []struct {
			ID               parser.AgentType `json:"id"`
			Dirs             []string         `json:"dirs"`
			ScanDirs         []string         `json:"scan_dirs"`
			ResolvedScanDirs []string         `json:"resolved_scan_dirs"`
		} `json:"session_providers"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	var found bool
	for _, p := range resp.SessionProviders {
		if p.ID != parser.AgentClaude {
			continue
		}
		found = true
		assert.Equal(t, []string{"~/custom-claude", trailingDir + string(filepath.Separator), linkDir}, p.ScanDirs)
		assert.Equal(t, []string{tildeDir, trailingDir, realTarget}, p.ResolvedScanDirs)
	}
	require.True(t, found, "settings response lists no claude provider")
}

func TestHiddenSessionDirsExpandsHermesAndAugureArchiveSiblings(t *testing.T) {
	t.Parallel()
	hermesHome := filepath.FromSlash("/roots/hermes-hidden")
	hermesSessions := filepath.Join(hermesHome, "sessions")
	augureHome := filepath.FromSlash("/roots/augure-hidden")
	augureDB := filepath.Join(augureHome, "state.db")
	shownClaude := filepath.FromSlash("/roots/claude-shown")

	te := setup(t, func(cfg *config.Config) {
		cfg.AgentDirs = map[parser.AgentType][]string{
			parser.AgentHermes:        {hermesSessions},
			parser.AgentAugureDesktop: {augureDB},
			parser.AgentClaude:        {shownClaude},
		}
	})
	te.requireFTS(t)

	for _, s := range []struct{ id, agent, project, branch, path string }{
		{"srv-hermes-db", "hermes", "srv-hermes-proj", "srv-hermes-branch", filepath.Join(hermesHome, "state.db") + "#h1"},
		{"srv-augure-db", "augure-desktop", "srv-augure-proj", "srv-augure-db-branch", augureDB + "#a1"},
		{"srv-augure-jsonl", "augure-desktop", "srv-augure-proj", "srv-augure-jsonl-branch", filepath.Join(augureHome, "sessions", "a2.jsonl")},
		{"srv-claude-shown", "claude", "srv-shown-proj", "srv-shown-branch", filepath.Join(shownClaude, "p", "c.jsonl")},
	} {
		te.seedSession(t, s.id, s.project, 2, func(sess *db.Session) {
			sess.Agent = s.agent
			sess.GitBranch = s.branch
			sess.FilePath = new(s.path)
		})
		te.seedMessages(t, s.id, 2, func(i int, m *db.Message) {
			if i == 0 {
				m.Content = "find the srvvirtualneedle"
				m.ContentLength = len(m.Content)
			}
		})
	}

	body, err := json.Marshal(map[string]map[string][]string{
		"agent_hidden_dirs": {
			"hermes":         {hermesSessions},
			"augure-desktop": {augureDB},
		},
	})
	require.NoError(t, err)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/api/v1/settings",
		strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	te.handler.ServeHTTP(w, req)
	assertStatus(t, w, http.StatusOK)

	ids := func(path, list, field string) []string {
		resp := te.get(t, path)
		require.Equal(t, http.StatusOK, resp.Code, resp.Body.String())
		var decoded map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &decoded))
		var rows []map[string]any
		require.NoError(t, json.Unmarshal(decoded[list], &rows), "%s.%s", path, list)
		var out []string
		for _, row := range rows {
			if id, _ := row[field].(string); strings.HasPrefix(id, "srv-") {
				out = append(out, id)
			}
		}
		slices.Sort(out)
		return slices.Compact(out)
	}

	assert.Equal(t, []string{"srv-claude-shown"}, ids("/api/v1/sessions/sidebar-index", "sessions", "id"))
	assert.Equal(t, []string{"srv-shown-proj"}, projectNames(t, te.get(t, "/api/v1/projects")))
	assert.Equal(t, []string{"srv-claude-shown"}, ids("/api/v1/search?q=srvvirtualneedle&apply_hidden_dirs=true", "results", "session_id"))
	assert.Equal(t, []string{"srv-claude-shown"}, ids("/api/v1/search/content?pattern=srvvirtualneedle&apply_hidden_dirs=true", "matches", "session_id"))
	assert.Equal(t, []string{"srv-shown-branch"},
		branchNames(t, te.get(t, "/api/v1/branch-names?scope=roots&search=srv-&apply_hidden_dirs=true")))
	assert.Equal(t, []string{"srv-augure-db-branch", "srv-augure-jsonl-branch", "srv-hermes-branch", "srv-shown-branch"},
		branchNames(t, te.get(t, "/api/v1/branch-names?scope=roots&search=srv-")))
}
