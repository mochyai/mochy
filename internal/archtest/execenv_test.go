package archtest

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"path/filepath"
	"slices"
	"testing"
)

// TestExecenvNoRuntimeAssertionsOrEmbedding enforces that production code
// discovers optional execenv capabilities explicitly via Driver, World.Browser,
// FS.Extensions, and Terminal.Waiter rather than runtime interface assertions
// or anonymous embedding of execenv interfaces (which silently drop or bypass
// wrapper policies on Extensions/Browser).
func TestExecenvNoRuntimeAssertionsOrEmbedding(t *testing.T) {
	t.Parallel()
	sum, err := moduleTypedSummary()
	if err != nil {
		t.Fatal(err)
	}
	banFound(t, sum.execenvViolations)
}

func (c *checker) collectExecenvViolations(lp string, files []*ast.File, info *types.Info) []string {
	if testOnly(lp) {
		return nil
	}
	var execenvIfaceName func(t types.Type, seen map[types.Type]bool) (string, bool)
	execenvIfaceName = func(t types.Type, seen map[types.Type]bool) (string, bool) {
		if t == nil {
			return "", false
		}
		t = types.Unalias(t)
		if seen[t] {
			return "", false
		}
		seen[t] = true
		if named, ok := t.(*types.Named); ok && types.IsInterface(named) {
			if tn := named.Origin().Obj(); tn != nil && tn.Pkg() != nil {
				if pkgLP, inMod := c.isModulePkg(tn.Pkg()); inMod && pkgLP == "execenv" {
					return tn.Name(), true
				}
			}
		}
		if iface, ok := t.Underlying().(*types.Interface); ok {
			for i := 0; i < iface.NumEmbeddeds(); i++ {
				if name, ok := execenvIfaceName(iface.EmbeddedType(i), seen); ok {
					return name, true
				}
			}
		}
		return "", false
	}

	var out []string
	loc := func(pos token.Pos) string {
		p := c.fset.Position(pos)
		return fmt.Sprintf("%s/%s:%d", lp, filepath.Base(p.Filename), p.Line)
	}
	checkAssert := func(pos token.Pos, srcType, dstType types.Type) {
		if name, ok := execenvIfaceName(dstType, map[types.Type]bool{}); ok {
			out = append(out, fmt.Sprintf("execenv assertion: %s asserts to execenv.%s", loc(pos), name))
			return
		}
		if srcName, ok := execenvIfaceName(srcType, map[types.Type]bool{}); ok && dstType != nil && types.IsInterface(dstType) {
			dstName := types.TypeString(dstType, (*types.Package).Name)
			out = append(out, fmt.Sprintf("execenv assertion: %s asserts execenv.%s to interface %s", loc(pos), srcName, dstName))
		}
	}

	for _, file := range files {
		ast.Inspect(file, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.TypeAssertExpr:
				if node.Type != nil {
					checkAssert(node.Pos(), info.TypeOf(node.X), info.TypeOf(node.Type))
				}
			case *ast.TypeSwitchStmt:
				var ta *ast.TypeAssertExpr
				switch a := node.Assign.(type) {
				case *ast.ExprStmt:
					ta, _ = a.X.(*ast.TypeAssertExpr)
				case *ast.AssignStmt:
					if len(a.Rhs) == 1 {
						ta, _ = a.Rhs[0].(*ast.TypeAssertExpr)
					}
				}
				if ta != nil && node.Body != nil {
					srcType := info.TypeOf(ta.X)
					for _, stmt := range node.Body.List {
						cc, ok := stmt.(*ast.CaseClause)
						if !ok {
							continue
						}
						for _, ce := range cc.List {
							checkAssert(ce.Pos(), srcType, info.TypeOf(ce))
						}
					}
				}
			case *ast.StructType:
				if node.Fields == nil {
					return true
				}
				for _, f := range node.Fields.List {
					if len(f.Names) != 0 {
						continue
					}
					if name, ok := execenvIfaceName(info.TypeOf(f.Type), map[types.Type]bool{}); ok {
						out = append(out, fmt.Sprintf("execenv embedding: %s anonymously embeds execenv.%s", loc(f.Pos()), name))
					}
				}
			}
			return true
		})
	}
	slices.Sort(out)
	return out
}
