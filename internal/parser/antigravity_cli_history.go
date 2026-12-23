package parser

import (
	"bufio"
	"cmp"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tidwall/gjson"
)

// history.jsonl holds one row per prompt or slash command the CLI read from
// the user, written just before the prompt's step: observed rows precede
// their step by 2 ms to 7 s. A row names its conversation once one exists,
// so the prompt that starts a conversation has no conversationId. A prompt
// that a rewind abandoned keeps its row while its step is overwritten,
// which makes history the only record of rewound prompts.
const (
	// antigravityHistoryClockSkew is how far after its step a row may be
	// dated and still be the step's row.
	antigravityHistoryClockSkew = time.Second
	// antigravityHistoryUntaggedWindow bounds how long before its step an
	// untagged row (a conversation's first prompt) may be.
	antigravityHistoryUntaggedWindow = 30 * time.Second
	// antigravityHistoryTimeMatchWindow pairs a step with a row whose text
	// differs, such as an @-mention the CLI expanded to @[path].
	antigravityHistoryTimeMatchWindow = 10 * time.Second
)

// antigravityHistoryRow is one non-blank history.jsonl row.
type antigravityHistoryRow struct {
	content   string
	timestamp time.Time
	workspace string
	// slash marks a slash command, which runs in the client and never
	// becomes a step.
	slash bool
	// untagged marks a row without a conversationId. It can only claim
	// the conversation's first prompt; it is never added to a transcript.
	untagged bool
}

// collectAntigravityHistoryRows returns the non-blank history.jsonl rows
// tagged with the conversation, in file order. With untagged set it also
// returns the rows that name no conversation, marked untagged.
func collectAntigravityHistoryRows(
	path, id string, untagged bool,
) []antigravityHistoryRow {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []antigravityHistoryRow
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		cid := gjson.GetBytes(line, "conversationId").Str
		if cid != id && (!untagged || cid != "") {
			continue
		}
		display := gjson.GetBytes(line, "display").Str
		if strings.TrimSpace(display) == "" {
			continue
		}
		var ts time.Time
		if ms := gjson.GetBytes(line, "timestamp").Int(); ms != 0 {
			ts = time.UnixMilli(ms)
		}
		out = append(out, antigravityHistoryRow{
			content:   display,
			timestamp: ts,
			workspace: gjson.GetBytes(line, "workspace").Str,
			slash:     gjson.GetBytes(line, "type").Str == "slash_command",
			untagged:  cid == "",
		})
	}
	return out
}

// antigravityUntaggedNudgeRows returns the dated rows without a
// conversationId, as CLI 1.4.7 wrote them, whose text is the runner's
// no-tool-call nudge. They show that a person typed it, once the session's
// workspace is known to match.
func antigravityUntaggedNudgeRows(
	rows []antigravityHistoryRow,
) []antigravityUntaggedNudgeRow {
	var out []antigravityUntaggedNudgeRow
	for _, row := range rows {
		if row.untagged && !row.timestamp.IsZero() &&
			normalizedAntigravityPrompt(row.content) == antigravityCLINoToolCallNudge {
			out = append(out, antigravityUntaggedNudgeRow{
				timestamp: row.timestamp, workspace: row.workspace,
			})
		}
	}
	return out
}

func (r antigravityHistoryRow) message() ParsedMessage {
	return ParsedMessage{
		Role:                    RoleUser,
		Content:                 r.content,
		DialogueText:            antigravityDialogueText(r.content),
		ContentLength:           len(r.content),
		Timestamp:               r.timestamp,
		antigravitySlashCommand: r.slash,
	}
}

// reconcileAntigravityCLIHistory pairs history rows with the prompts of the
// conversation's decoded steps, which the steps table orders and dates
// exactly. msgs are the conversation's own messages, steps their step
// indexes (-1 for none), and exactSteps the steps whose prompt was read
// from user_input.
//
// A row pairs only with a step dated at or after it, closest first: first
// with a step of the same prompt, then with any remaining step within
// antigravityHistoryTimeMatchWindow. A rewind's resend therefore claims its
// step before the abandoned copy it repeats. Pairing rewrites a step's text
// with the row's only when the step's text was guessed. Undated steps whose
// text was guessed pair with the remaining rows in order when both counts
// match; an undated exact prompt pairs only with a row of the same text.
// An undated prompt paired by text takes the row's time only when no later
// message is undated, so sorting by time keeps the turn order.
//
// Unpaired tagged rows are what the steps do not hold. A slash command is
// kept as a message at its time, as Claude Code keeps commands in its
// transcript. A prompt that a recorded rewind can have abandoned, because
// the rewind resumed between the kept steps around the prompt, becomes a
// rewound input, as Claude Code's abandoned prompts do. Any other prompt is
// kept as a message.
func reconcileAntigravityCLIHistory(
	storageID string, fork antigravityCLIFork,
	msgs []ParsedMessage, steps []int, exactSteps map[int]bool,
	rows []antigravityHistoryRow,
) ([]ParsedMessage, []ParsedRewoundInput) {
	stepOf := func(i int) int {
		if i < len(steps) {
			return steps[i]
		}
		return -1
	}
	var prompts []int
	for i, m := range msgs {
		if isAntigravityUserTurn(m) {
			prompts = append(prompts, i)
		}
	}
	pairedRow := make([]bool, len(rows))
	pairedMsg := make(map[int]bool, len(prompts))
	// rowTime holds the row time an undated prompt paired by text may
	// take once every pairing is known.
	rowTime := make(map[int]time.Time)
	pair := func(r, i int, rewrite bool) {
		pairedRow[r] = true
		pairedMsg[i] = true
		row := rows[r]
		if rewrite && !exactSteps[stepOf(i)] {
			msgs[i].Content = row.content
			msgs[i].DialogueText = antigravityDialogueText(row.content)
			msgs[i].ContentLength = len(row.content)
		}
		if msgs[i].Timestamp.IsZero() && !row.timestamp.IsZero() {
			if rewrite {
				msgs[i].Timestamp = row.timestamp
			} else {
				rowTime[i] = row.timestamp
			}
		}
	}

	type candidate struct {
		row, msg int
		gap      time.Duration
	}
	assign := func(cands []candidate, rewrite bool) {
		slices.SortStableFunc(cands, func(a, b candidate) int {
			return cmp.Compare(a.gap, b.gap)
		})
		for _, c := range cands {
			if !pairedRow[c.row] && !pairedMsg[c.msg] {
				pair(c.row, c.msg, rewrite)
			}
		}
	}

	var textCands []candidate
	for r, row := range rows {
		if row.slash {
			continue
		}
		key := normalizedAntigravityPrompt(row.content)
		for _, i := range prompts {
			if normalizedAntigravityPrompt(msgs[i].Content) != key {
				continue
			}
			if gap, ok := antigravityHistoryTextGap(
				row, msgs[i].Timestamp,
			); ok {
				textCands = append(textCands, candidate{r, i, gap})
			}
		}
	}
	assign(textCands, false)

	var timeCands []candidate
	for r, row := range rows {
		if row.slash || row.untagged || pairedRow[r] {
			continue
		}
		for _, i := range prompts {
			if pairedMsg[i] {
				continue
			}
			gap, dated := antigravityHistoryLead(row.timestamp, msgs[i].Timestamp)
			if dated && gap <= antigravityHistoryTimeMatchWindow {
				timeCands = append(timeCands, candidate{r, i, gap})
			}
		}
	}
	assign(timeCands, true)

	// Older payloads decode prompts without a date and often without
	// their text; pair them with the remaining rows in order, as the
	// count-based merge did. A prompt read from user_input is kept as
	// typed, so a row of other text is not its row.
	var undated, restRows []int
	for _, i := range prompts {
		if !pairedMsg[i] && msgs[i].Timestamp.IsZero() &&
			!exactSteps[stepOf(i)] {
			undated = append(undated, i)
		}
	}
	for r, row := range rows {
		if !row.slash && !row.untagged && !pairedRow[r] {
			restRows = append(restRows, r)
		}
	}
	if len(undated) > 0 && len(undated) == len(restRows) {
		for k, i := range undated {
			pair(restRows[k], i, true)
		}
	}
	// Dating a prompt ahead of an undated message would sort it after
	// that message.
	laterDated := true
	for i := len(msgs) - 1; i >= 0; i-- {
		if ts, ok := rowTime[i]; ok && laterDated {
			msgs[i].Timestamp = ts
		}
		laterDated = laterDated && !msgs[i].Timestamp.IsZero()
	}

	return placeAntigravityHistoryLeftovers(
		storageID, fork, msgs, steps, rows, pairedRow,
	)
}

// antigravityHistoryLead returns how long before a step its row was
// written, and false when either is undated or the row is dated after the
// step beyond antigravityHistoryClockSkew.
func antigravityHistoryLead(row, step time.Time) (time.Duration, bool) {
	if row.IsZero() || step.IsZero() {
		return 0, false
	}
	d := step.Sub(row)
	if d < -antigravityHistoryClockSkew {
		return 0, false
	}
	return max(d, 0), true
}

// antigravityHistoryTextGap ranks a row against a step with the same
// prompt. A tagged row may pair with an undated step, ranked after every
// dated match because it cannot be told from a resend; an untagged row
// must be dated within antigravityHistoryUntaggedWindow before the step.
func antigravityHistoryTextGap(
	row antigravityHistoryRow, step time.Time,
) (time.Duration, bool) {
	if gap, dated := antigravityHistoryLead(row.timestamp, step); dated {
		if row.untagged && gap > antigravityHistoryUntaggedWindow {
			return 0, false
		}
		return gap, true
	}
	if row.untagged || (!row.timestamp.IsZero() && !step.IsZero()) {
		// Dated after the step, or an untagged row without a date.
		return 0, false
	}
	return math.MaxInt64, true
}

// placeAntigravityHistoryLeftovers keeps the unpaired tagged rows: slash
// commands and prompts that no recorded rewind can have abandoned as
// messages, and the others as rewound inputs.
func placeAntigravityHistoryLeftovers(
	storageID string, fork antigravityCLIFork,
	msgs []ParsedMessage, steps []int,
	rows []antigravityHistoryRow, pairedRow []bool,
) ([]ParsedMessage, []ParsedRewoundInput) {
	rewound := []ParsedRewoundInput{}
	// kept lists the step messages a rewind could have resumed after, in
	// step order.
	kept := make([]int, 0, len(msgs))
	for i := range msgs {
		if i < len(steps) && steps[i] >= 0 && !isAntigravityToolResultCarrier(msgs[i]) {
			kept = append(kept, i)
		}
	}
	type gapRewound struct {
		rewinds     int
		lastUUID    string
		inputsSoFar int
	}
	gaps := map[int]*gapRewound{}
	seenUUID := map[string]int{}
	for r, row := range rows {
		if pairedRow[r] || row.untagged {
			continue
		}
		if row.slash || row.timestamp.IsZero() {
			msgs = append(msgs, row.message())
			continue
		}
		anchorMsg, rewinds := antigravityRewindGap(
			fork, msgs, steps, kept, row.timestamp,
		)
		if rewinds == 0 {
			msgs = append(msgs, row.message())
			continue
		}
		g := gaps[anchorMsg]
		if g == nil {
			g = &gapRewound{rewinds: rewinds}
			gaps[anchorMsg] = g
		}
		after := ""
		if anchorMsg >= 0 {
			after = msgs[anchorMsg].SourceUUID
		}
		// One rewind across the gap abandoned one branch, so its
		// prompts follow each other; several rewinds leave their
		// prompts as siblings at the kept message.
		if g.rewinds <= 1 && g.inputsSoFar > 0 {
			after = g.lastUUID
		}
		uuid := antigravityCLIRewoundSourceUUID(
			storageID, row.timestamp, seenUUID,
		)
		rewound = append(rewound, ParsedRewoundInput{
			SourceUUID: uuid,
			AfterUUID:  after,
			Timestamp:  row.timestamp,
			Content:    row.content,
		})
		g.lastUUID = uuid
		g.inputsSoFar++
	}
	return msgs, rewound
}

// antigravityRewindGap returns the kept message a prompt dated t followed
// (-1 when none) and how many rewinds resumed from a step between it and
// the next kept message, which is the first one, in step order, dated after
// t. A rewind to step M keeps steps 0..M, and its replacement steps come
// after the prompt it abandoned.
func antigravityRewindGap(
	fork antigravityCLIFork, msgs []ParsedMessage, steps, kept []int,
	t time.Time,
) (int, int) {
	lo, anchorMsg := -1, -1
	if fork.ok() {
		// Before its first own step, a fork follows the copy.
		lo = fork.inheritedThrough
	}
	hi := math.MaxInt
	for _, i := range kept {
		if len(steps) == 0 {
			break // kept indexes steps, so this cannot happen
		}
		if ts := msgs[i].Timestamp; !ts.IsZero() && ts.After(t) {
			hi = steps[i]
			break
		}
		anchorMsg = i
		lo = steps[i]
	}
	rewinds := 0
	for _, m := range fork.rewindSteps {
		if m >= lo && m < hi {
			rewinds++
		}
	}
	return anchorMsg, rewinds
}

// antigravityCLIRewoundSourceUUID identifies a rewound prompt by its
// conversation and history time, which no step identity shares.
func antigravityCLIRewoundSourceUUID(
	storageID string, ts time.Time, seen map[string]int,
) string {
	uuid := strings.ToLower(storageID) + ":prompt:" +
		strconv.FormatInt(ts.UnixMilli(), 10)
	seen[uuid]++
	if n := seen[uuid]; n > 1 {
		uuid += "-" + strconv.Itoa(n)
	}
	return uuid
}

func normalizedAntigravityPrompt(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
