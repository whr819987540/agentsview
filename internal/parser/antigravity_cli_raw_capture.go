package parser

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
)

func (p *antigravityCLIProvider) antigravityRawSource(source SourceRef) SourceRef {
	source.Key = source.DisplayPath
	source.FingerprintKey = source.DisplayPath
	for _, root := range p.sources.roots {
		if rawCapturePathWithin(root, source.DisplayPath) {
			source.ConfiguredRoot = root
			break
		}
	}
	return source
}

func (p *antigravityCLIProvider) DiscoverRawCaptureSourcesEach(ctx context.Context, yield func(SourceRef) error) (bool, error) {
	return p.discoverRawCaptureSourcesEach(ctx, yield, RawCaptureMaxEntries)
}

func (p *antigravityCLIProvider) discoverRawCaptureSourcesEach(ctx context.Context, yield func(SourceRef) error, maxEntries int) (bool, error) {
	var omissions error
	err := p.sources.DiscoverEach(withRawCaptureStreamingTraversal(ctx), func(source SourceRef) error {
		src, ok := source.Opaque.(antigravityCLISource)
		if !ok {
			return invalidRawCapturePlan("Antigravity source unavailable")
		}
		if !antigravityCLIRawCapturePath(src.Path) || filepath.Base(filepath.Dir(src.Path)) == "conversations" && strings.HasSuffix(src.Path, ".pb") && antigravityCLIConversationSource(src.Root, src.ID) != src.Path {
			return nil
		}
		source = p.antigravityRawSource(source)
		if _, err := p.planRawCapture(ctx, source, maxEntries); err != nil {
			if _, ok := errors.AsType[rawCaptureOmittedSourceError](err); !ok {
				return err
			}
			log.Printf("antigravity-cli: raw capture skipped %s: %s", src.Path, err)
			omissions = errors.Join(omissions, err)
			return nil
		}
		return yield(source)
	})
	if omissions != nil {
		err = errors.Join(err, incompleteDiscoveryError(AgentAntigravityCLI, "plan conversations", omissions))
	}
	return err == nil, err
}

func (p *antigravityCLIProvider) PlanRawCapture(ctx context.Context, source SourceRef) (RawCapturePlan, error) {
	return p.planRawCapture(ctx, source, RawCaptureMaxEntries)
}

func (p *antigravityCLIProvider) planRawCapture(ctx context.Context, source SourceRef, maxEntries int) (RawCapturePlan, error) {
	if err := ctx.Err(); err != nil {
		return RawCapturePlan{}, err
	}
	src, ok := source.Opaque.(antigravityCLISource)
	if !ok || !antigravityCLIRawCapturePath(src.Path) || source.Provider != AgentAntigravityCLI || source.Key != src.Path {
		return RawCapturePlan{}, invalidRawCapturePlan("Antigravity source unavailable")
	}
	info, err := os.Stat(src.Path)
	if err != nil {
		return RawCapturePlan{}, err
	}
	if !info.Mode().IsRegular() {
		return RawCapturePlan{}, invalidRawCapturePlan("conversation is not a regular file")
	}
	root, err := filepath.EvalSymlinks(src.Root)
	if err != nil {
		return RawCapturePlan{}, err
	}
	srcResolved, err := filepath.EvalSymlinks(src.Path)
	if err != nil {
		return RawCapturePlan{}, err
	}
	if !rawCapturePathWithin(root, srcResolved) {
		return RawCapturePlan{}, rawCaptureOmittedSourceError{src.Path + " leaves the instance root"}
	}
	if strings.HasSuffix(src.Path, ".db") {
		escaping, err := antigravityCLISQLiteSidecarEscape(root, src.Path)
		if err != nil {
			return RawCapturePlan{}, err
		}
		if escaping != "" {
			return RawCapturePlan{}, rawCaptureOmittedSourceError{escaping + " leaves the instance root"}
		}
	}
	plan := RawCapturePlan{ConfiguredRoot: source.ConfiguredRoot, CaptureRoot: root, SourceKey: source.Key}
	id := strings.TrimSuffix(strings.TrimSuffix(filepath.Base(src.Path), ".db"), ".pb")
	paths := append([]string{src.Path}, antigravityCLICompanionPaths(src.Path)...)
	ancestors, err := antigravityCLIForkAncestorPaths(ctx, src.Root, root, src.Path, id)
	if err != nil {
		return RawCapturePlan{}, err
	}
	paths = append(paths, ancestors...)
	summaries := filepath.Join(src.Root, AntigravitySummariesDBName)
	paths = append(paths, filepath.Join(src.Root, "annotations", id+".pbtxt"), filepath.Join(src.Root, "cache", "last_conversations.json"), summaries, summaries+"-wal")
	seen := map[string]bool{}
	for _, local := range paths {
		if err := ctx.Err(); err != nil {
			return RawCapturePlan{}, err
		}
		if local == src.Path+"-wal" || strings.HasSuffix(local, "-shm") || seen[local] {
			continue
		}
		seen[local] = true
		info, err := os.Stat(local)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return RawCapturePlan{}, err
		}
		resolved, err := filepath.EvalSymlinks(local)
		if err != nil {
			return RawCapturePlan{}, err
		}
		if !rawCapturePathWithin(root, resolved) {
			return RawCapturePlan{}, rawCaptureOmittedSourceError{local + " leaves the instance root"}
		}
		if !info.Mode().IsRegular() || (strings.HasSuffix(local, "-wal") && !SQLiteWALInfoHasFrames(info)) {
			continue
		}
		if len(plan.Entries) == maxEntries {
			return RawCapturePlan{}, rawCaptureOmittedSourceError{fmt.Sprintf("conversation exceeds %d manifest entries", maxEntries)}
		}
		relative, err := filepath.Rel(src.Root, local)
		if err != nil {
			return RawCapturePlan{}, err
		}
		relative = filepath.ToSlash(relative)
		plan.Entries = append(plan.Entries, RawCaptureEntry{Path: relative, LocalPath: local})
		if local == src.Path && strings.HasSuffix(local, ".db") {
			plan.SnapshotPath = relative
		}
	}
	return plan, nil
}

func (p *antigravityCLIProvider) RawCaptureSourcesForChangedPath(ctx context.Context, req ChangedPathRequest) ([]SourceRef, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Shared file changes are left to the bounded audit to avoid recapturing
	// every conversation on each prompt. Stale copies converge over successive
	// audit passes.
	if filepath.Base(req.Path) == "history.jsonl" || filepath.Base(req.Path) == "last_conversations.json" || strings.HasPrefix(filepath.Base(req.Path), AntigravitySummariesDBName) {
		return nil, ErrRawCaptureDeferred
	}
	sources, err := p.sources.SourcesForChangedPath(ctx, req)
	if err != nil {
		return nil, err
	}
	if len(sources) == 0 && filepath.Base(filepath.Dir(req.Path)) == "annotations" {
		id := strings.TrimSuffix(filepath.Base(req.Path), ".pbtxt")
		if IsValidSessionID(id) {
			req.Path = filepath.Join(filepath.Dir(filepath.Dir(req.Path)), "brain", id, "task.md")
			sources, err = p.sources.SourcesForChangedPath(ctx, req)
		}
	}
	var captured []SourceRef
	for _, source := range sources {
		if antigravityCLIRawCapturePath(source.DisplayPath) {
			captured = append(captured, p.antigravityRawSource(source))
		}
	}
	return captured, err
}

func (p *antigravityCLIProvider) RawSnapshotSessions(ctx context.Context, source SourceRef) ([]SourceRef, error) {
	src, ok := source.Opaque.(antigravityCLISource)
	if !ok {
		return nil, invalidRawCapturePlan("Antigravity source unavailable")
	}
	sources, err := p.sources.Discover(ctx)
	if err != nil {
		return nil, err
	}
	for _, candidate := range sources {
		if samePath(candidate.DisplayPath, src.Path) {
			return []SourceRef{candidate}, nil
		}
	}
	return nil, nil
}

var (
	_ StreamingRawCaptureSourceProvider = (*antigravityCLIProvider)(nil)
	_ RawCaptureProvider                = (*antigravityCLIProvider)(nil)
	_ RawCaptureSourceProvider          = (*antigravityCLIProvider)(nil)
	_ RawSnapshotSessionProvider        = (*antigravityCLIProvider)(nil)
)

// antigravityCLIForkAncestorPaths walks FORK parent_references from srcPath
// up to maxAntigravityForkHops hops and returns intermediate ancestor
// conversations/<parentID>.db files (and their -wal siblings) needed to
// inherit workspace attribution during hosted derivation. Terminal root DBs
// with no fork parent are not needed because resolveAntigravityCLIForkWorkspace
// looks up workspace paths in history/cache/summaries, never inside a root DB.
func antigravityCLIForkAncestorPaths(
	ctx context.Context, srcRoot, resolvedRoot, srcPath, id string,
) ([]string, error) {
	if filepath.Base(filepath.Dir(srcPath)) != "conversations" || !strings.HasSuffix(srcPath, ".db") {
		return nil, nil
	}
	self := canonicalAgyCascadeID(id)
	if self == "" {
		return nil, nil
	}
	fork, err := loadAntigravityCLIForkFromPath(ctx, srcPath, self)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, nil
	}
	if !fork.ok() {
		return nil, nil
	}
	seen := make(map[string]bool, maxAntigravityForkHops+1)
	seen[self] = true
	cur := fork.parentID
	var out []string
	for range maxAntigravityForkHops - 1 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if cur == "" || seen[cur] {
			break
		}
		seen[cur] = true
		parentPath := filepath.Join(srcRoot, "conversations", cur+".db")
		info, statErr := os.Stat(parentPath)
		if statErr != nil || !info.Mode().IsRegular() {
			break
		}
		resolved, linkErr := filepath.EvalSymlinks(parentPath)
		if linkErr != nil || !rawCapturePathWithin(resolvedRoot, resolved) {
			break
		}
		if escaping, sidecarErr := antigravityCLISQLiteSidecarEscape(resolvedRoot, parentPath); sidecarErr != nil || escaping != "" {
			break
		}
		parentFork, loadErr := loadAntigravityCLIForkFromPath(ctx, parentPath, cur)
		if loadErr != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			break
		}
		if !parentFork.ok() {
			break
		}
		out = append(out, parentPath, parentPath+"-wal")
		cur = parentFork.parentID
	}
	return out, nil //nolint:nilerr // Missing, escaping, or unreadable ancestor DB stops fork traversal cleanly.
}

// antigravityCLISQLiteSidecarEscape reports any existing SQLite WAL or rollback
// journal sibling of dbPath whose symlink target escapes resolvedRoot.
func antigravityCLISQLiteSidecarEscape(resolvedRoot, dbPath string) (string, error) {
	for _, suffix := range []string{"-wal", "-journal"} {
		sidecar := dbPath + suffix
		info, err := os.Lstat(sidecar)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		resolved, err := filepath.EvalSymlinks(sidecar)
		if err != nil {
			if info.Mode()&os.ModeSymlink == 0 && errors.Is(err, os.ErrNotExist) {
				continue
			}
			return "", err
		}
		if !rawCapturePathWithin(resolvedRoot, resolved) {
			return sidecar, nil
		}
	}
	return "", nil
}

// antigravityCLIRawCapturePath selects the formats supported by hosted capture.
func antigravityCLIRawCapturePath(path string) bool {
	return filepath.Base(filepath.Dir(path)) == "conversations" && (strings.HasSuffix(path, ".db") || strings.HasSuffix(path, ".pb")) ||
		filepath.Base(filepath.Dir(path)) == "implicit" && strings.HasSuffix(path, ".pb")
}
