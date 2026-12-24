//go:build darwin || linux

package app_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/tools/app"
)

// bigText is about 300KB of numbered lines, over one transfer chunk.
func bigText() string {
	var b strings.Builder
	for i := 1; b.Len() < 300<<10; i++ {
		fmt.Fprintf(&b, "line %06d of a file larger than one transfer chunk\n", i)
	}
	return b.String() + "THE END\n"
}

// The old client read a whole file in one call (910e189 cmd/mochy/ops.go:
// 286-306); the World's Read returns at most one chunk, so the tools loop.
func TestBigFileReadsAndEditsWhole(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	content := bigText()
	lines := strings.Count(content, "\n")
	s.put(t, "big.txt", content)

	o := s.call(t, app.ToolReadFile, args("file_path", "big.txt", "offset", lines, "limit", 1))
	if o.IsError || !strings.Contains(text(o), "THE END") {
		t.Fatalf("Read of the last line: %q", text(o))
	}
	o = s.call(t, app.ToolEditFile, args("file_path", "big.txt", "old_string", "THE END", "new_string", "THE FINISH"))
	if o.IsError {
		t.Fatalf("Edit: %q", text(o))
	}
	if got, want := s.content(t, "big.txt"), strings.Replace(content, "THE END", "THE FINISH", 1); got != want {
		t.Fatalf("after Edit the file has %d bytes, want %d", len(got), len(want))
	}
}
