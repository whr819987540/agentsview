package parser

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/tidwall/gjson"
)

// Antigravity's agent brain writes plaintext transcripts of a conversation to
//
//	brain/<uuid>/.system_generated/logs/transcript_full.jsonl
//	brain/<uuid>/.system_generated/logs/transcript.jsonl
//
// where transcript.jsonl is a compact log that truncates long fields in the
// middle with "<truncated N bytes>" markers and transcript_full.jsonl holds
// the complete untruncated steps. Both use one JSON object per line, one line
// per step:
//
//	step_index  number  step order, with gaps where a step logged nothing
//	source      string  USER_EXPLICIT, MODEL, or SYSTEM
//	type        string  USER_INPUT, PLANNER_RESPONSE, VIEW_FILE, ...
//	status      string  DONE, ...
//	created_at  string  RFC3339
//	content     string  the step's text; absent on some steps
//	thinking    string  the model's reasoning, when it logged any
//	tool_calls  array   [{"name": ..., "args": {...}}]
//
// This matters because a conversation's own stream, conversations/<uuid>.pb,
// is AES-encrypted: without the key it holds nothing this parser can read,
// while the brain transcript beside it is plaintext and carries the user's
// turns, the model's turns, its reasoning and its tool calls. So the
// transcript is a session source of its own whenever there is no
// conversations/<uuid>.db for the same conversation, and a companion of that
// database's session when there is one.
//
// Trust posture (SECURITY.md, "Imports and new readers"): the transcript is
// untrusted structured input. The read is size-capped, unknown sources and
// malformed lines are skipped, and nothing read here is executed or echoed to
// any outbound channel.

const (
	// antigravityBrainFullTranscriptName holds the untruncated brain
	// transcript; antigravityBrainTranscriptName is the compact fallback
	// written beside it. The two directories above them are fixed by the
	// brain's own layout.
	antigravityBrainFullTranscriptName = "transcript_full.jsonl"
	antigravityBrainTranscriptName     = "transcript.jsonl"
	antigravityBrainGeneratedDir       = ".system_generated"
	antigravityBrainLogsDir            = "logs"

	// maxAntigravityBrainTranscriptBytes caps the transcript read, matching
	// the cap on the trajectory sidecar next door.
	maxAntigravityBrainTranscriptBytes = maxTrajectorySidecarBytes
)

var errAntigravityBrainTranscriptTooLarge = errors.New("antigravity brain transcript exceeds byte cap")

// antigravityBrainFullTranscriptPath returns where conversation id's full
// untruncated brain transcript lives under root.
func antigravityBrainFullTranscriptPath(root, id string) string {
	return filepath.Join(
		root, "brain", id,
		antigravityBrainGeneratedDir,
		antigravityBrainLogsDir,
		antigravityBrainFullTranscriptName,
	)
}

// antigravityBrainTranscriptPath returns where conversation id's compact brain
// transcript lives under root.
func antigravityBrainTranscriptPath(root, id string) string {
	return filepath.Join(
		root, "brain", id,
		antigravityBrainGeneratedDir,
		antigravityBrainLogsDir,
		antigravityBrainTranscriptName,
	)
}

// antigravityBrainTranscriptPaths returns both candidate brain transcript
// paths for conversation id under root, full first.
func antigravityBrainTranscriptPaths(root, id string) []string {
	return []string{
		antigravityBrainFullTranscriptPath(root, id),
		antigravityBrainTranscriptPath(root, id),
	}
}

// preferredAntigravityBrainTranscriptPath returns the best existing brain
// transcript for conversation id under root, preferring transcript_full.jsonl
// over the compact transcript.jsonl, or "" when neither exists.
func preferredAntigravityBrainTranscriptPath(root, id string) string {
	for _, candidate := range antigravityBrainTranscriptPaths(root, id) {
		if IsRegularFile(candidate) {
			return candidate
		}
	}
	return ""
}

func isAntigravityBrainTranscriptFileName(name string) bool {
	return name == antigravityBrainFullTranscriptName ||
		name == antigravityBrainTranscriptName
}

// antigravityBrainTranscriptConversation reports whether path is a brain
// transcript (full or compact) and, if so, returns the root it sits under and
// the conversation id it belongs to. The shape is checked segment by segment
// so a file that merely shares the name is not mistaken for one.
func antigravityBrainTranscriptConversation(path string) (string, string, bool) {
	clean := filepath.Clean(path)
	if !isAntigravityBrainTranscriptFileName(filepath.Base(clean)) {
		return "", "", false
	}
	logs := filepath.Dir(clean)
	if filepath.Base(logs) != antigravityBrainLogsDir {
		return "", "", false
	}
	generated := filepath.Dir(logs)
	if filepath.Base(generated) != antigravityBrainGeneratedDir {
		return "", "", false
	}
	conversation := filepath.Dir(generated)
	id := filepath.Base(conversation)
	if !IsValidSessionID(id) {
		return "", "", false
	}
	brain := filepath.Dir(conversation)
	if filepath.Base(brain) != "brain" {
		return "", "", false
	}
	return filepath.Dir(brain), id, true
}

// antigravityBrainTranscriptSources lists the brain transcripts under root
// that are sessions in their own right: those whose conversation has no
// conversations/<uuid>.db. A transcript whose conversation does have one is
// left out here and folded into that database's session instead, so one
// conversation never becomes two sessions. When both transcript_full.jsonl and
// transcript.jsonl exist for a conversation, only transcript_full.jsonl is
// returned.
func antigravityBrainTranscriptSources(root string) []string {
	if root == "" {
		return nil
	}
	entries, err := os.ReadDir(filepath.Join(root, "brain"))
	if err != nil {
		return nil
	}
	var paths []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		id := entry.Name()
		if !IsValidSessionID(id) {
			continue
		}
		path := preferredAntigravityBrainTranscriptPath(root, id)
		if path == "" {
			continue
		}
		if IsRegularFile(filepath.Join(root, "conversations", id+".db")) {
			continue
		}
		paths = append(paths, path)
	}
	slices.Sort(paths)
	return paths
}

// antigravityBrainTranscriptEntry is one logged step.
type antigravityBrainTranscriptEntry struct {
	stepIndex    int64
	hasStepIndex bool
	source       string
	stepType     string
	status       string
	createdAt    time.Time
	content      string
	thinking     string
	toolCalls    []ParsedToolCall
}

// readAntigravityBrainTranscript parses the transcript at path into entries
// ordered by step_index. A line that is not an object, or that carries no
// step fields at all, is skipped; the rest of the file still reads.
//
// Antigravity appends to transcript.jsonl when a conversation rewinds or a
// step transitions status, repeating the same step_index. Later lines win
// for each explicit step_index so abandoned rewind branches do not interleave
// with the active conversation.
func readAntigravityBrainTranscript(
	path string,
) ([]antigravityBrainTranscriptEntry, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(
		io.LimitReader(f, maxAntigravityBrainTranscriptBytes+1),
	)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxAntigravityBrainTranscriptBytes {
		return nil, fmt.Errorf(
			"%w: %s exceeds %d-byte cap",
			errAntigravityBrainTranscriptTooLarge,
			path, int64(maxAntigravityBrainTranscriptBytes),
		)
	}

	encodedArgs := filepath.Base(path) == antigravityBrainTranscriptName
	entries := make([]antigravityBrainTranscriptEntry, 0)
	byStepIndex := make(map[int64]int)
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !gjson.Valid(line) {
			continue
		}
		parsed := gjson.Parse(line)
		if !parsed.IsObject() {
			continue
		}
		stepField := parsed.Get("step_index")
		entry := antigravityBrainTranscriptEntry{
			stepIndex:    stepField.Int(),
			hasStepIndex: stepField.Exists(),
			source:       parsed.Get("source").Str,
			stepType:     parsed.Get("type").Str,
			status:       parsed.Get("status").Str,
			content:      parsed.Get("content").Str,
			thinking:     parsed.Get("thinking").Str,
			toolCalls:    antigravityBrainToolCalls(parsed.Get("tool_calls"), encodedArgs),
		}
		if entry.source == "" && entry.stepType == "" {
			continue
		}
		if stamp := parsed.Get("created_at").Str; stamp != "" {
			if ts, err := time.Parse(time.RFC3339Nano, stamp); err == nil {
				entry.createdAt = ts.UTC()
			}
		}
		if entry.hasStepIndex {
			if prev, ok := byStepIndex[entry.stepIndex]; ok {
				entries[prev] = entry
				continue
			}
			byStepIndex[entry.stepIndex] = len(entries)
		}
		entries = append(entries, entry)
	}
	sort.SliceStable(entries, func(i, j int) bool {
		return entries[i].stepIndex < entries[j].stepIndex
	})
	return entries, nil
}

// antigravityBrainToolCalls reads the tool_calls array of one step. encodedArgs
// is set for the compact transcript.jsonl, whose arguments may carry an extra
// layer of JSON encoding.
func antigravityBrainToolCalls(calls gjson.Result, encodedArgs bool) []ParsedToolCall {
	if !calls.IsArray() {
		return nil
	}
	var out []ParsedToolCall
	for _, call := range calls.Array() {
		name := call.Get("name").Str
		if name == "" {
			continue
		}
		args := call.Get("args").Raw
		if encodedArgs {
			args = unwrapAntigravityCompactToolArgs(args)
		}
		out = append(out, ParsedToolCall{
			ToolName:  name,
			Category:  NormalizeToolCategory(name),
			InputJSON: args,
		})
	}
	return out
}

// antigravityBrainTruncationMarker starts the "<truncated N bytes>" text that
// the compact transcript leaves where it cut a long value.
const antigravityBrainTruncationMarker = "<truncated "

// unwrapAntigravityCompactToolArgs undoes the compact transcript.jsonl encoding
// of tool_calls[].args, which writes every value as a JSON literal inside a
// string: {"Path":"\"/a/b\"","Lines":"5"} becomes {"Path":"/a/b","Lines":5}.
// A value cut short by truncation is no longer a literal and stays as logged.
//
// Older builds logged plain values, where a string that holds JSON, such as the
// content of a .json file, is the text the agent sent. An object is therefore
// unwrapped only when every value is a string holding a literal or a truncated
// one. transcript_full.jsonl and the SQLite steps always hold plain JSON, so
// callers must not pass their arguments here.
func unwrapAntigravityCompactToolArgs(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "{") {
		return raw
	}
	var obj map[string]jsontext.Value
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil {
		return raw
	}
	unwrapped := make(map[string]jsontext.Value, len(obj))
	hasEncodedValue := false
	for k, v := range obj {
		var s string
		if err := json.Unmarshal(v, &s); err != nil {
			return raw
		}
		literal := strings.TrimSpace(s)
		switch {
		case literal != "" && gjson.Valid(literal):
			unwrapped[k] = jsontext.Value(literal)
			// A bare number or boolean also appears in plain logs, so it does
			// not identify the encoding by itself.
			hasEncodedValue = hasEncodedValue || strings.ContainsRune(`"{[`, rune(literal[0]))
		case strings.Contains(s, antigravityBrainTruncationMarker):
			unwrapped[k] = v
		default:
			return raw
		}
	}
	if !hasEncodedValue {
		return raw
	}
	// Deterministic key order keeps parsed-output digests stable.
	out, err := json.Marshal(unwrapped, json.Deterministic(true))
	if err != nil {
		return raw
	}
	return string(out)
}

// stripAntigravityBrainToolResultTimestamps removes leading RFC3339
// "Created At: ..." and "Completed At: ..." lines that Antigravity CLI
// prepends (sometimes twice) to GENERIC tool-result entries in
// transcript.jsonl. Content without RFC3339 timestamp lines, or content
// consisting solely of timestamp lines, is preserved verbatim.
func stripAntigravityBrainToolResultTimestamps(content string) string {
	rest := content
	for {
		line, after, hasNL := strings.Cut(rest, "\n")
		trimmed := strings.TrimSuffix(line, "\r")
		ts, ok := strings.CutPrefix(trimmed, "Created At: ")
		if !ok {
			ts, ok = strings.CutPrefix(trimmed, "Completed At: ")
		}
		if !ok {
			break
		}
		if _, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(ts)); err != nil {
			break
		}
		if !hasNL {
			return content
		}
		rest = after
	}
	if rest == "" {
		return content
	}
	return rest
}

// roleForAntigravityBrainSource maps a step's producer onto a message role. An
// unrecognized producer is treated as a system row rather than dropped: the
// step's text is still part of the conversation, and claiming it for the user
// or the model would be a guess.
func roleForAntigravityBrainSource(source string) (RoleType, bool) {
	switch source {
	case "USER_EXPLICIT":
		return RoleUser, false
	case "MODEL":
		return RoleAssistant, false
	default:
		return RoleSystem, true
	}
}

// antigravityBrainTranscriptStep pairs a rendered transcript message with its
// raw step_index from transcript.jsonl so callers can transfer per-step
// generation metadata from SQLite gen_metadata.
type antigravityBrainTranscriptStep struct {
	stepIndex int
	msg       ParsedMessage
}

// collectAntigravityBrainTranscriptSteps renders one step-indexed message per
// logged step, in step order. Consecutive MODEL/GENERIC steps immediately
// following a tool-calling step at step_index == planner.step_index + 1 + j
// are paired as synthetic tool-result carriers so ingest.PairAndFilterContext
// folds each output into its tool call card instead of rendering raw
// timestamp-prefixed assistant bubbles.
func collectAntigravityBrainTranscriptSteps(
	path string,
) ([]antigravityBrainTranscriptStep, error) {
	entries, err := readAntigravityBrainTranscript(path)
	if err != nil {
		return nil, err
	}
	steps := make([]antigravityBrainTranscriptStep, 0, len(entries))
	for i := 0; i < len(entries); i++ {
		entry := entries[i]
		role, isSystem := roleForAntigravityBrainSource(entry.source)
		content := entry.content
		toolCalls := slices.Clone(entry.toolCalls)

		var carriers []antigravityBrainTranscriptStep
		if entry.hasStepIndex && len(toolCalls) > 0 {
			j := i + 1
			for j < len(entries) {
				next := entries[j]
				if !next.hasStepIndex ||
					next.source != "MODEL" ||
					next.stepType != "GENERIC" ||
					len(next.toolCalls) > 0 {
					break
				}
				offset := int(next.stepIndex - entry.stepIndex - 1)
				if offset < 0 || offset >= len(toolCalls) {
					break
				}
				tuid := fmt.Sprintf("brain:%d:%d", entry.stepIndex, offset)
				toolCalls[offset].ToolUseID = tuid
				resultText := stripAntigravityBrainToolResultTimestamps(next.content)
				resJSON, _ := json.Marshal(resultText)
				carriers = append(carriers, antigravityBrainTranscriptStep{
					stepIndex: int(next.stepIndex),
					msg: ParsedMessage{
						Role:      RoleUser,
						Content:   "",
						Timestamp: next.createdAt,
						ToolResults: []ParsedToolResult{{
							ToolUseID:     tuid,
							ContentRaw:    string(resJSON),
							ContentLength: len(resultText),
						}},
						SourceType:    next.stepType,
						SourceSubtype: next.status,
					},
				})
				j++
			}
			i = j - 1
		}

		if content == "" && len(toolCalls) > 0 {
			// A step that only called tools has no prose of its own, so the
			// call headers are the message text, exactly as the trajectory
			// reader renders them.
			headers := make([]string, 0, len(toolCalls))
			for k := range toolCalls {
				header := formatToolHeader(
					toolCalls[k].Category,
					agyToolDetail(
						toolCalls[k].ToolName, toolCalls[k].InputJSON,
					),
				)
				toolCalls[k].Rendering = header
				headers = append(headers, header)
			}
			content = strings.Join(headers, "\n")
		}
		steps = append(steps, antigravityBrainTranscriptStep{
			stepIndex: int(entry.stepIndex),
			msg: ParsedMessage{
				Role:          role,
				IsSystem:      isSystem,
				Content:       content,
				ContentLength: len(content),
				ThinkingText:  entry.thinking,
				HasThinking:   entry.thinking != "",
				ToolCalls:     toolCalls,
				HasToolUse:    len(toolCalls) > 0,
				Timestamp:     entry.createdAt,
				SourceType:    entry.stepType,
				SourceSubtype: entry.status,
			},
		})
		steps = append(steps, carriers...)
	}
	return steps, nil
}

// collectPreferredAntigravityBrainTranscriptSteps reads transcript_full.jsonl
// when present and non-empty within the byte cap, falling back to the compact
// transcript.jsonl otherwise.
func collectPreferredAntigravityBrainTranscriptSteps(
	root, id string,
) ([]antigravityBrainTranscriptStep, error) {
	fullPath := antigravityBrainFullTranscriptPath(root, id)
	fullSteps, fullErr := collectAntigravityBrainTranscriptSteps(fullPath)
	if fullErr == nil && len(fullSteps) > 0 {
		return fullSteps, nil
	}
	if fullErr != nil && !os.IsNotExist(fullErr) && !errors.Is(fullErr, errAntigravityBrainTranscriptTooLarge) {
		return nil, fullErr
	}
	compactSteps, compactErr := collectAntigravityBrainTranscriptSteps(
		antigravityBrainTranscriptPath(root, id),
	)
	if compactErr == nil {
		return compactSteps, nil
	}
	if os.IsNotExist(compactErr) {
		if fullErr == nil {
			return fullSteps, nil
		}
		return nil, fullErr
	}
	return nil, compactErr
}

// collectPreferredAntigravityBrainTranscriptMessages renders messages from the
// preferred brain transcript (transcript_full.jsonl with fallback to
// transcript.jsonl).
func collectPreferredAntigravityBrainTranscriptMessages(
	root, id string,
) ([]ParsedMessage, error) {
	steps, err := collectPreferredAntigravityBrainTranscriptSteps(root, id)
	if err != nil {
		return nil, err
	}
	messages := make([]ParsedMessage, len(steps))
	for i, s := range steps {
		messages[i] = s.msg
	}
	return messages, nil
}

// collectAntigravityBrainTranscriptMessages renders one message per logged
// step, in step order. Ordinals are assigned by the caller's own ordering
// pass when the messages join a database session.
func collectAntigravityBrainTranscriptMessages(path string) ([]ParsedMessage, error) {
	steps, err := collectAntigravityBrainTranscriptSteps(path)
	if err != nil {
		return nil, err
	}
	messages := make([]ParsedMessage, len(steps))
	for i, s := range steps {
		messages[i] = s.msg
	}
	return messages, nil
}

// parseAntigravityBrainTranscriptSession parses a brain transcript that is a
// session in its own right, which is the case for every conversation whose
// own stream is encrypted and has no database beside it.
func parseAntigravityBrainTranscriptSession(
	path, id, project, machine string,
) (*ParsedSession, []ParsedMessage, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, nil, fmt.Errorf("stat %s: %w", path, err)
	}
	messages, err := collectAntigravityBrainTranscriptMessages(path)
	if err != nil {
		return nil, nil, err
	}
	for i := range messages {
		messages[i].Ordinal = i
	}

	var firstMessage string
	var userCount int
	var startedAt, endedAt time.Time
	for _, m := range messages {
		if m.Role == RoleUser && !isAntigravityToolResultCarrier(m) {
			userCount++
			if firstMessage == "" && m.Content != "" {
				firstMessage = truncate(
					strings.ReplaceAll(m.Content, "\n", " "), 300,
				)
			}
		}
		if m.Timestamp.IsZero() {
			continue
		}
		if startedAt.IsZero() || m.Timestamp.Before(startedAt) {
			startedAt = m.Timestamp
		}
		if m.Timestamp.After(endedAt) {
			endedAt = m.Timestamp
		}
	}
	if startedAt.IsZero() {
		startedAt = info.ModTime()
	}
	if endedAt.IsZero() {
		endedAt = info.ModTime()
	}

	sess := &ParsedSession{
		ID:               antigravityIDPrefix + id,
		Project:          project,
		Machine:          machine,
		Agent:            AgentAntigravity,
		FirstMessage:     firstMessage,
		StartedAt:        startedAt,
		EndedAt:          endedAt,
		MessageCount:     len(messages),
		UserMessageCount: userCount,
		File: FileInfo{
			Path:  path,
			Size:  info.Size(),
			Mtime: info.ModTime().UnixNano(),
		},
	}
	accumulateMessageTokenUsage(sess, messages)
	return sess, messages, nil
}
