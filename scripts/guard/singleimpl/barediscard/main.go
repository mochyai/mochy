// Command barediscard lists production multi-return assignments and var specs
// (len(Lhs) >= 2) that discard an error-typed result with the blank identifier
// `_` without a justification comment on the statement (AGENTS.md red line 8).
// Single-return `_ = f()` is guarded separately by rule_bare_discard in
// scripts/guard/ratchet.conf.
//
//	go run ./barediscard <module dir>
package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/tools/go/packages"
)

var (
	errorIface = types.Universe.Lookup("error").Type().Underlying().(*types.Interface)
	exemptCall = regexp.MustCompile(`^(Close|CloseHandle|Rollback|Set[A-Za-z]*Deadline)$`)
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: barediscard <module dir>")
		os.Exit(2)
	}
	lines, err := run(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, "barediscard:", err)
		os.Exit(2)
	}
	for _, l := range lines {
		fmt.Println(l)
	}
}

func run(dir string) ([]string, error) {
	root, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	cfg := &packages.Config{
		Dir:  root,
		Env:  append(os.Environ(), "GOWORK=off"),
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedTypes | packages.NeedTypesInfo | packages.NeedSyntax,
	}
	pkgs, err := packages.Load(cfg, "./...")
	if err != nil {
		return nil, err
	}
	var errs []string
	packages.Visit(pkgs, nil, func(p *packages.Package) {
		for _, e := range p.Errors {
			errs = append(errs, e.Error())
		}
	})
	if len(errs) > 0 {
		return nil, fmt.Errorf("loading %s:\n%s", root, strings.Join(errs, "\n"))
	}
	var out []string
	for _, p := range pkgs {
		for _, f := range p.Syntax {
			fname := p.Fset.Position(f.Pos()).Filename
			rel, err := filepath.Rel(root, fname)
			if err != nil || strings.HasPrefix(rel, "..") {
				continue
			}
			rel = filepath.ToSlash(rel)
			if strings.HasSuffix(rel, "_test.go") || strings.Contains(rel, "/testdata/") {
				continue
			}
			for _, d := range fileDiscards(p.Fset, p.TypesInfo, f) {
				pos := p.Fset.Position(d.pos)
				out = append(out, fmt.Sprintf("%s:%d: error result of %s discarded with _", rel, pos.Line, d.call))
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

type discard struct {
	pos  token.Pos
	call string
}

func fileDiscards(fset *token.FileSet, info *types.Info, f *ast.File) []discard {
	commentLines := justifiedCommentLines(fset, f)
	var out []discard
	ast.Inspect(f, func(n ast.Node) bool {
		switch s := n.(type) {
		case *ast.AssignStmt:
			if len(s.Lhs) < 2 || len(s.Rhs) == 0 {
				return true
			}
			if stmtHasComment(fset, s, commentLines) {
				return true
			}
			out = append(out, checkBindings(info, s.Lhs, s.Rhs)...)
		case *ast.ValueSpec:
			if len(s.Names) < 2 || len(s.Values) == 0 {
				return true
			}
			if stmtHasComment(fset, s, commentLines) {
				return true
			}
			lhs := make([]ast.Expr, len(s.Names))
			for i, id := range s.Names {
				lhs[i] = id
			}
			out = append(out, checkBindings(info, lhs, s.Values)...)
		}
		return true
	})
	return out
}

// justifiedCommentLines returns every line carrying a non-empty comment in f.
func justifiedCommentLines(fset *token.FileSet, f *ast.File) map[int]bool {
	lines := map[int]bool{}
	for _, cg := range f.Comments {
		for _, c := range cg.List {
			text := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(c.Text, "//"), "/*"))
			text = strings.TrimSpace(strings.TrimSuffix(text, "*/"))
			if text == "" {
				continue
			}
			lines[fset.Position(c.Pos()).Line] = true
		}
	}
	return lines
}

// stmtHasComment reports whether the statement's start or end line carries a
// non-empty AST comment explaining why the discard is right.
func stmtHasComment(fset *token.FileSet, n ast.Node, commentLines map[int]bool) bool {
	start := fset.Position(n.Pos()).Line
	end := fset.Position(n.End()).Line
	return commentLines[start] || commentLines[end]
}

func checkBindings(info *types.Info, lhs, rhs []ast.Expr) []discard {
	var out []discard
	if len(rhs) == 1 && len(lhs) >= 2 {
		call, ok := rhs[0].(*ast.CallExpr)
		if !ok || isExemptCall(call) {
			return nil
		}
		tv, ok := info.Types[call]
		if !ok || tv.Type == nil {
			return nil
		}
		tup, ok := tv.Type.(*types.Tuple)
		if !ok || tup.Len() != len(lhs) {
			return nil
		}
		// Skip value-discard on comma-ok type queries such as
		// `_, ok := errors.AsType[*MyErr](err)` where the last return is bool
		// and the caller is inspecting ok rather than dropping a failure error.
		if isCommaOkTuple(tup) && isBlank(lhs[0]) && !isBlank(lhs[len(lhs)-1]) {
			return nil
		}
		for i, l := range lhs {
			if isBlank(l) && isErrorType(tup.At(i).Type()) {
				out = append(out, discard{pos: l.Pos(), call: types.ExprString(call.Fun)})
			}
		}
		return out
	}
	if len(rhs) == len(lhs) {
		for i, l := range lhs {
			if !isBlank(l) {
				continue
			}
			call, ok := rhs[i].(*ast.CallExpr)
			if !ok || isExemptCall(call) {
				continue
			}
			tv, ok := info.Types[call]
			if !ok || tv.Type == nil {
				continue
			}
			if isErrorType(tv.Type) {
				out = append(out, discard{pos: l.Pos(), call: types.ExprString(call.Fun)})
			}
		}
	}
	return out
}

func isBlank(e ast.Expr) bool {
	id, ok := e.(*ast.Ident)
	return ok && id.Name == "_"
}

func isErrorType(t types.Type) bool {
	if t == nil {
		return false
	}
	// Exclude untyped nil.
	if b, ok := t.(*types.Basic); ok && b.Kind() == types.UntypedNil {
		return false
	}
	return types.Implements(t, errorIface)
}

func isCommaOkTuple(tup *types.Tuple) bool {
	if tup.Len() != 2 {
		return false
	}
	b, ok := tup.At(1).Type().Underlying().(*types.Basic)
	return ok && b.Kind() == types.Bool
}

func isExemptCall(call *ast.CallExpr) bool {
	var name string
	switch fn := call.Fun.(type) {
	case *ast.SelectorExpr:
		name = fn.Sel.Name
	case *ast.Ident:
		name = fn.Name
	}
	return exemptCall.MatchString(name)
}
