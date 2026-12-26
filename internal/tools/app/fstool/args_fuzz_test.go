package fstool

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/tools/app/toolbase"
	"github.com/mochyai/mochy/internal/tools/domain"
)

func FuzzFileArguments(f *testing.F) {
	for _, s := range []string{`{}`, `null`, `{"file_path":"a","offset":1}`, `{"old_string":"a","new_string":"b"}`, `{"content":"text"}`, "{"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, args string) {
		for _, target := range []any{&domain.ReadArgs{}, &editArgs{}, &writeArgs{}} {
			err := toolbase.Decode(args, target)
			if err == nil {
				continue
			}
			_, syntax := errors.AsType[*json.SyntaxError](err)
			_, wrongType := errors.AsType[*json.UnmarshalTypeError](err)
			if !syntax && !wrongType {
				t.Fatalf("untyped argument error: %v", err)
			}
		}
	})
}
