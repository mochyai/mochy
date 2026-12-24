//go:build darwin || linux

package app_test

import (
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// readThenEdit puts content, reads it and edits it with old and new.
func readThenEdit(t *testing.T, name, content, old, new string) (*session, string, bool) {
	t.Helper()
	s := newSession(t)
	s.put(t, name, content)
	s.call(t, app.ToolReadFile, args("file_path", name, "limit", 1))
	o := s.call(t, app.ToolEditFile, args("file_path", name, "old_string", old, "new_string", new))
	return s, text(o), o.IsError
}

// Ports of TestEditFile_CRLFPreservation and TestEditFile_CRLFNewStringInMarkdown.
func TestEditKeepsCRLF(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, file, content, old, new, want string }{
		{"crlf", "crlf.txt", "aaa\r\nbbb\r\nccc\r\n", "bbb", "BBB", "aaa\r\nBBB\r\nccc\r\n"},
		{"markdown crlf new", "notes.md", "aaa\r\nbbb\r\n", "bbb", "BBB\r\nccc", "aaa\r\nBBB\r\nccc\r\n"},
		{"bom crlf", "bom.txt", "\xEF\xBB\xBFa\r\nb\r\n", "b", "c", "a\r\nc\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, out, isErr := readThenEdit(t, tc.file, tc.content, tc.old, tc.new)
			if isErr || s.content(t, tc.file) != tc.want {
				t.Fatalf("result %q, file %q, want %q", out, s.content(t, tc.file), tc.want)
			}
		})
	}
}

// Ports of TestEditFile_UnicodeEscapeMatching and TestEditFile_UnicodeEscapeNotMatched.
func TestEditUnicodeEscapes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, content, old, new, want string }{
		{"literal old, escaped file", `name = "café"`, "café", "cafés", `name = "cafés"`},
		{"keeps upper-case hex", `x = "é"`, "é", "éè", `x = "éè"`},
		{"escaped old, literal file", "name = café", `café`, `cafè`, "name = cafè"},
		{"surrogate pair", `s = "😀"`, "\U0001F600", "\U0001F600!", `s = "😀!"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, out, isErr := readThenEdit(t, "f", tc.content, tc.old, tc.new)
			if isErr || s.content(t, "f") != tc.want {
				t.Fatalf("result %q, file %q, want %q", out, s.content(t, "f"), tc.want)
			}
		})
	}
	const note = `Edit also tried swapping \\uXXXX escapes` // as the error envelope escapes it
	for name, content := range map[string]string{"escaped backslash": `x = "\\u00e9"`, "absent": "x = \"è\""} {
		t.Run(name, func(t *testing.T) {
			s, out, isErr := readThenEdit(t, "f", content, "é", "e")
			if !isErr || !strings.Contains(out, note) || s.content(t, "f") != content {
				t.Fatalf("result %q, file %q", out, s.content(t, "f"))
			}
		})
	}
}

// Ports of TestEditFile_StringNotFound, TestEditFile_BinaryFile and
// TestEditFile_ClaudeCodeWording, compared whole.
func TestEditOldWording(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	s.put(t, "f", "a a")
	s.put(t, "bin.dat", "hello\x00world")
	s.put(t, "u16.txt", "\xFF\xFEh\x00")
	s.put(t, "big.txt", strings.Repeat("z", 16<<20+1))
	for _, f := range []string{"f", "bin.dat", "u16.txt"} {
		s.call(t, app.ToolReadFile, args("file_path", f, "limit", 1))
	}
	cwd := s.path(t, ".")
	for _, tc := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"same", args("file_path", "f", "old_string", "a", "new_string", "a"), "No changes to make: old_string and new_string are exactly the same."},
		{"exists", args("file_path", "f", "old_string", "", "new_string", "b"), "Cannot create new file - file already exists."},
		{"ambiguous", args("file_path", "f", "old_string", "a", "new_string", "b"), "Not executed: Found 2 matches of the string to replace, " +
			"but replace_all is false. To replace all occurrences, set replace_all to true. To replace only one occurrence, please " +
			"provide more context to uniquely identify the instance.\nString: a"},
		{"not found", args("file_path", "f", "old_string", "zz", "new_string", "y"), "Not executed: String to replace not found in file.\nString: zz"},
		{"binary", args("file_path", "bin.dat", "old_string", "hello", "new_string", "bye"), "binary file detected: bin.dat. Use exec_command with sed to edit"},
		{"utf-16", args("file_path", "u16.txt", "old_string", "h", "new_string", "i"),
			"file appears to be UTF-16LE encoded: u16.txt. Editing UTF-16 files is not supported"},
		{"missing", args("file_path", "nope.txt", "old_string", "a", "new_string", "b"),
			"File does not exist. Note: your current working directory is " + cwd + "."},
		{"directory", args("file_path", ".", "old_string", "a", "new_string", "b"), ". is a directory, not a file"},
		{"too large", args("file_path", "big.txt", "old_string", "z", "new_string", "y"),
			"File is too large to edit (16.0MB). Maximum editable file size is 16.0MB."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := s.call(t, app.ToolEditFile, tc.args)
			if want := errText(tc.want); !o.IsError || text(o) != want {
				t.Fatalf("got %q, want %q", text(o), want)
			}
		})
	}
	if s.content(t, "f") != "a a" || s.content(t, "bin.dat") != "hello\x00world" {
		t.Fatal("a refused edit wrote")
	}
}

// An empty old_string creates a missing file, or fills an empty one; the
// success texts are the old ones.
func TestEditCreateAndSuccessText(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	wantExact(t, s.call(t, app.ToolEditFile, args("file_path", "d/new.txt", "old_string", "", "new_string", "x x\n")), false,
		"The file d/new.txt has been updated successfully."+domain.FileStateCurrent)
	wantExact(t, s.call(t, app.ToolEditFile, args("file_path", "d/new.txt", "old_string", "x", "new_string", "y", "replace_all", true)), false,
		"The file d/new.txt has been updated. All occurrences were successfully replaced."+domain.FileStateCurrent)
	wantExact(t, s.call(t, app.ToolEditFile, args("file_path", "d/new.txt", "old_string", "y y", "new_string", "y y  ")), false,
		"No changes: d/new.txt already has the requested content.")
	if got := s.content(t, "d/new.txt"); got != "y y\n" {
		t.Fatalf("file %q", got)
	}
	s.put(t, "blank.txt", "\n")
	s.call(t, app.ToolReadFile, args("file_path", "blank.txt"))
	wantText(t, s.call(t, app.ToolEditFile, args("file_path", "blank.txt", "old_string", "", "new_string", "z")), false, "updated successfully")
	if got := s.content(t, "blank.txt"); got != "z" {
		t.Fatalf("blank file %q", got)
	}
}

// Ports of write_file_test.go: the three result texts, LF for a new file,
// CRLF kept for an existing CRLF file, unchanged ignoring line endings.
func TestWriteResults(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	wantExact(t, s.call(t, app.ToolWriteFile, args("file_path", "sub/new.txt", "content", "a\r\nb\n")), false,
		"File created successfully at: sub/new.txt"+domain.FileStateCurrent)
	if got := s.content(t, "sub/new.txt"); got != "a\nb\n" {
		t.Fatalf("created %q", got)
	}
	s.put(t, "crlf.txt", "one\r\ntwo\r\n")
	s.call(t, app.ToolReadFile, args("file_path", "crlf.txt"))
	wantExact(t, s.call(t, app.ToolWriteFile, args("file_path", "crlf.txt", "content", "one\ntwo\n")), false,
		"No changes: crlf.txt already has the requested content.")
	wantExact(t, s.call(t, app.ToolWriteFile, args("file_path", "crlf.txt", "content", "one\nthree\n")), false,
		"The file crlf.txt has been updated successfully."+domain.FileStateCurrent)
	if got := s.content(t, "crlf.txt"); got != "one\r\nthree\r\n" {
		t.Fatalf("updated %q", got)
	}
	wantExact(t, s.call(t, app.ToolWriteFile, args("file_path", "sub", "content", "x")), true, errText("sub is a directory, not a file"))
	wantExact(t, s.call(t, app.ToolWriteFile, args("content", "x")), true, errText("file_path is required"))
}

func wantExact(t *testing.T, o toolrt.Outcome, isError bool, want string) {
	t.Helper()
	if o.IsError != isError || text(o) != want {
		t.Fatalf("got %q (IsError %v), want %q (IsError %v)", text(o), o.IsError, want, isError)
	}
}

// Re-running an Edit whose new_string still contains old_string would apply
// the replacement a second time, so Edit declares Idempotent == No to forbid
// takeover replay.
func TestEditDeclaresNonIdempotentForReplay(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	_, traits := s.e.cat.Select(owner, allGroups)
	if got := traits[app.ToolEditFile]; got.Idempotent != tool.No {
		t.Fatalf("Edit Idempotent = %v, want No", got.Idempotent)
	}
}
