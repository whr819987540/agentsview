// ABOUTME: Resolves Claude background-fork lineage against sibling transcripts.
// ABOUTME: Plans the replayed-prefix trim for background-forked session files (#1370).
// ABOUTME: A recorded derived-from fork link names the parent directly (#3440).
package parser

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/tidwall/gjson"
)

// Claude Code's background handoff (left-arrow picker, Ctrl+B,
// /background) spawns `claude --resume <transcript> --fork-session` with
// CLAUDE_CODE_SESSION_KIND=bg. The forked process re-persists the entire
// prior message chain into a new transcript in the same project
// directory: replayed entries keep their original uuid, timestamp,
// message id, and usage, while sessionId is rewritten and
// sessionKind:"bg" is stamped on every chain entry. Older releases leave
// no pointer between the two transcripts, so lineage is established from
// content overlap.
//
// Claude Code 2.1.332 also writes pointers. A handoff appends a uuid-less
// continued-in record naming the new session to the transcript it leaves.
// /fork spawns the same kind of bg replay, which opens with a
// <fork-source> task notification, and records in the forking transcript
// a local_command whose stdout ends with the child's 8-character id
// prefix. The continued-in record and the child's own notification are
// never replayed, so they identify a parent and a fork. The /fork stdout
// is a chain entry that later replays copy, so it can only rule a named
// session out as an ancestor: a replayed /fork line names a sibling
// forked off an ancestor, never the transcript's own parent.
//
// Candidates are siblings whose first chain entry is the fork's root. A
// replay of a compacted chain starts at the compact_boundary record instead
// of the conversation's first prompt, so the transcript that ran /compact,
// where the boundary sits mid-chain, shares no root with it. The compact
// summary after the boundary keeps a session_id field naming that transcript
// when the replay rewrites sessionId, so that sibling is a candidate too.
// A rewind to the conversation's first prompt leaves the abandoned prompt as
// the original's first chain entry and starts a second root, and a replay
// copies only the live branch from that second root, so the two share no
// root either. Claude Code stamps assistant and tool result records with a
// session_id field naming the session the writing process started as, and a
// replay copies it unchanged, so the sibling the first copied session_id
// names is a candidate as well. Candidacy only admits a sibling to the
// overlap scoring below, which still requires shared records.
//
// A replay is written in one burst, so its replayed lines are contiguous
// uuid-bearing lines. The original writer interleaves its own uuid-less
// records (API request logs, last-prompt, titles). A candidate whose
// shared run with the fork extends past the fork's leading contiguous
// block is therefore not the source of that replay: it is the fork's
// descendant, and trimming against it would erase the fork's own turns.
//
// Direction is anchored on the asymmetric bg stamp: only a transcript
// whose root chain entry is bg-marked is ever considered a fork. The
// stamp is process-derived — the writer re-stamps sessionKind from the
// current process on every persisted line, so a non-bg fork of a bg
// transcript carries no marker and never trims. Both non-bg and bg
// siblings qualify as ancestors, so chained backgrounding trims each
// link against its nearest ancestor, but a bg candidate that strictly
// contains the fork never wins: it is the fork's descendant or an
// extension, and trimming against it could erase the ancestor. Equal
// uuid content (a fork that is a pure copy of a bg sibling) elects
// direction deterministically by stem. Anything else ambiguous
// (unmarked manual --fork-session copies, missing or divergent
// siblings) fails open: no trim and no relationship is emitted,
// leaving the status-quo duplicate rather than risking a
// wrongly-oriented trim.
//
// The replayed lines stay in the parse, marked replayed like a /branch
// head: they produce no messages, but the fork's own records hang off
// them. A fork can rewind into the copied history, which leaves several
// of its own branches hanging off the copy, and DAG branch selection
// decides which one the session keeps, as it does for any rewind.
//
// Newer Claude Code versions record the link themselves: a uuid-less
// derived-from record ahead of the replayed chain names the original
// session with via:"fork". That record is the strongest evidence and
// replaces the sibling election: the named session is the parent, found
// in the fork's project directory or another one under the same root
// (a fork can run from a different working directory), and the replayed
// prefix is the leading run of the fork's uuid-bearing lines that the
// parent's transcript also holds. A recorded fork links as a fork, not
// a continuation, unless the parent's continued-in record names it: that
// pointer marks a handoff, whatever else the transcript holds. A sibling
// that shares the root and records its own fork parent was written by a
// newer Claude Code than an unrecorded fork, so the election never takes
// it as that fork's ancestor.
//
// A record that carries a forkedFrom marker needs no comparison at all:
// the parse marks it replayed from the marker alone, and the last marker
// names the parent when no plan does.

const (
	// claudeLineageSniffMaxLines bounds how many leading lines are
	// scanned for a transcript's first chain entry. Real transcripts
	// carry at most a few non-chain records (summaries, ai-title,
	// mode, queue-operations) before the first uuid-bearing entry.
	claudeLineageSniffMaxLines = 256
	// claudeSniffCacheMaxEntries bounds the shared sniff memo. The
	// cache is rebuilt lazily after a reset, so overflow only costs
	// re-reads of transcript heads.
	claudeSniffCacheMaxEntries = 8192
	// claudeSniffDigestBytes bounds the transcript prefix hashed to
	// verify every metadata-matching sniff-cache entry. Size, mtime and
	// ctime can all match after a rapid same-length rewrite,
	// so those hits require an unchanged leading digest too.
	// Heads whose parse runs past the bound are not memoized.
	claudeSniffDigestBytes = 64 << 10
)

// claudeHeadSniff summarizes the first uuid-bearing chain entry of a
// transcript head.
type claudeHeadSniff struct {
	rootUUID string
	rootIsBG bool
	// compactSourceID names the session that ran the /compact whose
	// compact_boundary record is the root, taken from the session_id field
	// of the compact summary that follows it. A replay of a compacted chain
	// starts at that boundary, so the transcript it copied, whose own head
	// is the conversation's first prompt, shares no root with it. Empty
	// when the root is not a boundary or no summary names a session.
	compactSourceID string
	ok              bool
	// forkParentID is the session a derived-from record ahead of the
	// first chain entry names with via:"fork", independent of ok.
	forkParentID string
}

type claudeSniffCacheEntry struct {
	size    int64
	mtimeNS int64
	headSHA [sha256.Size]byte
	sniff   claudeHeadSniff
}

// The sniff memo is package-level because providers are re-instantiated
// for every classification and parse pass; per-instance state would
// never get cache hits.
var (
	claudeSniffMu    sync.Mutex
	claudeSniffCache = map[string]claudeSniffCacheEntry{}
)

// claudeParseOptions gates opt-in parse behaviors for providers that reuse the
// Claude transcript pipeline.
type claudeParseOptions struct {
	persistedOutputPathResolver func(string) (string, bool)
	// siblingLineage enables background-fork lineage resolution
	// against sibling transcripts in the same directory.
	siblingLineage bool
	// recordedLineage enables the launcher and fork links a transcript
	// records itself for sources with no sibling files. siblingLineage
	// implies it.
	recordedLineage bool
	// lineageResolved and resolvedLineage carry a recorded-fork lineage
	// plan discovered on the first full scan (past the leading head-sniff
	// window) into a single re-parse pass so replayed rows are marked in
	// pass 1.
	lineageResolved bool
	resolvedLineage *claudeLineagePlan
	// uploadIdentity enables adoption of explicit rooted transcript IDs.
	uploadIdentity bool
	// compatibleTitleEvents enables the sessionName and ai-title fields
	// written by compatible transcript producers and ranks custom-title
	// ahead of them.
	compatibleTitleEvents bool
	// aiTitleFallback enables native Claude ai-title metadata. A user rename
	// (/rename command or custom-title) keeps priority; sessionName remains a
	// compatible-only field.
	aiTitleFallback bool
	// subagentMetaTitle falls back to the description in a Claude subagent's
	// sibling agent-<id>.meta.json sidecar when the transcript carries no
	// title of its own.
	subagentMetaTitle bool
	// claudeCode marks a transcript Claude Code wrote.
	claudeCode bool
	// snapshotSize and snapshotMTimeNS are the size and modified time that the
	// caller's fingerprint describes. The parse stops at snapshotSize when the
	// file has grown since, so the stored size, time, and hash describe the
	// same bytes. Zero parses the file at its current size.
	snapshotSize    int64
	snapshotMTimeNS int64
}

// claudeLineagePlan describes an established fork lineage: the leading
// replayCount uuid-bearing lines of the fork transcript are a replay of
// the parent transcript. The parse keeps them in the DAG, marked
// replayed, and stores none of them as the fork's messages.
type claudeLineagePlan struct {
	parentSessionID string
	// relationship is RelFork for a /fork child and RelContinuation for
	// a handoff or an unmarked replay.
	relationship RelationshipType
	replayCount  int
}

func claudeSniffHead(
	ctx context.Context, path string,
) (claudeHeadSniff, error) {
	if err := ctx.Err(); err != nil {
		return claudeHeadSniff{}, err
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return claudeHeadSniff{}, nil //nolint:nilerr // Unavailable optional lineage metadata yields no lineage hint.
	}
	claudeSniffMu.Lock()
	e, cached := claudeSniffCache[path]
	claudeSniffMu.Unlock()
	if cached && e.size == info.Size() && e.mtimeNS == info.ModTime().UnixNano() {
		// Matching metadata does not prove matching content: a
		// same-length rewrite can restore mtime while ctime also stays
		// unchanged. Verify the bounded leading-byte digest on every
		// metadata hit before reusing a root UUID or background stamp.
		headSHA, ok := claudeHeadDigest(path)
		if ok && headSHA == e.headSHA {
			return e.sniff, nil
		}
	}

	sniff, headSHA, verified, err := claudeSniffHeadUncached(ctx, path)
	if err != nil {
		return claudeHeadSniff{}, err
	}
	if err := ctx.Err(); err != nil {
		return claudeHeadSniff{}, err
	}
	if verified {
		claudeSniffMu.Lock()
		if len(claudeSniffCache) >= claudeSniffCacheMaxEntries {
			claudeSniffCache = map[string]claudeSniffCacheEntry{}
		}
		claudeSniffCache[path] = claudeSniffCacheEntry{
			size:    info.Size(),
			mtimeNS: info.ModTime().UnixNano(),
			headSHA: headSHA,
			sniff:   sniff,
		}
		claudeSniffMu.Unlock()
	}
	return sniff, nil
}

// claudeHeadDigest hashes the leading claudeSniffDigestBytes of
// path. ok is false when the file cannot be opened or read.
func claudeHeadDigest(path string) ([sha256.Size]byte, bool) {
	f, err := os.Open(path)
	if err != nil {
		return [sha256.Size]byte{}, false
	}
	defer f.Close()
	headSHA, _, ok := claudeHashLeading(f, claudeSniffDigestBytes)
	return headSHA, ok
}

// claudeHashLeading hashes the leading limit bytes of f without
// moving the file offset, returning the digest and the number of
// bytes hashed. ok is false when the read fails, including for
// files that do not support positioned reads.
func claudeHashLeading(
	f *os.File, limit int64,
) ([sha256.Size]byte, int64, bool) {
	h := sha256.New()
	n, err := io.Copy(h, io.NewSectionReader(f, 0, limit))
	if err != nil {
		return [sha256.Size]byte{}, 0, false
	}
	var headSHA [sha256.Size]byte
	copy(headSHA[:], h.Sum(nil))
	return headSHA, n, true
}

func claudeSniffHeadUncached(
	ctx context.Context, path string,
) (claudeHeadSniff, [sha256.Size]byte, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return claudeHeadSniff{}, [sha256.Size]byte{}, false, nil
	}
	defer f.Close()
	// Digest the head before parsing it, from the same open file, so
	// the stored digest cannot describe content newer than the
	// parsed lines. A rewrite racing between the digest read and the
	// parse can still pair a digest with lines it did not cover; the
	// settled file then hashes differently and the next lookup
	// misses, so the mismatch cannot be served as a hit. The parse is
	// memoized only when it consumed bytes inside the digested
	// prefix: beyond it, a rewrite could hide from the digest.
	headSHA, hashed, digestOK := claudeHashLeading(f, claudeSniffDigestBytes)
	lr := newLineReaderContext(ctx, f, maxLineSize)
	defer releaseLineReader(lr)
	sniff, consumed, err := claudeSniffHeadLines(ctx, lr)
	verified := digestOK && consumed <= hashed
	return sniff, headSHA, verified, err
}

func claudeSniffHeadLines(
	ctx context.Context, lr *lineReader,
) (claudeHeadSniff, int64, error) {
	// sniff holds the root once it is found. A compact_boundary root keeps
	// the scan going, within the same line bound, to the compact summary
	// that names the session that compacted. A derived-from record ahead
	// of the root sets forkParentID whether or not a root follows.
	var sniff claudeHeadSniff
	for range claudeLineageSniffMaxLines {
		if err := ctx.Err(); err != nil {
			return claudeHeadSniff{}, lr.bytesRead, err
		}
		lineBytes, ok := lr.nextBytes()
		if !ok {
			if lr.Err() != nil {
				if err := ctx.Err(); err != nil {
					return claudeHeadSniff{}, lr.bytesRead, err
				}
			}
			return sniff, lr.bytesRead, nil
		}
		if !gjson.ValidBytes(lineBytes) {
			continue
		}
		if sniff.ok {
			if claudeIsCompactBoundary(lineBytes) {
				return sniff, lr.bytesRead, nil
			}
			if !gjson.GetBytes(lineBytes, "isCompactSummary").Bool() {
				continue
			}
			if id := gjson.GetBytes(lineBytes, "session_id").Str; IsValidSessionID(id) {
				sniff.compactSourceID = id
			}
			return sniff, lr.bytesRead, nil
		}
		uuid := gjson.GetBytes(lineBytes, "uuid").Str
		if uuid == "" {
			if gjson.GetBytes(lineBytes, "type").Str == "derived-from" {
				if id, changed := claudeDerivedFromForkTransition(lineBytes); changed {
					sniff.forkParentID = id
				}
			}
			continue
		}
		// The first chain entry of a well-formed transcript (or of a
		// replayed copy, which starts at the conversation root or at a
		// compact boundary) has no parentUuid. Any other head shape is
		// unexpected: fail open.
		if gjson.GetBytes(lineBytes, "parentUuid").Str != "" {
			return claudeHeadSniff{forkParentID: sniff.forkParentID}, lr.bytesRead, nil
		}
		sniff = claudeHeadSniff{
			rootUUID:     uuid,
			rootIsBG:     gjson.GetBytes(lineBytes, "sessionKind").Str == SessionKindBackground,
			ok:           true,
			forkParentID: sniff.forkParentID,
		}
		if !claudeIsCompactBoundary(lineBytes) {
			return sniff, lr.bytesRead, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return claudeHeadSniff{}, lr.bytesRead, err
	}
	return sniff, lr.bytesRead, nil
}

// claudeDerivedFromForkTransition evaluates a single version 1 derived-from
// record for fork/clear transitions. changed is true when the record lists at
// least one via:"fork" or via:"clear" entry, so a later via:"clear" record
// clears an earlier fork parent while non-fork records (subprocess, compact,
// resume, or unsupported versions) leave it intact.
func claudeDerivedFromForkTransition(line []byte) (parent string, changed bool) {
	if gjson.GetBytes(line, "v").Raw != "1" {
		return "", false
	}
	gjson.GetBytes(line, "sessions").ForEach(func(_, s gjson.Result) bool {
		switch s.Get("via").Str {
		case "fork":
			parent = s.Get("id").Str
			changed = true
		case "clear":
			parent = ""
			changed = true
		}
		return true
	})
	if !changed {
		return "", false
	}
	if !IsValidSessionID(parent) {
		return "", true
	}
	return strings.Clone(parent), true
}

var claudeDerivedFromMarker = []byte(`"derived-from"`)

// claudeFileRecordedForkParent returns the effective fork parent named by
// version 1 derived-from records anywhere in path, or "" when none holds, a
// later record cleared it, or it names the transcript itself.
func claudeFileRecordedForkParent(ctx context.Context, path string) (string, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", invalidRawCapturePlan(
			"read Claude lineage transcript: %s", rawCaptureFilesystemError(err),
		)
	}
	defer f.Close()
	lr := newLineReaderContext(ctx, f, maxLineSize)
	defer releaseLineReader(lr)
	var parent string
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		lineBytes, ok := lr.nextBytes()
		if !ok {
			break
		}
		if !bytes.Contains(lineBytes, claudeDerivedFromMarker) || !gjson.ValidBytes(lineBytes) {
			continue
		}
		if gjson.GetBytes(lineBytes, "type").Str != "derived-from" {
			continue
		}
		if id, changed := claudeDerivedFromForkTransition(lineBytes); changed {
			parent = id
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if parent == strings.TrimSuffix(filepath.Base(path), ".jsonl") {
		return "", nil
	}
	return parent, nil
}

// claudeRecordedForkParent returns the fork parent the head of path
// records, or "" when it records none or names the transcript itself.
func claudeRecordedForkParent(path string, self claudeHeadSniff) string {
	if self.forkParentID == strings.TrimSuffix(filepath.Base(path), ".jsonl") {
		return ""
	}
	return self.forkParentID
}

// claudeFindForkParentTranscript returns the top-level transcript of
// session parentID, preferring the fork's own project directory and
// then any other project directory under the same root. It returns ""
// when none exists.
func claudeFindForkParentTranscript(path, parentID string) string {
	if !IsValidSessionID(parentID) {
		return ""
	}
	sibling := filepath.Join(filepath.Dir(path), parentID+".jsonl")
	if info, err := os.Stat(sibling); err == nil && !info.IsDir() {
		return sibling
	}
	return claudeFindSourceFile(filepath.Dir(filepath.Dir(path)), parentID)
}

// claudeIsCompactBoundary reports whether a line is the compact_boundary
// record /compact writes ahead of its summary.
func claudeIsCompactBoundary(lineBytes []byte) bool {
	return gjson.GetBytes(lineBytes, "type").Str == "system" &&
		gjson.GetBytes(lineBytes, "subtype").Str == "compact_boundary"
}

// claudeLineageCandidate reports whether a sibling transcript, named stem,
// can hold the chain self replays: it starts from the same root, it is the
// session that ran the /compact whose boundary self starts from, or it is
// copySource, the session that wrote self's copied records. The last two are
// candidates whatever their own heads hold: the boundary sits in the middle
// of the compacting chain, and a rewound original starts with the prompt it
// abandoned.
func claudeLineageCandidate(
	self claudeHeadSniff, copySource string, sibling claudeHeadSniff, stem string,
) bool {
	if self.compactSourceID != "" && stem == self.compactSourceID {
		return true
	}
	if copySource != "" && stem == copySource {
		return true
	}
	// A sibling that records its own fork parent comes from a newer
	// Claude Code than this unrecorded transcript, so it descends from
	// it and is never its ancestor.
	return sibling.ok && sibling.rootUUID == self.rootUUID &&
		sibling.forkParentID == ""
}

// claudeCopySourceID returns the session that wrote the copied head of the
// transcript at path: the session_id field of its first chain entry that
// carries one, when that names another session. A replay rewrites sessionId
// but keeps session_id, which Claude Code stamps on assistant, tool result,
// and some attachment records, though not on typed prompts. It returns ""
// when that entry names the transcript itself, when no entry within
// claudeLineageSniffMaxLines lines carries one, or when the file cannot be
// read.
//
// The field names the session the writing process started as, not always
// the transcript it wrote: after /clear, a background process keeps stamping
// its first session on the new transcript's own records. Such a source
// shares no records with the transcript, so the resolver's overlap check
// rules it out.
//
// The scan is not part of the memoized head sniff: only the bg-marked
// transcript being resolved needs it, and large attachments can push its
// first session_id past the head digest bound, which would leave every
// sibling's sniff unmemoized.
func claudeCopySourceID(ctx context.Context, path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		// Unavailable optional lineage metadata yields no lineage hint.
		return "", nil
	}
	defer f.Close()
	selfID := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	lr := newLineReaderContext(ctx, f, maxLineSize)
	defer releaseLineReader(lr)
	for range claudeLineageSniffMaxLines {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		lineBytes, ok := lr.nextBytes()
		if !ok {
			break
		}
		if !gjson.ValidBytes(lineBytes) ||
			gjson.GetBytes(lineBytes, "uuid").Str == "" {
			continue
		}
		id := gjson.GetBytes(lineBytes, "session_id").Str
		if id == "" {
			continue
		}
		if id == selfID || !IsValidSessionID(id) {
			return "", nil
		}
		return strings.Clone(id), nil
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return "", nil
}

// claudeLineageMarks summarizes the lineage evidence of one transcript
// beyond its uuid sequence.
type claudeLineageMarks struct {
	// contiguous counts the leading uuid-bearing lines that no uuid-less
	// record interrupts. Records before the first uuid-bearing line do not
	// count as interruptions.
	contiguous int
	// continuedIn lists the sessions that continued-in records name.
	continuedIn []string
	// forkChildPrefixes lists the session id prefixes that /fork stdout
	// lines name.
	forkChildPrefixes []string
	// forkSourceAt lists, for each <fork-source> notification, how many
	// uuid-bearing lines precede it.
	forkSourceAt []int
	// forkParentID is the fork parent named by any version 1 derived-from
	// record in the transcript, including records past the head-sniff window.
	forkParentID string
}

// namesChild reports whether the marks name stem as a session this
// transcript handed off to or forked.
func (m claudeLineageMarks) namesChild(stem string) bool {
	if m.continues(stem) {
		return true
	}
	for _, prefix := range m.forkChildPrefixes {
		if strings.HasPrefix(stem, prefix) {
			return true
		}
	}
	return false
}

// continues reports whether a continued-in record names stem.
func (m claudeLineageMarks) continues(stem string) bool {
	return slices.Contains(m.continuedIn, stem)
}

// forkSourceAfter reports whether a <fork-source> notification follows
// the first n uuid-bearing lines, outside a replay of that length.
func (m claudeLineageMarks) forkSourceAfter(n int) bool {
	for _, at := range m.forkSourceAt {
		if at >= n {
			return true
		}
	}
	return false
}

// claudeForkSourceMarker opens the task notification a /fork child
// receives first.
var claudeForkSourceMarker = []byte("<fork-source>")

// claudeIsForkSourceNotice reports whether a line is the <fork-source> task
// notification a /fork child opens with: the queue record that enqueues it,
// or the user record that delivers it. Other lines can quote the marker,
// such as a tool result showing a search for it, so the notification must
// be the record's own content rather than text anywhere on the line.
func claudeIsForkSourceNotice(lineBytes []byte, entryType string) bool {
	if !bytes.Contains(lineBytes, claudeForkSourceMarker) {
		return false
	}
	var body string
	switch entryType {
	case "queue-operation":
		body = gjson.GetBytes(lineBytes, "content").Str
	case "user":
		if gjson.GetBytes(lineBytes, "origin.kind").Str != "task-notification" {
			return false
		}
		content := gjson.GetBytes(lineBytes, "message.content")
		if content.IsArray() {
			content = content.Get("0.text")
		}
		body = content.Str
	default:
		return false
	}
	body, ok := strings.CutPrefix(strings.TrimSpace(body), "<task-notification>")
	return ok && strings.HasPrefix(
		strings.TrimSpace(body), string(claudeForkSourceMarker),
	)
}

// claudeForkChildPrefix returns the child session id prefix at the end of
// a /fork stdout line, such as "session waiting for a prompt · <name> ·
// 1a2b3c4d". It returns "" for any other shape.
func claudeForkChildPrefix(lineBytes []byte) string {
	if gjson.GetBytes(lineBytes, "subtype").Str != "local_command" ||
		gjson.GetBytes(lineBytes, "commandRun.command").Str != "fork" {
		return ""
	}
	content := gjson.GetBytes(lineBytes, "content").Str
	content = strings.TrimSuffix(strings.TrimSpace(content), "</local-command-stdout>")
	i := strings.LastIndex(content, "·")
	if i < 0 {
		return ""
	}
	prefix := strings.TrimSpace(content[i+len("·"):])
	if len(prefix) < 8 || !IsValidSessionID(prefix) {
		return ""
	}
	return prefix
}

// claudeScanUUIDs streams the uuid of every uuid-bearing line of a
// transcript in order and returns the transcript's lineage marks. Errors and malformed
// lines are skipped; lineage resolution fails open on incomplete data.
func claudeScanUUIDs(
	ctx context.Context, path string, visit func(uuid string),
) (claudeLineageMarks, bool, error) {
	var marks claudeLineageMarks
	f, err := os.Open(path)
	if err != nil {
		return marks, false, nil
	}
	defer f.Close()
	lr := newLineReaderContext(ctx, f, maxLineSize)
	defer releaseLineReader(lr)
	uuidLines := 0
	interrupted := false
	for {
		if err := ctx.Err(); err != nil {
			return marks, false, err
		}
		lineBytes, ok := lr.nextBytes()
		if !ok {
			break
		}
		if !gjson.ValidBytes(lineBytes) {
			continue
		}
		uuid := gjson.GetBytes(lineBytes, "uuid").Str
		entryType := gjson.GetBytes(lineBytes, "type").Str
		if claudeIsForkSourceNotice(lineBytes, entryType) {
			marks.forkSourceAt = append(marks.forkSourceAt, uuidLines)
		}
		if entryType == "derived-from" {
			if id, changed := claudeDerivedFromForkTransition(lineBytes); changed {
				marks.forkParentID = id
			}
		}
		if uuid == "" {
			if uuidLines > 0 && !interrupted {
				interrupted = true
				marks.contiguous = uuidLines
			}
			if entryType == "continued-in" {
				if id := gjson.GetBytes(lineBytes, "continuedInSessionId").Str; id != "" {
					marks.continuedIn = append(marks.continuedIn, strings.Clone(id))
				}
			}
			continue
		}
		if entryType == "system" {
			if prefix := claudeForkChildPrefix(lineBytes); prefix != "" {
				marks.forkChildPrefixes = append(
					marks.forkChildPrefixes, strings.Clone(prefix),
				)
			}
		}
		uuidLines++
		visit(uuid)
	}
	if !interrupted {
		marks.contiguous = uuidLines
	}
	return marks, lr.Err() == nil, nil
}

// claudeLineageCaptureSiblings returns the sibling transcripts the lineage
// parser must be able to read for path: when path is a top-level project
// transcript whose head is a bg-marked fork, every sibling .jsonl in the same
// project directory whose first chain entry replays the fork's root uuid, the
// session whose /compact wrote that root, and the session that wrote the
// fork's copied records.
// Only bg-marked forks ever trim or link, so interactive originals, subagent
// transcripts, and unrelated conversations contribute no entries. The set is
// exactly the candidate filter claudeResolveSiblingLineage applies, so a
// capture generation carries every input the parser needs at replay time.
func claudeLineageCaptureSiblings(ctx context.Context, path string) ([]string, error) {
	self, err := claudeSniffHead(ctx, path)
	if err != nil {
		return nil, err
	}
	// A recorded fork reads only the transcript its record names, including
	// when the derived-from record appears past the head-sniff window.
	parentID, err := claudeFileRecordedForkParent(ctx, path)
	if err != nil {
		return nil, err
	}
	if parentID != "" {
		if parentPath := claudeFindForkParentTranscript(path, parentID); parentPath != "" {
			return []string{parentPath}, nil
		}
		return nil, nil
	}
	if !self.ok || !self.rootIsBG {
		return nil, nil
	}
	copySource, err := claudeCopySourceID(ctx, path)
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(path)
	dirEntries, err := os.ReadDir(dir)
	if err != nil {
		return nil, invalidRawCapturePlan(
			"read Claude lineage siblings: %s", rawCaptureFilesystemError(err),
		)
	}
	base := filepath.Base(path)
	var siblings []string
	for _, entry := range dirEntries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name := entry.Name()
		if entry.IsDir() || name == base ||
			!strings.HasSuffix(name, ".jsonl") ||
			strings.HasPrefix(name, "agent-") {
			continue
		}
		siblingPath := filepath.Join(dir, name)
		sniff, err := claudeSniffHead(ctx, siblingPath)
		if err != nil {
			return nil, err
		}
		stem := strings.TrimSuffix(name, ".jsonl")
		if claudeLineageCandidate(self, copySource, sniff, stem) {
			siblings = append(siblings, siblingPath)
		}
	}
	return siblings, nil
}

// claudeResolveSiblingLineage establishes the background-fork lineage
// for path, or returns nil when no lineage can be positively oriented.
// Sibling discovery is head-sniff only (memoized per size and mtime,
// with a bounded leading digest verifying every metadata hit).
// Qualifying candidates' full uuid sets are read once per full parse of a
// bg-marked fork.
func claudeResolveSiblingLineage(
	ctx context.Context, path string,
) (*claudeLineagePlan, string, error) {
	self, err := claudeSniffHead(ctx, path)
	if err != nil {
		return nil, "", err
	}
	if parentID := claudeRecordedForkParent(path, self); parentID != "" {
		plan, err := claudeResolveRecordedForkLineage(ctx, path, parentID)
		return plan, parentID, err
	}
	if !self.ok || !self.rootIsBG {
		return nil, "", nil
	}
	copySource, err := claudeCopySourceID(ctx, path)
	if err != nil {
		return nil, "", err
	}
	dir := filepath.Dir(path)
	dirEntries, err := os.ReadDir(dir)
	if err != nil {
		return nil, "", nil //nolint:nilerr // Unavailable optional lineage metadata yields no lineage hint.
	}
	base := filepath.Base(path)
	type candidate struct {
		path  string
		stem  string
		bg    bool
		sniff claudeHeadSniff
	}
	var candidates []candidate
	for _, de := range dirEntries {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		name := de.Name()
		if de.IsDir() || name == base ||
			!strings.HasSuffix(name, ".jsonl") ||
			strings.HasPrefix(name, "agent-") {
			continue
		}
		sibling, err := claudeSniffHead(ctx, filepath.Join(dir, name))
		if err != nil {
			return nil, "", err
		}
		stem := strings.TrimSuffix(name, ".jsonl")
		if !claudeLineageCandidate(self, copySource, sibling, stem) {
			continue
		}
		candidates = append(candidates, candidate{
			path:  filepath.Join(dir, name),
			stem:  stem,
			bg:    sibling.rootIsBG,
			sniff: sibling,
		})
	}
	if len(candidates) == 0 {
		return nil, "", nil
	}
	// Non-bg candidates first so an interactive original wins a run
	// tie against an unrelated bg fork of the same original.
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].bg != candidates[j].bg {
			return !candidates[i].bg
		}
		return candidates[i].stem < candidates[j].stem
	})

	var forkSeq []string
	selfMarks, complete, err := claudeScanUUIDs(ctx, path, func(uuid string) {
		forkSeq = append(forkSeq, uuid)
	})
	if err != nil {
		return nil, "", err
	}
	if !complete || len(forkSeq) == 0 {
		return nil, "", nil
	}

	// Pick the candidate whose uuid set covers the longest contiguous
	// leading run of the fork: with chained ancestors sharing one
	// root, the nearest ancestor is the one the fork replayed. A bg
	// candidate that fully covers the fork is its descendant or twin,
	// where content gives no direction. A strict superset never wins.
	// Equal-set twins elect direction deterministically by stem: the
	// larger stem trims against the smaller, never the reverse, so
	// the smaller twin keeps the content and no cycle can form.
	//
	// Explicit evidence narrows the field first. A session this
	// transcript names as its handoff or /fork child is a descendant, and
	// so is a candidate whose shared run reaches past the fork's leading
	// uninterrupted block, because that run includes lines this
	// transcript wrote itself. A candidate whose continued-in record names
	// this transcript is its parent regardless of run length.
	forkStem := strings.TrimSuffix(base, ".jsonl")
	forkUUIDs := make(map[string]struct{}, len(forkSeq))
	for _, uuid := range forkSeq {
		forkUUIDs[uuid] = struct{}{}
	}
	var best, handedOff *claudeLineageScore
	bestTied := false
	for _, c := range candidates {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		// A session that names this transcript as its handoff or /fork
		// child, or records it as its fork parent, descends from it.
		if selfMarks.namesChild(c.stem) || c.sniff.forkParentID == forkStem {
			continue
		}
		set := make(map[string]struct{})
		// backRun counts the candidate's own leading lines that this
		// transcript also holds, for the reverse election check below.
		backRun, seqLen := 0, 0
		marks, complete, err := claudeScanUUIDs(ctx, c.path, func(uuid string) {
			set[uuid] = struct{}{}
			if _, ok := forkUUIDs[uuid]; ok && backRun == seqLen {
				backRun++
			}
			seqLen++
		})
		if err != nil {
			return nil, "", err
		}
		if !complete {
			continue
		}
		// Apply the same recorded-fork exclusion to siblings whose
		// derived-from record appeared past the head-sniff window so an
		// unrecorded background fork cannot elect its own descendant.
		candidateRecordedParent := marks.forkParentID
		if candidateRecordedParent == c.stem {
			candidateRecordedParent = ""
		}
		if candidateRecordedParent == forkStem ||
			(candidateRecordedParent != "" &&
				c.stem != self.compactSourceID && c.stem != copySource) {
			continue
		}
		run := 0
		for _, uuid := range forkSeq {
			if _, ok := set[uuid]; !ok {
				break
			}
			run++
		}
		if c.bg && run == len(forkSeq) &&
			(len(set) != len(forkUUIDs) || forkStem < c.stem) {
			continue
		}
		cur := &claudeLineageScore{
			path: c.path, stem: c.stem, sniff: c.sniff, set: set, marks: marks,
			run: run, bg: c.bg, backRun: backRun, seqLen: seqLen,
		}
		if run > 0 && marks.continues(forkStem) {
			if handedOff == nil || run > handedOff.run {
				handedOff = cur
			}
			continue
		}
		if run > selfMarks.contiguous {
			continue
		}
		switch {
		case best == nil || run > best.run:
			if run > 0 {
				best = cur
				bestTied = false
			}
		case run > 0 && run == best.run && c.bg == best.bg && !maps.Equal(set, best.set):
			bestTied = true
		}
	}
	// Different UUID sets sharing a maximum do not identify an ancestor:
	// they may be independent forks. Identical sets keep the smallest stem.
	if handedOff != nil {
		best = handedOff
	} else if best == nil || bestTied {
		return nil, "", nil
	} else {
		// Content alone elected the parent. When the elected session
		// would elect this transcript by the same rules, the pair shares
		// a prefix that content alone does not orient, and linking both
		// ways is a parent cycle. A <fork-source> notice that only one
		// side holds after the shared prefix marks that side as the
		// /fork child, which keeps its link; otherwise both fail open.
		reverse, err := best.electsByContent(ctx, self, forkStem, forkUUIDs)
		if err != nil {
			return nil, "", err
		}
		if reverse && (!selfMarks.forkSourceAfter(best.run) ||
			best.marks.forkSourceAfter(best.backRun)) {
			return nil, "", nil
		}
	}
	// A continued-in record makes the transcript a handoff, whatever else
	// it holds.
	relationship := RelContinuation
	if !best.marks.continues(forkStem) &&
		(selfMarks.forkSourceAfter(best.run) || best.marks.namesChild(forkStem)) {
		relationship = RelFork
	}
	return &claudeLineagePlan{
		parentSessionID: best.stem,
		relationship:    relationship,
		replayCount:     best.run,
	}, "", nil
}

// claudeLineageScore is a sibling scored as the possible source of a
// transcript's replayed head.
type claudeLineageScore struct {
	path  string
	stem  string
	sniff claudeHeadSniff
	set   map[string]struct{}
	marks claudeLineageMarks
	// run is the transcript's leading run of uuid-bearing lines that the
	// sibling holds.
	run int
	bg  bool
	// backRun is the sibling's leading run of uuid-bearing lines that
	// the transcript holds, and seqLen its count of such lines.
	backRun int
	seqLen  int
}

// electsByContent reports whether the scored sibling, resolved as a
// background fork itself, would pass the content election rules with
// the bg-marked transcript self (stem forkStem, uuids forkUUIDs) as its
// candidate: the reverse of the election that picked the sibling. It
// checks the pair alone, not the sibling's other candidates.
func (c *claudeLineageScore) electsByContent(
	ctx context.Context, self claudeHeadSniff, forkStem string,
	forkUUIDs map[string]struct{},
) (bool, error) {
	recordedParent := c.marks.forkParentID
	if recordedParent == c.stem {
		recordedParent = ""
	}
	if !c.sniff.ok || !c.sniff.rootIsBG || recordedParent != "" ||
		c.marks.namesChild(forkStem) || c.backRun == 0 ||
		c.backRun > c.marks.contiguous {
		return false, nil
	}
	// The election skips a bg candidate that holds every line of the
	// sibling, unless the two are equal-set twins and the candidate has
	// the smaller stem.
	if c.backRun == c.seqLen &&
		(len(forkUUIDs) != len(c.set) || c.stem < forkStem) {
		return false, nil
	}
	copySource, err := claudeCopySourceID(ctx, c.path)
	if err != nil {
		return false, err
	}
	return claudeLineageCandidate(c.sniff, copySource, self, forkStem), nil
}

// claudeResolveRecordedForkLineage links path to the parent its
// derived-from record names. The replayed prefix is the leading run of
// path's uuid-bearing lines that the parent's transcript also holds;
// those stay in the DAG, marked replayed. The link stands even when the
// parent transcript is absent or unreadable: the record, not content
// overlap, establishes it, and the fork then keeps its copy as its own
// records.
//
// The relationship is RelFork, except that a continued-in record in the
// parent naming path marks a background handoff, which stays a
// continuation as it is without the record.
func claudeResolveRecordedForkLineage(
	ctx context.Context, path, parentID string,
) (*claudeLineagePlan, error) {
	plan := &claudeLineagePlan{
		parentSessionID: parentID,
		relationship:    RelFork,
	}
	parentPath := claudeFindForkParentTranscript(path, parentID)
	if parentPath == "" {
		return plan, nil
	}
	selfStem := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	parentSniff, err := claudeSniffHead(ctx, parentPath)
	if err != nil {
		return nil, err
	}
	parentUUIDs := make(map[string]struct{})
	parentMarks, complete, err := claudeScanUUIDs(ctx, parentPath, func(uuid string) {
		parentUUIDs[uuid] = struct{}{}
	})
	if err != nil {
		return nil, err
	}
	if !complete {
		if parentSniff.forkParentID == selfStem && selfStem < parentID {
			// Two transcripts that each record the other as their fork
			// parent would form a cycle. Only the larger stem keeps its
			// link, as the election does for equal-set twins.
			return nil, nil
		}
		return plan, nil
	}
	if parentMarks.forkParentID == selfStem && selfStem < parentID {
		return nil, nil
	}
	if parentMarks.continues(selfStem) {
		plan.relationship = RelContinuation
	}
	run, seen := 0, 0
	_, complete, err = claudeScanUUIDs(ctx, path, func(uuid string) {
		if _, ok := parentUUIDs[uuid]; ok && run == seen {
			run++
		}
		seen++
	})
	if err != nil {
		return nil, err
	}
	if complete {
		plan.replayCount = run
	}
	return plan, nil
}

// claudeDerivedFromLauncher returns the launcher recorded for this session.
func claudeDerivedFromLauncher(line []byte, sessionID string) string {
	if gjson.GetBytes(line, "v").Raw != "1" {
		return ""
	}
	var parent string
	gjson.GetBytes(line, "sessions").ForEach(func(_, s gjson.Result) bool {
		if s.Get("via").Str == "subprocess" && s.Get("started").Str == sessionID && s.Get("id").Str != sessionID {
			parent = strings.Clone(s.Get("id").Str)
		}
		return true
	})
	return parent
}
