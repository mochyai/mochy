package execenv

import (
	"context"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func TestWalkLocalTreePrunerReadDirCountsAndSafety(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for _, rel := range []string{
		"Projects/mochy/cmd/main.go",
		"Projects/other/main.go",
		"Downloads/a.bin",
		"Downloads/sub/b.bin",
		".cache/deep/x.tmp",
		".agents/memories/global.md",
		"src/app.ts",
		"src/sub/nested.ts",
		"cmd/server/main.go",
		"foobar",
		"foo/bar",
		"root.txt",
	} {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(filepath.Join(root, "Projects/mochy"), filepath.Join(root, "SymLinkDir")); err != nil {
			t.Fatal(err)
		}
	}

	walkWithCount := func(spec WalkSpec) ([]string, []string) {
		t.Helper()
		matchers, err := CompileWalkRegex(spec.MatchRegex)
		if err != nil {
			t.Fatalf("CompileWalkRegex(%v): %v", spec.MatchRegex, err)
		}
		var dirsRead []string
		fullPath := func(rel string) string {
			if rel == "" {
				return root
			}
			return filepath.Join(root, filepath.FromSlash(rel))
		}
		ops := localTreeOps{
			readDir: func(relDir string) ([]fs.DirEntry, error) {
				dirsRead = append(dirsRead, relDir)
				return os.ReadDir(fullPath(relDir))
			},
			lstat: func(relPath string) (fs.FileInfo, error) { return os.Lstat(fullPath(relPath)) },
			open:  func(relPath string) (io.ReadCloser, error) { return os.Open(fullPath(relPath)) },
		}
		res, err := walkLocalTree(context.Background(), nil, ops, matchers, spec)
		if err != nil {
			t.Fatalf("walkLocalTree(%v): %v", spec.MatchRegex, err)
		}
		rels := make([]string, len(res.Entries))
		for i, e := range res.Entries {
			rels[i] = e.Rel
		}
		return rels, dirsRead
	}

	// 1. Projects/mochy/**/*.go skips Downloads/, .cache/, Projects/other/, etc.
	got, dirs := walkWithCount(WalkSpec{MatchRegex: []string{`^Projects/mochy/(?:.*/)?[^/]*\.go$`}})
	if !slices.Equal(got, []string{"Projects/mochy/cmd/main.go"}) {
		t.Fatalf("Projects/mochy/**/*.go matches = %v", got)
	}
	if !slices.Equal(dirs, []string{"", "Projects", "Projects/mochy", "Projects/mochy/cmd"}) {
		t.Fatalf("Projects/mochy/**/*.go dirsRead = %v", dirs)
	}

	// 2. Single-level src/*.ts skips src/sub/ and all siblings.
	got, dirs = walkWithCount(WalkSpec{MatchRegex: []string{`^src/[^/]*\.ts$`}})
	if !slices.Equal(got, []string{"src/app.ts"}) {
		t.Fatalf("src/*.ts matches = %v", got)
	}
	if !slices.Equal(dirs, []string{"", "src"}) {
		t.Fatalf("src/*.ts dirsRead = %v", dirs)
	}

	// 3. Multi-branch alternation {src,cmd}/**/*.{ts,go} visits only src and cmd subtrees.
	got, dirs = walkWithCount(WalkSpec{MatchRegex: []string{
		`^src/(?:.*/)?[^/]*\.ts$`,
		`^cmd/(?:.*/)?[^/]*\.go$`,
	}})
	if !slices.Equal(got, []string{"cmd/server/main.go", "src/app.ts", "src/sub/nested.ts"}) {
		t.Fatalf("alternation matches = %v", got)
	}
	if slices.Contains(dirs, "Downloads") || slices.Contains(dirs, ".cache") || slices.Contains(dirs, "Projects") {
		t.Fatalf("alternation walked unrelated dirs: %v", dirs)
	}

	// 4. Escaped literal dot in prefix (".agents/memories/*.md") unescapes accurately.
	got, dirs = walkWithCount(WalkSpec{MatchRegex: []string{`^\.agents/memories/[^/]*\.md$`}})
	if !slices.Equal(got, []string{".agents/memories/global.md"}) {
		t.Fatalf(".agents/memories/*.md matches = %v", got)
	}
	if !slices.Equal(dirs, []string{"", ".agents", ".agents/memories"}) {
		t.Fatalf(".agents/memories/*.md dirsRead = %v", dirs)
	}

	// 5. Quantified slash ("^foo/?bar$") must NOT falsely require directory "foo", matching both "foobar" and "foo/bar".
	got, _ = walkWithCount(WalkSpec{MatchRegex: []string{`^foo/?bar$`}})
	if !slices.Equal(got, []string{"foo/bar", "foobar"}) {
		t.Fatalf("^foo/?bar$ matches = %v, want [foo/bar foobar]", got)
	}

	// 6. Unanchored regex (`\.go$`) disables pruning and finds every .go file.
	got, _ = walkWithCount(WalkSpec{MatchRegex: []string{`\.go$`}})
	if !slices.Equal(got, []string{"Projects/mochy/cmd/main.go", "Projects/other/main.go", "cmd/server/main.go"}) {
		t.Fatalf(`\.go$ matches = %v`, got)
	}

	// 7. Missing prefix directory returns empty result without error.
	got, dirs = walkWithCount(WalkSpec{MatchRegex: []string{`^DoesNotExist/(?:.*/)?[^/]*\.go$`}})
	if len(got) != 0 || !slices.Equal(dirs, []string{""}) {
		t.Fatalf("missing prefix = (matches=%v, dirs=%v), want empty & only root read", got, dirs)
	}

	// 8. Symlink matching prefix is never followed.
	if runtime.GOOS != "windows" {
		got, dirs = walkWithCount(WalkSpec{MatchRegex: []string{`^SymLinkDir/(?:.*/)?[^/]*\.go$`}})
		if len(got) != 0 || !slices.Equal(dirs, []string{""}) {
			t.Fatalf("symlink prefix = (matches=%v, dirs=%v), want empty & never followed", got, dirs)
		}
	}

	// 9. POSIX character classes like [[:punct:]] can match '/' and must not enable single-level pruning.
	got, _ = walkWithCount(WalkSpec{MatchRegex: []string{`^foo[[:punct:]]bar$`}})
	if !slices.Equal(got, []string{"foo/bar"}) {
		t.Fatalf("^foo[[:punct:]]bar$ matches = %v, want [foo/bar]", got)
	}

	// 10. Inner group alternation (^(?:src|cmd)/...) prunes unrelated top-level dirs.
	got, dirs = walkWithCount(WalkSpec{MatchRegex: []string{`^(?:src|cmd)/(?:.*/)?[^/]*\.(?:ts|go)$`}})
	if !slices.Equal(got, []string{"cmd/server/main.go", "src/app.ts", "src/sub/nested.ts"}) {
		t.Fatalf("inner alternation matches = %v", got)
	}
	if slices.Contains(dirs, "Downloads") || slices.Contains(dirs, ".cache") || slices.Contains(dirs, "Projects") {
		t.Fatalf("inner alternation walked unrelated dirs: %v", dirs)
	}

	// 11. Unanchored end ("^foo") can match "foo/bar" and must not enable single-level pruning.
	got, _ = walkWithCount(WalkSpec{MatchRegex: []string{`^foo`}})
	if !slices.Equal(got, []string{"foo/bar", "foobar"}) {
		t.Fatalf("^foo matches = %v, want [foo/bar foobar]", got)
	}

	// 12. FailOnUnreadable disables pruning so all directories are visited.
	_, dirs = walkWithCount(WalkSpec{MatchRegex: []string{`^src/[^/]*\.ts$`}, FailOnUnreadable: true})
	if !slices.Contains(dirs, "Downloads") {
		t.Fatalf("FailOnUnreadable unexpectedly pruned Downloads: %v", dirs)
	}
}
