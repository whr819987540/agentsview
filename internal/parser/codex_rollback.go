package parser

import (
	"context"
	"io"
	"strings"

	"github.com/tidwall/gjson"
)

// codexThreadRolledBackEvent is the event Codex writes when the user
// rewinds a thread: it drops the last num_turns user turns, and
// everything those turns produced, from the visible thread. The records
// stay in the rollout file, so a decode that replays the file verbatim
// would resurrect turns the user removed.
const codexThreadRolledBackEvent = "thread_rolled_back"

// codexRolledBackLines pre-scans decoded rollout bytes and reports which
// records thread_rolled_back events removed from the visible thread.
// Ordinals are 0-based and counted over valid JSON lines only, which is
// how every decoder walks the file, so the returned set can be applied by
// line position during the decode. r must yield the same decoded bytes
// the decode reads: for a compressed rollout that is the decompressed
// JSONL, never the .jsonl.zst bytes on disk.
//
// The scan exists because the decoder's sink is append-only: it cannot
// un-emit a message once a later line turns out to have cancelled it.
// Resolving rollbacks up front keeps the streaming decode single-pass
// and makes the suppression identical for the collecting sink.
//
// The second return value reports whether the file contains any
// rollback at all, which the full parse uses to refuse a checkpoint. An
// append then rebuilds its state from the records before it.
func codexRolledBackLines(
	ctx context.Context, r io.Reader,
) (map[int]struct{}, bool, error) {
	lr := newLineReaderContext(ctx, r, maxLineSize)
	defer releaseLineReader(lr)
	scan := codexRollbackScan{
		turns: make(map[string]codexTurnPrompts), delivery: codexNoPrompt,
	}
	for {
		line, ok := lr.next()
		if !ok {
			break
		}
		if gjson.Valid(line) {
			scan.observe(line)
		}
	}
	if err := lr.Err(); err != nil {
		return nil, false, err
	}
	if len(scan.rollbacks) == 0 {
		return nil, false, nil
	}
	return scan.removed(), true, nil
}

// codexNoPrompt marks a record that belongs to no prompt.
const codexNoPrompt = -1

// codexRollbackScan assigns every record to the prompt that produced it, so
// a rollback can remove a prompt together with its records. It follows the
// rules Codex applies to its own files: num_turns counts prompts, and the
// text Codex injects as user messages is not one. Sources are listed under
// "In-file rollbacks" in docs/internal/session-format-sources.md.
type codexRollbackScan struct {
	// owners holds the prompt each record belongs to, by record ordinal.
	owners []int32
	// dead reports, by prompt, whether a rollback removed it.
	dead []bool
	// live lists the prompts still in the thread, oldest first.
	live []int32
	// rollbacks holds the ordinals of the rollback events.
	rollbacks []int

	// turns maps a turn ID to its prompts. A turn has more than one when the
	// user adds to it while it runs.
	turns      map[string]codexTurnPrompts
	turnID     string
	turnActive bool

	// turnRecords are the records of the running turn that came before its
	// first prompt, and context the injected messages since the last record
	// of another kind. Both go to the next prompt.
	turnRecords []int
	context     []int
	// delivery is the prompt that inter-agent metadata opened for the
	// message right after it, or codexNoPrompt.
	delivery int32
}

type codexTurnPrompts struct{ first, last int32 }

func (s *codexRollbackScan) observe(line string) {
	record := len(s.owners)
	owner := int32(codexNoPrompt)
	if len(s.live) > 0 {
		owner = s.live[len(s.live)-1]
	}
	s.owners = append(s.owners, owner)
	delivery := s.delivery
	s.delivery = codexNoPrompt

	payload := gjson.Get(line, "payload")
	switch gjson.Get(line, "type").Str {
	case codexTypeSessionMeta:
		s.owners[record] = codexNoPrompt
	case codexTypeResponseItem:
		switch {
		case delivery != codexNoPrompt && payload.Get("type").Str == "agent_message":
			s.owners[record] = delivery
		case isCodexPrompt(payload):
			s.startPrompt(record)
		case isCodexInjectedMessage(payload):
			s.context = append(s.context, record)
		default:
			s.context = s.context[:0]
		}
	case "inter_agent_communication":
		s.startPrompt(record)
	case "inter_agent_communication_metadata":
		s.delivery = s.startPrompt(record)
	case codexTypeTurnContext:
		if s.turnActive && !s.turnPrompted() {
			s.turnRecords = append(s.turnRecords, record)
		}
	case codexTypeCompacted:
		s.owners[record] = codexNoPrompt
		if s.turnActive && s.turnPrompted() {
			s.owners[record] = s.turns[s.turnID].last
		}
	case codexTypeTokenUsageRecord:
		s.assignToTurn(record, payload.Get("turn_id").Str)
	case codexTypeEventMsg:
		s.observeEvent(record, payload)
	}
}

func (s *codexRollbackScan) observeEvent(record int, payload gjson.Result) {
	turnID := payload.Get("turn_id").Str
	switch payload.Get("type").Str {
	case codexThreadRolledBackEvent:
		s.rollBack(record, int(payload.Get("num_turns").Int()))
	case "task_started", "turn_started":
		s.turnID, s.turnActive = strings.Clone(turnID), true
		delete(s.turns, turnID)
		s.turnRecords = append(s.turnRecords[:0], record)
	case "task_complete", "turn_complete", "turn_aborted":
		// The end of a turn stays for as long as its start does: a rollback
		// of a later prompt in the turn leaves a finished turn behind.
		if turn, ok := s.turns[turnID]; ok {
			s.owners[record] = turn.first
		} else {
			s.assignToTurn(record, turnID)
		}
		if turnID == s.turnID {
			s.turnActive = false
			s.turnRecords = s.turnRecords[:0]
		}
	case "thread_settings_applied":
		if payload.Get("thread_id").Str != "" {
			s.owners[record] = codexNoPrompt
			return
		}
		s.assignToTurn(record, turnID)
	default:
		s.assignToTurn(record, turnID)
	}
}

// startPrompt opens a prompt at record and gives it the records that led up
// to it. The context ahead of the thread's first prompt outlives it.
func (s *codexRollbackScan) startPrompt(record int) int32 {
	prompt := int32(len(s.dead))
	s.dead = append(s.dead, false)
	if len(s.live) > 0 {
		for _, i := range s.context {
			s.owners[i] = prompt
		}
	}
	for _, i := range s.turnRecords {
		s.owners[i] = prompt
	}
	s.context, s.turnRecords = s.context[:0], s.turnRecords[:0]
	s.owners[record] = prompt
	s.live = append(s.live, prompt)
	if s.turnActive {
		turn, ok := s.turns[s.turnID]
		if !ok {
			turn.first = prompt
		}
		turn.last = prompt
		s.turns[s.turnID] = turn
	}
	return prompt
}

func (s *codexRollbackScan) turnPrompted() bool {
	_, ok := s.turns[s.turnID]
	return ok
}

// assignToTurn gives a record to the turn it names, which can be older than
// the newest one: work an earlier turn started can finish late.
func (s *codexRollbackScan) assignToTurn(record int, turnID string) {
	if turn, ok := s.turns[turnID]; ok && turnID != "" {
		s.owners[record] = turn.last
	} else if s.turnActive && !s.turnPrompted() {
		s.turnRecords = append(s.turnRecords, record)
	}
}

func (s *codexRollbackScan) rollBack(record, prompts int) {
	s.rollbacks = append(s.rollbacks, record)
	keep := max(len(s.live)-max(prompts, 0), 0)
	for _, prompt := range s.live[keep:] {
		s.dead[prompt] = true
	}
	s.live = s.live[:keep]
	if prompts > 0 {
		s.turnActive = false
		s.turnRecords, s.context = s.turnRecords[:0], s.context[:0]
	}
}

// removed returns the ordinals of the records that rollbacks took out of the
// thread, including the rollback events themselves.
func (s *codexRollbackScan) removed() map[int]struct{} {
	removed := make(map[int]struct{})
	for record, prompt := range s.owners {
		if prompt != codexNoPrompt && s.dead[prompt] {
			removed[record] = struct{}{}
		}
	}
	for _, record := range s.rollbacks {
		removed[record] = struct{}{}
	}
	return removed
}

// isCodexPrompt reports whether a response item starts a turn as num_turns
// counts them: a message the user wrote or one that another agent sent.
func isCodexPrompt(payload gjson.Result) bool {
	if payload.Get("type").Str == "agent_message" {
		return true
	}
	switch payload.Get("role").Str {
	case "user":
		return !isCodexInjectedMessage(payload)
	case "assistant":
		content := payload.Get("content").Array()
		if len(content) != 1 {
			return false
		}
		text := content[0].Get("text").Str
		if !strings.HasPrefix(strings.TrimSpace(text), "{") || !gjson.Valid(text) {
			return false
		}
		sent := gjson.Parse(text)
		return sent.Get("author").Type == gjson.String &&
			sent.Get("recipient").Type == gjson.String &&
			sent.Get("content").Type == gjson.String &&
			sent.Get("trigger_turn").IsBool()
	}
	return false
}

// isCodexInjectedMessage reports whether Codex added a message to the model's
// context by itself. One injected block marks the whole message.
func isCodexInjectedMessage(payload gjson.Result) bool {
	switch payload.Get("role").Str {
	case "developer":
		return true
	case "user":
		injected := false
		payload.Get("content").ForEach(func(_, block gjson.Result) bool {
			injected = block.Get("type").Str == "input_text" &&
				isCodexInjectedText(block.Get("text").Str)
			return !injected
		})
		return injected
	}
	return false
}

// codexInjectedEnvelopes are the opening and closing texts of the context
// that Codex records as user messages.
var codexInjectedEnvelopes = [][2]string{
	{"# AGENTS.md instructions", "</INSTRUCTIONS>"},
	{"<user_instructions>", "</user_instructions>"},
	{"<environment_context>", "</environment_context>"},
	{"<skill>", "</skill>"},
	{"<user_shell_command>", "</user_shell_command>"},
	{"<turn_aborted>", "</turn_aborted>"},
	{"<subagent_notification>", "</subagent_notification>"},
	{"<recommended_plugins>", "</recommended_plugins>"},
	{"<goal_context>", "</goal_context>"},
	{"<codex_internal_context", "</codex_internal_context>"},
	{"<hook_prompt ", "</hook_prompt>"},
}

func isCodexInjectedText(text string) bool {
	text = strings.TrimSpace(text)
	for _, envelope := range codexInjectedEnvelopes {
		if strings.HasPrefix(text, envelope[0]) && strings.HasSuffix(text, envelope[1]) {
			return true
		}
	}
	if rest, ok := strings.CutPrefix(text, "<external_"); ok {
		key, _, closed := strings.Cut(rest, ">")
		return closed && strings.HasSuffix(text, "</external_"+key+">")
	}
	return strings.HasPrefix(text, "Warning: The maximum number of unified exec processes you can keep open is") ||
		strings.HasPrefix(text, "Warning: Your account was flagged for potentially high-risk cyber activity") ||
		strings.HasPrefix(text, "Warning: apply_patch was requested via ") &&
			strings.HasSuffix(text, "Use the apply_patch tool instead of exec_command.")
}
