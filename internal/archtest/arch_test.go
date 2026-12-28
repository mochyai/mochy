// Package archtest enforces the dependency rules, the layer table's coverage,
// and the typed rules on who implements whose interfaces (implements_test.go)
// over the whole module; docs/principles.md and internal/testkit/layers/layers.go
// are the single source of truth. It holds only _test.go files, so nothing can
// import it.
package archtest

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
)

const moduleRoot = "../.."

func TestArchitecture(t *testing.T) {
	t.Parallel()
	m, err := load(moduleRoot)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"kernel", "archtest", "cmd/server"} {
		if _, ok := m.pkgs[want]; !ok {
			t.Fatalf("loader missed package %q; it does not see the module", show(want))
		}
	}
	for _, v := range check(m) {
		t.Error(v)
	}
	for _, v := range ruleE2EQuery(m, e2eQueryAllow) {
		t.Error(v)
	}
	for _, d := range sortedKeys(unlayered) {
		if !slices.ContainsFunc(sortedKeys(m.pkgs), func(p string) bool { return top(p) == d }) {
			t.Errorf("unlayered: %s holds no package any more; remove the entry", d)
		}
	}
	for _, prefix := range testOnlyPrefixes {
		if !slices.ContainsFunc(sortedKeys(m.pkgs), func(p string) bool { return hasPrefixPath(p, prefix) }) {
			t.Errorf("testOnlyPrefixes: %s matches no package any more; remove the entry", prefix)
		}
	}
}

func TestTestOnlyMatchesExactPrefixes(t *testing.T) {
	t.Parallel()
	for _, p := range []string{"store/storetest", "store/storetest/matrix", "testkit/layers", "execenv/fake", "tools/app/apptest"} {
		if !testOnly(p) {
			t.Errorf("testOnly(%q) = false, want true", p)
		}
	}
	for _, p := range []string{"run/latest", "model/attest", "conversation/contest", "blob/blobtestextra"} {
		if testOnly(p) {
			t.Errorf("testOnly(%q) = true, want false", p)
		}
	}
}

// The clock contract relies on synchronous timer channels (02-seam-08).
var asyncTimerChan = regexp.MustCompile(`(?m)^\s*godebug\b.*asynctimerchan`)

func TestGoModKeepsSyncTimers(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile(filepath.Join(moduleRoot, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	if asyncTimerChan.Match(b) {
		t.Fatal("go.mod sets godebug asynctimerchan; the Clock contract needs synchronous timers")
	}
}
