package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// EndTree is the one way an execution ends, so the aggregate's
// End(head, lease, outcome, result, at) is called only in the end
// function's file. Its five arguments tell it apart from the module's
// other End methods.
const endTreeFile = "execution/app/endtree.go"

func executionEndCalls(fset *token.FileSet, f *ast.File) []string {
	var out []string
	ast.Inspect(f, func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok || len(c.Args) != 5 {
			return true
		}
		if sel, ok := c.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "End" {
			out = append(out, fset.Position(c.Pos()).String())
		}
		return true
	})
	return out
}

func executionEndsOutside(root string) ([]string, error) {
	var out []string
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && path != root && (skipDir(d.Name()) || nestedModule(path)):
			return filepath.SkipDir
		case d.IsDir():
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = logical(rel)
		if rel == endTreeFile {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		out = append(out, executionEndCalls(fset, f)...)
		return nil
	})
	return out, err
}

func TestOnlyEndTreeEndsExecutions(t *testing.T) {
	t.Parallel()
	calls, err := executionEndsOutside(moduleRoot)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range calls {
		t.Errorf("%s: an execution ends only in %s (D-r4-3)", c, endTreeFile)
	}
}

func TestExecutionEndRule(t *testing.T) {
	t.Parallel()
	src := "package x\n" +
		"func f(e *E, it *I) {\n" +
		"	e.End(h, l, o, r, at)\n" +
		"	it.End(lease, out, now)\n" +
		"	u.Items.End(ctx, no, lease, out, now, spec)\n" +
		"}\n"
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "x.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := executionEndCalls(fset, f); len(got) != 1 {
		t.Fatalf("calls = %v, want the five-argument End only", got)
	}
}
