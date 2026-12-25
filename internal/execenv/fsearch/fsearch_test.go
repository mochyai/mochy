package fsearch

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// tree writes files (path -> content) under a new temp dir, oldest first in
// the order given by names.
func tree(t *testing.T, files map[string]string, order ...string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	base := time.Now().Add(-time.Hour)
	for i, name := range order {
		ts := base.Add(time.Duration(i) * time.Second)
		if err := os.Chtimes(filepath.Join(root, filepath.FromSlash(name)), ts, ts); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// search runs q natively, printing paths as found: Display defaults to
// Root with forward slashes.
func search(q Query, maxBytes int) (Result, error) {
	if q.Display == "" {
		q.Display = filepath.ToSlash(q.Root)
	}
	return Grep(context.Background(), q, maxBytes)
}

func native(t *testing.T, q Query) Result {
	t.Helper()
	res, err := search(q, 1<<20)
	if err != nil {
		t.Fatalf("Grep(%+v): %v", q, err)
	}
	return res
}

// relLines strips root, as printed with forward slashes, from output lines and sorts them, since search order
// across files is unspecified.
func relLines(root, out string) []string {
	var lines []string
	for l := range strings.SplitSeq(strings.TrimSuffix(out, "\n"), "\n") {
		if l != "" {
			lines = append(lines, strings.TrimPrefix(l, filepath.ToSlash(root)+"/"))
		}
	}
	slices.Sort(lines)
	return lines
}

func wantLines(t *testing.T, root string, got Result, want ...string) {
	t.Helper()
	slices.Sort(want)
	if g := relLines(root, got.Output); !slices.Equal(g, want) {
		t.Fatalf("got lines %q, want %q", g, want)
	}
}

// --- Grep ---

var sample = map[string]string{
	"a.go":       "package a\nfunc Hello() {}\n// hello world\n",
	"b/b.txt":    "one\ntwo\nHello again\nthree\nfour\nfive\nsix\nHello last\n",
	".hidden.go": "Hello hidden\n",
	".git/x":     "Hello in git\n",
}

func TestGrep_ContentLineNumbersAndHidden(t *testing.T) {
	root := tree(t, sample)
	got := native(t, Query{Pattern: "Hello", Root: root, Mode: ModeContent, LineNumbers: true, Globs: []string{"!.git"}})
	wantLines(t, root, got, "a.go:2:func Hello() {}", "b/b.txt:3:Hello again", "b/b.txt:8:Hello last", ".hidden.go:1:Hello hidden")
}

func TestGrep_WithoutLineNumbers(t *testing.T) {
	root := tree(t, map[string]string{"a.txt": "x\nfoo\n"})
	got := native(t, Query{Pattern: "foo", Root: root, Mode: ModeContent})
	wantLines(t, root, got, "a.txt:foo")
}

func TestGrep_FilesAndCountModes(t *testing.T) {
	root := tree(t, sample)
	files := native(t, Query{Pattern: "Hello", Root: root, Mode: ModeFiles, Globs: []string{"!.git"}})
	wantLines(t, root, files, "a.go", "b/b.txt", ".hidden.go")
	count := native(t, Query{Pattern: "(?i)hello", Root: root, Mode: ModeCount, Globs: []string{"!.git"}})
	wantLines(t, root, count, "a.go:2", "b/b.txt:2", ".hidden.go:1")
}

func TestGrep_IgnoreCase(t *testing.T) {
	root := tree(t, sample)
	got := native(t, Query{Pattern: "hello", Root: filepath.Join(root, "a.go"), Mode: ModeContent, IgnoreCase: true, LineNumbers: true})
	if got.Output != "2:func Hello() {}\n3:// hello world\n" {
		t.Fatalf("got %q", got.Output)
	}
}

func TestGrep_ExplicitFileHasNoPrefixExceptCount(t *testing.T) {
	root := tree(t, sample)
	file := filepath.Join(root, "b", "b.txt")
	if got := native(t, Query{Pattern: "again", Root: file, Mode: ModeContent, LineNumbers: true}); got.Output != "3:Hello again\n" {
		t.Fatalf("content: %q", got.Output)
	}
	if got := native(t, Query{Pattern: "Hello", Root: file, Mode: ModeCount}); got.Output != filepath.ToSlash(file)+":2\n" {
		t.Fatalf("count: %q", got.Output)
	}
}

func TestGrep_ContextSeparators(t *testing.T) {
	root := tree(t, map[string]string{"f": "1\nM\n3\n4\n5\n6\nM\n8\n"})
	file := filepath.Join(root, "f")
	got := native(t, Query{Pattern: "M", Root: file, Mode: ModeContent, LineNumbers: true, Before: 1, After: 1})
	if want := "1-1\n2:M\n3-3\n--\n6-6\n7:M\n8-8\n"; got.Output != want {
		t.Fatalf("-C1 got %q, want %q", got.Output, want)
	}
	got = native(t, Query{Pattern: "M", Root: file, Mode: ModeContent, LineNumbers: true, Before: 3})
	if want := "1-1\n2:M\n--\n4-4\n5-5\n6-6\n7:M\n"; got.Output != want {
		t.Fatalf("-B3 got %q, want %q", got.Output, want)
	}
	got = native(t, Query{Pattern: "M", Root: file, Mode: ModeContent, LineNumbers: true, After: 1, Before: 0})
	if want := "2:M\n3-3\n--\n7:M\n8-8\n"; got.Output != want {
		t.Fatalf("-A1 got %q, want %q", got.Output, want)
	}
}

func TestGrep_GitignoreOnlyInsideRepo(t *testing.T) {
	files := map[string]string{
		".gitignore":       "*.log\nbuild/\n!keep.log\n",
		"app.log":          "needle\n",
		"keep.log":         "needle\n",
		"build/out.txt":    "needle\n",
		"src/main.go":      "needle\n",
		"src/.gitignore":   "local.go\n",
		"src/local.go":     "needle\n",
		"vendored/.ignore": "*\n",
		"vendored/x.go":    "needle\n",
	}
	root := tree(t, files)
	q := Query{Pattern: "needle", Root: root, Mode: ModeFiles}
	// Not a git repository: .gitignore does not apply, .ignore does.
	wantLines(t, root, native(t, q), "app.log", "keep.log", "build/out.txt", "src/main.go", "src/local.go")

	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	wantLines(t, root, native(t, q), "keep.log", "src/main.go")

	// Searching a subdirectory still honors the repository's ignore files.
	q.Root = filepath.Join(root, "src")
	wantLines(t, root, native(t, q), "src/main.go")
}

func TestGrep_GitInfoExclude(t *testing.T) {
	root := tree(t, map[string]string{".git/info/exclude": "secret.txt\n", "secret.txt": "needle\n", "ok.txt": "needle\n"})
	wantLines(t, root, native(t, Query{Pattern: "needle", Root: root, Mode: ModeFiles, Globs: []string{"!.git"}}), "ok.txt")
}

func TestGrep_GlobOverrides(t *testing.T) {
	root := tree(t, map[string]string{".git/HEAD": "", ".gitignore": "gen.go\n", "a.go": "x\n", "gen.go": "x\n", "b.py": "x\n", "vendor/v.go": "x\n"})
	got := native(t, Query{Pattern: "x", Root: root, Mode: ModeFiles, Globs: []string{"!.git", "*.go"}})
	// A whitelisting glob re-includes a gitignored file, as in rg.
	wantLines(t, root, got, "a.go", "gen.go", "vendor/v.go")
	got = native(t, Query{Pattern: "x", Root: root, Mode: ModeFiles, Globs: []string{"!.git", "!vendor"}})
	wantLines(t, root, got, "a.go", "b.py")
}

func TestGrep_TypeFilter(t *testing.T) {
	root := tree(t, map[string]string{
		"a.go":       "x\n",
		"b.py":       "x\n",
		"c.ts":       "x\n",
		"d.tsx":      "x\n",
		"Dockerfile": "x\n",
		"app.yml":    "x\n",
		"Makefile":   "x\n",
		"svc.proto":  "x\n",
	})
	wantLines(t, root, native(t, Query{Pattern: "x", Root: root, Mode: ModeFiles, Type: "ts"}), "c.ts", "d.tsx")
	wantLines(t, root, native(t, Query{Pattern: "x", Root: root, Mode: ModeFiles, Type: "docker"}), "Dockerfile")
	wantLines(t, root, native(t, Query{Pattern: "x", Root: root, Mode: ModeFiles, Type: "yml"}), "app.yml")
	wantLines(t, root, native(t, Query{Pattern: "x", Root: root, Mode: ModeFiles, Type: "make"}), "Makefile")
	wantLines(t, root, native(t, Query{Pattern: "x", Root: root, Mode: ModeFiles, Type: "proto"}), "svc.proto")
	if _, err := search(Query{Pattern: "x", Root: root, Mode: ModeFiles, Type: "nosuch"}, 1<<20); err == nil {
		t.Fatal("want error for an unknown type")
	}
}

func TestGrep_SkipsBinary(t *testing.T) {
	root := tree(t, map[string]string{"bin": "needle\x00\x01", "text": "needle\n"})
	wantLines(t, root, native(t, Query{Pattern: "needle", Root: root, Mode: ModeFiles}), "text")
}

func TestGrep_Multiline(t *testing.T) {
	root := tree(t, map[string]string{"s.go": "type T struct {\n\ta int\n\tfield string\n}\nother\n"})
	file := filepath.Join(root, "s.go")
	got := native(t, Query{Pattern: `struct \{.*?field`, Root: file, Mode: ModeContent, Multiline: true, LineNumbers: true})
	if want := "1:type T struct {\n2:\ta int\n3:\tfield string\n"; got.Output != want {
		t.Fatalf("got %q, want %q", got.Output, want)
	}
	// Without multiline the pattern cannot span lines.
	if got := native(t, Query{Pattern: `struct \{.*?field`, Root: file, Mode: ModeContent}); got.Output != "" {
		t.Fatalf("single-line got %q", got.Output)
	}
}

// TestGrep_MultilineStreamingOverlap verifies matches crossing chunk boundaries
// keep exact line numbers, context separators, and count semantics with zero
// duplicate or dropped lines.
func TestGrep_MultilineStreamingOverlap(t *testing.T) {
	oldChunk, oldOverlap := multilineChunkBytes, multilineOverlapBytes
	multilineChunkBytes = 48
	multilineOverlapBytes = 24
	t.Cleanup(func() {
		multilineChunkBytes = oldChunk
		multilineOverlapBytes = oldOverlap
	})

	var b strings.Builder
	b.WriteString("pad01\npad02\npad03\n")
	b.WriteString("begin1\nmid1\nend1\n") // lines 4..6
	b.WriteString("sep07\nsep08\nsep09\nsep10\nsep11\n")
	b.WriteString("begin2\nmid2\nend2\n") // lines 12..14
	b.WriteString("tail15\n")
	root := tree(t, map[string]string{"stream.txt": b.String()})
	file := filepath.Join(root, "stream.txt")

	got := native(t, Query{
		Pattern:     `begin[0-9]\nmid[0-9]\nend[0-9]`,
		Root:        file,
		Mode:        ModeContent,
		Multiline:   true,
		LineNumbers: true,
		Before:      1,
		After:       1,
	})
	want := "3-pad03\n4:begin1\n5:mid1\n6:end1\n7-sep07\n--\n11-sep11\n12:begin2\n13:mid2\n14:end2\n15-tail15\n"
	if got.Output != want {
		t.Fatalf("streaming multiline content:\ngot:\n%s\nwant:\n%s", got.Output, want)
	}
	cnt := native(t, Query{
		Pattern:   `begin[0-9]\nmid[0-9]\nend[0-9]`,
		Root:      file,
		Mode:      ModeCount,
		Multiline: true,
	})
	if wantCnt := filepath.ToSlash(file) + ":6\n"; cnt.Output != wantCnt {
		t.Fatalf("streaming multiline count = %q, want %q", cnt.Output, wantCnt)
	}
}

// TestGrep_MultilineLargeFilePast64MiB verifies multiline search scans past
// 64 MiB rather than stopping at a fixed buffer cap.
func TestGrep_MultilineLargeFilePast64MiB(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping >64 MiB multiline file test in -short mode")
	}
	root := t.TempDir()
	file := filepath.Join(root, "large.txt")
	f, err := os.Create(file)
	if err != nil {
		t.Fatal(err)
	}
	line := strings.Repeat("a", 1023) + "\n" // 1 KiB per line
	block := []byte(strings.Repeat(line, 1024))
	const mebibytes = 65
	for range mebibytes {
		if _, err := f.Write(block); err != nil {
			f.Close()
			t.Fatal(err)
		}
	}
	if _, err := f.WriteString("MARKER_START\nMARKER_END\n"); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	got := native(t, Query{
		Pattern:     `MARKER_START\nMARKER_END`,
		Root:        file,
		Mode:        ModeContent,
		Multiline:   true,
		LineNumbers: true,
	})
	wantStart := mebibytes*1024 + 1
	want := "66561:MARKER_START\n66562:MARKER_END\n"
	if wantStart != 66561 || got.Output != want {
		t.Fatalf("large multiline got %q, want %q", got.Output, want)
	}
}

// CRLF files, common on Windows, match and print like LF files.
func TestGrep_CRLFLines(t *testing.T) {
	root := tree(t, map[string]string{"w.txt": "one\r\nfoo bar\r\n", "s.go": "a {\r\nb\r\n}\r\n"})
	got := native(t, Query{Pattern: "bar$", Root: root, Mode: ModeContent, LineNumbers: true})
	wantLines(t, root, got, "w.txt:2:foo bar")
	multi := native(t, Query{Pattern: `a \{\s*b`, Root: filepath.Join(root, "s.go"), Mode: ModeContent, Multiline: true, LineNumbers: true})
	if want := "1:a {\n2:b\n"; multi.Output != want {
		t.Fatalf("multiline got %q, want %q", multi.Output, want)
	}
}

func TestGrep_TruncatesAtLineBoundary(t *testing.T) {
	root := tree(t, map[string]string{"f": strings.Repeat("needle line\n", 100)})
	res, err := search(Query{Pattern: "needle", Root: filepath.Join(root, "f"), Mode: ModeContent}, 50)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Truncated || len(res.Output) > 50 || !strings.HasSuffix(res.Output, "\n") || res.Output != strings.Repeat("needle line\n", 4) {
		t.Fatalf("got %q truncated=%v", res.Output, res.Truncated)
	}
}

func TestGrep_NoMatchIsEmpty(t *testing.T) {
	root := tree(t, sample)
	if got := native(t, Query{Pattern: "zzz", Root: root, Mode: ModeContent}); got.Output != "" || got.Truncated {
		t.Fatalf("got %+v", got)
	}
}

func TestGrep_Errors(t *testing.T) {
	root := tree(t, sample)
	cases := map[string]Query{
		"missing path": {Pattern: "x", Root: filepath.Join(root, "nope"), Mode: ModeFiles},
		"bad regex":    {Pattern: "(", Root: root, Mode: ModeFiles},
		"look-around":  {Pattern: "foo(?=bar)", Root: root, Mode: ModeFiles},
	}
	for name, q := range cases {
		if _, err := search(q, 1<<20); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	_, err := search(cases["look-around"], 1<<20)
	if err == nil || !strings.Contains(err.Error(), "rg is not installed") {
		t.Errorf("look-around error should say why: %v", err)
	}
}

func TestGrep_DashPattern(t *testing.T) {
	root := tree(t, map[string]string{"f": "a -flag b\n"})
	if got := native(t, Query{Pattern: "-flag", Root: filepath.Join(root, "f"), Mode: ModeContent}); got.Output != "a -flag b\n" {
		t.Fatalf("got %q", got.Output)
	}
	args := RgArgs(Query{Pattern: "-flag", Display: "p", Mode: ModeContent})
	if i := slices.Index(args, "-e"); i < 0 || args[i+1] != "-flag" {
		t.Fatalf("rg args %q lack -e -flag", args)
	}
	sep := slices.Index(args, "--")
	if sep < 0 || sep != len(args)-2 || args[sep+1] != "p" {
		t.Fatalf("rg args %q lack trailing [\"--\", \"p\"]", args)
	}
}

func TestRgArgs_OptionInjectionAndDotDisplay(t *testing.T) {
	// Leading-dash paths and patterns (e.g., --pre=...) cannot be parsed as flags.
	for _, tc := range []struct {
		name string
		q    Query
	}{
		{"dash path --pre", Query{Pattern: "hello", Display: "--pre=sh", Mode: ModeFiles}},
		{"dash path with type", Query{Pattern: "hello", Display: "-x", Type: "go", Mode: ModeContent}},
		{"dash pattern and dash path", Query{Pattern: "--pre=sh", Display: "--pre=evil", Type: "go", Mode: ModeFiles}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := RgArgs(tc.q)
			sep := slices.Index(args, "--")
			if sep < 0 || sep != len(args)-2 || args[sep+1] != tc.q.Display {
				t.Fatalf("RgArgs(%+v) = %q; want trailing [\"--\", %q]", tc.q, args, tc.q.Display)
			}
			if strings.HasPrefix(tc.q.Pattern, "-") {
				idx := slices.Index(args[:sep], "-e")
				if idx < 0 || idx+1 >= sep || args[idx+1] != tc.q.Pattern {
					t.Fatalf("RgArgs(%+v) = %q; want -e %q before --", tc.q, args, tc.q.Pattern)
				}
			}
		})
	}

	// Display "." omits the path argument (and emits no trailing "--") so rg
	// prints bare paths instead of "./..." prefixes.
	dotArgs := RgArgs(Query{Pattern: "--pre=sh", Display: ".", Mode: ModeFiles})
	if slices.Contains(dotArgs, ".") || slices.Contains(dotArgs, "--") {
		t.Fatalf("Display \".\" should omit path and -- terminator, got %q", dotArgs)
	}
	if idx := slices.Index(dotArgs, "-e"); idx < 0 || idx+1 >= len(dotArgs) || dotArgs[idx+1] != "--pre=sh" {
		t.Fatalf("Display \".\" with dash pattern = %q; want -e --pre=sh", dotArgs)
	}
}

// TestGrep_MatchesRg runs the same queries through rg and the fallback.
func TestGrep_MatchesRg(t *testing.T) {
	rg, err := exec.LookPath("rg")
	if err != nil {
		t.Skip("rg is not on PATH: install ripgrep to compare it with the native search")
	}
	root := tree(t, map[string]string{
		".git/HEAD":      "Hello\n",
		".gitignore":     "*.log\n!keep.log\nout/\n",
		"a.go":           "package a\nfunc Hello() {}\n// hello world\n",
		"b/b.txt":        "one\ntwo\nHello again\nthree\nfour\nfive\nsix\nHello last\n",
		"b/.gitignore":   "skip.txt\n",
		"b/skip.txt":     "Hello\n",
		"x.log":          "Hello\n",
		"keep.log":       "Hello\n",
		"out/o.txt":      "Hello\n",
		".hidden/h.go":   "Hello\n",
		"bin.dat":        "Hello\x00",
		"m.go":           "type T struct {\n\tHello int\n}\n",
		"deep/a/b/c.ts":  "const Hello = 1\n",
		"deep/a/b/d.tsx": "<Hello/>\n",
	})
	vcs := []string{"!.git", "!.svn", "!.hg", "!.bzr", "!.jj", "!.sl"}
	queries := []Query{
		{Pattern: "Hello", Mode: ModeFiles, Globs: vcs},
		{Pattern: "Hello", Mode: ModeCount, Globs: vcs},
		{Pattern: "hello", Mode: ModeContent, IgnoreCase: true, LineNumbers: true, Globs: vcs},
		{Pattern: "Hello", Mode: ModeContent, LineNumbers: true, Before: 1, After: 1, Globs: vcs},
		{Pattern: "Hello", Mode: ModeFiles, Globs: append(slices.Clone(vcs), "*.go")},
		{Pattern: "Hello", Mode: ModeFiles, Globs: append(slices.Clone(vcs), "!deep")},
		{Pattern: "Hello", Mode: ModeFiles, Globs: append(slices.Clone(vcs), "*.{ts,tsx}")},
		// Run from the root, an anchored glob means the same to both.
		{Pattern: "Hello", Mode: ModeFiles, Globs: append(slices.Clone(vcs), "deep/**/*.ts")},
		{Pattern: "Hello", Mode: ModeFiles, Type: "ts", Globs: vcs},
		{Pattern: `struct \{.*?\}`, Mode: ModeContent, Multiline: true, LineNumbers: true, Globs: vcs},
		{Pattern: "Hello", Mode: ModeFiles},
	}
	for _, q := range queries {
		// From the root, searching ".".
		q.Root, q.Display, q.Dir = root, ".", root
		cmd := exec.Command(rg, RgArgs(q)...)
		cmd.Dir = root
		out, err := cmd.Output()
		if err != nil && cmd.ProcessState.ExitCode() != 1 {
			t.Fatalf("rg %+v: %v", q, err)
		}
		got := native(t, q)
		// Lines as printed, only sorted: rg searches files in parallel.
		if g, w := sortedLines(got.Output), sortedLines(string(out)); !slices.Equal(g, w) {
			t.Errorf("%+v:\n native %q\n     rg %q", q, g, w)
		}
	}
}

func sortedLines(out string) []string {
	lines := strings.Split(out, "\n")
	slices.Sort(lines)
	return lines
}

// Printed paths start with Display, as rg prints the path it was given
// relative to its working directory: "." gives bare names, a subdirectory
// its prefix, a file alone its own name when listing or counting.
func TestGrep_DisplayPaths(t *testing.T) {
	root := tree(t, sample)
	cases := []struct {
		q    Query
		want string
	}{
		{Query{Root: root, Display: ".", Pattern: "again", Mode: ModeContent, LineNumbers: true}, "b/b.txt:3:Hello again\n"},
		{Query{Root: filepath.Join(root, "b"), Display: "b", Pattern: "again", Mode: ModeFiles}, "b/b.txt\n"},
		{Query{Root: filepath.Join(root, "b", "b.txt"), Display: "b/b.txt", Pattern: "Hello", Mode: ModeCount}, "b/b.txt:2\n"},
		{Query{Root: filepath.Join(root, "b", "b.txt"), Display: "b/b.txt", Pattern: "again", Mode: ModeContent}, "Hello again\n"},
		{Query{Root: filepath.Join(root, "b"), Display: "C:/w/b", Pattern: "again", Mode: ModeFiles}, "C:/w/b/b.txt\n"},
	}
	for _, c := range cases {
		if got := native(t, c.q); got.Output != c.want {
			t.Errorf("%s %s: got %q, want %q", c.q.Display, c.q.Mode, got.Output, c.want)
		}
	}
}

// A missing root names the path as the query gave it, not the host path.
func TestGrep_MissingRootNamesDisplay(t *testing.T) {
	_, err := Grep(context.Background(), Query{Root: filepath.Join(t.TempDir(), "nope"), Display: "nope", Pattern: "x", Mode: ModeFiles}, 1<<20)
	if err == nil || !strings.HasPrefix(err.Error(), "nope: ") {
		t.Fatalf("err = %v", err)
	}
}

func TestGrep_Cancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	root := tree(t, sample)
	if _, err := Grep(ctx, Query{Root: root, Display: ".", Pattern: "Hello", Mode: ModeFiles}, 1<<20); err == nil {
		t.Fatal("want ctx error")
	}
}

// --- rule syntax ---

func TestCompileRule(t *testing.T) {
	cases := []struct {
		line, path string
		isDir      bool
		want       bool
	}{
		{"*.log", "a/b/x.log", false, true},
		{"/top.txt", "top.txt", false, true},
		{"/top.txt", "a/top.txt", false, false},
		{"build/", "build", true, true},
		{"build/", "build", false, false},
		{"a/**/z", "a/z", false, true},
		{"a/**/z", "a/b/c/z", false, true},
		{"**/foo", "x/foo", false, true},
		{`\#hash`, "#hash", false, true},
		{"trail  ", "trail", false, true},
		{"[!a]x", "bx", false, true},
		{"[!a]x", "ax", false, false},
		{"*.{js,ts}", "a/x.ts", false, true},
		{"*.{js,ts}", "x.go", false, false},
	}
	for _, c := range cases {
		r, ok, err := compileRule(c.line)
		if err != nil || !ok {
			t.Fatalf("%q: ok=%v err=%v", c.line, ok, err)
		}
		got := (!r.dirOnly || c.isDir) && r.re.MatchString(c.path)
		if got != c.want {
			t.Errorf("%q vs %q (dir=%v): got %v, want %v", c.line, c.path, c.isDir, got, c.want)
		}
	}
	for _, blank := range []string{"", "   ", "# comment"} {
		if _, ok, _ := compileRule(blank); ok {
			t.Errorf("%q should be skipped", blank)
		}
	}
}

func TestGrep_MultilineAcrossChunkBoundary(t *testing.T) {
	oldChunk, oldOverlap := multilineChunkBytes, multilineOverlapBytes
	multilineChunkBytes = 256
	multilineOverlapBytes = 96
	t.Cleanup(func() {
		multilineChunkBytes = oldChunk
		multilineOverlapBytes = oldOverlap
	})

	// Place a multiline match straddling the 256-byte boundary (with the
	// boundary splitting the first matched line mid-word), plus a false-positive
	// anchored check ensuring `$` does not match mid-line at chunk cut.
	var b strings.Builder
	for i := range 12 {
		b.WriteString("padding-line-")
		b.WriteString(strings.Repeat("x", 6))
		b.WriteByte(byte('0' + (i % 10)))
		b.WriteByte('\n')
	}
	// Right around byte 256:
	b.WriteString("ANCHOR_START_TOKEN\n")
	b.WriteString("ANCHOR_END_TOKEN\n")
	for i := range 10 {
		b.WriteString("trailing-line-")
		b.WriteByte(byte('0' + (i % 10)))
		b.WriteByte('\n')
	}

	root := tree(t, map[string]string{"big.txt": b.String()})
	res, err := Grep(t.Context(), Query{
		Root:        root,
		Display:     ".",
		Dir:         root,
		Pattern:     `ANCHOR_START_TOKEN\nANCHOR_END_TOKEN`,
		Mode:        ModeContent,
		Multiline:   true,
		LineNumbers: true,
	}, 1<<20)
	if err != nil {
		t.Fatalf("Grep multiline: %v", err)
	}
	want := "big.txt:13:ANCHOR_START_TOKEN\nbig.txt:14:ANCHOR_END_TOKEN\n"
	if res.Output != want {
		t.Fatalf("multiline across boundary = %q, want %q", res.Output, want)
	}

	// Anchored `$` must never match a truncated mid-line cut at chunk boundary.
	res2, err := Grep(t.Context(), Query{
		Root:      root,
		Display:   ".",
		Dir:       root,
		Pattern:   `(?m)^ANCHOR_START$`,
		Mode:      ModeContent,
		Multiline: true,
	}, 1<<20)
	if err != nil {
		t.Fatalf("Grep anchored: %v", err)
	}
	if res2.Output != "" {
		t.Fatalf("anchored $ falsely matched mid-line chunk cut: %q", res2.Output)
	}
}
