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
// op-assignment, ++/--, channel send (`ch <- v`), or builtin mutation
// (delete, copy, close, non-leading clear) whose target is rooted at a variable
// declared outside the closure: the variable itself, a field, an element or
// what it points to. A variable the closure resets in its leading statements
// (`x = nil`, `x = T{}`, `x = x[:0]`, `clear(m)` on a map) starts over on every
// run and is not counted; `clear(s)` on a slice zeroes elements in place so
// indexed writes (`s[i] = ...`) are safe, while `append` still grows the slice
// and is reported. Output is one line per write, "path:line: name written
// inside an InTx closure", paths relative to the module directory.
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
	reset, clearedSlice, leadingClears := resets(info, lit.Body, inside)
	var out []write
	check := func(lhs ast.Expr) {
		v := rootVar(info, lhs)
		if v == nil || inside(v) || reset[v] {
			return
		}
		if clearedSlice[v] && isSliceIndexTarget(lhs) {
			return
		}
		out = append(out, write{lhs.Pos(), types.ExprString(lhs)})
	}
	checkNoReset := func(target ast.Expr) {
		v := rootVar(info, target)
		if v == nil || inside(v) {
			return
		}
		out = append(out, write{target.Pos(), types.ExprString(target)})
	}
	ast.Inspect(lit.Body, func(n ast.Node) bool {
		switch s := n.(type) {
		case *ast.CallExpr:
			// The callback runs only after the transaction commits, so its
			// writes do not leak state from an attempt that gets redone.
			if sel, ok := s.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "OnCommit" {
				return false
			}
			// Closing an outer channel is an irreversible side effect even if
			// earlier statements touched the variable; never exempt via reset.
			if len(s.Args) == 1 && isBuiltin(info, s.Fun, "close") {
				checkNoReset(s.Args[0])
			}
			// Builtin mutators (delete, copy, non-leading clear) write to their
			// first argument without an assignment statement.
			if len(s.Args) >= 1 && (isBuiltin(info, s.Fun, "delete") || isBuiltin(info, s.Fun, "copy") || (isBuiltin(info, s.Fun, "clear") && !leadingClears[s])) {
				check(s.Args[0])
			}
		case *ast.SendStmt:
			// Sending on an outer channel leaks across transaction redos and
			// cannot be undone by leading resets.
			checkNoReset(s.Chan)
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

// isSliceIndexTarget reports whether e targets an element (or field of an
// element) of a slice rather than reassigning the slice header itself.
func isSliceIndexTarget(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.IndexExpr, *ast.IndexListExpr:
		return true
	case *ast.SelectorExpr:
		return isSliceIndexTarget(x.X)
	case *ast.StarExpr:
		return isSliceIndexTarget(x.X)
	case *ast.ParenExpr:
		return isSliceIndexTarget(x.X)
	}
	return false
}

// resets returns:
//   - full: variables set to a fresh value in leading statements (`x = nil`,
//     literal/make/&T{} with no outer-var reads, `x = x[:0]`, `clear(m)` on a map)
//   - clearedSlice: slice variables cleared in leading statements (`clear(s)`),
//     which zeroes existing slots for indexed writes (`s[i] = ...`) but keeps len(s)
//   - leadingClears: the leading `clear(...)` CallExprs themselves
func resets(info *types.Info, body *ast.BlockStmt, inside func(*types.Var) bool) (full, clearedSlice map[*types.Var]bool, leadingClears map[*ast.CallExpr]bool) {
	full = map[*types.Var]bool{}
	clearedSlice = map[*types.Var]bool{}
	leadingClears = map[*ast.CallExpr]bool{}
	for _, st := range body.List {
		vars, sliceVar, clearCall, ok := resetStmt(info, st, inside)
		if !ok {
			break
		}
		for _, v := range vars {
			full[v] = true
		}
		if sliceVar != nil {
			clearedSlice[sliceVar] = true
		}
		if clearCall != nil {
			leadingClears[clearCall] = true
		}
	}
	return full, clearedSlice, leadingClears
}

func resetStmt(info *types.Info, st ast.Stmt, inside func(*types.Var) bool) ([]*types.Var, *types.Var, *ast.CallExpr, bool) {
	switch s := st.(type) {
	case *ast.ExprStmt:
		call, ok := s.X.(*ast.CallExpr)
		if !ok || len(call.Args) != 1 || !isBuiltin(info, call.Fun, "clear") {
			return nil, nil, nil, false
		}
		id, ok := call.Args[0].(*ast.Ident)
		if v, isVar := info.Uses[id].(*types.Var); ok && isVar {
			switch v.Type().Underlying().(type) {
			case *types.Map:
				return []*types.Var{v}, nil, call, true
			case *types.Slice:
				return nil, v, call, true
			}
		}
	case *ast.AssignStmt:
		if s.Tok != token.ASSIGN || len(s.Lhs) != len(s.Rhs) {
			return nil, nil, nil, false
		}
		var vars []*types.Var
		for i, l := range s.Lhs {
			id, ok := l.(*ast.Ident)
			v, isVar := info.Uses[id].(*types.Var)
			if !ok || !isVar || !fresh(info, id, s.Rhs[i], inside) {
				return nil, nil, nil, false
			}
			vars = append(vars, v)
		}
		return vars, nil, nil, true
	}
	return nil, nil, nil, false
}

// fresh reports whether e is a value that does not carry x's last one or
// depend on outer mutable state.
func fresh(info *types.Info, x *ast.Ident, e ast.Expr, inside func(*types.Var) bool) bool {
	switch r := e.(type) {
	case *ast.Ident:
		_, isNil := info.Uses[r].(*types.Nil)
		return isNil || r.Name == "false" || r.Name == "true"
	case *ast.BasicLit:
		return true
	case *ast.CompositeLit:
		return !readsOuterVar(info, r, inside)
	case *ast.UnaryExpr:
		lit, isLit := r.X.(*ast.CompositeLit)
		return r.Op == token.AND && isLit && !readsOuterVar(info, lit, inside)
	case *ast.CallExpr:
		return isBuiltin(info, r.Fun, "make") && !readsOuterVar(info, r, inside)
	case *ast.SliceExpr:
		id, ok := r.X.(*ast.Ident)
		hi, isLit := r.High.(*ast.BasicLit)
		return ok && info.Uses[id] == info.Uses[x] && r.Low == nil && isLit && hi.Value == "0"
	}
	return false
}

// readsOuterVar reports whether e references any variable declared outside the
// closure (ignoring struct field keys, types, builtins, package names, and constants).
func readsOuterVar(info *types.Info, e ast.Expr, inside func(*types.Var) bool) bool {
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		if found {
			return false
		}
		if id, ok := n.(*ast.Ident); ok {
			if v, isVar := info.Uses[id].(*types.Var); isVar && !v.IsField() && !inside(v) {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

func isBuiltin(info *types.Info, fun ast.Expr, name string) bool {
	id, ok := fun.(*ast.Ident)
	if !ok || id.Name != name {
		return false
	}
	_, b := info.Uses[id].(*types.Builtin)
	return b
}
