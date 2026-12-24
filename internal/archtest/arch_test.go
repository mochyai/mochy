// Package archtest enforces the five dependency rules of arch-round2 3.2,
// the layer table's coverage, and the typed rules on who implements whose
// interfaces (implements_test.go) over the whole module; 05-layout section
// 2 points here instead of keeping a whitelist. It holds only _test.go files, so
// nothing can import it.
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
