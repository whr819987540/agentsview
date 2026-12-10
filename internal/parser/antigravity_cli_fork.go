package parser

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
)

// Antigravity CLI /fork and /branch write a new conversation database whose
// steps 0..N are byte-identical copies of the parent's, and record the copy
// in its parent_references table as one CortexTrajectoryReference row. A
// rewind inside a conversation (to step M) appends a reference of the same
// type that names the conversation itself. The field numbers and enum values
// below come from the FileDescriptorProto records embedded in the official
// Antigravity CLI binary (exa.cortex_pb.CortexTrajectoryReference and
// exa.cortex_pb.CortexTrajectoryReferenceType).
const (
	agTrajectoryReferenceStepIndexField      = 2
	agTrajectoryReferenceReferenceTypeField  = 5
	agTrajectoryReferenceConversationIDField = 6

	// agTrajectoryReferenceTypeFork is CORTEX_TRAJECTORY_REFERENCE_TYPE_FORK.
	// PRUNE, BATTLE_MODE, THOUGHT_REWRITE, and SUBAGENT_FORK references are
	// not conversation forks and are ignored.
	agTrajectoryReferenceTypeFork = 2
)

// antigravityCLIFork describes the parent a CLI conversation was forked from
// and the rewinds the conversation recorded in the same table.
type antigravityCLIFork struct {
	// parentID is the parent's canonical (lowercase) conversation ID.
	parentID string
	// inheritedThrough is the last step index the conversation still holds
	// as a copy of the parent: the fork's step, lowered by any later
	// rewind into the copied history.
	inheritedThrough int
	// rewindSteps holds, in write order, the step each rewind inside the
	// conversation resumed from. It is set whether or not the
	// conversation is a fork.
	rewindSteps []int
}

func (f antigravityCLIFork) ok() bool {
	return f.parentID != ""
}

// inherited reports whether the step at index belongs to the copy of the
// parent rather than to the conversation itself.
func (f antigravityCLIFork) inherited(step int) bool {
	return f.ok() && step >= 0 && step <= f.inheritedThrough
}

// loadAntigravityCLIFork reads the conversation's parent_references rows in
// write order. The latest FORK reference to another conversation names the
// parent. A later reference to the conversation itself is a rewind; a
// rewind to a step inside the copy shortens the inherited range, because the
// steps after it were rewritten. A database without the table, or a
// malformed reference, yields no fork. A table that cannot be read returns
// an error, so the caller retries instead of storing copied turns as the
// conversation's own.
func loadAntigravityCLIFork(
	ctx context.Context, db *sql.DB, id string,
) (antigravityCLIFork, error) {
	self := canonicalAgyCascadeID(id)
	if self == "" {
		return antigravityCLIFork{}, nil
	}
	var tables int
	if err := db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sqlite_master
		 WHERE type = 'table' AND name = 'parent_references'`,
	).Scan(&tables); err != nil {
		return antigravityCLIFork{}, fmt.Errorf(
			"probe parent_references: %w", err,
		)
	}
	if tables == 0 {
		return antigravityCLIFork{}, nil
	}
	rows, err := db.QueryContext(ctx,
		"SELECT data FROM parent_references ORDER BY idx",
	)
	if err != nil {
		return antigravityCLIFork{}, fmt.Errorf(
			"query parent_references: %w", err,
		)
	}
	defer rows.Close()
	var fork antigravityCLIFork
	for rows.Next() {
		var data []byte
		if err := rows.Scan(&data); err != nil {
			return antigravityCLIFork{}, fmt.Errorf(
				"scan parent_references: %w", err,
			)
		}
		conversation, step, ok := decodeAntigravityForkReference(data)
		if !ok {
			continue
		}
		if conversation != self {
			fork.parentID = conversation
			fork.inheritedThrough = step
			continue
		}
		fork.rewindSteps = append(fork.rewindSteps, step)
		if fork.ok() && step < fork.inheritedThrough {
			fork.inheritedThrough = step
		}
	}
	if err := rows.Err(); err != nil {
		return antigravityCLIFork{}, fmt.Errorf(
			"iterate parent_references: %w", err,
		)
	}
	return fork, nil
}

// decodeAntigravityForkReference returns the conversation and step a FORK
// CortexTrajectoryReference names. It reports false for other reference
// types and for references without a valid conversation ID or step. The
// message is proto3, so step 0 is written as an absent step_index.
func decodeAntigravityForkReference(data []byte) (string, int, bool) {
	fields, err := agProtoParse(data)
	if err != nil {
		return "", 0, false
	}
	refType, ok := agProtoFind(fields, agTrajectoryReferenceReferenceTypeField)
	if !ok || refType.Wire != pbWireVarint ||
		refType.Varint != agTrajectoryReferenceTypeFork {
		return "", 0, false
	}
	step := 0
	if stepField, ok := agProtoFind(
		fields, agTrajectoryReferenceStepIndexField,
	); ok {
		if stepField.Wire != pbWireVarint ||
			stepField.Varint > uint64(maxAntigravityForkStep) {
			return "", 0, false
		}
		step = int(stepField.Varint)
	}
	convField, ok := agProtoFind(
		fields, agTrajectoryReferenceConversationIDField,
	)
	if !ok {
		return "", 0, false
	}
	raw, ok := agProtoString(convField)
	if !ok {
		return "", 0, false
	}
	conversation := canonicalAgyCascadeID(raw)
	if conversation == "" {
		return "", 0, false
	}
	return conversation, step, true
}

// maxAntigravityForkStep bounds the step index a reference may name, so a
// hostile varint cannot overflow int on 32-bit builds.
const maxAntigravityForkStep = 1<<31 - 1

// maxAntigravityForkHops bounds how many FORK parent_references links
// workspace inheritance traverses when nested forks or /btw side questions
// carry no history.jsonl workspace entry of their own.
const maxAntigravityForkHops = 8

func loadAntigravityCLIForkFromPath(
	ctx context.Context, path, id string,
) (antigravityCLIFork, error) {
	fork, err := loadAntigravityCLIForkWithOptions(ctx, path, id, sqliteReadOptions{})
	if err != nil && !sqliteWALHasFrames(path+"-wal") {
		if retry, retryErr := loadAntigravityCLIForkWithOptions(
			ctx, path, id, sqliteReadOptions{stableSnapshot: true},
		); retryErr == nil {
			return retry, nil
		}
	}
	return fork, err
}

func loadAntigravityCLIForkWithOptions(
	ctx context.Context, path, id string, opts sqliteReadOptions,
) (antigravityCLIFork, error) {
	db, err := openSQLiteReadOnly(path, opts)
	if err != nil {
		return antigravityCLIFork{}, err
	}
	defer db.Close()
	return loadAntigravityCLIFork(ctx, db, id)
}

// resolveAntigravityCLIForkWorkspace walks FORK parent_references starting at
// startParentID (or reading conversations/<id>.db when startParentID is empty)
// until lookup reports a non-empty workspace for an ancestor. It opens parent
// databases only when lookup misses, so direct children of a mapped parent do
// no extra SQLite reads during parse.
func resolveAntigravityCLIForkWorkspace(
	ctx context.Context,
	root, id, startParentID string,
	lookup func(string) (string, error),
) (string, error) {
	if root == "" || lookup == nil {
		return "", nil
	}
	seen := make(map[string]bool, maxAntigravityForkHops+1)
	if self := canonicalAgyCascadeID(id); self != "" {
		seen[self] = true
	}
	cur := canonicalAgyCascadeID(startParentID)
	if cur == "" {
		self := canonicalAgyCascadeID(id)
		if self == "" {
			return "", nil
		}
		selfPath := filepath.Join(root, "conversations", self+".db")
		if !IsRegularFile(selfPath) {
			return "", nil
		}
		fork, err := loadAntigravityCLIForkFromPath(ctx, selfPath, self)
		if err != nil || !fork.ok() {
			return "", nil //nolint:nilerr // Unreadable or non-fork DB leaves workspace unset.
		}
		cur = fork.parentID
	}
	for range maxAntigravityForkHops {
		if cur == "" || seen[cur] {
			return "", nil
		}
		seen[cur] = true
		ws, err := lookup(cur)
		if err != nil {
			return "", err
		}
		if ws != "" {
			return ws, nil
		}
		parentPath := filepath.Join(root, "conversations", cur+".db")
		if !IsRegularFile(parentPath) {
			return "", nil
		}
		fork, err := loadAntigravityCLIForkFromPath(ctx, parentPath, cur)
		if err != nil || !fork.ok() {
			return "", nil //nolint:nilerr // Unreadable ancestor DB stops fork-workspace lookup cleanly.
		}
		cur = fork.parentID
	}
	return "", nil
}

// antigravityCLIStepSourceUUID is the source identity of the message a
// conversation's step produced. It is scoped by conversation ID because
// source UUIDs take part in cross-session usage deduplication; the bare step
// index repeats in every conversation.
func antigravityCLIStepSourceUUID(conversationID string, step int) string {
	return strings.ToLower(conversationID) + ":" + strconv.Itoa(step)
}

// applyAntigravityCLIStepLineage stamps each step-derived message with its
// source identity and drops the messages a fork copied from its parent, as
// the Claude parser does for a /fork child's copied history. storageID
// scopes the identities, so an implicit conversation never shares them with
// the regular conversation of the same UUID. steps holds the step index of
// each message. It returns the conversation's own messages with their
// steps, and the fork point: the source identity, in the parent, of the last
// copied message the parent keeps, or "" when the conversation is not a fork
// or copied none.
func applyAntigravityCLIStepLineage(
	storageID string, fork antigravityCLIFork,
	msgs []ParsedMessage, steps []int,
) ([]ParsedMessage, []int, string) {
	out := make([]ParsedMessage, 0, len(msgs))
	outSteps := make([]int, 0, len(msgs))
	lastInherited := -1
	for i, msg := range msgs {
		step := -1
		if i < len(steps) {
			step = steps[i]
		}
		if fork.inherited(step) {
			// Sync drops a tool-result carrier once its results pair
			// with their calls, so the parent never stores it.
			if !isAntigravityToolResultCarrier(msg) {
				lastInherited = max(lastInherited, step)
			}
			continue
		}
		if step >= 0 {
			msg.SourceUUID = antigravityCLIStepSourceUUID(storageID, step)
		}
		out = append(out, msg)
		outSteps = append(outSteps, step)
	}
	if lastInherited < 0 {
		return out, outSteps, ""
	}
	return out, outSteps,
		antigravityCLIStepSourceUUID(fork.parentID, lastInherited)
}

// isAntigravityToolResultCarrier reports whether msg is the synthetic user
// message the trajectory parser emits to carry tool results, which
// ingest.PairAndFilterContext removes after pairing.
func isAntigravityToolResultCarrier(msg ParsedMessage) bool {
	return msg.Role == RoleUser && len(msg.ToolResults) > 0 &&
		strings.TrimSpace(msg.Content) == ""
}

// dropInheritedAntigravityUsage removes the usage events of generations a
// fork copied from its parent, which the parent already reports. steps holds
// the highest step index each event's generation covered, or -1 when
// unknown; an event with no known step is kept.
func dropInheritedAntigravityUsage(
	fork antigravityCLIFork, events []ParsedUsageEvent, steps []int,
) []ParsedUsageEvent {
	if !fork.ok() {
		return events
	}
	out := make([]ParsedUsageEvent, 0, len(events))
	for i, event := range events {
		if i < len(steps) && fork.inherited(steps[i]) {
			continue
		}
		out = append(out, event)
	}
	return out
}
