package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// D-r4-2: the stopping state is the one cancel mark and only execution
// writes it. Comparing a state with StateStopping is a read and allowed
// anywhere; assigning it, putting it in a composite literal, or SQL that
// sets state to 'stopping' is a write.
var setsStopping = regexp.MustCompile(`(?i)\bstate\s*=\s*'stopping'`)

// stoppingWrites returns the positions of stopping writes in f.
func stoppingWrites(fset *token.FileSet, f *ast.File) []string {
	var out []string
	isStopping := func(e ast.Expr) bool {
		switch x := e.(type) {
		case *ast.Ident:
			return x.Name == "StateStopping"
		case *ast.SelectorExpr:
			return x.Sel.Name == "StateStopping"
		}
		return false
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.AssignStmt:
			for _, r := range x.Rhs {
				if isStopping(r) {
					out = append(out, fset.Position(r.Pos()).String())
				}
			}
		case *ast.KeyValueExpr:
			if isStopping(x.Value) {
				out = append(out, fset.Position(x.Value.Pos()).String())
			}
		case *ast.BasicLit:
			if x.Kind == token.STRING && setsStopping.MatchString(x.Value) && strings.Contains(strings.ToUpper(x.Value), "UPDATE") {
				out = append(out, fset.Position(x.Pos()).String())
			}
		}
		return true
	})
	return out
}

func stoppingWritesOutside(root, owner string) ([]string, error) {
	var out []string
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && path != root && skipDir(d.Name()):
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
		if top(logical(rel)) == owner {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		out = append(out, stoppingWrites(fset, f)...)
		return nil
	})
	return out, err
}

func TestOnlyExecutionWritesStopping(t *testing.T) {
	t.Parallel()
	writes, err := stoppingWritesOutside(moduleRoot, "execution")
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range writes {
		t.Errorf("%s: only execution writes the stopping state (D-r4-2)", w)
	}
}

func TestStoppingWriteRule(t *testing.T) {
	t.Parallel()
	src := "package x\n" +
		"func f(e *E, s *S) {\n" +
		"	_ = e.State() == domain.StateStopping\n" +
		"	s.State = domain.StateStopping\n" +
		"	_ = S{State: StateStopping}\n" +
		"	_ = `UPDATE execution_executions SET state = 'stopping' WHERE id = ?`\n" +
		"	_ = `SELECT id FROM execution_executions WHERE state = 'stopping'`\n" +
		"}\n"
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "x.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	got := stoppingWrites(fset, f)
	if len(got) != 3 {
		t.Fatalf("writes = %v, want the assignment, the literal and the UPDATE only", got)
	}
}
