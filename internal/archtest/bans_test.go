package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// prodFile is one parsed production file of a layered package.
type prodFile struct {
	rel  string // module-relative logical path
	pkg  string // its package's logical path
	fset *token.FileSet
	f    *ast.File
}

var moduleProdFiles = sync.OnceValues(func() ([]prodFile, error) { return prodFiles(moduleRoot) })

// prodFiles parses every production .go file of the layered packages under
// root, files behind build tags included.
func prodFiles(root string) ([]prodFile, error) {
	var out []prodFile
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && path != root && (skipDir(d.Name()) || nestedModule(path)):
			return filepath.SkipDir
		case d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go"):
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = logical(filepath.ToSlash(rel))
		pkg := filepath.ToSlash(filepath.Dir(rel))
		if !layered(pkg) {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		out = append(out, prodFile{rel, pkg, fset, f})
		return nil
	})
	return out, err
}

// importNames maps the local name of each import of f to its path.
func importNames(f *ast.File) map[string]string {
	names := map[string]string{}
	for _, s := range f.Imports {
		path := strings.Trim(s.Path.Value, `"`)
		name := path[strings.LastIndex(path, "/")+1:]
		if s.Name != nil {
			name = s.Name.Name
		}
		names[name] = path
	}
	return names
}

// pkgSelectors returns "importpath.Name" -> positions of every selector on an
// imported package in f.
func pkgSelectors(fset *token.FileSet, f *ast.File) map[string][]string {
	names := importNames(f)
	out := map[string][]string{}
	ast.Inspect(f, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if id, ok := sel.X.(*ast.Ident); ok && names[id.Name] != "" {
				k := names[id.Name] + "." + sel.Sel.Name
				out[k] = append(out[k], fset.Position(sel.Pos()).String())
			}
		}
		return true
	})
	return out
}

// backgroundRoots are the app files that start a context of their own, each
// with why no caller's context fits. A new one needs the same kind of reason.
var backgroundRoots = map[string]string{
	"capture/app/consentcache.go": "the cache's sweeper lives as long as the cache; Close cancels it",
	"capture/app/recorder.go":     "the recorder's writer lives as long as the recorder; Close cancels it",
	"execution/app/holds.go":      "a Hold outlives the call that takes it and ends with the hold's own done",
	"host/app/boot.go":            "a failed boot releases what it took after the boot context is gone, bounded by the drain deadline",
	"monitor/app/fire.go":         "a dead monitor's processes are let go after the Tx that ended its item commits, and that Tx's context refuses the Tx the world's opening takes; bounded by the release timeout",
}

// TestHardBans holds three rules of principles section 5 that no code breaks
// today: domain and app read no environment variables (configuration comes
// in from cmd), domain logs nothing (it returns what happened), and app
// starts no context of its own outside backgroundRoots.
func TestHardBans(t *testing.T) {
	t.Parallel()
	files, err := moduleProdFiles()
	if err != nil {
		t.Fatal(err)
	}
	used := map[string]bool{}
	for _, pf := range files {
		r := role(pf.pkg)
		for _, v := range bans(pf, r, used) {
			t.Error(v)
		}
	}
	for _, k := range sortedKeys(backgroundRoots) {
		if !used[k] {
			t.Errorf("backgroundRoots: %s starts no context any more; remove the entry", k)
		}
	}
}

var envCalls = []string{
	"os.Getenv", "os.LookupEnv", "os.Environ", "os.ExpandEnv",
	"os.Setenv", "os.Unsetenv", "os.Clearenv",
	"syscall.Getenv", "syscall.Setenv", "syscall.Unsetenv", "syscall.Clearenv",
}

// bans is pf's violations of the hard-ban rules for a package of role r; used
// collects the backgroundRoots entries that matched.
func bans(pf prodFile, r string, used map[string]bool) []string {
	if r != "domain" && r != "app" {
		return nil
	}
	var out []string
	sels := pkgSelectors(pf.fset, pf.f)
	for _, ref := range envCalls {
		for _, pos := range sels[ref] {
			out = append(out, pos+": "+ref+" in "+r+"; configuration comes in from cmd")
		}
	}
	for _, pos := range sels["os.Exit"] {
		out = append(out, pos+": os.Exit in "+r+"; only cmd exits the process")
	}
	if r == "domain" {
		for _, s := range pf.f.Imports {
			if p := strings.Trim(s.Path.Value, `"`); p == "log" || p == "log/slog" {
				out = append(out, pf.fset.Position(s.Pos()).String()+": domain imports "+p+"; return what happened instead")
			}
		}
		for _, ref := range []string{"context.Background", "context.TODO"} {
			for _, pos := range sels[ref] {
				out = append(out, pos+": "+ref+" in domain; domain starts no context of its own")
			}
		}
	}
	if r == "app" {
		for _, ref := range []string{"context.Background", "context.TODO"} {
			for _, pos := range sels[ref] {
				if _, ok := backgroundRoots[pf.rel]; ok {
					used[pf.rel] = true
					continue
				}
				out = append(out, pos+": "+ref+" in app; take the caller's context (or record why in backgroundRoots)")
			}
		}
	}
	return out
}

// TestBanRules plants each banned use once in a package of each role and
// checks only the role it is banned in reports it.
func TestBanRules(t *testing.T) {
	t.Parallel()
	src := `package x
import (
	"context"
	"log/slog"
	sys "os"
	"syscall"
)
func f() {
	_ = sys.Getenv("A")
	_ = sys.Setenv("A", "1")
	_ = syscall.Setenv("A", "1")
	sys.Exit(1)
	_ = context.Background()
	slog.Info("x")
}`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "x.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		pkg, rel string
		want     []string
	}{
		{"conversation/domain", "conversation/domain/x.go", []string{"os.Getenv in domain", "os.Setenv in domain", "syscall.Setenv in domain", "os.Exit in domain", "domain imports log/slog", "context.Background in domain"}},
		{"run/app", "run/app/x.go", []string{"os.Getenv in app", "os.Setenv in app", "syscall.Setenv in app", "os.Exit in app", "context.Background in app"}},
		{"run/app/loop", "run/app/loop/x.go", []string{"os.Getenv in app", "os.Setenv in app", "syscall.Setenv in app", "os.Exit in app", "context.Background in app"}},
		{"host/app", "host/app/boot.go", []string{"os.Getenv in app", "os.Setenv in app", "syscall.Setenv in app", "os.Exit in app"}},
		{"store/app", "store/app/x.go", nil}, // L0: store is the engine, not a context
		{"run/data", "run/data/x.go", nil},
		{"host/wire", "host/wire/x.go", nil},
	}
	for _, c := range cases {
		used := map[string]bool{}
		got := bans(prodFile{c.rel, c.pkg, fset, f}, role(c.pkg), used)
		if len(got) != len(c.want) {
			t.Errorf("%s: got %q, want %q", c.pkg, got, c.want)
			continue
		}
		for i, w := range c.want {
			if !strings.Contains(got[i], w) {
				t.Errorf("%s: violation %d = %q, want it to say %q", c.pkg, i, got[i], w)
			}
		}
	}
}
