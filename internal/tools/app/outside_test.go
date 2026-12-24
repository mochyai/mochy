//go:build darwin || linux

package app_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/tools/app"
)

// The old client used an absolute path as given and let the OS follow
// symlinks (910e189 cmd/mochy/ops.go:454-465): Read, Write and Edit reach
// files outside the working directory.
func TestFileToolsOutsideRoot(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	dir := t.TempDir()
	abs := filepath.Join(dir, "notes", "a.txt")
	o := s.call(t, app.ToolWriteFile, args("file_path", abs, "content", "outside\n"))
	if o.IsError || !strings.Contains(text(o), filepath.ToSlash(abs)) {
		t.Fatalf("Write outside: %q", text(o))
	}
	o = s.call(t, app.ToolReadFile, args("file_path", abs))
	if o.IsError || !strings.Contains(text(o), "1\toutside") {
		t.Fatalf("Read outside: %q", text(o))
	}
	if err := os.Symlink(filepath.Join(dir, "notes"), s.path(t, "linked")); err != nil {
		t.Fatal(err)
	}
	s.call(t, app.ToolReadFile, args("file_path", "linked/a.txt"))
	o = s.call(t, app.ToolEditFile, args("file_path", "linked/a.txt", "old_string", "outside", "new_string", "edited"))
	if o.IsError {
		t.Fatalf("Edit through a symlink leaving the root: %q", text(o))
	}
	if b, _ := os.ReadFile(abs); string(b) != "edited\n" {
		t.Fatalf("target = %q", b)
	}
	if fi, err := os.Lstat(s.path(t, "linked")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the edit replaced the symlink")
	}
}

// The old Read only looked for NUL in the first 512 bytes (910e189
// internal/tools/read_file.go:132-138): a UTF-16LE file without NUL reads.
func TestReadUTF16WithoutNUL(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	s.put(t, "zh.txt", "\xFF\xFE\x2D\x4E\x87\x65")
	if o := s.call(t, app.ToolReadFile, args("file_path", "zh.txt")); o.IsError {
		t.Fatalf("Read: %q", text(o))
	}
	s.put(t, "en.txt", "\xFF\xFEa\x00")
	if o := s.call(t, app.ToolReadFile, args("file_path", "en.txt")); !o.IsError || !strings.Contains(text(o), "binary") {
		t.Fatalf("Read of UTF-16 with NUL: %q", text(o))
	}
}
