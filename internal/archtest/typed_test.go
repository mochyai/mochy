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
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
)

// typedOSList are the production target operating systems type-checked
// sequentially by the typed rules so build-tagged files (*_linux.go,
// *_darwin.go, *_windows.go) never escape interface, adapter, or callback
// enforcement regardless of host OS.
var typedOSList = []string{"linux", "darwin", "windows"}

// typed is one OS build's production code type-checked from source with
// go/types, so rules match method sets exactly (types.Implements) and see
// unexported types, instantiated generic types, and function-type callbacks.
type typed struct {
	// types are the named non-interface types each package declares (both
	// non-generic types and concrete instantiations of module generic types),
	// keyed by logical owner package path.
	types map[string][]*types.Named
	// ifaces are the package-level interfaces each package declares (both
	// non-generic interfaces and concrete instantiations of module generic
	// interfaces with a method set), keyed by logical owner package path.
	ifaces map[string][]*types.Named
	// paths are the logical paths of the module's packages.
	paths map[*types.Package]string
	// callbacks are upward named function-type callback wirings observed in
	// production code for this OS build.
	callbacks []callbackEdge
	// strs are the string constants of production code, concatenations and
	// named constants evaluated, at each expression that has one.
	strs []strConst
	// execenvViolations are forbidden runtime interface assertions or
	// anonymous struct embeddings of execenv interfaces in production code.
	execenvViolations []string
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

// typedSummary merges normalized findings computed independently inside each
// OS type universe (never mixing types.Object/types.Type across OS universes).
type typedSummary struct {
	upward            []string
	upwardSeen        map[string]bool
	dataOnly          []string
	adapters          []string
	callbacks         []string
	callbacksSeen     map[string]bool
	uriViolations     []string
	execenvViolations []string
}

var moduleTypedSummary = sync.OnceValues(func() (*typedSummary, error) {
	return checkTypedAcrossOS(moduleRoot, typedOSList, registrationPoints, callbackRegistrationPoints)
})

// checkTypedAcrossOS runs loadTypedForOS sequentially for each goos in
// targets, runs every typed rule inside that OS's own type universe, and
// merges deduplicated findings and seen registration points.
func checkTypedAcrossOS(root string, targets []string, ifacePoints, cbPoints map[string]string) (*typedSummary, error) {
	sum := &typedSummary{
		upwardSeen:    map[string]bool{},
		callbacksSeen: map[string]bool{},
	}
	upSet := map[string][]string{}
	dataSet := map[string][]string{}
	adSet := map[string][]string{}
	cbSet := map[string][]string{}
	uriSet := map[string][]string{}
	execSet := map[string][]string{}
	addFinding := func(m map[string][]string, msg, goos string) {
		if !slices.Contains(m[msg], goos) {
			m[msg] = append(m[msg], goos)
		}
	}
	formatFindings := func(m map[string][]string) []string {
		out := make([]string, 0, len(m))
		for _, msg := range sortedKeys(m) {
			oses := m[msg]
			if len(oses) < len(targets) {
				out = append(out, fmt.Sprintf("%s [%s]", msg, strings.Join(oses, ",")))
			} else {
				out = append(out, msg)
			}
		}
		return out
	}

	for _, goos := range targets {
		ty, err := loadTypedForOS(root, goos)
		if err != nil {
			return nil, fmt.Errorf("GOOS=%s: %w", goos, err)
		}
		is := impls(ty)
		up, seen := upward(is, ifacePoints)
		for _, v := range up {
			addFinding(upSet, v, goos)
		}
		for k := range seen {
			sum.upwardSeen[k] = true
		}
		for _, v := range dataOnly(is) {
			addFinding(dataSet, v, goos)
		}
		for _, v := range adapters(is) {
			addFinding(adSet, v, goos)
		}
		cbs, cbSeen := upwardCallbacks(ty.callbacks, cbPoints)
		for _, v := range cbs {
			addFinding(cbSet, v, goos)
		}
		for k := range cbSeen {
			sum.callbacksSeen[k] = true
		}
		for _, v := range uriConstants(ty) {
			addFinding(uriSet, v, goos)
		}
		for _, v := range ty.execenvViolations {
			addFinding(execSet, v, goos)
		}
	}

	sum.upward = formatFindings(upSet)
	sum.dataOnly = formatFindings(dataSet)
	sum.adapters = formatFindings(adSet)
	sum.callbacks = formatFindings(cbSet)
	sum.uriViolations = formatFindings(uriSet)
	sum.execenvViolations = formatFindings(execSet)
	return sum, nil
}

// loadTyped type-checks every production package of the module at root for
// the host go command's GOOS.
func loadTyped(root string) (*typed, error) {
	return loadTypedForOS(root, "")
}

// loadTypedForOS type-checks every production package of the module at root
// for goos (or host GOOS when empty), preserving host GOARCH/CGO/GOCACHE and
// passing -tags=purego only for cross-OS type-checking where cgo is unavailable.
func loadTypedForOS(root, goos string) (*typed, error) {
	all, err := goList(root, goos, "-deps", "./...")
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
		xs, err := goList(root, goos, append([]string{"-export"}, ext...)...)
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
	c := &checker{
		fset: token.NewFileSet(),
		src:  src,
		done: map[string]*types.Package{},
		seen: map[string]map[string]bool{},
		out: &typed{
			types:  map[string][]*types.Named{},
			ifaces: map[string][]*types.Named{},
			paths:  map[*types.Package]string{},
		},
		mod: modPath,
	}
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
	sort.Slice(c.out.callbacks, func(i, j int) bool {
		a, b := c.out.callbacks[i], c.out.callbacks[j]
		if a.target != b.target {
			return a.target < b.target
		}
		if a.provider != b.provider {
			return a.provider < b.provider
		}
		return a.pos < b.pos
	})
	return c.out, nil
}

// goList runs `go list -e -json` in root and decodes its stream, passing
// -tags=purego only when cross-checking a non-host GOOS (matching
// `make verify-static`).
func goList(root, goos string, args ...string) ([]listed, error) {
	listArgs := []string{"list", "-e"}
	if goos != "" && goos != runtime.GOOS {
		listArgs = append(listArgs, "-tags=purego")
	}
	listArgs = append(listArgs, "-json=ImportPath,Dir,GoFiles,Export,Module,Error")
	args = append(listArgs, args...)
	cmd := exec.Command("go", args...)
	cmd.Dir = root
	env := append(os.Environ(), "GOWORK=off")
	if goos != "" {
		env = append(env, "GOOS="+goos)
	}
	cmd.Env = env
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
// the whole module for one OS build.
type checker struct {
	fset *token.FileSet
	src  map[string]listed
	gc   types.Importer
	done map[string]*types.Package
	seen map[string]map[string]bool // kind:pkg -> TypeString dedup for generic instantiations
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
	info := &types.Info{
		Defs:       map[*ast.Ident]types.Object{},
		Uses:       map[*ast.Ident]types.Object{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
		Types:      map[ast.Expr]types.TypeAndValue{},
		Instances:  map[*ast.Ident]types.Instance{},
	}
	p, err := (&types.Config{Importer: c}).Check(path, c.fset, files, info)
	if err != nil {
		return nil, fmt.Errorf("archtest: type-check %s: %w", path, err)
	}
	c.done[path] = p
	c.record(c.logical(path), p, files, info)
	return p, nil
}

func (c *checker) logical(importPath string) string {
	if importPath == c.mod {
		return ""
	}
	return logical(strings.TrimPrefix(importPath, c.mod+"/"))
}

func (c *checker) isModulePkg(p *types.Package) (string, bool) {
	if p == nil {
		return "", false
	}
	if lp, ok := c.out.paths[p]; ok {
		return lp, true
	}
	if p.Path() == c.mod || strings.HasPrefix(p.Path(), c.mod+"/") {
		return c.logical(p.Path()), true
	}
	return "", false
}

func (c *checker) addNamed(kind, lp string, named *types.Named) {
	key := kind + ":" + lp
	if c.seen[key] == nil {
		c.seen[key] = map[string]bool{}
	}
	sig := types.TypeString(named, nil)
	if c.seen[key][sig] {
		return
	}
	c.seen[key][sig] = true
	if kind == "iface" {
		c.out.ifaces[lp] = append(c.out.ifaces[lp], named)
	} else {
		c.out.types[lp] = append(c.out.types[lp], named)
	}
}

// record keeps the package's named types (both non-generic types and concrete
// instantiations of module generic types/interfaces), string constants, and
// upward function-type callback wirings.
func (c *checker) record(lp string, p *types.Package, files []*ast.File, info *types.Info) {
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
			c.addNamed("type", lp, named)
		case tn.Parent() == p.Scope() && it.NumMethods() > 0 && it.IsMethodSet():
			c.addNamed("iface", lp, named)
		}
	}
	recordInst := func(named *types.Named) {
		if named == nil || named.TypeArgs().Len() == 0 || hasTypeParam(named.TypeArgs()) {
			return
		}
		tn := named.Origin().Obj()
		if tn == nil || tn.IsAlias() {
			return
		}
		ownerLP, inMod := c.isModulePkg(tn.Pkg())
		if !inMod {
			return
		}
		it, isIface := named.Underlying().(*types.Interface)
		switch {
		case !isIface:
			c.addNamed("type", ownerLP, named)
		case tn.Parent() == tn.Pkg().Scope() && it.NumMethods() > 0 && it.IsMethodSet():
			c.addNamed("iface", ownerLP, named)
		}
	}
	// Record concrete instantiations of module generic types and interfaces
	// from both info.Instances and expression types (catching generic factory
	// return types such as `func New[T any]() *Box[T]` whose concrete
	// `*Box[int]` never appears as an explicit type instantiation ident).
	for _, inst := range info.Instances {
		collectInstantiatedNamed(inst.Type, map[types.Type]bool{}, recordInst)
	}
	for e, tv := range info.Types {
		if tv.Type != nil {
			collectInstantiatedNamed(tv.Type, map[types.Type]bool{}, recordInst)
		}
		if tv.Value != nil && tv.Value.Kind() == constant.String {
			pos := c.fset.Position(e.Pos())
			at := fmt.Sprintf("%s/%s:%d:%d", lp, filepath.Base(pos.Filename), pos.Line, pos.Column)
			c.out.strs = append(c.out.strs, strConst{lp, at, constant.StringVal(tv.Value)})
		}
	}
	c.out.callbacks = append(c.out.callbacks, c.collectCallbacks(lp, files, info)...)
	c.out.execenvViolations = append(c.out.execenvViolations, c.collectExecenvViolations(lp, files, info)...)
	sortNamed := func(s []*types.Named) {
		slices.SortFunc(s, func(a, b *types.Named) int {
			return strings.Compare(namedDisplay(a), namedDisplay(b))
		})
	}
	for k := range c.out.types {
		sortNamed(c.out.types[k])
	}
	for k := range c.out.ifaces {
		sortNamed(c.out.ifaces[k])
	}
}

func collectInstantiatedNamed(t types.Type, visited map[types.Type]bool, record func(*types.Named)) {
	if t == nil || visited[t] {
		return
	}
	visited[t] = true
	switch u := t.(type) {
	case *types.Named:
		if u.TypeArgs().Len() > 0 {
			record(u)
			for i := 0; i < u.TypeArgs().Len(); i++ {
				collectInstantiatedNamed(u.TypeArgs().At(i), visited, record)
			}
		}
	case *types.Pointer:
		collectInstantiatedNamed(u.Elem(), visited, record)
	case *types.Slice:
		collectInstantiatedNamed(u.Elem(), visited, record)
	case *types.Array:
		collectInstantiatedNamed(u.Elem(), visited, record)
	case *types.Map:
		collectInstantiatedNamed(u.Key(), visited, record)
		collectInstantiatedNamed(u.Elem(), visited, record)
	case *types.Chan:
		collectInstantiatedNamed(u.Elem(), visited, record)
	case *types.Tuple:
		for i := 0; i < u.Len(); i++ {
			collectInstantiatedNamed(u.At(i).Type(), visited, record)
		}
	case *types.Signature:
		collectInstantiatedNamed(u.Params(), visited, record)
		collectInstantiatedNamed(u.Results(), visited, record)
	case *types.Struct:
		for i := 0; i < u.NumFields(); i++ {
			collectInstantiatedNamed(u.Field(i).Type(), visited, record)
		}
	}
}

func hasTypeParam(args *types.TypeList) bool {
	visited := map[types.Type]bool{}
	for i := 0; i < args.Len(); i++ {
		if containsTypeParam(args.At(i), visited) {
			return true
		}
	}
	return false
}

func containsTypeParam(t types.Type, visited map[types.Type]bool) bool {
	if t == nil || visited[t] {
		return false
	}
	visited[t] = true
	switch u := t.(type) {
	case *types.TypeParam:
		return true
	case *types.Pointer:
		return containsTypeParam(u.Elem(), visited)
	case *types.Slice:
		return containsTypeParam(u.Elem(), visited)
	case *types.Array:
		return containsTypeParam(u.Elem(), visited)
	case *types.Map:
		return containsTypeParam(u.Key(), visited) || containsTypeParam(u.Elem(), visited)
	case *types.Chan:
		return containsTypeParam(u.Elem(), visited)
	case *types.Named:
		for i := 0; i < u.TypeArgs().Len(); i++ {
			if containsTypeParam(u.TypeArgs().At(i), visited) {
				return true
			}
		}
		return false
	case *types.Tuple:
		for i := 0; i < u.Len(); i++ {
			if containsTypeParam(u.At(i).Type(), visited) {
				return true
			}
		}
		return false
	case *types.Signature:
		return containsTypeParam(u.Params(), visited) || containsTypeParam(u.Results(), visited)
	case *types.Struct:
		for i := 0; i < u.NumFields(); i++ {
			if containsTypeParam(u.Field(i).Type(), visited) {
				return true
			}
		}
		return false
	case *types.Interface:
		for i := 0; i < u.NumEmbeddeds(); i++ {
			if containsTypeParam(u.EmbeddedType(i), visited) {
				return true
			}
		}
		for i := 0; i < u.NumMethods(); i++ {
			if containsTypeParam(u.Method(i).Type(), visited) {
				return true
			}
		}
		return false
	}
	return false
}

func namedDisplay(n *types.Named) string {
	base := n.Obj().Name()
	if n.TypeArgs().Len() == 0 {
		return base
	}
	args := make([]string, n.TypeArgs().Len())
	for i := 0; i < n.TypeArgs().Len(); i++ {
		args[i] = types.TypeString(n.TypeArgs().At(i), func(p *types.Package) string { return p.Name() })
	}
	return base + "[" + strings.Join(args, ", ") + "]"
}
