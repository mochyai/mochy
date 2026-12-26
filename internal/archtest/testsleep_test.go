package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// bareTimeAfterAllow ratchets the real wall-clock bare `<-time.After(...)`
// calls in *_test.go that sit outside `select` clauses and outside
// `synctest.Test` virtual-clock bubbles. Each entry records its exact count
// and reason so counts only shrink (AGENTS.md section 6).
var bareTimeAfterAllow = map[string]countedReason{
	"store/pg/on_test.go": {1, "verifies negative max-lifetime never closes a connection by waiting past the pool cleaner period"},
}

type countedReason struct {
	count  int
	reason string
}

// TestNoBareTimeAfterInTests catches bare `<-time.After(...)` sleeps in
// *_test.go while structurally excluding select timeouts (`case <-time.After`)
// and virtual-clock advances inside `synctest.Test` / `synctest.Run` bubbles.
func TestNoBareTimeAfterInTests(t *testing.T) {
	t.Parallel()
	found, err := bareTimeAfterCalls(moduleRoot)
	if err != nil {
		t.Fatal(err)
	}
	for _, msg := range checkBareTimeAfter(found, bareTimeAfterAllow) {
		t.Error(msg)
	}
}

func bareTimeAfterCalls(root string) (map[string][]string, error) {
	hits := map[string][]string{}
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && path != root && (skipDir(d.Name()) || nestedModule(path) || d.Name() == "web"):
			return filepath.SkipDir
		case d.IsDir() || !strings.HasSuffix(path, "_test.go"):
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = logical(filepath.ToSlash(rel))
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		if ps := fileBareTimeAfter(fset, f); len(ps) > 0 {
			hits[rel] = ps
		}
		return nil
	})
	return hits, err
}

func checkBareTimeAfter(found map[string][]string, allow map[string]countedReason) []string {
	var out []string
	for _, rel := range sortedKeys(found) {
		ps := found[rel]
		a, ok := allow[rel]
		if !ok {
			for _, pos := range ps {
				out = append(out, pos+": bare <-time.After in test; wait for an observable event, use select, or run inside synctest")
			}
			continue
		}
		if len(ps) > a.count {
			out = append(out, rel+": bare <-time.After count grew to "+strconv.Itoa(len(ps))+", allowed "+strconv.Itoa(a.count))
		}
	}
	for _, rel := range sortedKeys(allow) {
		got := len(found[rel])
		if got == 0 {
			out = append(out, "bareTimeAfterAllow: "+rel+" has no bare <-time.After left; remove the entry")
		} else if got < allow[rel].count {
			out = append(out, "bareTimeAfterAllow: "+rel+" count dropped to "+strconv.Itoa(got)+"; lower allowed count from "+strconv.Itoa(allow[rel].count))
		}
	}
	return out
}

// fileBareTimeAfter returns positions of bare `<-time.After(...)` expressions
// outside select CommClause headers and outside synctest.Test/synctest.Run
// callback bodies.
func fileBareTimeAfter(fset *token.FileSet, f *ast.File) []string {
	timeNames := map[string]bool{}
	synctestNames := map[string]bool{}
	dotTime := false
	for _, s := range f.Imports {
		p, err := strconv.Unquote(s.Path.Value)
		if err != nil {
			continue
		}
		switch p {
		case "time":
			if s.Name == nil {
				timeNames["time"] = true
			} else if s.Name.Name == "." {
				dotTime = true
			} else if s.Name.Name != "_" {
				timeNames[s.Name.Name] = true
			}
		case "testing/synctest":
			if s.Name == nil {
				synctestNames["synctest"] = true
			} else if s.Name.Name != "_" && s.Name.Name != "." {
				synctestNames[s.Name.Name] = true
			}
		}
	}
	if len(timeNames) == 0 && !dotTime {
		return nil
	}

	isTimeAfterCall := func(e ast.Expr) bool {
		call, ok := e.(*ast.CallExpr)
		if !ok {
			return false
		}
		switch fn := call.Fun.(type) {
		case *ast.SelectorExpr:
			id, ok := fn.X.(*ast.Ident)
			return ok && timeNames[id.Name] && fn.Sel.Name == "After"
		case *ast.Ident:
			return dotTime && fn.Name == "After"
		}
		return false
	}

	isSynctestCall := func(call *ast.CallExpr) bool {
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || (sel.Sel.Name != "Test" && sel.Sel.Name != "Run") {
			return false
		}
		id, ok := sel.X.(*ast.Ident)
		return ok && synctestNames[id.Name]
	}

	isSynctestWait := func(call *ast.CallExpr) bool {
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Wait" {
			return false
		}
		id, ok := sel.X.(*ast.Ident)
		return ok && synctestNames[id.Name]
	}

	bodyCallsSynctestWait := func(body *ast.BlockStmt) bool {
		if body == nil || len(synctestNames) == 0 {
			return false
		}
		found := false
		ast.Inspect(body, func(n ast.Node) bool {
			if found {
				return false
			}
			if _, isLit := n.(*ast.FuncLit); isLit {
				return false
			}
			if c, ok := n.(*ast.CallExpr); ok && isSynctestWait(c) {
				found = true
				return false
			}
			return true
		})
		return found
	}

	var out []string
	var walk func(n ast.Node, inSynctest bool, selectCommRecv *ast.UnaryExpr)
	walk = func(n ast.Node, inSynctest bool, selectCommRecv *ast.UnaryExpr) {
		if n == nil {
			return
		}
		ast.Inspect(n, func(cur ast.Node) bool {
			if cur == nil {
				return false
			}
			switch x := cur.(type) {
			case *ast.FuncDecl:
				if !inSynctest && bodyCallsSynctestWait(x.Body) {
					walk(x.Body, true, nil)
					return false
				}
			case *ast.CallExpr:
				if !inSynctest && isSynctestCall(x) {
					for _, arg := range x.Args {
						if lit, ok := arg.(*ast.FuncLit); ok {
							walk(lit.Body, true, nil)
						} else {
							walk(arg, false, nil)
						}
					}
					return false
				}
			case *ast.CommClause:
				var commRecv *ast.UnaryExpr
				switch c := x.Comm.(type) {
				case *ast.ExprStmt:
					if u, ok := c.X.(*ast.UnaryExpr); ok && u.Op == token.ARROW {
						commRecv = u
					}
				case *ast.AssignStmt:
					if len(c.Rhs) == 1 {
						if u, ok := c.Rhs[0].(*ast.UnaryExpr); ok && u.Op == token.ARROW {
							commRecv = u
						}
					}
				}
				if x.Comm != nil {
					walk(x.Comm, inSynctest, commRecv)
				}
				for _, st := range x.Body {
					walk(st, inSynctest, nil)
				}
				return false
			case *ast.UnaryExpr:
				if x.Op == token.ARROW && x != selectCommRecv && !inSynctest && isTimeAfterCall(x.X) {
					out = append(out, fset.Position(x.Pos()).String())
				}
			}
			return true
		})
	}
	walk(f, false, nil)
	return out
}

func TestBareTimeAfterRules(t *testing.T) {
	t.Parallel()
	src := `package x_test
import (
	"testing"
	"testing/synctest"
	tm "time"
)
func TestSamples(t *testing.T) {
	ch := make(chan int)
	select {
	case <-ch:
	case <-tm.After(1):
	case v := <-tm.After(2):
		_ = v
		<-tm.After(3) // inside case body, not the case guard: reported
	}
	synctest.Test(t, func(t *testing.T) {
		<-tm.After(4) // inside synctest bubble: allowed
	})
	<-tm.After(5) // bare wall-clock wait: reported
}
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "x_test.go", src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	got := fileBareTimeAfter(fset, f)
	want := []string{"x_test.go:14:3", "x_test.go:19:2"}
	if !slices.Equal(got, want) {
		t.Fatalf("fileBareTimeAfter = %v, want %v", got, want)
	}

	errs := checkBareTimeAfter(
		map[string][]string{"a/a_test.go": {"a/a_test.go:10:2"}, "b/b_test.go": {"b/b_test.go:5:2", "b/b_test.go:6:2"}},
		map[string]countedReason{"b/b_test.go": {1, "one"}, "c/c_test.go": {1, "stale"}},
	)
	if len(errs) != 3 {
		t.Fatalf("checkBareTimeAfter = %q, want 3 errors", errs)
	}
}
