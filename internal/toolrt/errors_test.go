package toolrt_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/toolrt"
)

// The result of a failed call is the envelope {"error": msg}, byte for byte.
func TestErrorText(t *testing.T) {
	// A parser's error whose text is itself a JSON-quoted string, built
	// here so the test does not depend on a parser.
	const parsed = `Syntax error, the input json is empty: Src:"", Msg:"invalid chars", path C:\tmp`
	quoted, err := json.Marshal(parsed)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"plain", errors.New("pattern is required"), `{"error":"pattern is required"}`},
		{"wrapped chain keeps every context",
			fmt.Errorf("Write not confirmed for /workspace/f; use Read to verify before retrying: %w", errors.New("connection lost")),
			`{"error":"Write not confirmed for /workspace/f; use Read to verify before retrying: connection lost"}`},
		{"joined errors", errors.Join(errors.New("could not confirm the process stopped"), context.DeadlineExceeded),
			`{"error":"could not confirm the process stopped\ncontext deadline exceeded"}`},
		{"JSON-quoted innermost error is decoded once",
			fmt.Errorf("tool failed: %w", fmt.Errorf("decode input: %w", errors.New(string(quoted)))),
			`{"error":"Syntax error, the input json is empty: Src:\"\", Msg:\"invalid chars\", path C:\\tmp"}`},
		{"quotes inside a message stay", errors.New(`invalid value "session"`), `{"error":"invalid value \"session\""}`},
		{"null stays", errors.New("null"), `{"error":"null"}`},
		{"a lone quote stays", errors.New(`"`), `{"error":"\""}`},
		{"empty", errors.New(""), `{"error":""}`},
		{"markup is escaped as json.Marshal does", errors.New("<a> & b"), `{"error":"\u003ca\u003e \u0026 b"}`},
		{"other wrappers stay",
			fmt.Errorf("[LocalFunc] failed to unmarshal arguments, toolName=Glob, err=%w", errors.New("bad json")),
			`{"error":"[LocalFunc] failed to unmarshal arguments, toolName=Glob, err=bad json"}`},
		{"an invoke line that wraps nothing stays",
			errors.New("[LocalFunc] failed to invoke tool, toolName=Glob, err=boom"),
			`{"error":"[LocalFunc] failed to invoke tool, toolName=Glob, err=boom"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := toolrt.ErrorText(tc.err); got != tc.want {
				t.Fatalf("ErrorText = %s, want %s", got, tc.want)
			}
		})
	}
}

// ErrorOutcome is an error result with ErrorText as its only text part and
// err kept whole, so how the execution ends is read from it.
func TestErrorOutcome(t *testing.T) {
	err := fmt.Errorf("fetch: %w", context.DeadlineExceeded)
	o := toolrt.ErrorOutcome(err)
	if !o.IsError || !errors.Is(o.Err, context.DeadlineExceeded) || o.Failed || o.Deferred != nil {
		t.Fatalf("outcome %+v", o)
	}
	if o.Result == nil || len(o.Result.Parts) != 1 || o.Result.Parts[0].Type != llm.ToolPartTypeText ||
		o.Result.Parts[0].Text != `{"error":"fetch: context deadline exceeded"}` {
		t.Fatalf("result %+v", o.Result)
	}
}
