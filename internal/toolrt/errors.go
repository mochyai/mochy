package toolrt

import (
	"encoding/json"
	"errors"

	"github.com/mochyai/mochy/internal/llm"
)

// ErrorText is the result the model reads, and clients recognise as a failure,
// for a tool call that err ended: {"error": msg}. msg is the whole chain's
// text, so recovery hints the tool added survive; when the innermost error's
// text is one JSON-quoted string (a parser's error) it is that string decoded
// instead.
func ErrorText(err error) string {
	msg := err.Error()
	root := err
	for inner := errors.Unwrap(root); inner != nil; inner = errors.Unwrap(root) {
		root = inner
	}
	var unquoted string
	if raw := root.Error(); len(raw) >= 2 && raw[0] == '"' && raw[len(raw)-1] == '"' &&
		json.Unmarshal([]byte(raw), &unquoted) == nil {
		msg = unquoted
	}
	b, _ := json.Marshal(map[string]string{"error": msg}) // a string map always marshals
	return string(b)
}

// MessageFailure is the negative counterpart of a SendMessage receipt.
func MessageFailure(err error) string {
	b, _ := json.Marshal(map[string]any{"success": false, "error": err.Error()}) // fixed primitives; always marshals
	return string(b)
}

// ErrorOutcome is the error result of a call that err ended: ErrorText as
// its text, err as the error that decides how its execution ends. Every
// producer of a result from an error builds it here.
func ErrorOutcome(err error) Outcome {
	return Outcome{Result: &llm.ToolResult{Parts: []llm.ToolOutputPart{{Type: llm.ToolPartTypeText, Text: ErrorText(err)}}},
		IsError: true, Err: err}
}
