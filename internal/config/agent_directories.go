package config

import (
	"bytes"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
	"go.kenn.io/agentsview/internal/parser"
	"go.kenn.io/kit/atomicfile"
)

// AgentDirectoryConfig is the shared [agents.<id>] configuration. A nil
// Dirs leaves defaults intact; an explicit empty array clears them. Homes
// always add their native session roots to the selected directories.
type AgentDirectoryConfig struct {
	Dirs  []string `toml:"dirs"`
	Homes []string `toml:"homes"`
	// HiddenDirs lists session roots whose sessions stay synced but are left
	// out of session lists, project lists, and search in the web UI.
	HiddenDirs []string `toml:"hidden_dirs"`
}

func (c *Config) applyAgentDirectories(value any) error {
	if value == nil {
		return nil
	}
	agents, ok := value.(map[string]any)
	if !ok {
		return errors.New("agents: expected a TOML table")
	}
	for _, name := range slices.Sorted(maps.Keys(agents)) {
		if name == string(parser.AgentCodexCloud) {
			// Parsed by parseCodexCloudTable; its errors stay local to that
			// source.
			continue
		}
		def, ok := parser.AgentByType(parser.AgentType(name))
		if !ok {
			return fmt.Errorf("agents: unknown session provider %q", name)
		}
		table, ok := agents[name].(map[string]any)
		if !ok {
			return fmt.Errorf("agents.%s: expected a TOML table", name)
		}
		var entry AgentDirectoryConfig
		if dirs, exists := table["dirs"]; exists {
			if !def.FileBased && def.EnvVar == "" {
				return fmt.Errorf("agents.%s.dirs: provider does not support configured directories", name)
			}
			entry.Dirs = agentDirectoryArray("agents."+name+".dirs", dirs)
		}
		if homes, exists := table["homes"]; exists {
			entry.Homes = agentDirectoryArray("agents."+name+".homes", homes)
		}
		if hidden, exists := table["hidden_dirs"]; exists {
			if !def.FileBased && def.EnvVar == "" {
				return fmt.Errorf("agents.%s.hidden_dirs: provider does not support configured directories", name)
			}
			entry.HiddenDirs = agentDirectoryArray("agents."+name+".hidden_dirs", hidden)
			if c.agentHiddenDirs == nil {
				c.agentHiddenDirs = make(map[parser.AgentType][]string)
			}
			c.agentHiddenDirs[def.Type] = dedupeTrimmedStrings(entry.HiddenDirs)
		}
		if entry.Homes != nil {
			if !def.HomesSupported {
				return fmt.Errorf("agents.%s.homes: provider does not support alternate homes", name)
			}
			if c.agentHomes == nil {
				c.agentHomes = make(map[parser.AgentType][]string)
			}
			c.agentHomes[def.Type] = dedupeTrimmedStrings(entry.Homes)
		}
		if entry.Dirs != nil && c.agentDirSource[def.Type] != dirEnv {
			c.AgentDirs[def.Type] = entry.Dirs
			c.agentDirSource[def.Type] = dirFile
		}
	}
	return nil
}

// Invalid directory lists retain the existing warning-and-ignore behavior.
func agentDirectoryArray(key string, value any) []string {
	raw, ok := value.([]any)
	if !ok {
		log.Printf("config: %s: expected string array: got %T", key, value)
		return nil
	}
	values := make([]string, 0, len(raw))
	for _, value := range raw {
		text, ok := value.(string)
		if !ok {
			log.Printf("config: %s: expected string array: element is %T", key, value)
			return nil
		}
		values = append(values, text)
	}
	return values
}

func setAgentHomes(config map[string]any, homes map[parser.AgentType][]string) error {
	return setAgentDirectoryLists(config, "homes", homes)
}

// setAgentDirectoryLists writes one list field of each listed [agents.<id>]
// table, removing the field when its list is empty and the table when
// nothing else remains in it.
func setAgentDirectoryLists(
	config map[string]any, field string, lists map[parser.AgentType][]string,
) error {
	if len(lists) == 0 {
		return nil
	}
	agents, err := configTable(config, "agents")
	if err != nil {
		return err
	}
	for agent, dirs := range lists {
		entry, err := configTable(agents, string(agent))
		if err != nil {
			return err
		}
		if len(dirs) == 0 {
			delete(entry, field)
		} else {
			entry[field] = dirs
		}
		if len(entry) == 0 {
			delete(agents, string(agent))
		}
	}
	if len(agents) == 0 {
		delete(config, "agents")
	}
	return nil
}

// HiddenSessionDirs returns the agent's current session roots that Settings
// hides from lists and search. Hidden entries that no longer name a current
// root are ignored, so removing a directory also stops hiding it.
func (c Config) HiddenSessionDirs(agent parser.AgentType) []string {
	hidden := c.agentHiddenDirs[agent]
	if len(hidden) == 0 {
		return nil
	}
	keys := make(map[string]struct{}, len(hidden)*2)
	for _, raw := range hidden {
		keys[raw] = struct{}{}
		// Hand-written entries may use ~ or a symbolic link; resolve them
		// the way configured roots were resolved.
		if dir, _, err := normalizeRuntimeSessionRoot(agent, raw); err == nil {
			if key, err := sessionSourceComparisonKey(dir); err == nil {
				keys[key] = struct{}{}
			}
		}
	}
	var out []string
	for _, dir := range c.AgentDirs[agent] {
		if _, ok := keys[dir]; ok {
			out = append(out, dir)
			continue
		}
		if key, err := sessionSourceComparisonKey(dir); err == nil {
			if _, ok := keys[key]; ok {
				out = append(out, dir)
			}
		}
	}
	return out
}

// NormalizeAgentHiddenDirs validates a settings update for hidden session
// roots. It rejects providers without configured directories, trims
// whitespace, and drops empty and repeated entries while keeping order.
func NormalizeAgentHiddenDirs(
	values map[string][]string,
) (map[parser.AgentType][]string, error) {
	normalized := make(map[parser.AgentType][]string, len(values))
	for rawAgent, dirs := range values {
		agent := parser.AgentType(strings.ToLower(strings.TrimSpace(rawAgent)))
		def, ok := parser.AgentByType(agent)
		if !ok {
			return nil, fmt.Errorf(
				`agent_hidden_dirs: unknown session provider %q`, rawAgent)
		}
		if !def.FileBased && def.EnvVar == "" {
			return nil, fmt.Errorf(
				`agent_hidden_dirs: %q does not support configured directories`, agent)
		}
		if _, dup := normalized[agent]; dup {
			return nil, fmt.Errorf(
				`agent_hidden_dirs: %q is listed more than once`, agent)
		}
		normalized[agent] = dedupeTrimmedStrings(dirs)
	}
	return normalized, nil
}

// configTable obtains a writable TOML table while preserving its other fields.
func configTable(parent map[string]any, key string) (map[string]any, error) {
	if value, exists := parent[key]; exists {
		table, ok := value.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%s: expected a TOML table", key)
		}
		return table, nil
	}
	table := make(map[string]any)
	parent[key] = table
	return table, nil
}

// convertAgentTables is the format-conversion boundary for configs written
// before [agents.<id>]. Normal loads persist it once; diagnostic loads only
// convert in memory. Runtime resolution and settings writes use the new format.
func convertAgentTables(data string) (string, bool, error) {
	var raw map[string]any
	if _, err := toml.Decode(data, &raw); err != nil {
		return "", false, fmt.Errorf("parsing config: %w", err)
	}
	changed, err := convertAgentTableMap(raw)
	if err != nil || !changed {
		return data, changed, err
	}
	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(raw); err != nil {
		return "", false, fmt.Errorf("encoding agent config: %w", err)
	}
	return buf.String(), true, nil
}

func convertAgentTableMap(raw map[string]any) (bool, error) {
	changed := false
	for _, def := range parser.Registry {
		keys := map[string]string{def.ConfigKey: "dirs"}
		switch def.Type {
		case parser.AgentClaude:
			keys["claude_homes"] = "homes"
		case parser.AgentCodex:
			keys["codex_homes"] = "homes"
		default:
			// Other providers only have the canonical dirs field.
		}
		for _, key := range slices.Sorted(maps.Keys(keys)) {
			value, exists := raw[key]
			if !exists || key == "" {
				continue
			}
			agents, err := configTable(raw, "agents")
			if err != nil {
				return false, err
			}
			entry, err := configTable(agents, string(def.Type))
			if err != nil {
				return false, err
			}
			field := keys[key]
			if _, conflict := entry[field]; conflict {
				return false, fmt.Errorf("both %s and agents.%s.%s are configured; remove one before migration", key, def.Type, field)
			}
			entry[field] = value
			delete(raw, key)
			changed = true
		}
	}
	return changed, nil
}

func (c *Config) migrateAgentTables() error {
	return c.withConfigLock(func() error {
		data, err := os.ReadFile(c.configPath())
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("reading config for agent table migration: %w", err)
		}
		converted, changed, err := convertAgentTables(string(data))
		if err != nil || !changed {
			return err
		}
		path := c.configPath()
		temp, err := os.CreateTemp(filepath.Dir(path), ".config.toml.*")
		if err != nil {
			return fmt.Errorf("creating temporary agent configuration: %w", err)
		}
		tempPath := temp.Name()
		defer func() {
			if tempPath != "" {
				_ = os.Remove(tempPath)
			}
		}()
		if err := temp.Chmod(0o600); err != nil {
			_ = temp.Close()
			return fmt.Errorf("setting temporary agent configuration permissions: %w", err)
		}
		if _, err := temp.WriteString(converted); err != nil {
			_ = temp.Close()
			return fmt.Errorf("writing temporary agent configuration: %w", err)
		}
		if err := temp.Sync(); err != nil {
			_ = temp.Close()
			return fmt.Errorf("syncing temporary agent configuration: %w", err)
		}
		if err := temp.Close(); err != nil {
			return fmt.Errorf("closing temporary agent configuration: %w", err)
		}
		if err := atomicfile.Replace(tempPath, path); err != nil {
			return fmt.Errorf("replacing agent configuration: %w", err)
		}
		tempPath = ""
		return nil
	})
}

// AdoptSessionSources replaces c's provider selection and resolved session
// roots with those of src, leaving every other setting untouched. A running
// daemon uses it to apply provider settings reloaded from disk.
func (c *Config) AdoptSessionSources(src Config) {
	c.DisabledAgents = slices.Clone(src.DisabledAgents)
	c.AgentDirs = cloneAgentMap(src.AgentDirs, slices.Clone)
	c.agentHomes = cloneAgentMap(src.agentHomes, slices.Clone)
	c.agentHiddenDirs = cloneAgentMap(src.agentHiddenDirs, slices.Clone)
	c.agentDirSource = maps.Clone(src.agentDirSource)
	c.SessionSources = slices.Clone(src.SessionSources)
	c.SourceMachines = cloneAgentMap(src.SourceMachines, maps.Clone)
	c.ProviderMetadata = cloneAgentMap(src.ProviderMetadata,
		func(dirs map[string][]string) map[string][]string {
			return cloneAgentMap(dirs, slices.Clone)
		})
}

func cloneAgentMap[K comparable, V any](m map[K]V, clone func(V) V) map[K]V {
	if m == nil {
		return nil
	}
	out := make(map[K]V, len(m))
	for k, v := range m {
		out[k] = clone(v)
	}
	return out
}
