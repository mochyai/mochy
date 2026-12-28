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
	"slices"
	"strings"

	"golang.org/x/tools/go/packages"
)

var errorIface = types.Universe.Lookup("error").Type().Underlying().(*types.Interface)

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
			src, err := os.ReadFile(fname)
			if err != nil {
				return nil, err
			}
			for _, d := range fileDiscards(p.Fset, p.TypesInfo, f, src) {
				pos := p.Fset.Position(d.pos)
				out = append(out, fmt.Sprintf("%s:%d: error result of %s discarded with _", rel, pos.Line, d.call))
			}
		}
	}
	slices.Sort(out)
	return out, nil
}

type discard struct {
	pos  token.Pos
	call string
}

func fileDiscards(fset *token.FileSet, info *types.Info, f *ast.File, src []byte) []discard {
	commentsByLine := nonEmptyCommentsByLine(fset, f)
	var out []discard
	ast.Inspect(f, func(n ast.Node) bool {
		switch s := n.(type) {
		case *ast.AssignStmt:
			if len(s.Lhs) < 2 || len(s.Rhs) == 0 {
				return true
			}
			if stmtHasTrailingComment(fset, s, commentsByLine, src) {
				return true
			}
			out = append(out, checkBindings(info, s.Lhs, s.Rhs)...)
		case *ast.ValueSpec:
			if len(s.Names) < 2 || len(s.Values) == 0 {
				return true
			}
			if stmtHasTrailingComment(fset, s, commentsByLine, src) {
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

// nonEmptyCommentsByLine indexes every non-empty comment in f by its starting line.
func nonEmptyCommentsByLine(fset *token.FileSet, f *ast.File) map[int][]*ast.Comment {
	byLine := map[int][]*ast.Comment{}
	for _, cg := range f.Comments {
		for _, c := range cg.List {
			text := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(c.Text, "//"), "/*"))
			text = strings.TrimSpace(strings.TrimSuffix(text, "*/"))
			if text == "" {
				continue
			}
			line := fset.Position(c.Pos()).Line
			byLine[line] = append(byLine[line], c)
		}
	}
	return byLine
}

// stmtHasTrailingComment reports whether the statement's end line carries a
// non-empty AST comment placed directly after n.End() with only whitespace
// between n.End() and the comment (so an unrelated comment after `; other()`
// on the same line does not exempt n).
func stmtHasTrailingComment(fset *token.FileSet, n ast.Node, byLine map[int][]*ast.Comment, src []byte) bool {
	endPos := fset.Position(n.End())
	for _, c := range byLine[endPos.Line] {
		if c.Pos() <= n.End() {
			continue
		}
		cOff := fset.Position(c.Pos()).Offset
		if endPos.Offset >= 0 && cOff >= endPos.Offset && cOff <= len(src) {
			if strings.TrimSpace(string(src[endPos.Offset:cOff])) == "" {
				return true
			}
		}
	}
	return false
}

func checkBindings(info *types.Info, lhs, rhs []ast.Expr) []discard {
	var out []discard
	if len(rhs) == 1 && len(lhs) >= 2 {
		call, ok := ast.Unparen(rhs[0]).(*ast.CallExpr)
		if !ok {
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
		// Allow `_, ok := errors.AsType[T](err)` where the caller checks whether
		// err matches target error type T without needing the extracted value.
		if isErrorsAsTypeCall(info, call) && len(lhs) == 2 && isBlank(lhs[0]) && !isBlank(lhs[1]) {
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
			call, ok := ast.Unparen(rhs[i]).(*ast.CallExpr)
			if !ok {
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

func isErrorsAsTypeCall(info *types.Info, call *ast.CallExpr) bool {
	fun := ast.Unparen(call.Fun)
	switch f := fun.(type) {
	case *ast.IndexExpr:
		fun = ast.Unparen(f.X)
	case *ast.IndexListExpr:
		fun = ast.Unparen(f.X)
	}
	sel, ok := fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	fn, ok := info.Uses[sel.Sel].(*types.Func)
	return ok && fn.Pkg() != nil && fn.Pkg().Path() == "errors" && fn.Name() == "AsType"
}
