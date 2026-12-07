package db

import (
	"path/filepath"
	"strings"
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

// sessionSourceRootPrefix returns the stored file_path of root and the prefix
// every path beneath it starts with. S3 roots keep their double slash, which
// filepath.Clean would collapse.
func sessionSourceRootPrefix(root string) (exact, prefix string) {
	if strings.HasPrefix(strings.ToLower(root), "s3://") {
		exact = strings.TrimRight(root, "/")
		return exact, exact + "/"
	}
	exact = filepath.Clean(root)
	prefix = exact
	if !strings.HasSuffix(prefix, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}
	return exact, prefix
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

// HiddenSourcesPredicate returns a predicate that holds for sessions outside
// every hidden root, or "" when roots is empty. Sessions without a source path
// stay visible. q qualifies column names for the caller's query.
func (b *QueryBuilder) HiddenSourcesPredicate(
	roots []SessionSourceRoot, q func(string) string,
) string {
	if len(roots) == 0 {
		return ""
	}
	path := "COALESCE(" + q("file_path") + ", '')"
	matches := make([]string, 0, len(roots))
	for _, root := range roots {
		exact, prefix := sessionSourceRootPrefix(root.Path)
		matches = append(matches, "("+q("agent")+" = "+b.Add(root.Agent)+
			" AND ("+path+" = "+b.Add(exact)+" OR "+
			b.startsWithSQL(path, prefix)+"))")
	}
	return "NOT (" + strings.Join(matches, " OR ") + ")"
}
