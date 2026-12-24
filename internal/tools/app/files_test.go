//go:build darwin || linux

package app_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/tools/app"
	"github.com/mochyai/mochy/internal/tools/domain"
)

func jsonArgs(v map[string]any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestFileTools(t *testing.T) {
	t.Parallel()
	files := map[string]string{"notes.txt": "cloud line\n", "docs/c#100%.md": "escaped line\n", "big.png": strings.Repeat("x", 17<<20)}
	sp := newMemSpace()
	for p, body := range files {
		sp.seed(p, body)
	}
	e := newEnv(t, generalTools(app.GeneralDeps{CloudSpace: sp}))
	var seen []tool.FileResult
	steps := []struct {
		name     string
		tool     string
		args     map[string]any
		noWorld  bool
		isError  bool
		contains string
	}{
		{"write", app.ToolWriteFile, map[string]any{"file_path": "src/a.go", "content": "one\ntwo\ntwo\nthree\n"}, false, false, "File created successfully at: src/a.go"},
		{"read numbered", app.ToolReadFile, map[string]any{"file_path": "src/a.go"}, false, false, "1\tone\n2\ttwo\n"},
		{"read window", app.ToolReadFile, map[string]any{"file_path": "src/a.go", "offset": 2, "limit": 1}, false, false, "2\ttwo"},
		{"read past end", app.ToolReadFile, map[string]any{"file_path": "src/a.go", "offset": 9}, false, false, "The file has 4 lines."},
		{"read missing", app.ToolReadFile, map[string]any{"file_path": "nope.txt"}, false, true, "File does not exist."},
		{"edit ambiguous", app.ToolEditFile, map[string]any{"file_path": "src/a.go", "old_string": "two", "new_string": "2"}, false, true, "Not executed: Found 2 matches of the string to replace"},
		{"edit no match", app.ToolEditFile, map[string]any{"file_path": "src/a.go", "old_string": "four", "new_string": "4"}, false, true, "Not executed: String to replace not found in file."},
		{"edit noop", app.ToolEditFile, map[string]any{"file_path": "src/a.go", "old_string": "one", "new_string": "one"}, false, true, "the same"},
		{"edit once", app.ToolEditFile, map[string]any{"file_path": "src/a.go", "old_string": "one", "new_string": "1"}, false, false, "The file src/a.go has been updated successfully."},
		{"edit all", app.ToolEditFile, map[string]any{"file_path": "src/a.go", "old_string": "two", "new_string": "2", "replace_all": true}, false, false, "All occurrences were successfully replaced."},
		{"read edited", app.ToolReadFile, map[string]any{"file_path": "src/a.go"}, false, false, "1\t1\n2\t2\n3\t2\n"},
		{"search", app.ToolGrep, map[string]any{"pattern": "^th", "glob": "*.go", "output_mode": "content"}, false, false, "a.go:4:three"},
		{"search in dir", app.ToolGrep, map[string]any{"pattern": "three", "path": "src", "output_mode": "content"}, false, false, "src/a.go:4:three"},
		{"search none", app.ToolGrep, map[string]any{"pattern": "zzz"}, false, false, "No files found"},
		{"search bad regex", app.ToolGrep, map[string]any{"pattern": "("}, false, true, `{"error":"search failed: `},
		{"read space", app.ToolReadFile, map[string]any{"file_path": "space:/notes.txt"}, true, false, "1\tcloud line"},
		{"read space escaped name", app.ToolReadFile, map[string]any{"file_path": "space:/docs/c%23100%25.md"}, true, false, "1\tescaped line"},
		{"read space image too large by its size", app.ToolReadFile, map[string]any{"file_path": "space:/big.png"}, true, true, "(17.0MB) exceeds"},
		{"read space missing", app.ToolReadFile, map[string]any{"file_path": "space:/nope.txt"}, true, true, "File does not exist: space:/nope.txt"},
		{"read space root", app.ToolReadFile, map[string]any{"file_path": "space:/"}, true, true, "directory"},
		{"read space directory", app.ToolReadFile, map[string]any{"file_path": "space:/docs/"}, true, true, "Use Glob with pattern"},
		{"read retired files scheme", app.ToolReadFile, map[string]any{"file_path": "files://notes.txt"}, true, true, "use space:/notes.txt"},
		{"read space with authority", app.ToolReadFile, map[string]any{"file_path": "space://notes.txt"}, true, true, "use space:/notes.txt"},
		{"read unknown scheme", app.ToolReadFile, map[string]any{"file_path": "notes:v2.md"}, true, true, "unknown resource URI scheme"},
		{"read attachment without a conversation", app.ToolReadFile, map[string]any{"file_path": "attachment:/n1/0"}, true, true, "cannot be read here"},
		{"read world without world", app.ToolReadFile, map[string]any{"file_path": "src/a.go"}, true, true, domain.ErrNeedsWorld.Error()},
		{"write attachment refused", app.ToolWriteFile, map[string]any{"file_path": "attachment:/n1/0", "content": "y"}, false, true, "cannot be written"},
		{"write retired scheme refused", app.ToolWriteFile, map[string]any{"file_path": "files://x", "content": "y"}, false, true, "use space:/x"},
		{"edit attachment refused", app.ToolEditFile, map[string]any{"file_path": "attachment:/n1/0", "old_string": "a", "new_string": "b"}, false, true, "cannot be written"},
		{"grep space refused", app.ToolGrep, map[string]any{"pattern": "a", "path": "space:/docs"}, false, true, "not File Space (space:/)"},
		{"glob unknown scheme refused", app.ToolGlob, map[string]any{"pattern": "*.md", "path": "memory:/a"}, false, true, "unknown resource URI scheme"},
		{"glob retired pattern under a space path refused", app.ToolGlob, map[string]any{"pattern": "files://*.md", "path": "space:/docs"}, false, true, "unknown resource URI scheme"},
		{"glob retired pattern refused", app.ToolGlob, map[string]any{"pattern": "files://docs/*.md"}, false, true, "unknown resource URI scheme"},
		{"outside root", app.ToolWriteFile, map[string]any{"file_path": "../escape", "content": "y"}, false, false, "File created successfully"},
	}
	for _, s := range steps {
		t.Run(s.name, func(t *testing.T) {
			inv := e.inv(s.tool, jsonArgs(s.args))
			if s.noWorld {
				inv.World = nil
			}
			inv.Files = tool.Collect(seen)
			o := e.exec(t, inv)
			seen = append(seen, tool.FileResult{CallID: string(inv.Exec), State: o.File})
			wantText(t, o, s.isError, s.contains)
		})
	}
}

// CloudSpace left nil refuses space references while Images still lets
// Read decode and store local images from the active environment.
func TestReadFileWithoutCloud(t *testing.T) {
	t.Parallel()
	s, images := newImageSession(t)
	wantText(t, s.call(t, app.ToolReadFile, args("file_path", "space:/x")), true, "File Space is unavailable")
	wantText(t, s.call(t, app.ToolWriteFile, args("file_path", "space:/x", "content", "y")), true, "File Space is unavailable")
	s.put(t, "a.png", encodePNG(t, solid(8, 8)))
	_, img := readImage(t, s, images, "a.png")
	if img.w != 8 || img.h != 8 || img.mime != "image/png" {
		t.Fatalf("local image read failed with nil CloudSpace: %+v", img)
	}
}
