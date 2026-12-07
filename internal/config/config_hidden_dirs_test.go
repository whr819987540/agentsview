package config

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/parser"
)

func TestLoadFileHiddenDirsFollowCurrentRoots(t *testing.T) {
	f := newConfigFixture(t)
	home := canonicalTempDir(t)
	setTestHome(t, home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	shown := filepath.ToSlash(absoluteTestPath(t, "/data/shown"))
	hidden := filepath.ToSlash(absoluteTestPath(t, "/data/hidden"))
	removed := filepath.ToSlash(absoluteTestPath(t, "/data/removed"))
	f.WriteConfigText(t, `
[agents.claude]
dirs = ["`+shown+`", "`+hidden+`"]
homes = ["~/.claude-work"]
hidden_dirs = ["`+hidden+`", "~/.claude-work/projects", "`+removed+`"]
`)

	cfg := f.LoadMinimal(t)

	// The home entry is written with ~ and still matches its resolved root;
	// the removed directory is no longer a root, so it hides nothing.
	assert.Equal(t, []string{
		absoluteTestPath(t, "/data/hidden"),
		filepath.Join(home, ".claude-work", "projects"),
	}, cfg.HiddenSessionDirs(parser.AgentClaude))
	assert.Nil(t, cfg.HiddenSessionDirs(parser.AgentCodex))
}

func TestLoadFileHiddenDirsRejectProvidersWithoutDirs(t *testing.T) {
	f := newConfigFixture(t)
	setTestHome(t, canonicalTempDir(t))
	f.WriteConfigText(t, `
[agents.chatgpt]
hidden_dirs = ["/x"]
`)

	_, err := LoadMinimal()
	require.Error(t, err)
	assert.Contains(t, err.Error(),
		"agents.chatgpt.hidden_dirs: provider does not support configured directories")
}

func TestSaveSettingsPersistsHiddenDirs(t *testing.T) {
	f := newConfigFixture(t)
	setTestHome(t, canonicalTempDir(t))
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	shown := absoluteTestPath(t, "/data/shown")
	hidden := absoluteTestPath(t, "/data/hidden")
	f.WriteConfigText(t, `
[agents.claude]
dirs = ["`+filepath.ToSlash(shown)+`", "`+filepath.ToSlash(hidden)+`"]
homes = ["/homes/work"]
`)
	cfg := f.LoadMinimal(t)

	require.NoError(t, cfg.SaveSettings(map[string]any{
		"agent_hidden_dirs": map[parser.AgentType][]string{
			parser.AgentClaude: {" " + hidden + " ", hidden},
		},
	}))
	assert.Equal(t, []string{hidden}, cfg.HiddenSessionDirs(parser.AgentClaude))

	// Hiding a directory leaves the directories and homes in config.toml.
	reloaded, err := LoadMinimal()
	require.NoError(t, err)
	assert.Equal(t, []string{hidden}, reloaded.HiddenSessionDirs(parser.AgentClaude))
	assert.Equal(t, []string{shown, hidden, filepath.Join(absoluteTestPath(t, "/homes/work"), "projects")},
		reloaded.ResolveDirs(parser.AgentClaude))
	assert.Equal(t, []string{"/homes/work"}, reloaded.ConfiguredAgentHomes(parser.AgentClaude))

	require.NoError(t, cfg.SaveSettings(map[string]any{
		"agent_hidden_dirs": map[parser.AgentType][]string{parser.AgentClaude: {}},
	}))
	assert.Nil(t, cfg.HiddenSessionDirs(parser.AgentClaude))
	reloaded, err = LoadMinimal()
	require.NoError(t, err)
	assert.Nil(t, reloaded.HiddenSessionDirs(parser.AgentClaude))
	assert.Equal(t, []string{"/homes/work"}, reloaded.ConfiguredAgentHomes(parser.AgentClaude))
}

func TestNormalizeAgentHiddenDirsRejectsUnsupportedInput(t *testing.T) {
	tests := []struct {
		name    string
		input   map[string][]string
		wantErr string
	}{
		{
			name:    "unknown agent",
			input:   map[string][]string{"nope": {"/x"}},
			wantErr: `agent_hidden_dirs: unknown session provider "nope"`,
		},
		{
			name:    "agent without configured directories",
			input:   map[string][]string{"chatgpt": {"/x"}},
			wantErr: `agent_hidden_dirs: "chatgpt" does not support configured directories`,
		},
		{
			name:    "aliased provider keys",
			input:   map[string][]string{"codex": {"/a"}, aliasedProviderKey: {"/b"}},
			wantErr: `agent_hidden_dirs: "codex" is listed more than once`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NormalizeAgentHiddenDirs(tt.input)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}
