// Command singleimpl lists the interfaces of a Go module that only one
// named type implements. An interface with one implementation is usually
// indirection without a second side; a fake in a test counts as a second
// side for outbound ports, while httpapi entry packages are counted by
// production implementations alone. It is the single_impl rule of
// scripts/guard/ratchet.sh.
//
//	go run . <module dir>
//
// Every package of the module is loaded with its tests. An interface counts
// when it is declared in a non-test file, has methods and is not a type
// constraint. Implementations are the named non-interface types declared
// anywhere in the module, test files included, whose method set (value or
// pointer) holds every method with the same signature; generic types are
// left out. Output is one line per such interface, "path:line: Name: one
// implementation, Type", paths relative to the module directory.
package main

import (
	"fmt"
	"go/types"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/tools/go/packages"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: singleimpl <module dir>")
		os.Exit(2)
	}
	lines, err := run(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, "singleimpl:", err)
		os.Exit(2)
	}
	for _, l := range lines {
		fmt.Println(l)
	}
}

// decl is one type declaration, keyed by where it is declared so the
// copies of a package in its test variants are one.
type decl struct {
	where   string // path:line
	name    string // package path.Name
	test    bool   // declared in a _test.go file
	methods map[string]string
}

func run(dir string) ([]string, error) {
	root, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	cfg := &packages.Config{Dir: root, Tests: true, Env: append(os.Environ(), "GOWORK=off"),
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedTypes | packages.NeedTypesInfo | packages.NeedSyntax | packages.NeedModule}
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
	ifaces, impls := map[string]decl{}, map[string]decl{}
	for _, p := range pkgs {
		if strings.HasSuffix(p.PkgPath, ".test") {
			continue // the generated test main
		}
		for _, obj := range p.TypesInfo.Defs {
			tn, ok := obj.(*types.TypeName)
			if !ok || tn.IsAlias() {
				continue
			}
			pos := p.Fset.Position(tn.Pos())
			rel, err := filepath.Rel(root, pos.Filename)
			if err != nil || strings.HasPrefix(rel, "..") {
				continue
			}
			isTest := strings.HasSuffix(rel, "_test.go")
			d := decl{where: fmt.Sprintf("%s:%d", filepath.ToSlash(rel), pos.Line), name: p.PkgPath + "." + tn.Name(), test: isTest}
			named, ok := tn.Type().(*types.Named)
			if !ok {
				continue
			}
			if it, ok := named.Underlying().(*types.Interface); ok {
				if isTest || named.TypeParams().Len() > 0 || !it.IsMethodSet() || it.NumMethods() == 0 {
					continue
				}
				d.methods = interfaceMethods(it)
				ifaces[d.where] = d
				continue
			}
			if named.TypeParams().Len() > 0 {
				continue
			}
			d.methods = methodSet(named)
			if len(d.methods) > 0 {
				impls[d.where] = d
			}
		}
	}
	return report(ifaces, impls, modulePath(pkgs)), nil
}

// modulePath is the loaded module's path, which names drop.
func modulePath(pkgs []*packages.Package) string {
	for _, p := range pkgs {
		if p.Module != nil {
			return p.Module.Path + "/"
		}
	}
	return ""
}

func isHTTPEntry(where string) bool {
	return strings.HasPrefix(where, "httpapi/") || strings.Contains(where, "/httpapi/")
}

func report(ifaces, impls map[string]decl, module string) []string {
	var out []string
	for _, it := range ifaces {
		prodOnly := isHTTPEntry(it.where)
		var found []string
		for _, im := range impls {
			if prodOnly && im.test {
				continue
			}
			if implements(im.methods, it.methods) {
				found = append(found, im.name)
			}
		}
		if len(found) == 1 {
			out = append(out, fmt.Sprintf("%s: %s: one implementation, %s", it.where,
				strings.TrimPrefix(it.name, module), strings.TrimPrefix(found[0], module)))
		}
	}
	slices.Sort(out)
	return out
}

func implements(have, want map[string]string) bool {
	for id, sig := range want {
		if have[id] != sig {
			return false
		}
	}
	return true
}

// interfaceMethods is the interface's full method set, embedded ones
// included, by method id (unexported names carry their package).
func interfaceMethods(it *types.Interface) map[string]string {
	m := map[string]string{}
	for i := range it.NumMethods() {
		f := it.Method(i)
		m[f.Id()] = signature(f.Type())
	}
	return m
}

// methodSet is the method set of *T, which holds T's: promoted methods of
// embedded fields included.
func methodSet(named *types.Named) map[string]string {
	ms := types.NewMethodSet(types.NewPointer(named))
	m := map[string]string{}
	for i := range ms.Len() {
		sel := ms.At(i)
		m[sel.Obj().Id()] = signature(sel.Type())
	}
	return m
}

// signature prints a method's parameter and result types, without the
// receiver or any names, packages by path, so the copies of a type in a
// package's test variants print the same.
func signature(t types.Type) string {
	sig, ok := t.(*types.Signature)
	if !ok {
		return types.TypeString(t, nil)
	}
	list := func(tup *types.Tuple) string {
		var parts []string
		for v := range tup.Variables() {
			parts = append(parts, types.TypeString(unnamed(v.Type()), nil))
		}
		return strings.Join(parts, ", ")
	}
	return fmt.Sprintf("(%s) variadic=%v (%s)", list(sig.Params()), sig.Variadic(), list(sig.Results()))
}

// unnamed is t with the parameter and result names of every func type in it
// dropped, so func(ctx context.Context) and func(context.Context), the same
// type to Go, print the same.
func unnamed(t types.Type) types.Type {
	switch t := t.(type) {
	case *types.Signature:
		strip := func(tup *types.Tuple) *types.Tuple {
			vars := make([]*types.Var, 0, tup.Len())
			for v := range tup.Variables() {
				vars = append(vars, types.NewParam(v.Pos(), v.Pkg(), "", unnamed(v.Type())))
			}
			return types.NewTuple(vars...)
		}
		return types.NewSignatureType(nil, nil, nil, strip(t.Params()), strip(t.Results()), t.Variadic())
	case *types.Pointer:
		return types.NewPointer(unnamed(t.Elem()))
	case *types.Slice:
		return types.NewSlice(unnamed(t.Elem()))
	case *types.Array:
		return types.NewArray(unnamed(t.Elem()), t.Len())
	case *types.Map:
		return types.NewMap(unnamed(t.Key()), unnamed(t.Elem()))
	case *types.Chan:
		return types.NewChan(t.Dir(), unnamed(t.Elem()))
	}
	return t
}
