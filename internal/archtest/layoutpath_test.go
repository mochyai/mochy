package archtest

import (
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// Every package except the binaries lives under internal/ (open-items
// 5.2): the module is public, and nothing but cmd/ is its API. Rules and
// tables name packages without that prefix; logical converts.
const internalDir = "internal/"

// logical is a module-relative directory with internal/ dropped.
func logical(rel string) string {
	rel = filepath.ToSlash(rel)
	if rel == "internal" {
		return ""
	}
	return strings.TrimPrefix(rel, internalDir)
}

func TestOnlyBinariesOutsideInternal(t *testing.T) {
	t.Parallel()
	dirs, err := packageDirs(moduleRoot)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range dirs {
		if d != "cmd" && !strings.HasPrefix(d, "cmd/") && !strings.HasPrefix(d, internalDir) {
			t.Errorf("%s: only cmd/ may sit outside internal/", d)
		}
	}
}

// packageDirs are the module-relative directories holding .go files, as
// they are on disk (internal/ kept), nested modules and testdata skipped.
func packageDirs(root string) ([]string, error) {
	seen := map[string]bool{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != root && (skipDir(d.Name()) || nestedModule(p)) {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(p, ".go") {
			rel, err := filepath.Rel(root, filepath.Dir(p))
			if err != nil {
				return err
			}
			if rel != "." {
				seen[filepath.ToSlash(rel)] = true
			}
		}
		return nil
	})
	out := make([]string, 0, len(seen))
	for d := range seen {
		out = append(out, d)
	}
	return out, err
}
