package archtest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/constant"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// typed is the module's production code type-checked from source with
// go/types, so the rules below match method sets exactly (types.Implements)
// and see unexported types, which export data drops. Packages outside the
// module come from the go command's export data.
type typed struct {
	// types are the named non-interface types each package declares,
	// function-local ones included, by logical path.
	types map[string][]*types.TypeName
	// ifaces are the package-level interfaces each package declares.
	ifaces map[string][]*types.TypeName
	// paths are the logical paths of the module's packages.
	paths map[*types.Package]string
	// strs are the string constants of production code, concatenations and
	// named constants evaluated, at each expression that has one.
	strs []strConst
}

// strConst is a constant string expression of a package.
type strConst struct{ pkg, pos, val string }

// listed is the part of `go list -json` the loader reads.
type listed struct {
	ImportPath string
	Dir        string
	GoFiles    []string
	Export     string
	Module     *struct{ Main bool }
	Error      *struct{ Err string }
}

var (
	moduleTyped = sync.OnceValues(func() (*typed, error) { return loadTyped(moduleRoot) })
	moduleImpls = sync.OnceValues(func() ([]impl, error) {
		ty, err := moduleTyped()
		if err != nil {
			return nil, err
		}
		return impls(ty), nil
	})
)

// loadTyped type-checks every production package of the module at root for
// the build context of the go command (GOOS, GOARCH, default tags).
func loadTyped(root string) (*typed, error) {
	all, err := goList(root, "-deps", "./...")
	if err != nil {
		return nil, err
	}
	src := map[string]listed{}
	var ext []string
	for _, p := range all {
		switch {
		case p.Error != nil:
			return nil, fmt.Errorf("archtest: go list %s: %s", p.ImportPath, p.Error.Err)
		case p.Module != nil && p.Module.Main:
			src[p.ImportPath] = p
		case p.ImportPath != "unsafe":
			ext = append(ext, p.ImportPath)
		}
	}
	exports := map[string]string{}
	if len(ext) > 0 {
		xs, err := goList(root, append([]string{"-export"}, ext...)...)
		if err != nil {
			return nil, err
		}
		for _, x := range xs {
			exports[x.ImportPath] = x.Export
		}
	}
	modPath, err := modulePath(filepath.Join(root, "go.mod"))
	if err != nil {
		return nil, err
	}
	c := &checker{fset: token.NewFileSet(), src: src, done: map[string]*types.Package{},
		out: &typed{types: map[string][]*types.TypeName{}, ifaces: map[string][]*types.TypeName{},
			paths: map[*types.Package]string{}}, mod: modPath}
	c.gc = importer.ForCompiler(c.fset, "gc", func(path string) (io.ReadCloser, error) {
		if f := exports[path]; f != "" {
			return os.Open(f)
		}
		return nil, fmt.Errorf("archtest: no export data for %s", path)
	})
	for _, path := range sortedKeys(src) {
		if _, err := c.Import(path); err != nil {
			return nil, err
		}
	}
	return c.out, nil
}

// goList runs `go list -e -json` in root and decodes its stream.
func goList(root string, args ...string) ([]listed, error) {
	args = append([]string{"list", "-e", "-json=ImportPath,Dir,GoFiles,Export,Module,Error"}, args...)
	cmd := exec.Command("go", args...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOWORK=off")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("archtest: go list: %v\n%s", err, stderr.String())
	}
	var ps []listed
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var p listed
		if err := dec.Decode(&p); errors.Is(err, io.EOF) {
			return ps, nil
		} else if err != nil {
			return nil, err
		}
		ps = append(ps, p)
	}
}

// checker imports module packages by type-checking their source, and
// everything else through one gc importer, so type identity holds across
// the whole module.
type checker struct {
	fset *token.FileSet
	src  map[string]listed
	gc   types.Importer
	done map[string]*types.Package
	out  *typed
	mod  string
}

func (c *checker) Import(path string) (*types.Package, error) {
	if p, ok := c.done[path]; ok {
		return p, nil
	}
	lp, ok := c.src[path]
	if !ok {
		return c.gc.Import(path)
	}
	var files []*ast.File
	for _, name := range lp.GoFiles {
		f, err := parser.ParseFile(c.fset, filepath.Join(lp.Dir, name), nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		files = append(files, f)
	}
	info := &types.Info{Defs: map[*ast.Ident]types.Object{}, Types: map[ast.Expr]types.TypeAndValue{}}
	p, err := (&types.Config{Importer: c}).Check(path, c.fset, files, info)
	if err != nil {
		return nil, fmt.Errorf("archtest: type-check %s: %w", path, err)
	}
	c.done[path] = p
	c.record(c.logical(path), p, info)
	return p, nil
}

func (c *checker) logical(importPath string) string {
	if importPath == c.mod {
		return ""
	}
	return logical(strings.TrimPrefix(importPath, c.mod+"/"))
}

// record keeps the package's non-generic named types: package-level
// interfaces with a method, and every non-interface type.
func (c *checker) record(lp string, p *types.Package, info *types.Info) {
	c.out.paths[p] = lp
	for _, obj := range info.Defs {
		tn, ok := obj.(*types.TypeName)
		if !ok || tn.IsAlias() || tn.Pkg() != p {
			continue
		}
		named, ok := tn.Type().(*types.Named)
		if !ok || named.TypeParams().Len() > 0 {
			continue
		}
		it, isIface := named.Underlying().(*types.Interface)
		switch {
		case !isIface:
			c.out.types[lp] = append(c.out.types[lp], tn)
		case tn.Parent() == p.Scope() && it.NumMethods() > 0 && it.IsMethodSet():
			c.out.ifaces[lp] = append(c.out.ifaces[lp], tn)
		}
	}
	for e, tv := range info.Types {
		if tv.Value != nil && tv.Value.Kind() == constant.String {
			pos := c.fset.Position(e.Pos())
			at := fmt.Sprintf("%s/%s:%d:%d", lp, filepath.Base(pos.Filename), pos.Line, pos.Column)
			c.out.strs = append(c.out.strs, strConst{lp, at, constant.StringVal(tv.Value)})
		}
	}
	byPos := func(s []*types.TypeName) {
		sort.Slice(s, func(i, j int) bool { return s[i].Pos() < s[j].Pos() })
	}
	byPos(c.out.types[lp])
	byPos(c.out.ifaces[lp])
}
