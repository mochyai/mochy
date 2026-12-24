package archtest

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Three model rules no code breaks today (03-context model; v1-gaps
// code:model#60, code:model#3, memory-1#48):
//   - http.DefaultTransport is never used or replaced, only cloned: a
//     process-wide transport swapped by one caller changes every other
//     client's proxy and limits, and a type assertion on it panics once
//     someone wraps it.
//   - model does not use eino's ModelRetryConfig or ShouldRetry: model's own
//     channel switch retries, and the two retry loops stacked deadlock a
//     call that holds its channel.
//   - no code branches on a channel's name or host outside the preset table
//     and its model-list readers: a channel is configured by its format and
//     preset data, not special-cased (red line 12). A format name is not a
//     channel name.
func TestModelRules(t *testing.T) {
	t.Parallel()
	files, err := moduleProdFiles()
	if err != nil {
		t.Fatal(err)
	}
	names, err := channelNames(moduleRoot)
	if err != nil {
		t.Fatal(err)
	}
	for _, pf := range files {
		for _, v := range modelRules(pf, names) {
			t.Error(v)
		}
	}
}

// channelHomes are the files that may name channels: the preset table and
// the readers it names.
var channelHomes = []string{"model/domain/preset.go", "model/data/probe/list.go"}

func modelRules(pf prodFile, channels map[string]bool) []string {
	var out []string
	pos := func(n ast.Node) string { return pf.fset.Position(n.Pos()).String() }
	names := importNames(pf.f)
	isPkgSel := func(e ast.Expr, path, name string) bool {
		sel, ok := e.(*ast.SelectorExpr)
		return ok && names[identName(sel.X)] == path && sel.Sel.Name == name
	}
	cloned := map[ast.Expr]bool{}
	ast.Inspect(pf.f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.CallExpr:
			if sel, ok := x.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Clone" {
				if ta, ok := sel.X.(*ast.TypeAssertExpr); ok {
					cloned[ta.X] = true
				}
			}
			if sel, ok := x.Fun.(*ast.SelectorExpr); ok && len(x.Args) > 0 && names[identName(sel.X)] == "strings" {
				for _, a := range x.Args {
					out = append(out, channelLit(pf, a, channels)...)
				}
			}
		case *ast.SelectorExpr:
			if isPkgSel(x, "net/http", "DefaultTransport") && !cloned[x] {
				out = append(out, pos(x)+": http.DefaultTransport is only cloned, never used or replaced")
			}
			if unit(pf.pkg) == "model" && retryName(x.Sel.Name) {
				out = append(out, pos(x)+": model does not stack eino's "+x.Sel.Name+" on its own channel switch")
			}
		case *ast.KeyValueExpr:
			if k, ok := x.Key.(*ast.Ident); ok && unit(pf.pkg) == "model" && retryName(k.Name) {
				out = append(out, pos(k)+": model does not stack eino's "+k.Name+" on its own channel switch")
			}
		case *ast.BinaryExpr:
			if x.Op == token.EQL || x.Op == token.NEQ {
				out = append(out, channelLit(pf, x.X, channels)...)
				out = append(out, channelLit(pf, x.Y, channels)...)
			}
		case *ast.CaseClause:
			for _, e := range x.List {
				out = append(out, channelLit(pf, e, channels)...)
			}
		}
		return true
	})
	return out
}

func identName(e ast.Expr) string {
	if id, ok := e.(*ast.Ident); ok {
		return id.Name
	}
	return ""
}

// channelLit reports e when it is a string literal naming a channel, outside
// channelHomes.
func channelLit(pf prodFile, e ast.Expr, channels map[string]bool) []string {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING || slices.Contains(channelHomes, pf.rel) {
		return nil
	}
	s, err := strconv.Unquote(lit.Value)
	if err != nil || !channels[strings.ToLower(s)] {
		return nil
	}
	return []string{pf.fset.Position(lit.Pos()).String() + ": branches on the channel " + strconv.Quote(s) + "; configure it in the preset table (red line 12)"}
}

func retryName(n string) bool { return n == "ModelRetryConfig" || n == "ShouldRetry" }

// channelNames are the preset table's channel ids and hosts, lower-cased,
// less every format name (a format is a protocol, not a channel).
func channelNames(root string) (map[string]bool, error) {
	dir := filepath.Join(root, internalDir, "model", "domain")
	b, err := os.ReadFile(filepath.Join(dir, "preset", "channels.json"))
	if err != nil {
		return nil, err
	}
	var presets []struct {
		ID    string   `json:"id"`
		Match []string `json:"match"`
	}
	if err := json.Unmarshal(b, &presets); err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, p := range presets {
		out[strings.ToLower(p.ID)] = true
		for _, h := range p.Match {
			out[strings.ToLower(h)] = true
		}
	}
	f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, "format.go"), nil, 0)
	if err != nil {
		return nil, err
	}
	ast.Inspect(f, func(n ast.Node) bool {
		if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
			if s, err := strconv.Unquote(lit.Value); err == nil {
				delete(out, strings.ToLower(s))
			}
		}
		return true
	})
	if len(out) == 0 {
		return nil, os.ErrNotExist
	}
	return out, nil
}

// TestTestNamesNameNoChannel carries the channel rule to the tests' names
// (AGENTS.md red line 12): a test is named for the rule it pins, not for the
// channel it was written against. The tests that sit beside the preset table
// and its model-list readers are the exception, as their code is.
func TestTestNamesNameNoChannel(t *testing.T) {
	t.Parallel()
	names, err := channelNames(moduleRoot)
	if err != nil {
		t.Fatal(err)
	}
	words := channelWords(names)
	fset := token.NewFileSet()
	err = filepath.WalkDir(moduleRoot, func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && path != moduleRoot && (skipDir(d.Name()) || nestedModule(path)):
			return filepath.SkipDir
		case d.IsDir() || !strings.HasSuffix(path, "_test.go"):
			return nil
		}
		rel, err := filepath.Rel(moduleRoot, path)
		if err != nil {
			return err
		}
		rel = logical(filepath.ToSlash(rel))
		if home := strings.TrimSuffix(rel, "_test.go") + ".go"; slices.Contains(channelHomes, home) {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		for _, v := range channelTestNames(fset, f, words) {
			t.Error(v)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// channelWords are the brand words a test name could carry: each preset
// channel id up to its region suffix ("siliconflow-cn" is "siliconflow"),
// lower-cased. Hosts are left out; a name is a word, not an address.
func channelWords(channels map[string]bool) []string {
	var out []string
	for c := range channels {
		if strings.Contains(c, ".") {
			continue
		}
		w, _, _ := strings.Cut(c, "-")
		out = append(out, w)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// channelTestNames reports the top-level Test, Fuzz and Benchmark functions of
// f whose name contains one of words.
func channelTestNames(fset *token.FileSet, f *ast.File, words []string) []string {
	var out []string
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || !isTestFunc(fn.Name.Name) {
			continue
		}
		low := strings.ToLower(fn.Name.Name)
		for _, w := range words {
			if strings.Contains(low, w) {
				out = append(out, fset.Position(fn.Pos()).String()+": "+fn.Name.Name+" is named for the channel "+strconv.Quote(w)+"; name the rule it pins (red line 12)")
			}
		}
	}
	return out
}

func isTestFunc(n string) bool {
	return strings.HasPrefix(n, "Test") || strings.HasPrefix(n, "Fuzz") || strings.HasPrefix(n, "Benchmark")
}

// TestChannelTestNameCases plants a test named for a channel, a benchmark
// named for one, a format name, a rule name and a helper that only carries a
// channel's name, and checks exactly the first two report.
func TestChannelTestNameCases(t *testing.T) {
	t.Parallel()
	names, err := channelNames(moduleRoot)
	if err != nil {
		t.Fatal(err)
	}
	words := channelWords(names)
	if !slices.Contains(words, "aihubmix") || !slices.Contains(words, "siliconflow") || slices.Contains(words, "openrouter") {
		t.Fatalf("channel words: ids in, region suffixes and format names out; got %v", words)
	}
	src := `package x
func TestAiHubMixCatalogCached() {}      // banned
func BenchmarkSiliconFlowList() {}       // banned
func TestOpenRouterReasoningKept() {}    // allowed: a format name
func TestListIsCachedOncePerHour() {}    // allowed: the rule
func aiHubMixFixture() {}                // allowed: not a test
func (s suite) TestAiHubMix() {}         // allowed: a method is not a go test
type suite struct{}`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "x_test.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	got := channelTestNames(fset, f, words)
	if len(got) != 2 || !strings.Contains(got[0], "TestAiHubMixCatalogCached") || !strings.Contains(got[1], "BenchmarkSiliconFlowList") {
		t.Fatalf("want the first two functions reported, got %q", got)
	}
}

// TestModelRuleCases plants each banned use once, next to the allowed forms
// (a clone of DefaultTransport, a format name, a channel named in the
// preset table's own file), and checks exactly the banned ones report.
func TestModelRuleCases(t *testing.T) {
	t.Parallel()
	src := `package x
import (
	nh "net/http"
	"strings"
	"github.com/cloudwego/eino/adk"
)
var keep = nh.DefaultTransport.(*nh.Transport).Clone() // allowed
var swap = nh.DefaultTransport                         // banned
func f(host, format string) {
	_ = adk.ModelRetryConfig{ShouldRetry: nil} // banned twice in model
	if host == "openrouter.ai" {}             // banned
	switch format { case "openrouter": }      // allowed: a format name
	_ = strings.HasSuffix(host, "aihubmix")    // banned
}`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "x.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	names, err := channelNames(moduleRoot)
	if err != nil {
		t.Fatal(err)
	}
	if !names["aihubmix"] || !names["openrouter.ai"] || names["openrouter"] || names["openai"] {
		t.Fatalf("channel names: ids and hosts in, format names out; got %v", sortedKeys(names))
	}
	count := func(pkg, rel string) map[string]int {
		n := map[string]int{}
		for _, v := range modelRules(prodFile{rel, pkg, fset, f}, names) {
			switch {
			case strings.Contains(v, "DefaultTransport"):
				n["transport"]++
			case strings.Contains(v, "stack eino"):
				n["retry"]++
			case strings.Contains(v, "branches on the channel"):
				n["channel"]++
			}
		}
		return n
	}
	for _, c := range []struct {
		pkg, rel string
		want     map[string]int
	}{
		{"model/app", "model/app/x.go", map[string]int{"transport": 1, "retry": 2, "channel": 2}},
		{"run/app", "run/app/x.go", map[string]int{"transport": 1, "channel": 2}},
		{"model/domain", "model/domain/preset.go", map[string]int{"transport": 1, "retry": 2}},
	} {
		if got := count(c.pkg, c.rel); !maps.Equal(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.rel, got, c.want)
		}
	}
}
