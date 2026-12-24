//go:build darwin || linux

package app_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/tools/app"
)

func TestGrepDefaultHeadLimit(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	for i := range 300 {
		s.put(t, fmt.Sprintf("file-%03d.txt", i), "needle\n")
	}
	for _, tc := range []struct {
		name      string
		args      map[string]any
		count     int
		paginated bool
	}{
		{"default", args("pattern", "needle"), 250, true},
		{"unlimited", args("pattern", "needle", "head_limit", 0), 300, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := s.call(t, app.ToolGrep, tc.args)
			if o.IsError {
				t.Fatal(text(o))
			}
			found := 0
			for line := range strings.SplitSeq(text(o), "\n") {
				if strings.HasPrefix(line, "file-") {
					found++
				}
			}
			if found != tc.count || strings.Contains(text(o), "limit: 250") != tc.paginated {
				t.Fatalf("Grep returned %d files: %s", found, text(o))
			}
		})
	}
}

func TestReadBaselineRules(t *testing.T) {
	t.Parallel()
	t.Run("past-end", func(t *testing.T) {
		s := newSession(t)
		s.put(t, "file.txt", "old\n")
		read := s.call(t, app.ToolReadFile, args("file_path", "file.txt", "offset", 100))
		if read.IsError || read.File != nil {
			t.Fatalf("out-of-range read: %+v %s", read.File, text(read))
		}
		del := s.call(t, app.ToolDeleteFile, args("file_path", "file.txt"))
		wantText(t, del, true, notRead)
		if s.content(t, "file.txt") != "old\n" {
			t.Fatalf("delete without baseline mutated content: %q", s.content(t, "file.txt"))
		}
		// Because out-of-range Read recorded no baseline, an external change does not trip ErrModifiedSinceRead on Edit.
		s.put(t, "file.txt", "old\nadded\n")
		edit := s.call(t, app.ToolEditFile, args("file_path", "file.txt", "old_string", "old", "new_string", "new"))
		if edit.IsError || strings.Contains(text(edit), "changed on disk") || s.content(t, "file.txt") != "new\nadded\n" {
			t.Fatalf("edit after past-end read: %s", text(edit))
		}
	})
	t.Run("empty", func(t *testing.T) {
		s := newSession(t)
		s.put(t, "empty.txt", "")
		read := s.call(t, app.ToolReadFile, args("file_path", "empty.txt"))
		if read.IsError || read.File == nil {
			t.Fatalf("empty read: %s", text(read))
		}
		write := s.call(t, app.ToolWriteFile, args("file_path", "empty.txt", "content", "written"))
		if write.IsError || s.content(t, "empty.txt") != "written" {
			t.Fatalf("write after empty read: %s", text(write))
		}
	})
	t.Run("newline", func(t *testing.T) {
		s := newSession(t)
		s.put(t, "newline.txt", "\n")
		read := s.call(t, app.ToolReadFile, args("file_path", "newline.txt"))
		if read.IsError || text(read) != "1\t" {
			t.Fatalf("newline read: %q", text(read))
		}
	})
}
