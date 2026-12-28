package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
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
		path, err := strconv.Unquote(s.Path.Value)
		if err != nil {
			continue
		}
		name := path[strings.LastIndex(path, "/")+1:]
		if s.Name != nil {
			if s.Name.Name == "." || s.Name.Name == "_" {
				continue
			}
			name = s.Name.Name
		}
		names[name] = path
	}
	return names
}

// dotImports returns the positions of any dot-imports (`import . "pkg"`) of
// the named standard packages in f.
func dotImports(fset *token.FileSet, f *ast.File, pkgs ...string) map[string][]string {
	want := map[string]bool{}
	for _, p := range pkgs {
		want[p] = true
	}
	out := map[string][]string{}
	for _, s := range f.Imports {
		if s.Name == nil || s.Name.Name != "." {
			continue
		}
		path, err := strconv.Unquote(s.Path.Value)
		if err == nil && want[path] {
			out[path] = append(out[path], fset.Position(s.Pos()).String())
		}
	}
	return out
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

// withoutCancelAllow ratchets app-layer files that detach cancellation with
// context.WithoutCancel, recording exact counts and reasons so calls only
// shrink or stay explicitly audited (AGENTS.md section 6).
var withoutCancelAllow = map[string]countedReason{
	"activity/app/follow.go":           {1, "long-lived follow stream derives its own cancellable lifecycle from caller values"},
	"environment/app/holds.go":         {1, "post-cancel hold release must persist after caller ctx ends"},
	"environment/app/lifecycle.go":     {3, "post-cancel hold-release warning, world lifecycle cancel-cause, and terminal world state publish"},
	"environment/app/lifecycle_ops.go": {2, "post-cancel terminal world state publish and final reload"},
	"environment/app/sandbox_user.go":  {4, "post-cancel browser hold release and structured warning logs"},
	"execution/app/held.go":            {1, "held-execution transition completes under lease ownership after caller ctx ends"},
	"host/app/drain.go":                {1, "drain runs after shutdown signal cancels the server root ctx, bounded by drain deadline"},
	"machine/app/connect.go":           {1, "machine disconnect cleanup outlives cancelled connection ctx"},
	"machine/app/invoke.go":            {3, "asynchronous ephemeral/detached call cancellation and detached invocation ctx"},
	"memory/app/reset.go":              {1, "memory reset finishes cleanup once admitted"},
	"model/app/chainstate.go":          {3, "bounded channel failure/cooldown state writes outlive cancelled upstream attempt"},
	"model/app/usagelog.go":            {1, "billing usage finish must record consumed tokens after client ctx cancels"},
	"monitor/app/check.go":             {3, "bounded stop, kill, and hold release after monitor ctx ends"},
	"monitor/app/holds.go":             {1, "releases monitor hold after stream process stop completes"},
	"run/app/await.go":                 {1, "bounded commit grace for terminal await result after cancel"},
	"run/app/end.go":                   {1, "bounded terminal run end write after stop/cancel"},
	"run/app/loop/call.go":             {1, "bounded stop cleanup after model call cancel"},
	"run/app/loop/drive.go":            {1, "bounded stop persistence after drive loop cancel"},
	"run/app/loop/takeover.go":         {1, "bounded takeover cleanup after cancel"},
	"tools/app/await.go":               {2, "bounded background tool stop and output recording after cancel"},
	"tools/app/detach.go":              {1, "detached background command outlives originating turn ctx with its own cancel cause"},
	"tools/app/fstool/move.go":         {1, "bounded rollback cleanup of destination on move failure after cancel"},
	"tools/app/resume.go":              {3, "bounded stop and detach cleanup on resumed tool calls after cancel"},
	"tools/app/shelltool/exec_read.go": {1, "bounded persistence of captured command output after cancel"},
	"tools/app/toolbase/release.go":    {1, "bounded world hold release after tool ctx cancels"},
	"work/app/attempt.go":              {1, "bounded attempt end persistence after work attempt ctx cancels"},
}

// TestHardBans holds hard-ban rules of principles section 5: domain and app
// read no environment variables (configuration comes in from cmd), domain logs
// nothing (it returns what happened), domain never starts a context or detaches
// cancellation, and app starts no root context outside backgroundRoots nor
// detaches cancellation outside withoutCancelAllow.
func TestHardBans(t *testing.T) {
	t.Parallel()
	files, err := moduleProdFiles()
	if err != nil {
		t.Fatal(err)
	}
	used := map[string]bool{}
	wcCounts := map[string]int{}
	for _, pf := range files {
		r := role(pf.pkg)
		for _, v := range bans(pf, r, used, wcCounts) {
			t.Error(v)
		}
	}
	for _, k := range sortedKeys(backgroundRoots) {
		if !used[k] {
			t.Errorf("backgroundRoots: %s starts no context any more; remove the entry", k)
		}
	}
	for _, k := range sortedKeys(withoutCancelAllow) {
		got := wcCounts[k]
		want := withoutCancelAllow[k].count
		if got == 0 {
			t.Errorf("withoutCancelAllow: %s has no context.WithoutCancel left; remove the entry", k)
		} else if got < want {
			t.Errorf("withoutCancelAllow: %s count dropped to %d; lower allowed count from %d", k, got, want)
		}
	}
}

var envCalls = []string{
	"os.Getenv", "os.LookupEnv", "os.Environ", "os.ExpandEnv",
	"os.Setenv", "os.Unsetenv", "os.Clearenv",
	"syscall.Getenv", "syscall.Setenv", "syscall.Unsetenv", "syscall.Clearenv",
}

// bans is pf's violations of the hard-ban rules for a package of role r; used
// collects the backgroundRoots entries that matched and wcCounts tallies
// app-layer context.WithoutCancel calls per file.
func bans(pf prodFile, r string, used map[string]bool, wcCounts map[string]int) []string {
	if r != "domain" && r != "app" {
		return nil
	}
	var out []string
	for pkg, positions := range dotImports(pf.fset, pf.f, "context", "os", "syscall") {
		for _, pos := range positions {
			out = append(out, pos+": dot-import of "+pkg+" in "+r+" is banned")
		}
	}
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
			if p, err := strconv.Unquote(s.Path.Value); err == nil && (p == "log" || p == "log/slog") {
				out = append(out, pf.fset.Position(s.Pos()).String()+": domain imports "+p+"; return what happened instead")
			}
		}
		for _, ref := range []string{"context.Background", "context.TODO", "context.WithoutCancel"} {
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
		if positions := sels["context.WithoutCancel"]; len(positions) > 0 {
			wcCounts[pf.rel] += len(positions)
			a, ok := withoutCancelAllow[pf.rel]
			if !ok {
				for _, pos := range positions {
					out = append(out, pos+": context.WithoutCancel in app; bound cleanup or record why in withoutCancelAllow")
				}
			} else if wcCounts[pf.rel] > a.count {
				out = append(out, positions[len(positions)-1]+": context.WithoutCancel count in "+pf.rel+" grew to "+strconv.Itoa(wcCounts[pf.rel])+", allowed "+strconv.Itoa(a.count))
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
func f(ctx context.Context) {
	_ = sys.Getenv("A")
	_ = sys.Setenv("A", "1")
	_ = syscall.Setenv("A", "1")
	sys.Exit(1)
	_ = context.Background()
	_ = context.WithoutCancel(ctx)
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
		{"conversation/domain", "conversation/domain/x.go", []string{"os.Getenv in domain", "os.Setenv in domain", "syscall.Setenv in domain", "os.Exit in domain", "domain imports log/slog", "context.Background in domain", "context.WithoutCancel in domain"}},
		{"run/app", "run/app/x.go", []string{"os.Getenv in app", "os.Setenv in app", "syscall.Setenv in app", "os.Exit in app", "context.Background in app", "context.WithoutCancel in app"}},
		{"run/app/loop", "run/app/loop/x.go", []string{"os.Getenv in app", "os.Setenv in app", "syscall.Setenv in app", "os.Exit in app", "context.Background in app", "context.WithoutCancel in app"}},
		{"host/app", "host/app/boot.go", []string{"os.Getenv in app", "os.Setenv in app", "syscall.Setenv in app", "os.Exit in app", "context.WithoutCancel in app"}},
		{"run/app", "run/app/end.go", []string{"os.Getenv in app", "os.Setenv in app", "syscall.Setenv in app", "os.Exit in app", "context.Background in app"}},
		{"store/app", "store/app/x.go", nil}, // L0: store is the engine, not a context
		{"run/data", "run/data/x.go", nil},
		{"host/wire", "host/wire/x.go", nil},
	}
	for _, c := range cases {
		used := map[string]bool{}
		wc := map[string]int{}
		got := bans(prodFile{c.rel, c.pkg, fset, f}, role(c.pkg), used, wc)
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

	dotSrc := `package x
import . "context"
func f() { _ = Background() }`
	dotF, err := parser.ParseFile(fset, "dot.go", dotSrc, 0)
	if err != nil {
		t.Fatal(err)
	}
	dotGot := bans(prodFile{"run/app/dot.go", "run/app", fset, dotF}, role("run/app"), map[string]bool{}, map[string]int{})
	if len(dotGot) != 1 || !strings.Contains(dotGot[0], "dot-import of context in app") {
		t.Errorf("dot-import bans = %q, want dot-import of context in app", dotGot)
	}
}
