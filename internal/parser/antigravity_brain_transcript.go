package parser

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"math"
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
//	type        string  USER_INPUT, PLANNER_RESPONSE, GENERIC, ...
//	status      string  DONE, ERROR, RUNNING, ...
//	created_at  string  RFC3339
//	content     string  the step's text; absent on some steps
//	thinking    string  the model's reasoning, when it logged any
//	tool_calls  array   [{"name": ..., "args": {...}}]
//
// The output of a tool call is a step of its own. It also has source MODEL,
// but it carries no tool_calls and its type is the tool step (GENERIC on
// current builds). It follows the planner step that made the call, and a
// planner step that makes several calls is followed by one such step per call,
// normally in call order. Such a step is the call's result, not model prose,
// so it becomes a tool result paired with its call. The transcript names no
// call IDs; the conversation's database does, so its IDs pair the two when it
// is readable (see linkAntigravityBrainToolCalls), and the call order does
// otherwise.
//
// This matters because a conversation's own stream, conversations/<uuid>.pb,
// is AES-encrypted: without the key it holds nothing this parser can read,
// while the brain transcript beside it is plaintext and carries the user's
// turns, the model's turns, its reasoning and its tool calls. So the
// transcript is a session source of its own whenever there is no
// conversations/<uuid>.db for the same conversation. When there is one, the
// transcript supplies that session's messages while it covers every step the
// database holds (see antigravityBrainTranscriptCoversDB), and otherwise only
// the content of steps the database lost, such as the output of a cleared tool
// step (see antigravityStepLoadResult.fillFromBrain).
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
func antigravityBrainTranscriptSources(root string) ([]string, error) {
	if root == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(filepath.Join(root, "brain"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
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
	return paths, nil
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

// readPreferredAntigravityBrainTranscript reads transcript_full.jsonl when it
// is present and non-empty within the byte cap, falling back to the compact
// transcript.jsonl otherwise. A conversation without either has no entries.
func readPreferredAntigravityBrainTranscript(
	root, id string,
) ([]antigravityBrainTranscriptEntry, error) {
	entries, err := readAntigravityBrainTranscript(
		antigravityBrainFullTranscriptPath(root, id),
	)
	if err == nil && len(entries) > 0 {
		return entries, nil
	}
	if err != nil && !os.IsNotExist(err) &&
		!errors.Is(err, errAntigravityBrainTranscriptTooLarge) {
		return nil, err
	}
	compact, compactErr := readAntigravityBrainTranscript(
		antigravityBrainTranscriptPath(root, id),
	)
	if !os.IsNotExist(compactErr) {
		return compact, compactErr
	}
	if os.IsNotExist(err) {
		err = nil
	}
	return nil, err
}

// readAntigravityBrainTranscript parses the transcript at path into entries
// ordered by step_index. A line that is not an object, or that carries no
// step fields at all, is skipped; the rest of the file still reads.
//
// The log is append-only, so lines that later ones replace are dropped (see
// dropSupersededAntigravityBrainEntries).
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
		entries = append(entries, entry)
	}
	entries = dropSupersededAntigravityBrainEntries(entries)
	sort.SliceStable(entries, func(i, j int) bool {
		return entries[i].stepIndex < entries[j].stepIndex
	})
	return entries, nil
}

// dropSupersededAntigravityBrainEntries keeps the last line of each step_index
// and drops the branches that rewinds abandoned. entries are in file order. A
// rewind to step M goes on with a prompt logged as step M+1, so a prompt ends
// everything logged before it from its own step on, including steps the new
// branch has not reached or logged nothing for.
func dropSupersededAntigravityBrainEntries(
	entries []antigravityBrainTranscriptEntry,
) []antigravityBrainTranscriptEntry {
	kept := make([]antigravityBrainTranscriptEntry, 0, len(entries))
	logged := make(map[int64]bool, len(entries))
	// resumed is the lowest step of the prompts after the current line.
	resumed := int64(math.MaxInt64)
	for _, entry := range slices.Backward(entries) {
		if entry.hasStepIndex {
			if entry.stepIndex >= resumed || logged[entry.stepIndex] {
				continue
			}
			logged[entry.stepIndex] = true
			if entry.stepType == antigravityBrainUserInputType {
				resumed = entry.stepIndex
			}
		}
		kept = append(kept, entry)
	}
	slices.Reverse(kept)
	return kept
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

// isAntigravityUserTurn reports whether m counts as a user turn. A system row
// is not the user's, and a user message that only carries tool results is a
// transport for a call's output.
func isAntigravityUserTurn(m ParsedMessage) bool {
	return m.Role == RoleUser && !m.IsSystem && len(m.ToolResults) == 0
}

// antigravityBrainTranscriptStep pairs a rendered transcript message with its
// raw step_index from transcript.jsonl so callers can transfer per-step
// generation metadata from SQLite gen_metadata.
type antigravityBrainTranscriptStep struct {
	stepIndex int
	msg       ParsedMessage
}

const (
	// antigravityBrainUserInputType is the type of a prompt.
	antigravityBrainUserInputType = "USER_INPUT"
	// antigravityBrainPlannerResponseType is the type of a model turn, the
	// only MODEL step that is the model's own output rather than a tool's.
	antigravityBrainPlannerResponseType = "PLANNER_RESPONSE"
	// antigravityBrainErrorStatus is the status of a step that failed. The
	// database records CORTEX_STEP_STATUS_ERROR for the same steps.
	antigravityBrainErrorStatus = "ERROR"
)

// isAntigravityBrainToolOutput reports whether entry is the output of a tool
// call rather than a model turn.
func isAntigravityBrainToolOutput(entry antigravityBrainTranscriptEntry) bool {
	return entry.source == "MODEL" &&
		entry.stepType != antigravityBrainPlannerResponseType &&
		len(entry.toolCalls) == 0
}

// antigravityToolOutputText drops the timing lines Antigravity writes ahead of
// a tool's output, sometimes twice, in the brain transcript and in the database
// alike. They repeat the step's timestamps and are not part of what the tool
// returned. Only leading lines whose value is a timestamp are dropped, so
// output that itself starts with such a label keeps it.
func antigravityToolOutputText(content string) string {
	for {
		line, rest, found := strings.Cut(content, "\n")
		if !isAntigravityTimingLine(line) {
			return content
		}
		if !found {
			return ""
		}
		content = rest
	}
}

func isAntigravityTimingLine(line string) bool {
	for _, label := range []string{"Created At: ", "Completed At: "} {
		if value, ok := strings.CutPrefix(line, label); ok {
			_, err := time.Parse(time.RFC3339, strings.TrimSpace(value))
			return err == nil
		}
	}
	return false
}

// renderAntigravityBrainTranscriptSteps renders one step-indexed message per
// logged step, in step order. A tool's output becomes a result-only user
// message that the sync engine pairs with its call and then drops, as for the
// trajectory sidecar. An output with no call to pair with stays a message of
// its own so its text is not lost.
func renderAntigravityBrainTranscriptSteps(
	entries []antigravityBrainTranscriptEntry,
) []antigravityBrainTranscriptStep {
	steps := make([]antigravityBrainTranscriptStep, 0, len(entries))
	callOf := pairAntigravityBrainToolOutputs(entries)
	for i, entry := range entries {
		stepIndex := int(entry.stepIndex)
		isOutput := isAntigravityBrainToolOutput(entry)
		if callID, ok := callOf[i]; ok {
			result := ParsedToolResult{ToolUseID: callID, Source: "tool_result"}
			if entry.status == antigravityBrainErrorStatus {
				result.Status = "errored"
			}
			msg := antigravityToolResultCarrier(
				result,
				antigravityToolOutputText(entry.content),
				entry.createdAt, entry.stepType,
			)
			msg.SourceSubtype = entry.status
			steps = append(steps, antigravityBrainTranscriptStep{
				stepIndex: stepIndex, msg: msg,
			})
			continue
		}
		role, isSystem := roleForAntigravityBrainSource(entry.source)
		content := entry.content
		var dialogue *string
		switch {
		case isOutput:
			content = antigravityToolOutputText(content)
			dialogue = new("")
		case !isSystem:
			dialogue = antigravityDialogueText(content)
		}
		toolCalls := slices.Clone(entry.toolCalls)
		for k := range toolCalls {
			toolCalls[k].ToolUseID = antigravityBrainToolUseID(entry, k)
		}
		if content == "" && len(toolCalls) > 0 {
			// A step that only called tools has no prose of its own, so the
			// call headers are the message text, exactly as the trajectory
			// reader renders them.
			for k := range toolCalls {
				toolCalls[k].Rendering = antigravityToolHeader(toolCalls[k])
			}
			content = antigravityToolHeaders(toolCalls)
		}
		steps = append(steps, antigravityBrainTranscriptStep{
			stepIndex: stepIndex,
			msg: ParsedMessage{
				Role:          role,
				IsSystem:      isSystem,
				Content:       content,
				DialogueText:  dialogue,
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
	}
	return steps
}

// antigravityBrainToolUseID identifies call number k of a model turn, which the
// transcript does not name.
func antigravityBrainToolUseID(
	turn antigravityBrainTranscriptEntry, k int,
) string {
	return fmt.Sprintf("brain:%d:%d", turn.stepIndex, k)
}

// pairAntigravityBrainToolOutputs returns, for the position of each tool output
// that answers a call, that call's ID. The outputs logged between a model turn
// and the next one belong to its calls. When every call logged an output they
// pair in call order. When one is missing, such as a canceled call's, the
// distance from the turn names the call, because call k runs as step
// turn+1+k.
func pairAntigravityBrainToolOutputs(
	entries []antigravityBrainTranscriptEntry,
) map[int]string {
	callOf := make(map[int]string)
	for i, turn := range entries {
		if len(turn.toolCalls) == 0 {
			continue
		}
		var outputs []int
		for j := i + 1; j < len(entries); j++ {
			if isAntigravityBrainToolOutput(entries[j]) {
				outputs = append(outputs, j)
			} else if entries[j].source == "MODEL" {
				break
			}
		}
		taken := make([]bool, len(turn.toolCalls))
		for n, j := range outputs {
			k := n
			if len(outputs) < len(turn.toolCalls) && turn.hasStepIndex && entries[j].hasStepIndex {
				k = int(entries[j].stepIndex - turn.stepIndex - 1)
			}
			if k < 0 || k >= len(taken) || taken[k] {
				k = slices.Index(taken, false)
			}
			if k < 0 {
				break
			}
			taken[k] = true
			callOf[j] = antigravityBrainToolUseID(turn, k)
		}
	}
	return callOf
}

// antigravityBrainStepMessages lists the rendered steps' messages.
func antigravityBrainStepMessages(
	steps []antigravityBrainTranscriptStep,
) []ParsedMessage {
	messages := make([]ParsedMessage, len(steps))
	for i, step := range steps {
		messages[i] = step.msg
	}
	return messages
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
	entries, err := readAntigravityBrainTranscript(path)
	if err != nil {
		return nil, nil, err
	}
	messages := antigravityBrainStepMessages(
		renderAntigravityBrainTranscriptSteps(entries),
	)
	for i := range messages {
		messages[i].Ordinal = i
	}

	var firstMessage string
	var userCount int
	var startedAt, endedAt time.Time
	for _, m := range messages {
		if isAntigravityUserTurn(m) {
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

// antigravityBrainStepIndexes lists the rendered steps' step indexes.
func antigravityBrainStepIndexes(steps []antigravityBrainTranscriptStep) []int {
	indexes := make([]int, len(steps))
	for i, step := range steps {
		indexes[i] = step.stepIndex
	}
	return indexes
}

// dropRewoundAntigravityBrainEntries removes the lines of a branch that a
// rewind abandoned while the log does not yet hold the prompt that replaces it
// (see dropSupersededAntigravityBrainEntries). The steps table holds the
// current branch only, and the producer writes a step there before it logs it,
// so a line past the table's last step that is older than that step is left
// over. A line newer than it is kept.
func dropRewoundAntigravityBrainEntries(
	entries []antigravityBrainTranscriptEntry, dbSteps []antigravityLoadedStep,
) []antigravityBrainTranscriptEntry {
	if len(dbSteps) == 0 {
		return entries
	}
	last := dbSteps[len(dbSteps)-1]
	// The log dates its lines in whole seconds.
	ended := last.createdAt.Truncate(time.Second)
	return slices.DeleteFunc(entries, func(entry antigravityBrainTranscriptEntry) bool {
		return entry.stepIndex > int64(last.idx) &&
			!entry.createdAt.IsZero() && entry.createdAt.Before(ended)
	})
}

// completeAntigravityBrainSteps adds to a rendered brain transcript what only
// the conversation's database records: the text of the error steps the
// conversation owns, and which call each tool output answers.
func completeAntigravityBrainSteps(
	brainSteps []antigravityBrainTranscriptStep,
	dbSteps []antigravityLoadedStep,
	fork antigravityCLIFork,
) []antigravityBrainTranscriptStep {
	brainSteps = fillAntigravityBrainErrorSteps(brainSteps, dbSteps, fork)
	linkAntigravityBrainToolCalls(brainSteps, dbSteps)
	return brainSteps
}

// linkAntigravityBrainToolCalls gives the brain transcript's calls and outputs
// the call IDs the database records. The log names none, so pairing by order
// would give an output to the wrong call if the outputs of calls made together
// were ever logged out of call order. A result also takes the outcome the
// database recorded for it. A turn keeps its provisional pairing unless the
// database names both its calls and the call of every output it logged.
func linkAntigravityBrainToolCalls(
	brainSteps []antigravityBrainTranscriptStep,
	dbSteps []antigravityLoadedStep,
) {
	dbStep := make(map[int]*antigravityLoadedStep, len(dbSteps))
	for i := range dbSteps {
		dbStep[dbSteps[i].idx] = &dbSteps[i]
	}
	outputOf := make(map[string]int)
	for i := range brainSteps {
		for _, result := range brainSteps[i].msg.ToolResults {
			outputOf[result.ToolUseID] = i
		}
	}
	for i := range brainSteps {
		calls := brainSteps[i].msg.ToolCalls
		planner := dbStep[brainSteps[i].stepIndex]
		if len(calls) == 0 || planner == nil || planner.callsRestored ||
			!slices.EqualFunc(calls, planner.msg.ToolCalls, func(a, b ParsedToolCall) bool {
				return a.ToolName == b.ToolName
			}) {
			continue
		}
		known := make(map[string]bool, len(calls))
		for _, call := range planner.msg.ToolCalls {
			known[call.ToolUseID] = true
		}
		type link struct {
			result *ParsedToolResult
			from   *antigravityLoadedStep
		}
		var links []link
		named := true
		for _, call := range calls {
			pos, ok := outputOf[call.ToolUseID]
			if !ok {
				continue
			}
			from := dbStep[brainSteps[pos].stepIndex]
			if from == nil || len(from.msg.ToolResults) != 1 ||
				!known[from.msg.ToolResults[0].ToolUseID] {
				named = false
				break
			}
			links = append(links, link{&brainSteps[pos].msg.ToolResults[0], from})
		}
		if !named {
			continue
		}
		for k := range calls {
			calls[k].ToolUseID = planner.msg.ToolCalls[k].ToolUseID
		}
		for _, l := range links {
			recorded := l.from.msg.ToolResults[0]
			l.result.ToolUseID = recorded.ToolUseID
			l.result.Status = recorded.Status
			if l.result.ContentLength == 0 && !l.from.outputMissing {
				l.result.ContentRaw = recorded.ContentRaw
				l.result.ContentLength = recorded.ContentLength
			}
		}
	}
}

// fillFromBrain fills in, from the brain transcript line with the same
// step_index, content a database step lacks. Antigravity clears old steps'
// content from the database to save context while the transcript keeps it, and
// some step types store tool output in bodies this decoder does not read. Only
// gaps are filled; content the database holds always wins.
func (r *antigravityStepLoadResult) fillFromBrain(
	entries []antigravityBrainTranscriptEntry,
) {
	if len(entries) == 0 {
		return
	}
	byStep := make(map[int]antigravityBrainTranscriptEntry, len(entries))
	for _, entry := range entries {
		byStep[int(entry.stepIndex)] = entry
	}
	for i := range r.steps {
		step := &r.steps[i]
		entry, ok := byStep[step.idx]
		if !ok {
			continue
		}
		switch {
		case step.outputMissing && isAntigravityBrainToolOutput(entry):
			if output := antigravityToolOutputText(entry.content); output != "" {
				setAntigravityToolOutput(&step.msg.ToolResults[0], output)
				step.outputMissing = false
				step.structured = true
			}
		case step.kind == antigravityStepKindPlannerResponse &&
			entry.stepType == antigravityBrainPlannerResponseType:
			step.fillPlannerFromBrain(entry)
		case !step.decoded && entry.source == "SYSTEM" && entry.content != "":
			step.msg.Role = RoleSystem
			step.msg.IsSystem = true
			step.msg.Content = entry.content
			step.msg.ContentLength = len(entry.content)
			step.msg.Timestamp = step.createdAt
			step.msg.SourceType = entry.stepType
			step.decoded = true
			step.structured = true
		}
	}
	r.collectMessages()
}

// fillPlannerFromBrain fills in the thinking and the reply a planner step
// lost. The calls of a cleared step come back from the tool steps that ran
// them (see restoreAntigravityClearedToolCalls), so a step without a message
// whose calls only the transcript lists stays incomplete.
func (s *antigravityLoadedStep) fillPlannerFromBrain(
	entry antigravityBrainTranscriptEntry,
) {
	if entry.content == "" && entry.thinking == "" {
		return
	}
	msg := &s.msg
	if !s.decoded {
		msg.Role = RoleAssistant
		msg.DialogueText = new("")
		msg.Timestamp = s.createdAt
		msg.SourceType = entry.stepType
		s.decoded = true
		s.structured = len(entry.toolCalls) == 0
	}
	if msg.ThinkingText == "" && entry.thinking != "" {
		msg.ThinkingText = entry.thinking
		msg.HasThinking = true
	}
	if entry.content != "" && msg.DialogueText != nil && *msg.DialogueText == "" {
		msg.Content = entry.content
		msg.ContentLength = len(entry.content)
		msg.DialogueText = antigravityDialogueText(entry.content)
		// Calls carry their header only in a turn without prose.
		for i := range msg.ToolCalls {
			msg.ToolCalls[i].Rendering = ""
		}
	}
}
