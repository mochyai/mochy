package archtest

import (
	"fmt"
	"go/types"
	"sort"
	"strings"
)

// impl is one production type that implements an interface another
// package declares. Names are "pkg.Name" (or "pkg.Name[T]" for instantiated
// generics) with logical package paths; a function-local type is named after
// its function's package.
type impl struct {
	iface, ifacePkg string
	typ, typPkg     string
}

// impls are every implements relation across packages in t: a named
// non-interface type T (including instantiated generic types) in package Q
// whose value or pointer method set covers an interface declared in package
// P ≠ Q (types.Implements, so parameter and result types count, and unexported
// types are included). Test-only packages take no part on either side.
func impls(t *typed) []impl {
	var out []impl
	for _, p := range sortedKeys(t.ifaces) {
		if testOnly(p) {
			continue
		}
		for _, inamed := range t.ifaces[p] {
			it := inamed.Underlying().(*types.Interface)
			ifaceKey := p + "." + namedDisplay(inamed)
			for _, q := range sortedKeys(t.types) {
				if q == p || testOnly(q) {
					continue
				}
				for _, tnamed := range t.types[q] {
					if !hasMethod(tnamed, it.Method(0)) {
						continue
					}
					if types.Implements(tnamed, it) || types.Implements(types.NewPointer(tnamed), it) {
						out = append(out, impl{
							iface:    ifaceKey,
							ifacePkg: p,
							typ:      q + "." + namedDisplay(tnamed),
							typPkg:   q,
						})
					}
				}
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].iface != out[j].iface {
			return out[i].iface < out[j].iface
		}
		return out[i].typ < out[j].typ
	})
	return out
}

// hasMethod is a cheap filter before types.Implements: T or *T has a
// method, own or promoted, named like m.
func hasMethod(t types.Type, m *types.Func) bool {
	obj, _, _ := types.LookupFieldOrMethod(t, true, m.Pkg(), m.Name())
	_, ok := obj.(*types.Func)
	return ok
}

// upward: a context implements an interface that a context of a lower or
// the same layer declares (an L0 definition package excepted: providing its seams is what it is
// for). That is a call from the lower context into the higher one, an
// edge the import rule cannot see. It is allowed only for an interface in
// points, the registration points. The second result is every interface
// with such an implementation, to find stale entries.
func upward(is []impl, points map[string]string) (out []string, seen map[string]bool) {
	seen = map[string]bool{}
	for _, i := range is {
		p, q := i.ifacePkg, i.typPkg
		if !layered(p) || !layered(q) || composition(p) || composition(q) ||
			role(p) == "l0" || (layerOf(p) == 0 && role(q) == "l0") ||
			unit(p) == unit(q) || layerOf(q) < layerOf(p) {
			continue
		}
		seen[i.iface] = true
		if _, ok := points[i.iface]; !ok {
			out = append(out, fmt.Sprintf("upward: %s (L%d) implements %s (L%d)", i.typ, layerOf(q), i.iface, layerOf(p)))
		}
	}
	return out, seen
}

// dataOnly: an interface whose implementations outside its own context
// are all another context's data types. The declaring context then calls
// that data layer through a structural type, which the import rule forbids
// it to import. An L0 definition package is excepted, as in upward: it
// declares seams and calls nothing.
func dataOnly(is []impl) []string {
	by := map[string][]string{}
	other := map[string]bool{}
	for _, i := range is {
		p, q := i.ifacePkg, i.typPkg
		if !layered(p) || !layered(q) || composition(p) || composition(q) || role(p) == "l0" || unit(p) == unit(q) {
			continue
		}
		by[i.iface] = append(by[i.iface], i.typ)
		other[i.iface] = other[i.iface] || role(q) != "data"
	}
	var out []string
	for _, k := range sortedKeys(by) {
		if !other[k] {
			out = append(out, fmt.Sprintf("data-only: %s is implemented outside its context only by %s", k, strings.Join(by[k], ", ")))
		}
	}
	return out
}

// adapters: a composition-root type, exported or not, implements an
// interface a context declares. host and cmd construct and wire; a type
// that translates one context's port into another's calls is a rule
// without an owner (red line 6).
func adapters(is []impl) []string {
	var out []string
	for _, i := range is {
		if composition(i.typPkg) && layered(i.ifacePkg) && !composition(i.ifacePkg) {
			out = append(out, fmt.Sprintf("adapter: %s implements %s", i.typ, i.iface))
		}
	}
	return out
}
