package archtest

import (
	"fmt"
	"go/ast"
	"go/types"
	"path/filepath"
	"testing"
)

// callbackRegistrationPoints lists the named function types declared by a
// lower context into which a higher context injects a callback or hook
// (AGENTS.md red line 4). Dynamic/indirect flows that cannot be resolved
// statically remain covered by code review.
var callbackRegistrationPoints = map[string]string{
	"work/app.AttemptEndHook":  "work runs attempt-end hooks after an attempt finishes; execution and usage register listeners",
	"work/app.TerminalHook":    "work runs per-kind terminal hooks when an item reaches a terminal state; higher-layer workers register their own kind hooks",
	"work/app.HandlerFunc":     "work dispatches queued jobs to handlers registered per kind by higher-layer contexts",
	"run/app.OnRunStarted":     "run notifies higher-layer listeners (titles) inside the Tx that starts a run",
	"run/app.OnRunEnded":       "run notifies higher-layer listeners (memory, titles) inside the Tx that ends a run",
	"run/app.OnBranchesPurged": "run notifies higher-layer listeners (memory) inside the Tx that purges deleted branches",
}

// extensionCallbackRegistrationPoints lists optional callback registration
// points exposed for deployment extensions (host/wire/extension.go). They are
// permitted when wired by an extension and are not flagged as stale when no
// extension is linked.
var extensionCallbackRegistrationPoints = map[string]string{
	"environment/app.SandboxGate":     "environment checks an optional deployment-extension gate before opening a sandbox; environment knows nothing of policy extensions",
	"model/app/control.PriceAt":       "model resolves per-request deployment pricing via an optional deployment-extension hook; model knows nothing of commercial pricing strategies",
	"model/app/control.SourceOrderAt": "model resolves dynamic aggregate source priority via an optional deployment-extension hook; model knows nothing of commercial routing schedules",
}

// callbackEdge is one statically resolved wiring of a higher-or-equal-layer
// function/method/factory value into a lower context's named function type.
type callbackEdge struct {
	target    string // "pkg.FuncTypeName"
	targetPkg string
	provider  string // logical package path supplying the callback
	pos       string
}

func TestUpwardCallbacksOnlyAtRegistrationPoints(t *testing.T) {
	t.Parallel()
	sum, err := moduleTypedSummary()
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range sortedKeys(callbackRegistrationPoints) {
		if !sum.callbacksSeen[k] {
			t.Errorf("callbackRegistrationPoints: %s has no upward callback wiring any more; remove the entry", k)
		}
	}
	banFound(t, sum.callbacks)
}

func upwardCallbacks(edges []callbackEdge, points map[string]string) (out []string, seen map[string]bool) {
	seen = map[string]bool{}
	for _, e := range edges {
		p, q := e.targetPkg, e.provider
		if !layered(p) || !layered(q) || composition(p) || composition(q) ||
			role(p) == "l0" || (layerOf(p) == 0 && role(q) == "l0") ||
			unit(p) == unit(q) || layerOf(q) < layerOf(p) {
			continue
		}
		seen[e.target] = true
		if _, ok := points[e.target]; !ok {
			if _, extOK := extensionCallbackRegistrationPoints[e.target]; !extOK {
				out = append(out, fmt.Sprintf("upward callback: %s (L%d) wired into %s (L%d)", q, layerOf(q), e.target, layerOf(p)))
			}
		}
	}
	return out, seen
}

// collectCallbacks scans files of package lp for statically resolvable values
// wired into named function types declared by another module package (including
// assignments, composite literals, call/append arguments, explicit conversions,
// and factory/map-returned named hooks).
func (c *checker) collectCallbacks(lp string, files []*ast.File, info *types.Info) []callbackEdge {
	if testOnly(lp) {
		return nil
	}
	localDefs := collectLocalVarInits(files, info)
	var out []callbackEdge
	record := func(targetType types.Type, val ast.Expr) {
		tn := namedFuncType(targetType)
		if tn == nil {
			return
		}
		targetPkg, ok := c.isModulePkg(tn.Pkg())
		if !ok || testOnly(targetPkg) {
			return
		}
		name := tn.Name()
		for _, prov := range c.callbackProviders(lp, val, info, localDefs, map[*types.Var]bool{}) {
			if prov == "" || testOnly(prov) || prov == targetPkg {
				continue
			}
			pos := c.fset.Position(val.Pos())
			out = append(out, callbackEdge{
				target:    targetPkg + "." + name,
				targetPkg: targetPkg,
				provider:  prov,
				pos:       fmt.Sprintf("%s/%s:%d", lp, filepath.Base(pos.Filename), pos.Line),
			})
		}
	}

	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.AssignStmt:
				if len(x.Lhs) == len(x.Rhs) {
					for i, lhs := range x.Lhs {
						if tv, ok := info.Types[lhs]; ok {
							record(tv.Type, x.Rhs[i])
						}
					}
				}
			case *ast.ValueSpec:
				if len(x.Names) == len(x.Values) {
					for i, id := range x.Names {
						if obj := info.Defs[id]; obj != nil {
							record(obj.Type(), x.Values[i])
						}
					}
				}
			case *ast.CompositeLit:
				tv, ok := info.Types[x]
				if !ok {
					return true
				}
				switch u := tv.Type.Underlying().(type) {
				case *types.Slice:
					for _, elt := range x.Elts {
						if kv, ok := elt.(*ast.KeyValueExpr); ok {
							record(u.Elem(), kv.Value)
						} else {
							record(u.Elem(), elt)
						}
					}
				case *types.Array:
					for _, elt := range x.Elts {
						if kv, ok := elt.(*ast.KeyValueExpr); ok {
							record(u.Elem(), kv.Value)
						} else {
							record(u.Elem(), elt)
						}
					}
				case *types.Map:
					for _, elt := range x.Elts {
						if kv, ok := elt.(*ast.KeyValueExpr); ok {
							record(u.Elem(), kv.Value)
						}
					}
				case *types.Struct:
					for i, elt := range x.Elts {
						if kv, ok := elt.(*ast.KeyValueExpr); ok {
							if id, ok := kv.Key.(*ast.Ident); ok {
								if obj := info.Uses[id]; obj != nil {
									record(obj.Type(), kv.Value)
								}
							}
						} else if i < u.NumFields() {
							record(u.Field(i).Type(), elt)
						}
					}
				}
			case *ast.CallExpr:
				// Explicit type conversion `P.Hook(expr)`.
				if tv, ok := info.Types[x.Fun]; ok && tv.IsType() && len(x.Args) == 1 {
					record(tv.Type, x.Args[0])
					return true
				}
				// Builtin `append(slice, elems...)`.
				if id, ok := x.Fun.(*ast.Ident); ok && id.Name == "append" && len(x.Args) >= 2 {
					if _, isBuiltin := info.Uses[id].(*types.Builtin); isBuiltin {
						if tv, ok := info.Types[x.Args[0]]; ok {
							if sl, ok := tv.Type.Underlying().(*types.Slice); ok {
								for _, arg := range x.Args[1:] {
									record(sl.Elem(), arg)
								}
							}
						}
						return true
					}
				}
				// Regular function/method call arguments.
				ftv, ok := info.Types[x.Fun]
				if !ok || ftv.Type == nil {
					return true
				}
				sig, ok := ftv.Type.Underlying().(*types.Signature)
				if !ok {
					return true
				}
				params := sig.Params()
				for i, arg := range x.Args {
					var pt types.Type
					if sig.Variadic() && i >= params.Len()-1 {
						last := params.At(params.Len() - 1).Type()
						if x.Ellipsis.IsValid() && i == len(x.Args)-1 {
							if sl, ok := last.Underlying().(*types.Slice); ok {
								pt = sl.Elem()
							}
						} else if sl, ok := last.Underlying().(*types.Slice); ok {
							pt = sl.Elem()
						}
					} else if i < params.Len() {
						pt = params.At(i).Type()
					}
					if pt != nil {
						record(pt, arg)
					}
				}
			}
			return true
		})
		// Also catch factory functions declared in a higher layer that directly
		// return a lower context's named function type (or map/slice of it),
		// such as `func Terminal(...) workapp.TerminalHook` or
		// `func Handlers(...) map[Kind]workapp.HandlerFunc`.
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Type.Results == nil {
				continue
			}
			obj, ok := info.Defs[fn.Name].(*types.Func)
			if !ok {
				continue
			}
			sig, ok := obj.Type().(*types.Signature)
			if !ok {
				continue
			}
			res := sig.Results()
			for i := 0; i < res.Len(); i++ {
				for _, tn := range extractReturnedNamedFuncs(res.At(i).Type(), map[types.Type]bool{}) {
					targetPkg, ok := c.isModulePkg(tn.Pkg())
					if !ok || testOnly(targetPkg) || targetPkg == lp {
						continue
					}
					name := tn.Name()
					pos := c.fset.Position(fn.Pos())
					out = append(out, callbackEdge{
						target:    targetPkg + "." + name,
						targetPkg: targetPkg,
						provider:  lp,
						pos:       fmt.Sprintf("%s/%s:%d", lp, filepath.Base(pos.Filename), pos.Line),
					})
				}
			}
		}
	}
	return out
}

func namedFuncType(t types.Type) *types.TypeName {
	if t == nil {
		return nil
	}
	named, ok := t.(*types.Named)
	if !ok {
		return nil
	}
	if _, isSig := named.Underlying().(*types.Signature); !isSig {
		return nil
	}
	return named.Obj()
}

func extractReturnedNamedFuncs(t types.Type, visited map[types.Type]bool) []*types.TypeName {
	if t == nil || visited[t] {
		return nil
	}
	visited[t] = true
	if tn := namedFuncType(t); tn != nil {
		return []*types.TypeName{tn}
	}
	switch u := t.Underlying().(type) {
	case *types.Slice:
		return extractReturnedNamedFuncs(u.Elem(), visited)
	case *types.Map:
		return extractReturnedNamedFuncs(u.Elem(), visited)
	}
	return nil
}

// collectLocalVarInits maps each local variable declared or assigned in files
// to the RHS expressions assigned to it, so `cb := func(...) {}` passed into a
// lower-layer hook still resolves to its real provider while forwarded function
// parameters (no local RHS) produce no false upward edge.
func collectLocalVarInits(files []*ast.File, info *types.Info) map[*types.Var][]ast.Expr {
	inits := map[*types.Var][]ast.Expr{}
	addVar := func(id *ast.Ident, rhs ast.Expr) {
		var v *types.Var
		if obj := info.Defs[id]; obj != nil {
			v, _ = obj.(*types.Var)
		} else if obj := info.Uses[id]; obj != nil {
			v, _ = obj.(*types.Var)
		}
		if v == nil || v.IsField() || (v.Pkg() != nil && v.Parent() == v.Pkg().Scope()) {
			return
		}
		inits[v] = append(inits[v], rhs)
	}
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.AssignStmt:
				if len(x.Lhs) == len(x.Rhs) {
					for i, lhs := range x.Lhs {
						if id, ok := lhs.(*ast.Ident); ok {
							addVar(id, x.Rhs[i])
						}
					}
				}
			case *ast.ValueSpec:
				if len(x.Names) == len(x.Values) {
					for i, id := range x.Names {
						addVar(id, x.Values[i])
					}
				}
			}
			return true
		})
	}
	return inits
}

// callbackProviders resolves the logical module package(s) supplying the
// callable expression val.
func (c *checker) callbackProviders(curLP string, val ast.Expr, info *types.Info, localDefs map[*types.Var][]ast.Expr, seenVars map[*types.Var]bool) []string {
	switch e := val.(type) {
	case *ast.ParenExpr:
		return c.callbackProviders(curLP, e.X, info, localDefs, seenVars)
	case *ast.Ident:
		if obj := info.Uses[e]; obj != nil {
			if _, isNil := obj.(*types.Nil); isNil {
				return nil
			}
			switch o := obj.(type) {
			case *types.Func:
				if lp, ok := c.isModulePkg(o.Pkg()); ok {
					return []string{lp}
				}
			case *types.Var:
				if o.Pkg() != nil && o.Parent() == o.Pkg().Scope() {
					if lp, ok := c.isModulePkg(o.Pkg()); ok {
						return []string{lp}
					}
				}
				// Resolve locally initialized variables (`cb := func(...) {}`,
				// `cb := svc.Handle`) while ignoring forwarded parameters with
				// no local initializer.
				if exprs := localDefs[o]; len(exprs) > 0 && !seenVars[o] {
					seenVars[o] = true
					seen := map[string]bool{}
					for _, rhs := range exprs {
						for _, p := range c.callbackProviders(curLP, rhs, info, localDefs, seenVars) {
							if p != "" {
								seen[p] = true
							}
						}
					}
					return sortedKeys(seen)
				}
			}
		}
	case *ast.SelectorExpr:
		if sel, ok := info.Selections[e]; ok {
			// Method values (recv.Method) supply a callback from the method's
			// declaring package; struct field reads (s.Binder) forward an
			// already-injected callback value and do not create a new edge.
			if fn, isFunc := sel.Obj().(*types.Func); isFunc {
				if lp, ok := c.isModulePkg(fn.Pkg()); ok {
					return []string{lp}
				}
			}
			return nil
		}
		if obj := info.Uses[e.Sel]; obj != nil {
			switch o := obj.(type) {
			case *types.Func:
				if lp, ok := c.isModulePkg(o.Pkg()); ok {
					return []string{lp}
				}
			case *types.Var:
				if o.Pkg() != nil && o.Parent() == o.Pkg().Scope() {
					if lp, ok := c.isModulePkg(o.Pkg()); ok {
						return []string{lp}
					}
				}
			}
		}
	case *ast.CallExpr:
		// Type conversion P.Hook(inner) unwraps to inner.
		if tv, ok := info.Types[e.Fun]; ok && tv.IsType() && len(e.Args) == 1 {
			return c.callbackProviders(curLP, e.Args[0], info, localDefs, seenVars)
		}
		return c.callbackProviders(curLP, e.Fun, info, localDefs, seenVars)
	case *ast.FuncLit:
		// If a composition-root closure wraps a call into a higher-layer
		// package, attribute it to any layered non-composition package called
		// inside the closure; otherwise attribute to curLP.
		if !composition(curLP) {
			return []string{curLP}
		}
		seen := map[string]bool{}
		ast.Inspect(e.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			for _, p := range c.callbackProviders(curLP, call.Fun, info, localDefs, seenVars) {
				if p != "" && !composition(p) {
					seen[p] = true
				}
			}
			return true
		})
		return sortedKeys(seen)
	}
	return nil
}
