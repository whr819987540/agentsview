package db

import (
	"strings"

	"go.kenn.io/agentsview/internal/pathutil"
)

// SessionSourceRoot names one provider's session root, as Settings lists it.
// Filters that take hidden roots leave out sessions whose source file is the
// root itself or lies beneath it. The rows stay in the archive, so stars,
// marks, and folders are untouched and the sessions return when the root is
// shown again.
type SessionSourceRoot struct {
	Agent string
	Path  string
}

// SourceRootGroup is one selectable directory root for a provider together
// with the underlying session directories matched against sessions.file_path.
type SourceRootGroup struct {
	Agent string
	Path  string
	Dirs  []string
}

// SourceRootCount reports how many live sessions match a SourceRootGroup.
type SourceRootCount struct {
	Agent        string
	Path         string
	SessionCount int
}

// sessionSourceRootPrefix returns the stored file_path of root, the child-file
// prefix beneath it, and the virtual-container prefix (<exact>#<id>) used by
// SQLite-backed providers such as Hermes, Augure Desktop, Goose, and Crush.
// Path separators follow root's own style so remote/cross-OS archives match
// regardless of the serving host OS.
func sessionSourceRootPrefix(root string) (exact, prefix, virtualPrefix string) {
	exact = pathutil.CleanPreservingStyle(root)
	sep := pathutil.SeparatorForPath(exact)
	prefix = exact
	if !strings.HasSuffix(prefix, sep) {
		prefix += sep
	}
	virtualPrefix = exact + "#"
	return exact, prefix, virtualPrefix
}

// startsWithSQL renders a byte-exact prefix test. PostgreSQL range comparisons
// follow the column collation, which can order "/" after letters, so each
// dialect uses a prefix function instead of a file_path range.
func (b *QueryBuilder) startsWithSQL(column, prefix string) string {
	switch b.dialect.name {
	case "clickhouse":
		return "startsWith(" + column + ", " + b.Add(prefix) + ")"
	case "postgres":
		return "left(" + column + ", length(" + b.Add(prefix) + ")) = " + b.Add(prefix)
	default:
		return "substr(" + column + ", 1, length(" + b.Add(prefix) + ")) = " + b.Add(prefix)
	}
}

func (b *QueryBuilder) sourceRootsMatchExpr(
	roots []SessionSourceRoot, q func(string) string,
) string {
	path := "COALESCE(" + q("file_path") + ", '')"
	matches := make([]string, 0, len(roots))
	for _, root := range roots {
		exact, prefix, virtualPrefix := sessionSourceRootPrefix(root.Path)
		matches = append(matches, "("+q("agent")+" = "+b.Add(root.Agent)+
			" AND ("+path+" = "+b.Add(exact)+" OR "+
			b.startsWithSQL(path, prefix)+" OR "+
			b.startsWithSQL(path, virtualPrefix)+"))")
	}
	return "(" + strings.Join(matches, " OR ") + ")"
}

// SourceRootsPredicate returns a predicate that holds for sessions stored
// under at least one listed root, or "" when roots is empty.
func (b *QueryBuilder) SourceRootsPredicate(
	roots []SessionSourceRoot, q func(string) string,
) string {
	if len(roots) == 0 {
		return ""
	}
	return b.sourceRootsMatchExpr(roots, q)
}

// HiddenSourcesPredicate returns a predicate that holds for sessions outside
// every hidden root, or "" when roots is empty. Sessions without a source path
// stay visible. q qualifies column names for the caller's query.
func (b *QueryBuilder) HiddenSourcesPredicate(
	roots []SessionSourceRoot, q func(string) string,
) string {
	if len(roots) == 0 {
		return ""
	}
	return "NOT " + b.sourceRootsMatchExpr(roots, q)
}

// BuildSourceGroupCountQuery builds one aggregate SELECT that counts live
// sessions matching each SourceRootGroup in order. Callers should chunk large
// slices so bound parameters stay within dialect limits.
func BuildSourceGroupCountQuery(
	b *QueryBuilder,
	groups []SourceRootGroup,
	excludeOneShot, excludeAutomated bool,
) string {
	q := func(col string) string { return "s." + col }
	selectCols := make([]string, 0, len(groups))
	agentSeen := make(map[string]struct{}, len(groups))
	agents := make([]string, 0, len(groups))
	for _, group := range groups {
		if group.Agent != "" {
			if _, ok := agentSeen[group.Agent]; !ok {
				agentSeen[group.Agent] = struct{}{}
				agents = append(agents, group.Agent)
			}
		}
		roots := make([]SessionSourceRoot, 0, len(group.Dirs))
		for _, dir := range group.Dirs {
			if dir != "" {
				roots = append(roots, SessionSourceRoot{Agent: group.Agent, Path: dir})
			}
		}
		pred := b.SourceRootsPredicate(roots, q)
		if pred == "" {
			if b.dialect.name == "clickhouse" {
				selectCols = append(selectCols, "toInt64(0)")
			} else {
				selectCols = append(selectCols, "0")
			}
			continue
		}
		if b.dialect.name == "clickhouse" {
			selectCols = append(selectCols, "toInt64(SUM(CASE WHEN "+pred+" THEN 1 ELSE 0 END))")
		} else {
			selectCols = append(selectCols, "COALESCE(SUM(CASE WHEN "+pred+" THEN 1 ELSE 0 END), 0)")
		}
	}
	where := `s.message_count > 0 AND s.agent <> ''
		  AND s.deleted_at IS NULL
		  AND s.relationship_type NOT IN ('subagent', 'fork')
		  AND COALESCE(s.file_path, '') <> ''`
	if pred := b.ValuesPredicate("s.agent", agents, true); pred != "" {
		where += " AND " + pred
	}
	if excludeOneShot {
		if !excludeAutomated {
			where += " AND (s.user_message_count > 1 OR COALESCE(s.is_automated, " + b.dialect.falseLiteral + ") = " + b.dialect.trueLiteral + ")"
		} else {
			where += " AND s.user_message_count > 1"
		}
	}
	if excludeAutomated {
		where += " AND COALESCE(s.is_automated, " + b.dialect.falseLiteral + ") = " + b.dialect.falseLiteral
	}
	return "SELECT " + strings.Join(selectCols, ", ") + " FROM sessions s WHERE " + where
}
