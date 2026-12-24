package archtest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// graph builds a module from "from -> to" production edges. A to with a
// dot is third-party and a to starting with "std:" is stdlib.
func graph(edges ...string) *module {
	m := &module{path: "example.com/m", pkgs: map[string]*pkg{}}
	for _, e := range edges {
		from, to, _ := strings.Cut(e, " -> ")
		if std, ok := strings.CutPrefix(to, "std:"); ok {
			m.pkg(from).prod[ext(std)] = true
			continue
		}
		internal := !strings.Contains(top(to), ".")
		m.pkg(from).prod[imp{path: to, internal: internal}] = true
		if internal {
			m.pkg(to)
		}
	}
	return m
}

func TestLoadSeesTestsAndTaggedFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	files := map[string]string{
		"go.mod":            "module example.com/m\n\ngo 1.25\n",
		"a/a.go":            "package a\nimport _ \"example.com/m/b\"\n",
		"a/a_test.go":       "package a_test\nimport _ \"example.com/m/c\"\n",
		"a/tag.go":          "//go:build never\n\npackage a\nimport _ \"example.com/m\"\n",
		"b/b.go":            "package b\nimport _ \"fmt\"\n",
		"c/c.go":            "package c\n",
		"a/testdata/x/x.go": "package x\nimport _ \"example.com/m/b\"\n",
		".hidden/h/h.go":    "package h\n",
		"nested/go.mod":     "module example.com/n\n\ngo 1.25\n",
		"nested/n.go":       "package n\nimport _ \"github.com/x/z\"\n",
		"root.go":           "package m\nimport _ \"github.com/x/y\"\n",
	}
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m, err := load(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]struct{ prod, test []imp }{
		"":  {prod: []imp{ext("github.com/x/y")}},
		"a": {prod: []imp{in("b"), in("")}, test: []imp{in("c")}},
		"b": {prod: []imp{ext("fmt")}},
		"c": {},
	}
	if len(m.pkgs) != len(want) {
		t.Fatalf("packages = %v, want %d (testdata, hidden dirs and nested modules skipped)", sortedKeys(m.pkgs), len(want))
	}
	for p, w := range want {
		pk := m.pkgs[p]
		if pk == nil || len(pk.prod) != len(w.prod) || len(pk.test) != len(w.test) {
			t.Fatalf("package %q = %+v, want %+v", p, pk, w)
		}
		for _, im := range w.prod {
			if !pk.prod[im] {
				t.Errorf("package %q misses production import %v", p, im)
			}
		}
		for _, im := range w.test {
			if !pk.test[im] {
				t.Errorf("package %q misses test import %v", p, im)
			}
		}
	}
}

func in(p string) imp  { return imp{path: p, internal: true} }
func ext(p string) imp { return imp{path: p} }
