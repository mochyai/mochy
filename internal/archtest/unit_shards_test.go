package archtest

import (
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestUnitShardsPartitionAllPackages guarantees CI's 3 unit-test shards are
// pairwise disjoint and cover every non-archtest package in the module so
// newly added packages can never fall through the cracks.
func TestUnitShardsPartitionAllPackages(t *testing.T) {
	t.Parallel()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}

	run := func(args ...string) []string {
		t.Helper()
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s failed: %v\n%s", strings.Join(args, " "), err, out)
		}
		var lines []string
		for line := range strings.Lines(string(out)) {
			if s := strings.TrimSpace(line); s != "" {
				lines = append(lines, s)
			}
		}
		return lines
	}

	expected := run("go", "list", "-f", `{{if ne .ImportPath "github.com/mochyai/mochy/internal/archtest"}}{{.ImportPath}}{{end}}`, "./...")
	slices.Sort(expected)

	allPkgs := run("bash", filepath.Join("scripts", "ci", "unit-packages.sh"), "all")
	seenAll := make(map[string]bool, len(allPkgs))
	for _, p := range allPkgs {
		if seenAll[p] {
			t.Fatalf("unit-packages.sh all emitted duplicate package %q", p)
		}
		seenAll[p] = true
	}
	slices.Sort(allPkgs)
	if !slices.Equal(allPkgs, expected) {
		t.Fatalf("unit-packages.sh all (%d) != go list non-archtest (%d)", len(allPkgs), len(expected))
	}

	union := make([]string, 0, len(expected))
	owner := make(map[string]string, len(expected))
	for _, shard := range []string{"1", "2", "3"} {
		got := run("bash", filepath.Join("scripts", "ci", "unit-packages.sh"), shard)
		if len(got) == 0 {
			t.Fatalf("unit-packages.sh %s returned zero packages", shard)
		}
		seenShard := make(map[string]bool, len(got))
		for _, p := range got {
			if seenShard[p] {
				t.Fatalf("unit-packages.sh %s emitted duplicate package %q", shard, p)
			}
			seenShard[p] = true
			if prev, dup := owner[p]; dup {
				t.Fatalf("package %q appears in both shard %s and shard %s", p, prev, shard)
			}
			owner[p] = shard
			union = append(union, p)
		}
	}
	slices.Sort(union)
	if !slices.Equal(union, expected) {
		t.Fatalf("union of shards 1..3 (%d) != expected non-archtest packages (%d)", len(union), len(expected))
	}
}
