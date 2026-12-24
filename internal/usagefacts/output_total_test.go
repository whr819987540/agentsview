package usagefacts

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestOutputTotalCountsEachResponseAtItsLargestRecord(t *testing.T) {
	t.Parallel()
	const model = "claude-opus-4-1"
	var total OutputTotal
	for _, step := range []struct {
		name     string
		response ClaudeResponse
		tokens   int
		want     int
	}{
		{"first record", NewClaudeResponse("m1", "q1", model, true), 5, 5},
		{"larger record", NewClaudeResponse("m1", "q1", model, true), 900, 900},
		{"smaller record", NewClaudeResponse("m1", "q1", model, true), 5, 900},
		{"other request", NewClaudeResponse("m1", "q2", model, true), 40, 940},
		{"no request ID", NewClaudeResponse("m1", "", model, true), 7, 947},
		{"no message ID", NewClaudeResponse("", "q1", model, true), 3, 950},
		{"no message ID again", NewClaudeResponse("", "q1", model, true), 3, 953},
		{"no model", NewClaudeResponse("m1", "q1", "", true), 2, 955},
		{"no usage", NewClaudeResponse("m1", "q1", model, false), 2, 957},
	} {
		total.Add(step.response, step.tokens)
		assert.Equal(t, step.want, total.Total(), step.name)
	}
}
