package config

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/BurntSushi/toml"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.kenn.io/agentsview/internal/parser"
)

func TestPiHomesAddSessionRoots(t *testing.T) {
	for _, tt := range []struct {
		name     string
		env      map[string]string
		dirs     []string
		wantBase string
	}{
		{name: "defaults", wantBase: ".pi/agent/sessions"},
		{name: "cleared defaults", dirs: []string{}},
		{name: "explicit dirs", dirs: []string{"~/explicit"}, wantBase: "explicit"},
		{name: "native home", env: map[string]string{"PI_CODING_AGENT_DIR": "~/native"}, wantBase: "native/sessions"},
		{name: "native session dir", env: map[string]string{"PI_CODING_AGENT_SESSION_DIR": "~/native-sessions"}, wantBase: "native-sessions"},
		{name: "PI_DIR", env: map[string]string{"PI_DIR": "~/override"}, wantBase: "override"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := setupTestEnv(t)
			home := canonicalTempDir(t)
			setTestHome(t, home)
			for _, name := range []string{"PI_DIR", "PI_CODING_AGENT_DIR", "PI_CODING_AGENT_SESSION_DIR"} {
				t.Setenv(name, tt.env[name])
			}
			entry := map[string]any{"homes": []string{"~/pi-work/agent", "~/pi-personal/agent", "~/pi-work/agent/./"}}
			if tt.dirs != nil {
				entry["dirs"] = tt.dirs
			}
			writeConfig(t, dir, map[string]any{"agents": map[string]any{"pi": entry}})
			cfg, err := LoadMinimal()
			require.NoError(t, err)
			wantRoots := []string{}
			if tt.wantBase != "" {
				wantRoots = append(wantRoots, filepath.Join(home, filepath.FromSlash(tt.wantBase)))
			}
			wantRoots = append(wantRoots,
				filepath.Join(home, "pi-work", "agent", "sessions"),
				filepath.Join(home, "pi-personal", "agent", "sessions"))
			assert.Equal(t, wantRoots, cfg.ResolveDirs(parser.AgentPi))
			assert.True(t, cfg.IsUserConfigured(parser.AgentPi))

			// Both configured homes contribute real sessions; duplicate home
			// spellings must not register or discover a second copy.
			workSession := filepath.Join(home, "pi-work", "agent", "sessions", "--project-a--", "work.jsonl")
			personalSession := filepath.Join(home, "pi-personal", "agent", "sessions", "--project-b--", "personal.jsonl")
			for _, path := range []string{workSession, personalSession} {
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
				require.NoError(t, os.WriteFile(path, []byte(`{"type":"session","version":3,"cwd":"/project-a"}`+"\n"), 0o600))
			}
			provider, ok := parser.NewProvider(parser.AgentPi, parser.ProviderConfig{Roots: cfg.ResolveDirs(parser.AgentPi)})
			require.True(t, ok)
			sources, err := provider.Discover(t.Context())
			require.NoError(t, err)
			require.Len(t, sources, 2)
			assert.ElementsMatch(t, []string{workSession, personalSession}, []string{sources[0].DisplayPath, sources[1].DisplayPath})
		})
	}
}

func TestAgentTableMigration(t *testing.T) {
	for _, readOnly := range []bool{false, true} {
		t.Run(map[bool]string{false: "startup", true: "read only"}[readOnly], func(t *testing.T) {
			dir := setupTestEnv(t)
			home := canonicalTempDir(t)
			setTestHome(t, home)
			for _, key := range []string{"CLAUDE_PROJECTS_DIR", "CLAUDE_CONFIG_DIR", "CODEX_SESSIONS_DIR", "CODEX_HOME", "PI_DIR", "PI_CODING_AGENT_DIR", "PI_CODING_AGENT_SESSION_DIR", "GEMINI_DIR"} {
				t.Setenv(key, "")
			}
			path := filepath.Join(dir, "config.toml")
			original := `port = 9191
claude_project_dirs = []
claude_homes = ["~/claude-work"]
codex_sessions_dirs = ["~/codex-sessions"]
codex_homes = ["~/codex-work"]
pi_dirs = ["~/pi-sessions"]
gemini_dirs = ["~/gemini-a", "~/gemini-b"]
[agents.pi]
homes = ["~/pi-work/agent"]
[terminal]
mode = "auto"
`
			require.NoError(t, os.WriteFile(path, []byte(original), 0o600))
			if !readOnly && runtime.GOOS != "windows" {
				require.NoError(t, os.Chmod(path, 0o644))
			}
			load := LoadMinimal
			if readOnly {
				load = LoadReadOnly
			}
			cfg, err := load()
			require.NoError(t, err)
			assert.Equal(t, []string{filepath.Join(home, "claude-work", "projects")}, cfg.ResolveDirs(parser.AgentClaude))
			assert.Equal(t, []string{filepath.Join(home, "codex-sessions"), filepath.Join(home, "codex-work", "sessions"), filepath.Join(home, "codex-work", "archived_sessions")}, cfg.ResolveDirs(parser.AgentCodex))
			assert.Equal(t, []string{filepath.Join(home, "pi-sessions"), filepath.Join(home, "pi-work", "agent", "sessions")}, cfg.ResolveDirs(parser.AgentPi))
			assert.Equal(t, []string{filepath.Join(home, "gemini-a"), filepath.Join(home, "gemini-b")}, cfg.ResolveDirs(parser.AgentGemini))
			after, err := os.ReadFile(path)
			require.NoError(t, err)
			if readOnly {
				assert.Equal(t, original, string(after))
				return
			}
			if runtime.GOOS != "windows" {
				info, err := os.Stat(path)
				require.NoError(t, err)
				assert.Equal(t, os.FileMode(0o644), info.Mode().Perm())
			}
			var saved struct {
				Port     int                             `toml:"port"`
				Agents   map[string]AgentDirectoryConfig `toml:"agents"`
				Terminal TerminalConfig                  `toml:"terminal"`
			}
			_, err = toml.Decode(string(after), &saved)
			require.NoError(t, err)
			assert.Equal(t, []string{}, saved.Agents["claude"].Dirs)
			assert.Equal(t, []string{"~/claude-work"}, saved.Agents["claude"].Homes)
			assert.Equal(t, []string{"~/codex-work"}, saved.Agents["codex"].Homes)
			assert.Equal(t, []string{"~/pi-sessions"}, saved.Agents["pi"].Dirs)
			assert.Equal(t, 9191, saved.Port)
			assert.Equal(t, "auto", saved.Terminal.Mode)
			_, err = load()
			require.NoError(t, err)
			again, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, string(after), string(again), "a second load must leave the migrated file unchanged")
		})
	}
}

func TestAgentTableMigrationConflictPreservesFile(t *testing.T) {
	dir := setupTestEnv(t)
	original := "codex_homes = [\"~/old\"]\n[agents.codex]\nhomes = [\"~/new\"]\n"
	path := filepath.Join(dir, "config.toml")
	require.NoError(t, os.WriteFile(path, []byte(original), 0o600))
	_, err := LoadMinimal()
	require.ErrorContains(t, err, "both codex_homes and agents.codex.homes")
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, original, string(after))
}

func TestAgentTablesRejectInvalidProviders(t *testing.T) {
	for _, tt := range []struct {
		name string
		text string
		want string
	}{
		{name: "unknown provider", text: "[agents.unknown]\ndirs = []", want: `unknown session provider "unknown"`},
		{name: "import-only dirs", text: "[agents.chatgpt]\ndirs = [\"~/exports\"]", want: "agents.chatgpt.dirs: provider does not support configured directories"},
		{name: "unsupported homes", text: "[agents.gemini]\nhomes = [\"~/profile\"]", want: "agents.gemini.homes: provider does not support alternate homes"},
		{name: "agents is not a table", text: "agents = []", want: "agents: expected a TOML table"},
		{name: "provider is not a table", text: "[agents]\npi = []", want: "agents.pi: expected a TOML table"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := setupTestEnv(t)
			require.NoError(t, os.WriteFile(filepath.Join(dir, "config.toml"), []byte(tt.text), 0o600))
			_, err := LoadMinimal()
			require.ErrorContains(t, err, tt.want)
		})
	}
}

func TestScanDirsSaveResetAndValidation(t *testing.T) {
	dir := setupTestEnv(t)
	t.Setenv("GEMINI_DIR", "")
	cfg, err := LoadMinimal()
	require.NoError(t, err)
	defaults, state := cfg.ScanDirs(parser.AgentGemini)
	require.Equal(t, "default", state)
	dirs, err := cfg.NormalizeAgentDirs(map[string][]string{"gemini": {" ~/sessions ", ""}})
	require.NoError(t, err)
	require.Equal(t, []string{"~/sessions"}, dirs[parser.AgentGemini])
	require.NoError(t, cfg.SaveSettings(map[string]any{"agent_dirs": dirs}))
	cfg, err = LoadMinimal()
	require.NoError(t, err)
	got, state := cfg.ScanDirs(parser.AgentGemini)
	require.Equal(t, "saved", state)
	require.Equal(t, []string{"~/sessions"}, got)
	require.NoError(t, cfg.SaveSettings(map[string]any{"agent_dirs": map[parser.AgentType][]string{parser.AgentGemini: {}}}))
	cfg, err = LoadMinimal()
	require.NoError(t, err)
	got, state = cfg.ScanDirs(parser.AgentGemini)
	require.Equal(t, "saved", state)
	require.Empty(t, got)
	require.NoError(t, cfg.SaveSettings(map[string]any{"agent_dirs": map[parser.AgentType][]string{parser.AgentGemini: nil}}))
	cfg, err = LoadMinimal()
	require.NoError(t, err)
	got, state = cfg.ScanDirs(parser.AgentGemini)
	require.Equal(t, "default", state)
	require.Equal(t, defaults, got)
	for _, root := range []string{"relative", "/bad\x00path"} {
		_, err = cfg.NormalizeAgentDirs(map[string][]string{"gemini": {root}})
		require.Error(t, err, root)
	}
	root := t.TempDir()
	for _, duplicate := range []string{root, root + "/", root + "/."} {
		_, err = cfg.NormalizeAgentDirs(map[string][]string{"gemini": {root, duplicate}})
		require.ErrorContains(t, err, "already listed")
	}
	_, err = cfg.NormalizeAgentDirs(map[string][]string{"claude": {"s3://bucket?region=us-east-1"}})
	require.ErrorContains(t, err, "query")
	for _, root := range []string{"s3://bucket/raw/100%/sessions", "s3://bucket/raw/a?b#c"} {
		dirs, err := cfg.NormalizeAgentDirs(map[string][]string{"claude": {root}})
		require.NoError(t, err)
		require.NoError(t, cfg.SaveSettings(map[string]any{"agent_dirs": dirs}))
		loaded, err := LoadMinimal()
		require.NoError(t, err)
		assert.Equal(t, []string{root}, loaded.AgentDirs[parser.AgentClaude])
	}
	dirs, err = cfg.NormalizeAgentDirs(map[string][]string{"gemini": {root}, "claude": {"S3://bucket/sessions"}})
	require.NoError(t, err)
	assert.Equal(t, []string{root}, dirs[parser.AgentGemini])
	assert.Equal(t, []string{"s3://bucket/sessions"}, dirs[parser.AgentClaude])
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.toml"), []byte("[agents.gemini]\ndirs = [\"/sessions\", \"/sessions/.\"]\n"), 0o600))
	cfg, err = LoadMinimal()
	require.NoError(t, err)
	got, state = cfg.ScanDirs(parser.AgentGemini)
	assert.Equal(t, "saved", state)
	assert.Equal(t, []string{"/sessions"}, got)
	assert.Equal(t, []string{"/sessions", "/sessions/."}, cfg.SavedAgentDirs(parser.AgentGemini))
	dirs, err = cfg.NormalizeAgentDirs(map[string][]string{"gemini": append(got, root)})
	require.NoError(t, err)
	require.NoError(t, cfg.SaveSettings(map[string]any{"agent_dirs": dirs}))
	cfg, err = LoadMinimal()
	require.NoError(t, err)
	got, _ = cfg.ScanDirs(parser.AgentGemini)
	assert.Equal(t, []string{"/sessions", root}, got)
	t.Run("empty S3 bucket", func(t *testing.T) {
		dir := setupTestEnv(t)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "config.toml"), []byte("[agents.gemini]\ndirs = [\"s3://\"]\n"), 0o600))
		cfg, err := LoadMinimal()
		require.NoError(t, err)
		assert.Equal(t, []string{"s3://"}, cfg.AgentDirs[parser.AgentGemini])
		_, err = cfg.NormalizeAgentDirs(map[string][]string{"gemini": {"s3://"}})
		require.ErrorContains(t, err, "must include a bucket")
	})
}

func TestScanDirsPreservesSourcesAndEnvOverride(t *testing.T) {
	dir := setupTestEnv(t)
	newDir := filepath.Join(t.TempDir(), "new")
	t.Setenv("CLAUDE_PROJECTS_DIR", "/env/projects")
	original := "[agents.claude]\ndirs = [\"relative-old\"]\nhomes = [\"~/work\"]\nextra = \"keep\"\n\n[[session_sources]]\nagent = \"claude\"\ndir = \"/other\"\nmachine = \"host-a\"\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.toml"), []byte(original), 0o600))
	cfg, err := LoadMinimal()
	require.NoError(t, err)
	dirs, state := cfg.ScanDirs(parser.AgentClaude)
	assert.Equal(t, "env", state)
	assert.Equal(t, []string{"/env/projects"}, dirs)
	_, err = cfg.NormalizeAgentDirs(map[string][]string{"claude": {newDir}})
	require.ErrorContains(t, err, "environment variable")
	t.Setenv("CLAUDE_PROJECTS_DIR", "")
	cfg, err = LoadMinimal()
	require.NoError(t, err)
	normalized, err := cfg.NormalizeAgentDirs(map[string][]string{"claude": {"relative-old", newDir}})
	require.NoError(t, err)
	require.NoError(t, cfg.SaveSettings(map[string]any{"agent_dirs": normalized}))
	raw, err := os.ReadFile(filepath.Join(dir, "config.toml"))
	require.NoError(t, err)
	var data map[string]any
	_, err = toml.Decode(string(raw), &data)
	require.NoError(t, err)
	agents := data["agents"].(map[string]any)
	claude := agents["claude"].(map[string]any)
	assert.Equal(t, "keep", claude["extra"])
	assert.Equal(t, []any{"~/work"}, claude["homes"])
	sources := data["session_sources"].([]map[string]any)
	require.Len(t, sources, 1)
	assert.Equal(t, "host-a", sources[0]["machine"])
}

func TestRestoreScanDirsWithInaccessibleAncestor(t *testing.T) {
	t.Run("relative path", func(t *testing.T) {
		setupTestEnv(t)
		cfg, err := LoadMinimal()
		require.NoError(t, err)
		newDir := t.TempDir()
		// A failed apply restores the hand-edited folder after saving a new one.
		require.NoError(t, cfg.SaveSettings(map[string]any{"agent_dirs": map[parser.AgentType][]string{parser.AgentClaude: {newDir}}}))
		require.NoError(t, cfg.SaveSettings(map[string]any{"restore_agent_dirs": map[parser.AgentType][]string{parser.AgentClaude: {"relative-old"}}}))
		cfg, err = LoadMinimal()
		require.NoError(t, err)
		assert.Equal(t, []string{"relative-old"}, cfg.SavedAgentDirs(parser.AgentClaude))
	})
	skipIfNotUnix(t)
	setupTestEnv(t)
	t.Setenv("GEMINI_DIR", "")
	ancestor := t.TempDir()
	oldRoot := filepath.Join(ancestor, "sessions")
	require.NoError(t, os.Mkdir(oldRoot, 0o700))
	cfg, err := LoadMinimal()
	require.NoError(t, err)
	require.NoError(t, cfg.SaveSettings(map[string]any{"agent_dirs": map[parser.AgentType][]string{parser.AgentGemini: {oldRoot}}}))
	previous := cfg.SavedAgentDirs(parser.AgentGemini)
	require.NoError(t, cfg.SaveSettings(map[string]any{"agent_dirs": map[parser.AgentType][]string{parser.AgentGemini: {t.TempDir()}}}))
	require.NoError(t, os.Chmod(ancestor, 0o000))
	t.Cleanup(func() { assert.NoError(t, os.Chmod(ancestor, 0o700)) })
	if file, err := os.Open(ancestor); err == nil {
		_ = file.Close()
		t.Skip("filesystem permits reading despite permissions")
	}
	require.NoError(t, cfg.SaveSettings(map[string]any{"restore_agent_dirs": map[parser.AgentType][]string{parser.AgentGemini: previous}}))
	assert.Equal(t, previous, cfg.SavedAgentDirs(parser.AgentGemini))
	require.NoError(t, os.Chmod(ancestor, 0o700))
	loaded, err := LoadMinimal()
	require.NoError(t, err)
	assert.Equal(t, previous, loaded.SavedAgentDirs(parser.AgentGemini))
}

func TestAgentSourceGroupsAndResolveUsageSourceDir(t *testing.T) {
	home := canonicalTempDir(t)
	setTestHome(t, home)
	cfg := Config{
		AgentDirs: map[parser.AgentType][]string{
			parser.AgentCodex: {
				filepath.Join(home, ".codex", "sessions"),
				filepath.Join(home, ".codex", "archived_sessions"),
				filepath.Join(home, ".codex-work", "sessions"),
				filepath.Join(home, ".codex-work", "archived_sessions"),
			},
			parser.AgentClaude: {
				filepath.Join(home, ".claude", "projects"),
				filepath.Join(home, ".claude-work", "projects"),
				filepath.Join(home, "custom-claude-flat"),
			},
			parser.AgentAntigravityCLI: {
				filepath.Join(home, ".gemini", "antigravity-cli"),
				filepath.Join(home, ".local", "share", "agy-profiles", "acc1"),
				filepath.Join(home, ".local", "share", "agy-profiles", "acc2"),
			},
			parser.AgentAntigravity: {
				filepath.Join(home, ".gemini", "antigravity"),
				filepath.Join(home, ".gemini", "antigravity-ide"),
			},
			parser.AgentPi: {
				filepath.Join(home, ".pi", "agent", "sessions"),
				filepath.Join(home, "pi-work", "sessions"),
			},
			parser.AgentJunie: {
				filepath.Join(home, ".junie", "sessions"),
				filepath.Join(home, "junie-work", "sessions"),
			},
			parser.AgentHermes: {
				filepath.Join(home, ".hermes", "sessions"),
			},
		},
	}

	assert.Equal(t, []SessionSourceGroup{
		{
			Agent: parser.AgentCodex,
			Home:  filepath.Join(home, ".codex"),
			Dirs: []string{
				filepath.Join(home, ".codex", "sessions"),
				filepath.Join(home, ".codex", "archived_sessions"),
			},
		},
		{
			Agent: parser.AgentCodex,
			Home:  filepath.Join(home, ".codex-work"),
			Dirs: []string{
				filepath.Join(home, ".codex-work", "sessions"),
				filepath.Join(home, ".codex-work", "archived_sessions"),
			},
		},
	}, cfg.AgentSourceGroups(parser.AgentCodex))

	assert.Equal(t, []SessionSourceGroup{
		{
			Agent: parser.AgentClaude,
			Home:  filepath.Join(home, ".claude"),
			Dirs:  []string{filepath.Join(home, ".claude", "projects")},
		},
		{
			Agent: parser.AgentClaude,
			Home:  filepath.Join(home, ".claude-work"),
			Dirs:  []string{filepath.Join(home, ".claude-work", "projects")},
		},
		{
			Agent: parser.AgentClaude,
			Home:  filepath.Join(home, "custom-claude-flat"),
			Dirs:  []string{filepath.Join(home, "custom-claude-flat")},
		},
	}, cfg.AgentSourceGroups(parser.AgentClaude))

	assert.Equal(t, []SessionSourceGroup{
		{
			Agent: parser.AgentAntigravityCLI,
			Home:  filepath.Join(home, ".gemini", "antigravity-cli"),
			Dirs:  []string{filepath.Join(home, ".gemini", "antigravity-cli")},
		},
		{
			Agent: parser.AgentAntigravityCLI,
			Home:  filepath.Join(home, ".local", "share", "agy-profiles", "acc1"),
			Dirs:  []string{filepath.Join(home, ".local", "share", "agy-profiles", "acc1")},
		},
		{
			Agent: parser.AgentAntigravityCLI,
			Home:  filepath.Join(home, ".local", "share", "agy-profiles", "acc2"),
			Dirs:  []string{filepath.Join(home, ".local", "share", "agy-profiles", "acc2")},
		},
	}, cfg.AgentSourceGroups(parser.AgentAntigravityCLI))

	// Providers without HomesSupported must not collapse distinct DefaultDirs
	// under a shared parent directory.
	assert.Equal(t, []SessionSourceGroup{
		{
			Agent: parser.AgentAntigravity,
			Home:  filepath.Join(home, ".gemini", "antigravity"),
			Dirs:  []string{filepath.Join(home, ".gemini", "antigravity")},
		},
		{
			Agent: parser.AgentAntigravity,
			Home:  filepath.Join(home, ".gemini", "antigravity-ide"),
			Dirs:  []string{filepath.Join(home, ".gemini", "antigravity-ide")},
		},
	}, cfg.AgentSourceGroups(parser.AgentAntigravity))

	assert.Equal(t, []SessionSourceGroup{
		{
			Agent: parser.AgentPi,
			Home:  filepath.Join(home, ".pi", "agent"),
			Dirs:  []string{filepath.Join(home, ".pi", "agent", "sessions")},
		},
		{
			Agent: parser.AgentPi,
			Home:  filepath.Join(home, "pi-work"),
			Dirs:  []string{filepath.Join(home, "pi-work", "sessions")},
		},
	}, cfg.AgentSourceGroups(parser.AgentPi))

	assert.Equal(t, []SessionSourceGroup{
		{
			Agent: parser.AgentJunie,
			Home:  filepath.Join(home, ".junie"),
			Dirs:  []string{filepath.Join(home, ".junie", "sessions")},
		},
		{
			Agent: parser.AgentJunie,
			Home:  filepath.Join(home, "junie-work"),
			Dirs:  []string{filepath.Join(home, "junie-work", "sessions")},
		},
	}, cfg.AgentSourceGroups(parser.AgentJunie))

	// Configured Codex home expands to both sessions and archived_sessions.
	assert.Equal(t, []string{
		filepath.Join(home, ".codex-work", "sessions"),
		filepath.Join(home, ".codex-work", "archived_sessions"),
	}, cfg.ResolveUsageSourceDir(parser.AgentCodex, "~/.codex-work"))

	// Unconfigured Codex home (e.g. remote/replica archive) still expands.
	assert.Equal(t, []string{
		filepath.Join("/remote", "codex-alt", "sessions"),
		filepath.Join("/remote", "codex-alt", "archived_sessions"),
	}, cfg.ResolveUsageSourceDir(parser.AgentCodex, filepath.Join("/remote", "codex-alt")))

	// Exact configured leaf directory resolves to that directory alone.
	assert.Equal(t, []string{
		filepath.Join(home, ".codex-work", "sessions"),
	}, cfg.ResolveUsageSourceDir(parser.AgentCodex, filepath.Join(home, ".codex-work", "sessions")))

	assert.Equal(t, []SessionSourceGroup{
		{
			Agent: parser.AgentHermes,
			Home:  filepath.Join(home, ".hermes", "sessions"),
			Dirs: []string{
				filepath.Join(home, ".hermes", "sessions"),
				filepath.Join(home, ".hermes", "state.db"),
			},
		},
	}, cfg.AgentSourceGroups(parser.AgentHermes))

	// Hermes default sessions root resolves to both sessions and sibling state.db,
	// and direct state.db roots cover sibling sessions transcripts (for both Hermes
	// and Augure Desktop, which share the same state.db + sessions archive layout).
	assert.Equal(t, []string{
		filepath.Join(home, ".hermes", "sessions"),
		filepath.Join(home, ".hermes", "state.db"),
	}, cfg.ResolveUsageSourceDir(parser.AgentHermes, "~/.hermes/sessions"))
	assert.Equal(t, []string{
		"/remote/.hermes/sessions",
		"/remote/.hermes/state.db",
	}, cfg.ResolveUsageSourceDir(parser.AgentHermes, "/remote/.hermes/sessions"))
	assert.Equal(t, []string{
		`C:\profiles\work\.hermes\sessions`,
		`C:\profiles\work\.hermes\state.db`,
	}, cfg.ResolveUsageSourceDir(parser.AgentHermes, `C:\profiles\work\.hermes\sessions`))
	assert.Equal(t, []string{
		"/remote/.hermes/state.db",
		"/remote/.hermes/sessions",
	}, cfg.ResolveUsageSourceDir(parser.AgentHermes, "/remote/.hermes/state.db"))
	assert.Equal(t, []string{
		"/remote/.augure-desktop/sessions",
		"/remote/.augure-desktop/state.db",
	}, cfg.ResolveUsageSourceDir(parser.AgentAugureDesktop, "/remote/.augure-desktop/sessions"))
	assert.Equal(t, []string{
		"/remote/.augure-desktop/state.db",
		"/remote/.augure-desktop/sessions",
	}, cfg.ResolveUsageSourceDir(parser.AgentAugureDesktop, "/remote/.augure-desktop/state.db"))

	// Cross-OS paths keep their own separator style in SessionSourceGroupHome
	// and ResolveUsageSourceDir regardless of host OS.
	codexDef, ok := parser.AgentByType(parser.AgentCodex)
	require.True(t, ok)
	assert.Equal(t, `C:\profiles\work\.codex-work`,
		SessionSourceGroupHome(codexDef, `C:\profiles\work\.codex-work\sessions`))
	assert.Equal(t, `/profiles/work/.codex-work`,
		SessionSourceGroupHome(codexDef, `/profiles/work/.codex-work/sessions`))
	assert.Equal(t, []string{
		`C:\profiles\work\.codex-work\sessions`,
		`C:\profiles\work\.codex-work\archived_sessions`,
	}, cfg.ResolveUsageSourceDir(parser.AgentCodex, `C:\profiles\work\.codex-work`))
	assert.Equal(t, []string{
		`C:\profiles\work\.codex-work\sessions`,
		`C:\profiles\work\.codex-work\archived_sessions`,
	}, cfg.ResolveUsageSourceDir(parser.AgentCodex, `C:/profiles/work/.codex-work/`))
	assert.Equal(t, []string{
		`\\fileserver\share\.codex-work\sessions`,
		`\\fileserver\share\.codex-work\archived_sessions`,
	}, cfg.ResolveUsageSourceDir(parser.AgentCodex, `\\fileserver\share\.codex-work`))
	assert.Equal(t, []string{
		`/profiles/work/.codex-work/sessions`,
		`/profiles/work/.codex-work/archived_sessions`,
	}, cfg.ResolveUsageSourceDir(parser.AgentCodex, `/profiles/work/.codex-work`))

	// Foreign Windows roots group and resolve case-insensitively while preserving
	// the configured canonical casing for byte-exact SQL prefix matching.
	foreignWinCfg := Config{
		AgentDirs: map[parser.AgentType][]string{
			parser.AgentCodex: {
				`C:\Profiles\Work\.codex-win\sessions`,
				`c:\profiles\work\.codex-win\archived_sessions`,
			},
			parser.AgentClaude: {
				"s3://bucket/claude",
			},
		},
	}
	assert.Equal(t, []SessionSourceGroup{
		{
			Agent: parser.AgentCodex,
			Home:  `C:\Profiles\Work\.codex-win`,
			Dirs: []string{
				`C:\Profiles\Work\.codex-win\sessions`,
				`c:\profiles\work\.codex-win\archived_sessions`,
			},
		},
	}, foreignWinCfg.AgentSourceGroups(parser.AgentCodex))
	assert.Equal(t, []string{
		`C:\Profiles\Work\.codex-win\sessions`,
		`c:\profiles\work\.codex-win\archived_sessions`,
	}, foreignWinCfg.ResolveUsageSourceDir(parser.AgentCodex, `c:/profiles/work/.codex-win/`))
	assert.Equal(t, []string{
		`C:\Profiles\Work\.codex-win\sessions`,
	}, foreignWinCfg.ResolveUsageSourceDir(parser.AgentCodex, `c:\profiles\work\.codex-win\sessions`))
	assert.Equal(t, []string{"s3://bucket/claude"},
		foreignWinCfg.ResolveUsageSourceDir(parser.AgentClaude, "S3://bucket/claude/"))

	// S3 roots preserve their double slash and canonicalize the scheme.
	assert.Equal(t, []string{"s3://bucket/claude"}, cfg.ResolveUsageSourceDir(parser.AgentClaude, "s3://bucket/claude/"))
	assert.Equal(t, []string{"s3://bucket/claude"}, cfg.ResolveUsageSourceDir(parser.AgentClaude, "S3://bucket/claude/"))

	// DisplaySessionPath shortens paths under $HOME.
	assert.Equal(t, filepath.Join("~", ".local", "share", "agy-profiles", "acc2"),
		cfg.DisplaySessionPath(filepath.Join(home, ".local", "share", "agy-profiles", "acc2")))
	assert.Equal(t, "~", cfg.DisplaySessionPath(home))
	assert.Equal(t, "s3://bucket/prefix", cfg.DisplaySessionPath("s3://bucket/prefix"))
}

func TestResolvedScanDirs(t *testing.T) {
	home := canonicalTempDir(t)
	setTestHome(t, home)
	tildeTarget := filepath.Join(home, "custom-claude")
	trailingTarget := filepath.Join(home, "trailing-claude")
	realTarget := filepath.Join(home, "real-claude")
	linkDir := filepath.Join(home, "link-claude")
	brokenTarget := filepath.Join(home, "future-claude")
	brokenLink := filepath.Join(home, "broken-claude")
	for _, dir := range []string{tildeTarget, trailingTarget, realTarget} {
		require.NoError(t, os.MkdirAll(dir, 0o755))
	}
	require.NoError(t, os.Symlink(realTarget, linkDir))
	require.NoError(t, os.Symlink(brokenTarget, brokenLink))

	cfg := Config{
		AgentDirs: map[parser.AgentType][]string{
			parser.AgentClaude: {
				tildeTarget,
				trailingTarget,
				realTarget,
				brokenTarget,
				"s3://bucket/claude",
			},
		},
	}
	got := cfg.ResolvedScanDirs(parser.AgentClaude, []string{
		"~/custom-claude",
		trailingTarget + string(filepath.Separator),
		linkDir,
		realTarget,
		brokenLink,
		"s3://bucket/claude",
		filepath.Join(home, "unconfigured"),
	})
	assert.Equal(t, []string{
		tildeTarget,
		trailingTarget,
		realTarget,
		realTarget,
		brokenTarget,
		"s3://bucket/claude",
		"",
	}, got)
	assert.Equal(t, []string{}, cfg.ResolvedScanDirs(parser.AgentClaude, nil))
}
