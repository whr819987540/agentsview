package parser

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSQLiteCompanionChangedPathRelevance(t *testing.T) {
	root := t.TempDir()
	cli := filepath.Join(root, "antigravity-cli")
	ide := filepath.Join(root, "antigravity")
	inner := filepath.Join(cli, "another-gemini-home")
	cliConv := filepath.Join(cli, "conversations")
	ideConv := filepath.Join(ide, "conversations")
	chat := filepath.Join("tmp", "project", "chats", "session-fixture.json")
	summaries := filepath.Join(ide, AntigravitySummariesDBName)
	const (
		nonData     = ChangedPathNonData
		dataBearing = ChangedPathDataBearing
		unknown     = ChangedPathUnclassified
	)
	cliFramedWAL := filepath.Join(cliConv, "framed.db-wal")
	ideFramedWAL := filepath.Join(ideConv, "framed.db-wal")
	writeSourceFile(t, cliFramedWAL, walWithFramesFixture)
	writeSourceFile(t, ideFramedWAL, walWithFramesFixture)
	for _, tc := range []struct {
		name  string
		agent AgentType
		roots []string
		path  string
		want  ChangedPathRelevance
	}{
		{
			"cli_shm", AgentAntigravityCLI,
			[]string{cli},
			filepath.Join(cliConv, "session.db-shm"), nonData,
		},
		{
			"cli_db", AgentAntigravityCLI,
			[]string{cli},
			filepath.Join(cliConv, "session.db"), unknown,
		},
		{
			"cli_wal_missing", AgentAntigravityCLI,
			[]string{cli},
			filepath.Join(cliConv, "session.db-wal"), nonData,
		},
		{
			"cli_wal_framed", AgentAntigravityCLI,
			[]string{cli},
			cliFramedWAL, dataBearing,
		},
		{
			"cli_outside", AgentAntigravityCLI,
			[]string{cli},
			filepath.Join(root, "conversations", "session.db-shm"), unknown,
		},
		{
			"cli_unknown", AgentAntigravityCLI,
			[]string{cli},
			filepath.Join(cliConv, "unknown.bin"), unknown,
		},
		{
			"ide_shm", AgentAntigravity,
			[]string{ide},
			filepath.Join(ideConv, "session.db-shm"), nonData,
		},
		{
			"ide_db", AgentAntigravity,
			[]string{ide},
			filepath.Join(ideConv, "session.db"), unknown,
		},
		{
			"ide_wal_missing", AgentAntigravity,
			[]string{ide},
			filepath.Join(ideConv, "session.db-wal"), nonData,
		},
		{
			"ide_wal_framed", AgentAntigravity,
			[]string{ide},
			ideFramedWAL, dataBearing,
		},
		{"ide_titles_shm", AgentAntigravity, []string{ide}, summaries + "-shm", nonData},
		{"ide_titles_db", AgentAntigravity, []string{ide}, summaries, unknown},
		{"ide_titles_wal_missing", AgentAntigravity, []string{ide}, summaries + "-wal", nonData},
		{
			"ide_unknown", AgentAntigravity,
			[]string{ide},
			filepath.Join(ideConv, "unknown.bin"), unknown,
		},
		{
			"gemini_nested_cli_shm", AgentGemini,
			[]string{root},
			filepath.Join(cliConv, "session.db-shm"), nonData,
		},
		{
			"gemini_nested_cli_db", AgentGemini,
			[]string{root},
			filepath.Join(cliConv, "session.db"), nonData,
		},
		{
			"gemini_nested_ide_wal", AgentGemini,
			[]string{root},
			filepath.Join(ideConv, "session.db-wal"), nonData,
		},
		{"gemini_nested_ide_titles", AgentGemini, []string{root}, summaries, nonData},
		{"gemini_session", AgentGemini, []string{root}, filepath.Join(root, chat), unknown},
		{"gemini_tmp_dir", AgentGemini, []string{root}, filepath.Join(root, "tmp"), unknown},
		{
			"gemini_projects", AgentGemini,
			[]string{root},
			filepath.Join(root, "projects.json"), unknown,
		},
		{
			"gemini_trusted_folders", AgentGemini,
			[]string{root},
			filepath.Join(root, "trustedFolders.json"), unknown,
		},
		{
			"gemini_explicit_inner_root", AgentGemini,
			[]string{root, inner},
			filepath.Join(inner, chat), unknown,
		},
		{
			"gemini_outside_roots", AgentGemini,
			[]string{cli},
			filepath.Join(ide, "session.db-shm"), unknown,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider, ok := NewProvider(tc.agent, ProviderConfig{Roots: tc.roots})
			require.True(t, ok)
			relevance, err := ResolveChangedPathRelevance(t.Context(), provider,
				ChangedPathRequest{Path: tc.path, EventKind: "write"})
			require.NoError(t, err)
			assert.Equal(t, tc.want, relevance)

			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			_, err = ResolveChangedPathRelevance(ctx, provider, ChangedPathRequest{Path: tc.path})
			assert.ErrorIs(t, err, context.Canceled)
		})
	}
}

func TestAntigravityFramelessWALIgnoredAndFramedWALRouted(t *testing.T) {
	t.Parallel()
	const id = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"

	for _, tc := range []struct {
		name  string
		agent AgentType
	}{
		{name: "antigravity-cli", agent: AgentAntigravityCLI},
		{name: "antigravity-ide", agent: AgentAntigravity},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			convDir := filepath.Join(root, "conversations")
			require.NoError(t, os.MkdirAll(convDir, 0o755))
			dbPath := filepath.Join(convDir, id+".db")
			walPath := dbPath + "-wal"
			summariesWAL := filepath.Join(root, AntigravitySummariesDBName+"-wal")
			require.NoError(t, os.WriteFile(dbPath, []byte("placeholder"), 0o600))

			provider, ok := NewProvider(tc.agent, ProviderConfig{Roots: []string{root}})
			require.True(t, ok)

			check := func(path string) (ChangedPathRelevance, []SourceRef) {
				t.Helper()
				req := ChangedPathRequest{Path: path, WatchRoot: root, EventKind: "write"}
				rel, err := ResolveChangedPathRelevance(t.Context(), provider, req)
				require.NoError(t, err)
				sources, err := provider.SourcesForChangedPath(t.Context(), req)
				require.NoError(t, err)
				return rel, sources
			}

			// Missing, 0-byte, and 32-byte header-only WALs carry no frames.
			for _, size := range []int{-1, 0, int(sqliteWALHeaderSize)} {
				if size < 0 {
					_ = os.Remove(walPath)
					_ = os.Remove(summariesWAL)
				} else {
					require.NoError(t, os.WriteFile(walPath, make([]byte, size), 0o600))
					require.NoError(t, os.WriteFile(summariesWAL, make([]byte, size), 0o600))
				}
				rel, sources := check(walPath)
				assert.Equal(t, ChangedPathNonData, rel, "frameless conversation WAL (size=%d) must be non-data", size)
				assert.Empty(t, sources, "frameless conversation WAL (size=%d) must not route to DB", size)

				sumRel, err := ResolveChangedPathRelevance(t.Context(), provider, ChangedPathRequest{
					Path: summariesWAL, WatchRoot: root, EventKind: "write",
				})
				require.NoError(t, err)
				assert.Equal(t, ChangedPathNonData, sumRel, "frameless summaries WAL (size=%d) must be non-data", size)
			}

			// A WAL holding transaction frames (> 32 bytes) remains data-bearing and routes to the DB.
			require.NoError(t, os.WriteFile(walPath, make([]byte, sqliteWALHeaderSize+1), 0o600))
			require.NoError(t, os.WriteFile(summariesWAL, make([]byte, sqliteWALHeaderSize+1), 0o600))

			rel, sources := check(walPath)
			assert.Equal(t, ChangedPathDataBearing, rel, "framed conversation WAL must be data-bearing")
			require.Len(t, sources, 1)
			assert.Equal(t, dbPath, sources[0].DisplayPath)

			sumRel, err := ResolveChangedPathRelevance(t.Context(), provider, ChangedPathRequest{
				Path: summariesWAL, WatchRoot: root, EventKind: "write",
			})
			require.NoError(t, err)
			assert.Equal(t, ChangedPathDataBearing, sumRel, "framed summaries WAL must be data-bearing")

			// Unexpected stat failures fail open so real updates are never suppressed.
			if runtime.GOOS != "windows" && os.Geteuid() != 0 {
				require.NoError(t, os.Chmod(convDir, 0o000))
				t.Cleanup(func() { _ = os.Chmod(convDir, 0o755) })
				rel, err := ResolveChangedPathRelevance(t.Context(), provider, ChangedPathRequest{
					Path: walPath, WatchRoot: root, EventKind: "write",
				})
				require.NoError(t, err)
				assert.Equal(t, ChangedPathDataBearing, rel, "stat failure on WAL must fail open")
			}
		})
	}
}
