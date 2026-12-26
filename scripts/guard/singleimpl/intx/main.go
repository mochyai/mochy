// Command intx lists the writes an InTx closure makes to variables declared
// outside it. A transaction's closure runs again whenever the engine redoes
// the transaction (a serialization failure, a deadlock, a busy database), so
// state it leaves outside itself must not depend on how many times it ran
// (AGENTS.md red line 10): counts, handles and caches belong on the Tx's
// OnCommit and Done. It is the intx_capture rule of scripts/guard/ratchet.sh.
//
//	go run ./intx <module dir>
//
// Every production package of the module is loaded. A closure counts when it
// is a function literal passed to a call of a function or method named InTx
// or inTx (or prefixed with InTx/inTx, covering context wrappers over it).
// Inside it, nested literals included, a write is an assignment,
// op-assignment, ++/--, or builtin mutation (delete, copy, non-leading clear)
// whose target is rooted at a variable declared outside the closure: the
// variable itself, a field, an element or what it points to. A variable the
// closure resets in its leading statements (`x = nil`, `x = T{}`,
// `x = x[:0]`, `clear(x)`) starts over on every run and is not counted. Output is one
// line per write, "path:line: name written inside an InTx closure", paths
// relative to the module directory.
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

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: intx <module dir>")
		os.Exit(2)
	}
	lines, err := run(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, "intx:", err)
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
	cfg := &packages.Config{Dir: root, Env: append(os.Environ(), "GOWORK=off"),
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedTypes | packages.NeedTypesInfo | packages.NeedSyntax}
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
			for _, w := range fileWrites(p.TypesInfo, f) {
				pos := p.Fset.Position(w.pos)
				rel, err := filepath.Rel(root, pos.Filename)
				if err != nil || strings.HasPrefix(rel, "..") {
					continue
				}
				out = append(out, fmt.Sprintf("%s:%d: %s written inside an InTx closure", filepath.ToSlash(rel), pos.Line, w.name))
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

type write struct {
	pos  token.Pos
	name string
}

// fileWrites is every counted write in f's InTx closures.
func fileWrites(info *types.Info, f *ast.File) []write {
	var out []write
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || !isInTx(call.Fun) {
			return true
		}
		for _, a := range call.Args {
			if lit, ok := a.(*ast.FuncLit); ok {
				out = append(out, closureWrites(info, lit)...)
			}
		}
		return true
	})
	return out
}

func isInTx(fun ast.Expr) bool {
	switch f := fun.(type) {
	case *ast.Ident:
		return isInTxName(f.Name)
	case *ast.SelectorExpr:
		return isInTxName(f.Sel.Name)
	case *ast.IndexExpr: // a generic function instantiated by hand
		return isInTx(f.X)
	case *ast.IndexListExpr: // a generic function with multiple type args
		return isInTx(f.X)
	}
	return false
}

func isInTxName(name string) bool {
	return strings.HasPrefix(name, "InTx") || strings.HasPrefix(name, "inTx")
}

// closureWrites is the writes lit makes to variables declared outside it,
// less the ones its leading statements reset.
func closureWrites(info *types.Info, lit *ast.FuncLit) []write {
	inside := func(v *types.Var) bool { return v.Pos() >= lit.Pos() && v.Pos() < lit.End() }
	reset := resets(info, lit.Body)
	var out []write
	check := func(lhs ast.Expr) {
		v := rootVar(info, lhs)
		if v == nil || inside(v) || reset[v] {
			return
		}
		out = append(out, write{lhs.Pos(), types.ExprString(lhs)})
	}
	ast.Inspect(lit.Body, func(n ast.Node) bool {
		switch s := n.(type) {
		case *ast.CallExpr:
			// The callback runs only after the transaction commits, so its
			// writes do not leak state from an attempt that gets redone.
			if sel, ok := s.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "OnCommit" {
				return false
			}
			// Builtin mutators (delete, copy, non-leading clear) write to their
			// first argument without an assignment statement.
			if len(s.Args) >= 1 && (isBuiltin(info, s.Fun, "delete") || isBuiltin(info, s.Fun, "copy") || isBuiltin(info, s.Fun, "clear")) {
				check(s.Args[0])
			}
		case *ast.AssignStmt:
			if s.Tok != token.DEFINE {
				for _, l := range s.Lhs {
					check(l)
				}
			}
		case *ast.IncDecStmt:
			check(s.X)
		case *ast.RangeStmt:
			if s.Tok == token.ASSIGN {
				for _, l := range []ast.Expr{s.Key, s.Value} {
					if l != nil {
						check(l)
					}
				}
			}
		}
		return true
	})
	return out
}

// rootVar is the variable a write target is rooted at: x in x, x.f, x[i],
// *x, or the package variable in pkg.V. nil for the blank identifier and for
// targets rooted at a call.
func rootVar(info *types.Info, e ast.Expr) *types.Var {
	switch x := e.(type) {
	case *ast.Ident:
		v, _ := info.Uses[x].(*types.Var)
		return v
	case *ast.SelectorExpr:
		if id, ok := x.X.(*ast.Ident); ok {
			if _, isPkg := info.Uses[id].(*types.PkgName); isPkg {
				return rootVar(info, x.Sel)
			}
		}
		return rootVar(info, x.X)
	case *ast.IndexExpr:
		return rootVar(info, x.X)
	case *ast.IndexListExpr:
		return rootVar(info, x.X)
	case *ast.StarExpr:
		return rootVar(info, x.X)
	case *ast.ParenExpr:
		return rootVar(info, x.X)
	}
	return nil
}

// resets is the variables body's leading statements set to a fresh value:
// `x = nil`, a literal, `make(...)`, `&T{}`, `x = x[:0]`, or `clear(x)`.
func resets(info *types.Info, body *ast.BlockStmt) map[*types.Var]bool {
	out := map[*types.Var]bool{}
	for _, st := range body.List {
		vars, ok := resetStmt(info, st)
		if !ok {
			break
		}
		for _, v := range vars {
			out[v] = true
		}
	}
	return out
}

func resetStmt(info *types.Info, st ast.Stmt) ([]*types.Var, bool) {
	switch s := st.(type) {
	case *ast.ExprStmt:
		call, ok := s.X.(*ast.CallExpr)
		if !ok || len(call.Args) != 1 || !isBuiltin(info, call.Fun, "clear") {
			return nil, false
		}
		id, ok := call.Args[0].(*ast.Ident)
		if v, isVar := info.Uses[id].(*types.Var); ok && isVar {
			return []*types.Var{v}, true
		}
	case *ast.AssignStmt:
		if s.Tok != token.ASSIGN || len(s.Lhs) != len(s.Rhs) {
			return nil, false
		}
		var vars []*types.Var
		for i, l := range s.Lhs {
			id, ok := l.(*ast.Ident)
			v, isVar := info.Uses[id].(*types.Var)
			if !ok || !isVar || !fresh(info, id, s.Rhs[i]) {
				return nil, false
			}
			vars = append(vars, v)
		}
		return vars, true
	}
	return nil, false
}

// fresh reports whether e is a value that does not carry x's last one.
func fresh(info *types.Info, x *ast.Ident, e ast.Expr) bool {
	switch r := e.(type) {
	case *ast.Ident:
		_, isNil := info.Uses[r].(*types.Nil)
		return isNil || r.Name == "false" || r.Name == "true"
	case *ast.BasicLit, *ast.CompositeLit:
		return true
	case *ast.UnaryExpr:
		_, lit := r.X.(*ast.CompositeLit)
		return r.Op == token.AND && lit
	case *ast.CallExpr:
		return isBuiltin(info, r.Fun, "make")
	case *ast.SliceExpr:
		id, ok := r.X.(*ast.Ident)
		hi, isLit := r.High.(*ast.BasicLit)
		return ok && info.Uses[id] == info.Uses[x] && r.Low == nil && isLit && hi.Value == "0"
	}
	return false
}

func isBuiltin(info *types.Info, fun ast.Expr, name string) bool {
	id, ok := fun.(*ast.Ident)
	if !ok || id.Name != name {
		return false
	}
	_, b := info.Uses[id].(*types.Builtin)
	return b
}
