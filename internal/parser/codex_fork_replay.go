package parser

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/tidwall/gjson"
)

// codexReplayBoundary anchors the instant a forked Codex rollout was
// created. A fork replays the parent's history at the top of its own
// file, so telling replayed turns from the fork's own turns needs a
// boundary. The main parse gets one by reading the parent transcript
// and matching turn ids (see codexForkGate); a caller holding only the
// fork's path cannot do that, so this boundary derives the instant from
// the fork's own metadata and compares it against each turn's embedded
// UUIDv7 timestamp. It fails closed: any turn id that carries no
// timestamp makes the boundary unusable rather than guessed.
type codexReplayBoundary struct {
	createdMs int64
}

// codexReplayBoundaryFromMeta anchors the boundary from a forked
// session_meta: the fork's UUIDv7 id, its payload timestamp, or the
// JSONL envelope timestamp, in that order. ok is false for a
// non-forked meta or when no anchor is available.
func codexReplayBoundaryFromMeta(
	payload gjson.Result, envelopeTS time.Time,
) (codexReplayBoundary, bool) {
	if strings.TrimSpace(payload.Get("forked_from_id").Str) == "" {
		return codexReplayBoundary{}, false
	}
	ms := uuidV7Millis(payload.Get("id").Str)
	if ms == 0 {
		if t := parseTimestamp(payload.Get("timestamp").Str); !t.IsZero() {
			ms = t.UnixMilli()
		}
	}
	if ms == 0 && !envelopeTS.IsZero() {
		ms = envelopeTS.UnixMilli()
	}
	if ms == 0 {
		return codexReplayBoundary{}, false
	}
	return codexReplayBoundary{createdMs: ms}, true
}

// replayedTurnContext reports whether a turn_context record belongs to
// the replayed parent prefix. ok is false when the turn id carries no
// UUIDv7 timestamp, which leaves the boundary undecidable.
func (b codexReplayBoundary) replayedTurnContext(
	payload gjson.Result,
) (replayed bool, ok bool) {
	tid := payload.Get("turn_id").Str
	if tid == "" {
		return true, true // pre-turn_id parent history
	}
	ms := uuidV7Millis(tid)
	if ms == 0 {
		return false, false
	}
	return ms < b.createdMs, true
}

// uuidV7Millis extracts the millisecond timestamp embedded in a
// UUIDv7, returning 0 for anything that is not a v7 UUID.
func uuidV7Millis(id string) int64 {
	hex := strings.ReplaceAll(id, "-", "")
	if len(hex) != 32 || hex[12] != '7' {
		return 0
	}
	ms, err := strconv.ParseInt(hex[:12], 16, 64)
	if err != nil {
		return 0
	}
	return ms
}

// CodexForkOrigin is what a rollout's own session_meta says about the
// history it continues.
type CodexForkOrigin struct {
	// CreatedAt is when the fork was made. It is zero for a rollout that is
	// not a fork, and for a thread/revert page, whose metadata keeps the
	// creation time of its thread.
	CreatedAt time.Time
	// BaseRolloutID is the rollout whose records this one continues without
	// copying them. A thread's first rollout has the thread's ID. It is empty
	// for a rollout that copied its history or inherits none.
	BaseRolloutID string
	// BaseEndOrdinal is the ordinal of the first record of that rollout the
	// inherited history leaves out.
	BaseEndOrdinal int64
}

// ReadCodexForkOrigin reads the session_meta that opens a rollout. ok is false
// when the rollout does not open with one.
func ReadCodexForkOrigin(ctx context.Context, path string) (origin CodexForkOrigin, ok bool, err error) {
	path = codexCurrentRolloutPath(path)
	snapshot, err := openCodexRollout(ctx, path)
	if err != nil {
		return CodexForkOrigin{}, false, err
	}
	defer snapshot.Close()
	lr := newLineReaderContext(ctx, snapshot.Reader, maxLineSize)
	defer releaseLineReader(lr)
	for {
		line, more := lr.next()
		if !more {
			return CodexForkOrigin{}, false, lr.Err()
		}
		if !gjson.Valid(line) {
			continue
		}
		if gjson.Get(line, "type").Str != codexTypeSessionMeta {
			return CodexForkOrigin{}, false, nil
		}
		payload := gjson.Get(line, "payload")
		key := CodexSessionUUIDFromFilename(filepath.Base(path))
		if CodexThreadIDFromSessionKey(key) == key {
			boundary, forked := codexReplayBoundaryFromMeta(
				payload, parseTimestamp(gjson.Get(line, "timestamp").Str),
			)
			if forked {
				origin.CreatedAt = time.UnixMilli(boundary.createdMs)
			}
		}
		origin.BaseRolloutID = strings.Clone(strings.TrimSpace(payload.Get("history_base.thread_id").Str))
		origin.BaseEndOrdinal = payload.Get("history_base.end_ordinal_exclusive").Int()
		return origin, true, nil
	}
}

// CodexRolloutRecordTime returns the time of the first record of a paginated
// rollout whose ordinal is at least ordinal. ok is false when the rollout
// ends before that record or does not number its records.
func CodexRolloutRecordTime(
	ctx context.Context, path string, ordinal int64,
) (at time.Time, ok bool, err error) {
	snapshot, err := openCodexRollout(ctx, codexCurrentRolloutPath(path))
	if err != nil {
		return time.Time{}, false, err
	}
	defer snapshot.Close()
	lr := newLineReaderContext(ctx, snapshot.Reader, maxLineSize)
	defer releaseLineReader(lr)
	for {
		line, more := lr.next()
		if !more {
			return time.Time{}, false, lr.Err()
		}
		// Codex writes the ordinal ahead of the payload, so this read stops
		// early on the long records.
		recorded := gjson.Get(line, "ordinal")
		if recorded.Type != gjson.Number {
			if gjson.Valid(line) {
				return time.Time{}, false, nil
			}
			continue
		}
		if recorded.Int() < ordinal {
			continue
		}
		if at = parseTimestamp(gjson.Get(line, "timestamp").Str); !at.IsZero() {
			return at, true, nil
		}
	}
}

// CodexForkReplayMessages returns the parent-history messages replayed
// at the top of a forked Codex rollout, as the fork itself recorded
// them. Callers use it to trim the inherited context shown above a
// fork boundary to exactly the prefix the fork replayed.
//
// The bool is false when the file is not a forked Codex rollout, when it
// names its history in history_base instead of copying it, or when the
// replay/genuine boundary cannot be identified safely; callers then
// fall back to the fork's origin.
func CodexForkReplayMessages(
	ctx context.Context, path string,
) ([]ParsedMessage, bool, error) {
	return CodexForkReplayMessagesForAgent(ctx, path, AgentCodex)
}

// CodexForkReplayMessagesForAgent returns the parent-history messages replayed
// at the top of a forked Codex-format rollout for the given agent (Codex,
// TraeX, Augure Code, or Open Interpreter).
func CodexForkReplayMessagesForAgent(
	ctx context.Context, path string, agent AgentType,
) ([]ParsedMessage, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if agent == "" {
		agent = AgentCodex
	}
	origin, ok, err := ReadCodexForkOrigin(ctx, path)
	if err != nil || !ok || origin.BaseRolloutID != "" {
		return nil, false, err
	}
	sink := NewCodexCollectingSink(0)
	// A nil parent-turn resolver keeps the builder's own fork gate
	// disarmed: this scan feeds it only replayed records and wants
	// them collected, not suppressed.
	b := newCodexSessionBuilder(agent, false, nil, sink)

	// The stored path can name the form of the rollout that is gone, since
	// Codex compresses a rollout in place after a while.
	snapshot, err := openCodexRollout(ctx, codexCurrentRolloutPath(path))
	if err != nil {
		return nil, false, err
	}
	defer snapshot.Close()

	// The replayed prefix carries the parent's rollbacks with it, so
	// the same pre-scan the full parse uses decides which replayed
	// records the user had already rewound past.
	prescan, err := snapshot.rescan(ctx)
	if err != nil {
		return nil, false, err
	}
	rolledBackLines, _, err := codexRolledBackLines(ctx, prescan)
	prescan.Close()
	if err != nil {
		return nil, false, err
	}
	b.rolledBackLines = rolledBackLines
	var (
		boundary    codexReplayBoundary
		sawForkMeta bool
		usable      = true
		done        bool
	)

	visit := func(line string) error {
		lineType := gjson.Get(line, "type").Str
		payload := gjson.Get(line, "payload")
		if lineType == codexTypeSessionMeta {
			// The builder counts records to know which ones a rollback
			// removed.
			b.sourceLine++
			if sawForkMeta {
				// The copied parent meta inside the replay prefix.
				return nil
			}
			anchored, ok := codexReplayBoundaryFromMeta(
				payload, parseTimestamp(gjson.Get(line, "timestamp").Str),
			)
			if !ok {
				usable = false
				return nil
			}
			boundary = anchored
			sawForkMeta = true
			return nil
		}
		if !sawForkMeta {
			// Content before the fork's own meta: not a fork file.
			done = true
			return nil
		}
		if lineType == codexTypeTurnContext {
			replayed, ok := boundary.replayedTurnContext(payload)
			if !ok {
				usable = false
				return nil
			}
			if !replayed {
				done = true
				return nil
			}
		}
		// The parent's own parse stored a row for whatever this record
		// yields, so the prefix has to go through the same handlers.
		_, err := b.processLine(ctx, line)
		return err
	}
	lr := newLineReaderContext(ctx, snapshot.Reader, maxLineSize)
	defer releaseLineReader(lr)
	for usable && !done {
		line, ok := lr.next()
		if !ok {
			break
		}
		if !gjson.Valid(line) {
			continue
		}
		if err := visit(line); err != nil {
			return nil, false, err
		}
	}
	if err := lr.Err(); err != nil {
		return nil, false, err
	}
	if !sawForkMeta || !usable {
		return nil, false, nil
	}
	if err := b.flushPendingAgentResultsContext(ctx); err != nil {
		return nil, false, err
	}
	sink.Finalize()
	return sink.Messages(), true, nil
}
