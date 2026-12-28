package wails

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func entries(dir string) map[string]bool {
	got, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	names := make(map[string]bool, len(got))
	for _, e := range got {
		names[e.Name()] = true
	}
	return names
}

// saveString saves body and reports the name the file got.
func saveString(t *testing.T, dir, name, body string) string {
	t.Helper()
	before := entries(dir)
	if err := saveIn(dir, name, strings.NewReader(body)); err != nil {
		t.Fatalf("saveIn(%q): %v", name, err)
	}
	for got := range entries(dir) {
		if !before[got] {
			b, err := os.ReadFile(filepath.Join(dir, got))
			if err != nil || string(b) != body {
				t.Fatalf("file %q = %q, %v; want %q", got, b, err, body)
			}
			return got
		}
	}
	t.Fatalf("saveIn(%q) created no file", name)
	return ""
}

// A file keeps its name; a taken one is numbered before its extension, and
// nothing already there is overwritten.
func TestSaveInNumbersTakenNames(t *testing.T) {
	dir := t.TempDir()
	for i, want := range []string{"report.pdf", "report (1).pdf", "report (2).pdf"} {
		if got := saveString(t, dir, "report.pdf", strings.Repeat("x", i+1)); got != want {
			t.Fatalf("save %d = %q; want %q", i, got, want)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "report.pdf")); string(b) != "x" {
		t.Fatalf("first file overwritten: %q", b)
	}
	if got := saveString(t, dir, "notes", "a"); got != "notes" {
		t.Fatalf("no extension = %q", got)
	}
	if got := saveString(t, dir, "notes", "b"); got != "notes (1)" {
		t.Fatalf("no extension, taken = %q", got)
	}
}

// Whatever the name says, the file lands in dir, visible, with a name.
func TestSaveInKeepsTheFileInDir(t *testing.T) {
	for _, tc := range []struct{ name, want string }{
		{"../../etc/passwd", "passwd"},
		{`..\..\boot.ini`, "boot.ini"},
		{"/abs/path/a.png", "a.png"},
		{".hidden", "hidden"},
		{"..", "download"},
		{"", "download"},
		{"  spaced.txt  ", "spaced.txt"},
		{"a\x00b\nc.txt", "abc.txt"},
		{"C:evil.txt", "Cevil.txt"},
		{"dir/", "download"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if got := saveString(t, dir, tc.name, "x"); got != tc.want {
				t.Fatalf("saveIn(%q) = %q; want %q", tc.name, got, tc.want)
			}
			if got := len(entries(dir)); got != 1 {
				t.Fatalf("dir holds %d files; want one", got)
			}
		})
	}
}

// A long name is cut to maxName bytes without splitting a character.
func TestSaveInCutsLongNames(t *testing.T) {
	dir := t.TempDir()
	got := saveString(t, dir, strings.Repeat("汉", 100)+".txt", "x")
	if len(got) > maxName || !utf8.ValidString(got) {
		t.Fatalf("name %q: %d bytes, valid %v", got, len(got), utf8.ValidString(got))
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("read failed") }

// A failed copy leaves no partial file behind.
func TestSaveInRemovesAPartialFile(t *testing.T) {
	dir := t.TempDir()
	if err := saveIn(dir, "a.bin", failingReader{}); err == nil {
		t.Fatal("saveIn with a failing reader succeeded")
	}
	if len(entries(dir)) != 0 {
		t.Fatalf("partial file left: %v", entries(dir))
	}
}

// A directory that does not exist is an error, not a created tree.
func TestSaveInNeedsTheDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing")
	if err := saveIn(dir, "a.txt", strings.NewReader("x")); err == nil {
		t.Fatal("saveIn into a missing dir succeeded")
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing dir was created: %v", err)
	}
}
