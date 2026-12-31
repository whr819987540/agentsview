package config

import (
	"bytes"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
	"go.kenn.io/agentsview/internal/parser"
	"go.kenn.io/agentsview/internal/pathutil"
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
		if entry.Dirs != nil {
			if c.fileAgentDirs == nil {
				c.fileAgentDirs = make(map[parser.AgentType][]string)
			}
			c.fileAgentDirs[def.Type] = slices.Clone(entry.Dirs)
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

// setAgentList writes one list field of each listed [agents.<id>] table and
// drops the table when nothing else remains in it. A nil list removes the
// field. An empty list also removes homes and hidden_dirs, but an empty dirs
// is written as is, because it clears the default scan folders.
func setAgentList(config map[string]any, key string, lists map[parser.AgentType][]string) error {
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
		if dirs == nil || (key != "dirs" && len(dirs) == 0) {
			delete(entry, key)
		} else {
			entry[key] = dirs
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

// SessionSourceGroup is one selectable directory root for a provider. For
// providers that support alternate homes, sibling subdirectories under the
// same home (for example Codex's sessions and archived_sessions) are grouped
// under that home path. Other configured directories stay as their own group.
type SessionSourceGroup struct {
	Agent parser.AgentType
	Home  string
	Dirs  []string
}

func agentDefaultDirHomeSuffixes(def parser.AgentDef) []string {
	if !def.HomesSupported || len(def.DefaultDirs) == 0 {
		return nil
	}
	sep := string(filepath.Separator)
	cleanDefault := ""
	if def.DefaultRootDir != "" {
		cleanDefault = filepath.Clean(def.DefaultRootDir)
	}
	seen := make(map[string]struct{}, len(def.DefaultDirs))
	var suffixes []string
	for _, rel := range def.DefaultDirs {
		cleanRel := filepath.Clean(rel)
		var suffix string
		if cleanDefault != "" {
			if cleanRel == cleanDefault {
				continue
			}
			if strings.HasPrefix(cleanRel, cleanDefault+sep) {
				suffix = strings.TrimPrefix(cleanRel, cleanDefault+sep)
			}
		} else if _, tail, ok := strings.Cut(cleanRel, sep); ok && tail != "" {
			suffix = tail
		}
		if suffix == "" {
			continue
		}
		if _, dup := seen[suffix]; dup {
			continue
		}
		seen[suffix] = struct{}{}
		suffixes = append(suffixes, suffix)
	}
	slices.SortFunc(suffixes, func(a, b string) int {
		if len(a) != len(b) {
			return len(b) - len(a)
		}
		return strings.Compare(a, b)
	})
	return suffixes
}

func hasPathSuffix(clean, suffix string) bool {
	if len(clean) <= len(suffix) {
		return false
	}
	tail := clean[len(clean)-len(suffix):]
	if runtime.GOOS == "windows" {
		return strings.EqualFold(tail, suffix)
	}
	return tail == suffix
}

// SessionSourceGroupHome returns the logical home directory for one configured
// session root of def. Providers with HomesSupported strip their known
// home-relative session subdirectory suffix (such as "projects" for Claude or
// "sessions"/"archived_sessions" for Codex); other providers keep dir intact.
func SessionSourceGroupHome(def parser.AgentDef, dir string) string {
	if strings.HasPrefix(strings.ToLower(dir), "s3://") {
		return strings.TrimRight(dir, "/")
	}
	clean := filepath.Clean(dir)
	sep := string(filepath.Separator)
	for _, suffix := range agentDefaultDirHomeSuffixes(def) {
		tail := sep + suffix
		if !hasPathSuffix(clean, tail) {
			continue
		}
		candidate := clean[:len(clean)-len(tail)]
		if candidate == "" || candidate == filepath.VolumeName(clean) {
			continue
		}
		return filepath.Clean(candidate)
	}
	return clean
}

// AgentSourceGroups returns the configured session roots for agent grouped by
// logical home directory, preserving first-seen order.
func (c Config) AgentSourceGroups(agent parser.AgentType) []SessionSourceGroup {
	def, ok := parser.AgentByType(agent)
	if !ok {
		return nil
	}
	dirs := c.AgentDirs[agent]
	if len(dirs) == 0 {
		return nil
	}
	indexByKey := make(map[string]int, len(dirs))
	groups := make([]SessionSourceGroup, 0, len(dirs))
	for _, dir := range dirs {
		home := SessionSourceGroupHome(def, dir)
		key, err := sessionSourceComparisonKey(home)
		if err != nil {
			key = home
		}
		if idx, exists := indexByKey[key]; exists {
			if !slices.Contains(groups[idx].Dirs, dir) {
				groups[idx].Dirs = append(groups[idx].Dirs, dir)
			}
			continue
		}
		indexByKey[key] = len(groups)
		groups = append(groups, SessionSourceGroup{
			Agent: agent,
			Home:  home,
			Dirs:  []string{dir},
		})
	}
	return groups
}

// ResolveUsageSourceDir maps a user-supplied directory path for agent to the
// underlying session root paths to match against sessions.file_path. When
// rawPath names a configured home group (such as a Codex home), every session
// directory under that home is returned. Unconfigured paths still expand via
// AgentHomeDirs for home-supporting providers so remote/replica servers and
// bookmarked URLs keep working.
func (c Config) ResolveUsageSourceDir(agent parser.AgentType, rawPath string) []string {
	def, ok := parser.AgentByType(agent)
	if !ok {
		return nil
	}
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return nil
	}
	keys := make(map[string]struct{}, 4)
	addKey := func(p string) {
		if p == "" {
			return
		}
		keys[p] = struct{}{}
		if strings.HasPrefix(strings.ToLower(p), "s3://") {
			keys[strings.TrimRight(p, "/")] = struct{}{}
			return
		}
		clean := filepath.Clean(p)
		keys[clean] = struct{}{}
		if k, err := sessionSourceComparisonKey(clean); err == nil {
			keys[k] = struct{}{}
		}
	}
	addKey(trimmed)
	expanded := trimmed
	if !strings.HasPrefix(strings.ToLower(trimmed), "s3://") {
		if exp, err := pathutil.ExpandHomeIn(c.env, trimmed); err == nil {
			expanded = exp
			addKey(exp)
		}
		if resolved, _, err := normalizeRuntimeSessionRoot(c.env, agent, trimmed); err == nil {
			addKey(resolved)
		}
	}

	for _, group := range c.AgentSourceGroups(agent) {
		if _, ok := keys[group.Home]; ok {
			return slices.Clone(group.Dirs)
		}
		if k, err := sessionSourceComparisonKey(group.Home); err == nil {
			if _, ok := keys[k]; ok {
				return slices.Clone(group.Dirs)
			}
		}
	}
	for _, dir := range c.AgentDirs[agent] {
		if _, ok := keys[dir]; ok {
			return []string{dir}
		}
		if k, err := sessionSourceComparisonKey(dir); err == nil {
			if _, ok := keys[k]; ok {
				return []string{dir}
			}
		}
	}
	if strings.HasPrefix(strings.ToLower(expanded), "s3://") {
		return []string{strings.TrimRight(expanded, "/")}
	}
	clean := filepath.Clean(expanded)
	if def.HomesSupported && SessionSourceGroupHome(def, clean) == clean {
		if derived := AgentHomeDirs(def, clean); len(derived) > 0 {
			return derived
		}
	}
	return []string{clean}
}

// DisplaySessionPath shortens a local path under the current user's home
// directory to start with "~" for compact UI display.
func (c Config) DisplaySessionPath(path string) string {
	if strings.HasPrefix(strings.ToLower(path), "s3://") {
		return path
	}
	clean := filepath.Clean(path)
	home, err := c.env.HomeDir()
	if err != nil || home == "" {
		return clean
	}
	candidates := []string{filepath.Clean(home)}
	if resolved, err := pathutil.ResolveAbsolute(candidates[0]); err == nil && resolved != candidates[0] {
		candidates = append(candidates, resolved)
	}
	sep := string(filepath.Separator)
	for _, candidate := range candidates {
		if runtime.GOOS == "windows" {
			if strings.EqualFold(clean, candidate) {
				return "~"
			}
			prefix := candidate + sep
			if len(clean) > len(prefix) && strings.EqualFold(clean[:len(prefix)], prefix) {
				return "~" + clean[len(candidate):]
			}
			continue
		}
		if clean == candidate {
			return "~"
		}
		prefix := candidate + sep
		if strings.HasPrefix(clean, prefix) {
			return "~" + clean[len(candidate):]
		}
	}
	return clean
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
		if dir, _, err := normalizeRuntimeSessionRoot(c.env, agent, raw); err == nil {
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
		data, err := readSharedFile(c.configPath())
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
		if err := writeConfigFileAtomically(c.configPath(), []byte(converted)); err != nil {
			return fmt.Errorf("writing agent configuration: %w", err)
		}
		return nil
	})
}

// AdoptSessionSources replaces c's provider selection and resolved session
// roots with those of src, leaving every other setting untouched. A running
// daemon uses it to apply provider settings reloaded from disk.
func (c *Config) AdoptSessionSources(src Config) {
	c.DisabledAgents = slices.Clone(src.DisabledAgents)
	c.AgentDirs = cloneAgentMap(src.AgentDirs, slices.Clone)
	c.LocalOrcaDirs = slices.Clone(src.LocalOrcaDirs)
	c.agentHomes = cloneAgentMap(src.agentHomes, slices.Clone)
	c.agentHiddenDirs = cloneAgentMap(src.agentHiddenDirs, slices.Clone)
	c.fileAgentDirs = cloneAgentMap(src.fileAgentDirs, slices.Clone)
	c.defaultAgentDirs = cloneAgentMap(src.defaultAgentDirs, slices.Clone)
	c.envAgentDirs = cloneAgentMap(src.envAgentDirs, slices.Clone)
	c.SyncInterval = src.SyncInterval
	c.BackgroundSyncInterval = src.BackgroundSyncInterval
	c.agentDirSource = maps.Clone(src.agentDirSource)
	c.SessionSources = slices.Clone(src.SessionSources)
	c.SourceMachines = cloneAgentMap(src.SourceMachines, maps.Clone)
	c.SourceIdentities = maps.Clone(src.SourceIdentities)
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
