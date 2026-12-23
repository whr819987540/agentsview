package usagefacts

// OutputTotal adds up the output tokens of one session's messages.
//
// Claude Code splits an API response into several records, and every record
// repeats the usage of the whole response. Records that sit apart in the
// transcript, such as parallel tool calls with their results in between, stay
// separate messages. OutputTotal counts each response once, at its largest
// record, which is the record that usage reports keep. A message without a
// response always counts.
//
// The zero value is an empty total.
type OutputTotal struct {
	total     int
	responses map[ClaudeResponse]int
}

// ClaudeResponse identifies the API response a message belongs to.
type ClaudeResponse struct {
	MessageID, RequestID string
}

// NewClaudeResponse returns the response a message counts under. Usage reports
// read only messages that carry usage from a named model, so every other
// message counts on its own and gets the zero value.
func NewClaudeResponse(messageID, requestID, model string, hasUsage bool) ClaudeResponse {
	if messageID == "" || !hasUsage || model == "" || model == "<synthetic>" {
		return ClaudeResponse{}
	}
	return ClaudeResponse{MessageID: messageID, RequestID: requestID}
}

// Add counts one message's output tokens.
func (t *OutputTotal) Add(response ClaudeResponse, tokens int) {
	if response.MessageID == "" {
		t.total += tokens
		return
	}
	counted, seen := t.responses[response]
	if seen && tokens <= counted {
		return
	}
	if t.responses == nil {
		t.responses = make(map[ClaudeResponse]int)
	}
	t.responses[response] = tokens
	t.total += tokens - counted
}

// Total returns the tokens counted so far.
func (t *OutputTotal) Total() int { return t.total }

// SessionOutputTokens returns a session's output tokens with each Claude
// response counted once. stored is the session's saved total. rows is the
// output of all its usage rows, and duplicates is the part of rows that
// repeats another row's response.
//
// Older parsers saved totals that count every row. An archive keeps such a
// total until the session is parsed again, and a replica keeps it until the
// session is pushed again. A saved total that covers every row is one of them.
func SessionOutputTokens(stored, rows, duplicates int) int {
	if stored < rows {
		return stored
	}
	return stored - duplicates
}
