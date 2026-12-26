package toolrt

import (
	"encoding/json"
	"errors"
	"regexp"

	"github.com/cloudwego/eino/schema"
)

// einoInvokeWrap is the line eino's inferred tools put around the tool's
// own error; it names only the framework and the tool.
var einoInvokeWrap = regexp.MustCompile(`^\[(Enhanced)?LocalFunc\] failed to invoke tool, toolName=[^,]*, err=`)

// ErrorText is the result the model reads, and the old client recognises
// as a failure, for a tool call that err ended: {"error": msg}. msg is the
// whole chain's text, so recovery hints the tool added survive, without
// eino's invoke line; when the innermost error's text is one JSON-quoted
// string (a parser's error) it is that string decoded instead.
func ErrorText(err error) string {
	if inner := errors.Unwrap(err); inner != nil && einoInvokeWrap.MatchString(err.Error()) {
		err = inner
	}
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
	return Outcome{Result: &schema.ToolResult{Parts: []schema.ToolOutputPart{{Type: schema.ToolPartTypeText, Text: ErrorText(err)}}},
		IsError: true, Err: err}
}
