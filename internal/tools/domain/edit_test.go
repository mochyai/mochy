package domain

import (
	"errors"
	"strings"
	"testing"
)

func TestApplyEditMatching(t *testing.T) {
	tests := []struct {
		name, content, old, new string
		all                     bool
		want                    string
	}{
		{"literal old, escaped file", "x = \"caf\\u00e9\"", "caf\u00e9", "caf\u00e9s", false, "x = \"caf\\u00e9s\""},
		{"keeps upper-case hex", "x = \"\\u00E9\"", "\u00e9", "\u00e9\u00e8", false, "x = \"\\u00E9\\u00E8\""},
		{"surrogate pair", "s = \"\\ud83d\\ude00\"", "\U0001F600", "\U0001F600!", false, "s = \"\\ud83d\\ude00!\""},
		{"escaped old, literal file", "name = caf\u00e9", "caf\\u00e9", "caf\\u00e8", false, "name = caf\u00e8"},
		{"curly double quotes", "say \u201chi\u201d now", `say "hi"`, `say "bye"`, false, "say \u201cbye\u201d now"},
		{"curly apostrophe", "it\u2019s fine", "it's", "it's not", false, "it\u2019s not fine"},
		{"replace_all adjacent deletes", "\nfoo\nfoo", "\nfoo", "", true, ""},
		{"crlf kept", "aaa\r\nbbb\r\nccc\r\n", "bbb", "BBB", false, "aaa\r\nBBB\r\nccc\r\n"},
		{"crlf across lines", "aaa\r\nbbb\r\nccc\r\n", "aaa\nbbb", "x\ny", false, "x\r\ny\r\nccc\r\n"},
		{"lf kept", "aaa\nbbb\n", "bbb", "BBB", false, "aaa\nBBB\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ApplyEdit(tt.content, tt.old, tt.new, tt.all)
			if err != nil || got != tt.want {
				t.Fatalf("ApplyEdit = %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}

func TestReplace(t *testing.T) {
	tests := []struct {
		name    string
		content string
		req     EditRequest
		want    string
	}{
		{"all", "x x x", EditRequest{Old: "x", New: "y", All: true}, "y y y"},
		{"all adjacent", "\nfoo\nfoo", EditRequest{Old: "\nfoo", All: true}, ""},
		{"markdown keeps crlf new", "aaa\r\nbbb\r\n", EditRequest{Path: "notes.md", Old: "bbb", New: "BBB\r\nccc"}, "aaa\r\nBBB\r\nccc\r\n"},
		{"code strips trailing space", "a\nb\n", EditRequest{Path: "a.go", Old: "b", New: "c  \nd"}, "a\nc\nd\n"},
		{"markdown keeps trailing space", "a\nb\n", EditRequest{Path: "a.md", Old: "b", New: "c  "}, "a\nc  \n"},
		{"desanitized tag", "<name>x</name>", EditRequest{Old: "<n>x</n>", New: "<n>y</n>"}, "<name>y</name>"},
		{"trailing space only", "a\r\nb\n\r", EditRequest{Path: "a.go", Old: "b", New: "b  "}, "a\r\nb\n\r"},
		{"deletion eats newline", "a\nb\nc\n", EditRequest{Old: "b", New: ""}, "a\nc\n"},
		{"end-of-line substring deletion preserves newline", "foo bar\nbaz\n", EditRequest{Old: " bar", New: ""}, "foo\nbaz\n"},
		{"newline-prefixed deletion preserves trailing newline", "a\nb\n", EditRequest{Old: "\nb", New: ""}, "a\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Replace(tt.content, tt.req)
			if err != nil || got != tt.want {
				t.Fatalf("Replace = %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}

func TestReplaceErrors(t *testing.T) {
	ambiguous := "Not executed: Found 2 matches of the string to replace, but replace_all is false. To replace all occurrences, " +
		"set replace_all to true. To replace only one occurrence, please provide more context to uniquely identify the instance.\nString: a"
	tests := []struct {
		name    string
		content string
		req     EditRequest
		kind    error
		text    string
	}{
		{"noop", "a", EditRequest{Old: "a", New: "a"}, ErrEditNoop, "No changes to make: old_string and new_string are exactly the same."},
		{"ambiguous", "a a", EditRequest{Old: "a", New: "b"}, ErrEditAmbiguous, ambiguous},
		{"not found", "abc", EditRequest{Old: "z", New: "y"}, ErrEditNoMatch, "Not executed: String to replace not found in file.\nString: z"},
		{"empty old", "abc", EditRequest{Old: "", New: "y"}, ErrEditNoMatch, ""},
		{"escaped backslash is not an escape", "x = \"\\\\u00e9\"", EditRequest{Old: "\u00e9", New: "e"}, ErrEditNoMatch, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Replace(tt.content, tt.req)
			if !errors.Is(err, tt.kind) {
				t.Fatalf("err = %v, want %v", err, tt.kind)
			}
			if tt.text != "" && err.Error() != tt.text {
				t.Fatalf("text = %q\nwant %q", err.Error(), tt.text)
			}
		})
	}
	_, err := Replace("x = \"\\\\u00e9\"", EditRequest{Old: "\u00e9", New: "e"})
	if !strings.Contains(err.Error(), "Edit also tried swapping \\uXXXX escapes") {
		t.Fatalf("escape note missing: %q", err)
	}
	var e *EditError
	if _, err := Replace("a a", EditRequest{Old: "a", New: "b"}); !errors.As(err, &e) || e.Matches != 2 {
		t.Fatalf("EditError = %+v", err)
	}
	if !strings.Contains(e.Error(), "uniquely identify the instance.\nString: a") {
		t.Fatalf("ambiguous text: %q", e.Error())
	}
}
