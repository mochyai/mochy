package shelltool

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/tools/app/toolbase"
)

func FuzzExecArguments(f *testing.F) {
	for _, s := range []string{`{}`, `null`, `{"cmd":"echo hi","tty":true}`, `{"tty":"yes"}`, `{"yield_time_ms":"x"}`, "{"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, args string) {
		err := toolbase.Decode(args, &execArgs{})
		if err == nil {
			return
		}
		_, syntax := errors.AsType[*json.SyntaxError](err)
		_, wrongType := errors.AsType[*json.UnmarshalTypeError](err)
		if !syntax && !wrongType {
			t.Fatalf("untyped argument error: %v", err)
		}
	})
}
