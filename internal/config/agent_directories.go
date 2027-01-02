package config

import (
	"bytes"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"path"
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
	cleanDefault := ""
	if def.DefaultRootDir != "" {
		cleanDefault = path.Clean(strings.ReplaceAll(def.DefaultRootDir, `\`, "/"))
	}
	seen := make(map[string]struct{}, len(def.DefaultDirs))
	var suffixes []string
	for _, rel := range def.DefaultDirs {
		cleanRel := path.Clean(strings.ReplaceAll(rel, `\`, "/"))
		var suffix string
		if cleanDefault != "" {
			if cleanRel == cleanDefault {
				continue
			}
			if tail, ok := strings.CutPrefix(cleanRel, cleanDefault+"/"); ok {
				suffix = tail
			}
		} else if _, tail, ok := strings.Cut(cleanRel, "/"); ok && tail != "" {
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

func hasPathSuffix(clean, suffix string, foldCase bool) bool {
	if len(clean) <= len(suffix) {
		return false
	}
	tail := clean[len(clean)-len(suffix):]
	if foldCase {
		return strings.EqualFold(tail, suffix)
	}
	return tail == suffix
}

// AgentHomeDirsPreservingStyle derives the native session roots that def keeps
// under home while preserving home's own path separator style across platforms.
func AgentHomeDirsPreservingStyle(def parser.AgentDef, home string) []string {
	if len(def.DefaultDirs) == 0 {
		return nil
	}
	cleanHome := pathutil.CleanPreservingStyle(home)
	cleanDefault := ""
	if def.DefaultRootDir != "" {
		cleanDefault = path.Clean(strings.ReplaceAll(def.DefaultRootDir, `\`, "/"))
	}
	dirs := make([]string, 0, len(def.DefaultDirs))
	for _, rel := range def.DefaultDirs {
		cleanRel := path.Clean(strings.ReplaceAll(rel, `\`, "/"))
		if cleanDefault != "" {
			if cleanRel == cleanDefault {
				dirs = append(dirs, cleanHome)
				continue
			}
			if tail, ok := strings.CutPrefix(cleanRel, cleanDefault+"/"); ok {
				dirs = append(dirs, pathutil.JoinPreservingStyle(cleanHome, tail))
				continue
			}
			dirs = append(dirs, pathutil.JoinPreservingStyle(cleanHome, cleanRel))
			continue
		}
		if _, tail, ok := strings.Cut(cleanRel, "/"); ok && tail != "" {
			dirs = append(dirs, pathutil.JoinPreservingStyle(cleanHome, tail))
			continue
		}
		dirs = append(dirs, cleanHome)
	}
	return dirs
}

// ExpandAgentSourceRootDirs returns the stored file_path roots that belong to
// one configured session root for agent. For Hermes and Augure Desktop (which
// share the Hermes archive layout where state.db and sessions/ are two
// spellings of one archive), a root ending in "sessions" also covers its
// sibling state.db container (<home>/state.db#<id>), and a root ending in
// "state.db" also covers its sibling sessions transcript directory.
func ExpandAgentSourceRootDirs(agent parser.AgentType, dir string) []string {
	if (agent != parser.AgentHermes && agent != parser.AgentAugureDesktop) || pathutil.IsS3Path(dir) {
		return []string{dir}
	}
	clean := pathutil.CleanPreservingStyle(dir)
	base := pathutil.BasePreservingStyle(clean)
	foldCase := pathutil.IsWindowsPath(clean)
	matchesName := func(want string) bool {
		if foldCase {
			return strings.EqualFold(base, want)
		}
		return base == want
	}
	var siblingName string
	switch {
	case matchesName("sessions"):
		siblingName = "state.db"
	case matchesName("state.db"):
		siblingName = "sessions"
	default:
		return []string{dir}
	}
	parent := pathutil.DirPreservingStyle(clean)
	sibling := pathutil.JoinPreservingStyle(parent, siblingName)
	if sibling == "" || sibling == clean {
		return []string{clean}
	}
	return []string{clean, sibling}
}

// SessionSourceGroupHome returns the logical home directory for one configured
// session root of def. Providers with HomesSupported strip their known
// home-relative session subdirectory suffix (such as "projects" for Claude or
// "sessions"/"archived_sessions" for Codex); other providers keep dir intact.
// Path separators follow dir's own style so remote/cross-OS roots normalize
// consistently on every host OS.
func SessionSourceGroupHome(def parser.AgentDef, dir string) string {
	clean := pathutil.CleanPreservingStyle(dir)
	if pathutil.IsS3Path(clean) {
		return clean
	}
	sep := pathutil.SeparatorForPath(clean)
	foldCase := pathutil.IsWindowsPath(clean) || (runtime.GOOS == "windows" && !strings.HasPrefix(clean, "/"))
	vol := pathutil.VolumeNamePreservingStyle(clean)
	for _, suffix := range agentDefaultDirHomeSuffixes(def) {
		styledSuffix := suffix
		if sep != "/" {
			styledSuffix = strings.ReplaceAll(suffix, "/", sep)
		}
		tail := sep + styledSuffix
		if !hasPathSuffix(clean, tail, foldCase) {
			continue
		}
		candidate := clean[:len(clean)-len(tail)]
		if candidate == "" || (vol != "" && candidate == vol) {
			continue
		}
		return pathutil.CleanPreservingStyle(candidate)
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
		key := pathutil.ComparisonKeyPreservingStyle(home)
		if !pathutil.IsForeignPath(home) {
			if k, err := sessionSourceComparisonKey(home); err == nil {
				key = k
			}
		}
		expandedDirs := ExpandAgentSourceRootDirs(agent, dir)
		if idx, exists := indexByKey[key]; exists {
			for _, expanded := range expandedDirs {
				if !slices.Contains(groups[idx].Dirs, expanded) {
					groups[idx].Dirs = append(groups[idx].Dirs, expanded)
				}
			}
			continue
		}
		indexByKey[key] = len(groups)
		groups = append(groups, SessionSourceGroup{
			Agent: agent,
			Home:  home,
			Dirs:  expandedDirs,
		})
	}
	return groups
}

// ResolveUsageSourceDir maps a user-supplied directory path for agent to the
// underlying session root paths to match against sessions.file_path. When
// rawPath names a configured home group (such as a Codex home), every session
// directory under that home is returned. Unconfigured paths still expand via
// AgentHomeDirsPreservingStyle for home-supporting providers so remote/replica
// servers and bookmarked URLs keep working across operating systems.
func (c Config) ResolveUsageSourceDir(agent parser.AgentType, rawPath string) []string {
	def, ok := parser.AgentByType(agent)
	if !ok {
		return nil
	}
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return nil
	}
	foreign := pathutil.IsForeignPath(trimmed)
	keys := make(map[string]struct{}, 4)
	addKey := func(p string) {
		if p == "" {
			return
		}
		keys[p] = struct{}{}
		clean := pathutil.CleanPreservingStyle(p)
		keys[clean] = struct{}{}
		keys[pathutil.ComparisonKeyPreservingStyle(clean)] = struct{}{}
		if pathutil.IsS3Path(clean) || pathutil.IsForeignPath(clean) {
			return
		}
		if k, err := sessionSourceComparisonKey(clean); err == nil {
			keys[k] = struct{}{}
		}
	}
	addKey(trimmed)
	expanded := trimmed
	if !pathutil.IsS3Path(trimmed) && !foreign {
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
		if _, ok := keys[pathutil.ComparisonKeyPreservingStyle(group.Home)]; ok {
			return slices.Clone(group.Dirs)
		}
		if !pathutil.IsForeignPath(group.Home) {
			if k, err := sessionSourceComparisonKey(group.Home); err == nil {
				if _, ok := keys[k]; ok {
					return slices.Clone(group.Dirs)
				}
			}
		}
	}
	for _, dir := range c.AgentDirs[agent] {
		if _, ok := keys[dir]; ok {
			return ExpandAgentSourceRootDirs(agent, dir)
		}
		if _, ok := keys[pathutil.ComparisonKeyPreservingStyle(dir)]; ok {
			return ExpandAgentSourceRootDirs(agent, dir)
		}
		if !pathutil.IsForeignPath(dir) {
			if k, err := sessionSourceComparisonKey(dir); err == nil {
				if _, ok := keys[k]; ok {
					return ExpandAgentSourceRootDirs(agent, dir)
				}
			}
		}
	}
	clean := pathutil.CleanPreservingStyle(expanded)
	if pathutil.IsS3Path(clean) {
		return []string{clean}
	}
	if def.HomesSupported && SessionSourceGroupHome(def, clean) == clean {
		if derived := AgentHomeDirsPreservingStyle(def, clean); len(derived) > 0 {
			return derived
		}
	}
	return ExpandAgentSourceRootDirs(agent, clean)
}

// DisplaySessionPath shortens a local path under the current user's home
// directory to start with "~" for compact UI display.
func (c Config) DisplaySessionPath(p string) string {
	if pathutil.IsS3Path(p) {
		return p
	}
	clean := pathutil.CleanPreservingStyle(p)
	if pathutil.IsForeignPath(clean) {
		return clean
	}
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
