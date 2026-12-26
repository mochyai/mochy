package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// D-clock-6: a context's domain and app layers read and wait for time only
// through kernel.Clock; its data layer may also wait real durations. The
// wallclock provider and store are exempt.
//
// Entry packages (HTTP, SSE, workers, the providers) are held as a data
// layer: a real wait or timeout is theirs to take, reading the clock is not.
// context.WithTimeout reads the clock as WithDeadline does; only a real wait
// may take it.
var (
	strictBanned = []string{"time.Now", "time.Since", "time.Until", "time.After", "time.AfterFunc",
		"time.NewTimer", "time.NewTicker", "time.Tick", "time.Sleep",
		"context.WithDeadline", "context.WithDeadlineCause", "context.WithTimeout", "context.WithTimeoutCause"}
	dataAllowed = []string{"time.NewTimer", "time.NewTicker", "time.Sleep", "context.WithTimeout", "context.WithTimeoutCause"}
)

// mechanismTempo lists the app-layer waits that are mechanism tempo in real
// time (D-clock-11): Hint fallback polls, backoff and grace. Liveness
// renewal is the store's alone (D-r2-1), so no context renews anything. The
// claim loop is in work/app, so these stay in app as a recorded deviation
// from D-clock-6. A new entry needs the same reason; business time goes
// through kernel.Clock.
var mechanismTempo = map[string]string{
	"work/app/attempt.go time.After":  "TimeoutGrace after the attempt was cancelled",
	"work/app/drain.go time.NewTimer": "drain grace",
}

// clockLayer is "strict" for domain and app, "data" for data and entry
// packages, or "" for files the rule does not cover: the wallclock provider,
// store, and the binaries, which construct the real clock and hand it in.
func clockLayer(p string) string {
	if !layered(p) || p == "kernel/wallclock" || top(p) == "store" || top(p) == "cmd" {
		return ""
	}
	segs := strings.Split(p, "/")
	if slices.Contains(segs, "domain") || slices.Contains(segs, "app") {
		return "strict"
	}
	return "data"
}

func banned(layer, ref string) bool {
	if !slices.Contains(strictBanned, ref) {
		return false
	}
	return layer == "strict" || !slices.Contains(dataAllowed, ref)
}

// clockRefs returns "file ref" -> first position of every banned time or
// context selector (or dot-import) used in production files of covered packages.
func clockRefs(files []prodFile) map[string]string {
	refs := map[string]string{}
	for _, pf := range files {
		layer := clockLayer(pf.pkg)
		if layer == "" {
			continue
		}
		for _, ref := range fileClockRefs(pf.fset, pf.f) {
			if ref.dotImport || banned(layer, ref.name) {
				key := pf.rel + " " + ref.name
				if _, ok := refs[key]; !ok {
					refs[key] = ref.pos
				}
			}
		}
	}
	return refs
}

type clockRef struct {
	name, pos string
	dotImport bool
}

// fileClockRefs resolves the local names of the time and context imports
// and returns every selector on them (called or taken as a value), plus any
// dot-import of time or context which would otherwise bypass selector checks.
func fileClockRefs(fset *token.FileSet, f *ast.File) []clockRef {
	local := map[string]string{}
	var out []clockRef
	for _, s := range f.Imports {
		path, err := strconv.Unquote(s.Path.Value)
		if err != nil || (path != "time" && path != "context") {
			continue
		}
		name := path
		if s.Name != nil {
			if s.Name.Name == "." {
				out = append(out, clockRef{name: path + ".<dot-import>", pos: fset.Position(s.Pos()).String(), dotImport: true})
				continue
			}
			if s.Name.Name == "_" {
				continue
			}
			name = s.Name.Name
		}
		local[name] = path
	}
	ast.Inspect(f, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if id, ok := sel.X.(*ast.Ident); ok && local[id.Name] != "" {
			out = append(out, clockRef{name: local[id.Name] + "." + sel.Sel.Name, pos: fset.Position(sel.Pos()).String()})
		}
		return true
	})
	return out
}

func TestClockLayering(t *testing.T) {
	t.Parallel()
	files, err := moduleProdFiles()
	if err != nil {
		t.Fatal(err)
	}
	refs := clockRefs(files)
	for _, key := range sortedKeys(refs) {
		_, tempo := mechanismTempo[key]
		if !tempo && !slices.Contains(clockDebt, key) {
			t.Errorf("%s: %s is banned in this layer (D-clock-6); use kernel.Clock", refs[key], strings.Fields(key)[1])
		}
	}
	for _, key := range sortedKeys(mechanismTempo) {
		if _, ok := refs[key]; !ok {
			t.Errorf("mechanismTempo entry %q matches no call; remove it", key)
		}
	}
	for _, key := range clockDebt {
		if _, ok := refs[key]; !ok {
			t.Errorf("clockDebt entry %q matches no call; remove it", key)
		}
	}
}

func TestClockRules(t *testing.T) {
	t.Parallel()
	src := "package x\nimport (\n\t\"context\"\n\ttm `time`\n)\nfunc f(ctx context.Context) {\n\t_ = tm.Now\n\ttm.Sleep(1)\n\tcontext.WithDeadline(ctx, tm.Time{})\n}\n"
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "x.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range fileClockRefs(fset, f) {
		got = append(got, r.name)
	}
	want := []string{"context.Context", "time.Now", "time.Sleep", "context.WithDeadline", "time.Time"}
	if !slices.Equal(got, want) {
		t.Fatalf("refs = %v, want %v", got, want)
	}

	dotSrc := `package x
import (
	. "time"
	. "context"
)
func g() { _ = Now; _ = Background }
`
	dotF, err := parser.ParseFile(fset, "dot.go", dotSrc, 0)
	if err != nil {
		t.Fatal(err)
	}
	dotRefs := clockRefs([]prodFile{{rel: "execution/data/dot.go", pkg: "execution/data", fset: fset, f: dotF}})
	for _, wantKey := range []string{"execution/data/dot.go time.<dot-import>", "execution/data/dot.go context.<dot-import>"} {
		if _, ok := dotRefs[wantKey]; !ok {
			t.Errorf("dot-import missing from clockRefs: want %q in %v", wantKey, dotRefs)
		}
	}
	cases := []struct {
		pkg, ref string
		banned   bool
	}{
		{"work/app", "time.Now", true},
		{"conversation/domain", "time.Sleep", true},
		{"execution/data", "time.NewTimer", false},
		{"execution/data", "time.Now", true},
		{"host/app", "context.WithDeadline", true},
		{"work/app", "time.Duration", false},
		{"kernel/wallclock", "time.Now", false},
		{"store/pg", "time.After", false},
		{"run/sse", "time.NewTicker", false},
		{"run/sse", "time.Now", true},
		{"machine/hostexec", "time.Now", true},
		{"activity/sse", "time.Since", true},
		{"run/app", "context.WithTimeout", true},
		{"run/app", "context.WithTimeoutCause", true},
		{"execution/data", "context.WithTimeout", false},
		{"execution/data", "context.WithTimeoutCause", false},
		{"machine/ws", "context.WithTimeout", false},
		{"machine/ws", "context.WithTimeoutCause", false},
		{"host/app", "context.WithDeadlineCause", true},
		{"execution/data", "context.WithDeadline", true},
		{"execution/data", "context.WithDeadlineCause", true},
		{"cmd/mochy", "time.Now", false},
		{"agent/contracttest", "time.Now", false},
	}
	for _, c := range cases {
		layer := clockLayer(c.pkg)
		if got := layer != "" && banned(layer, c.ref); got != c.banned {
			t.Errorf("%s %s: banned=%v, want %v", c.pkg, c.ref, got, c.banned)
		}
	}
}
