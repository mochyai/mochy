package archtest

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/testkit/layers"
)

// TestVerificationDocTestsExist checks that every standalone backtick-quoted
// Test function name (including pkg.TestXxx, excluding wildcards and shell
// commands) in docs/verification.md exists in the repository's test sources.
func TestVerificationDocTestsExist(t *testing.T) {
	t.Parallel()
	docPath := filepath.Join(moduleRoot, "docs", "verification.md")
	body, err := os.ReadFile(docPath)
	if err != nil {
		t.Fatal(err)
	}
	errs, err := checkVerificationDocTests(moduleRoot, string(body))
	if err != nil {
		t.Fatal(err)
	}
	for _, msg := range errs {
		t.Error(msg)
	}
}

// TestActiveDocsRefsExist checks that active docs (root AGENTS.md, docs/*.md,
// and docs/knowledge/*.md) do not carry stale test references, and that living
// reference docs (AGENTS.md, principles, decisions, verification, knowledge)
// do not carry stale Go file paths, file-qualified symbol declarations, or
// broken relative Markdown links.
func TestActiveDocsRefsExist(t *testing.T) {
	t.Parallel()
	errs, err := checkActiveDocsRefs(moduleRoot, historicalDeletedDocPaths)
	if err != nil {
		t.Fatal(err)
	}
	for _, msg := range errs {
		t.Error(msg)
	}
}

// livingPathDocs are the living reference docs whose Go file path, symbol, and
// relative Markdown link references must stay synchronized with current source code.
var livingPathDocs = map[string]bool{
	"AGENTS.md":            true,
	"docs/principles.md":   true,
	"docs/decisions.md":    true,
	"docs/verification.md": true,
}

// historicalDeletedDocPaths lists deleted repository paths that living docs
// intentionally name as historical git markers (for example rollback-check
// commit lookup), each with why. Stale entries no longer referenced fail.
var historicalDeletedDocPaths = map[string]string{
	"internal/identity/app/ticket.go": "docs/verification.md describes how scripts/rollback-check.sh locates the last commit before ticket.go was removed",
}

type docTestRef struct {
	line int
	pkg  string
	name string
	raw  string
}

type docGoFileRef struct {
	line int
	path string
}

type docGoSymbolRef struct {
	line int
	path string
	sym  string
	raw  string
}

type docMarkdownLinkRef struct {
	line int
	href string
	raw  string
}

var (
	inlineCodeRe = regexp.MustCompile("`([^`]+)`")
	strikeRe     = regexp.MustCompile("~~[^~]+~~")
	mdLinkRe     = regexp.MustCompile(`!?\[[^\]]*\]\(([^)\s]+)(?:\s+"[^"]*")?\)`)
	mdRefDefRe   = regexp.MustCompile(`^\s*\[[^\]]+\]:\s*<?([^\s>]+)>?`)
	docTestRefRe = regexp.MustCompile(`^(?:([a-z][a-z0-9_]*)\.)?(Test[A-Z0-9_][A-Za-z0-9_]*)$`)
	docGoFileRe  = regexp.MustCompile(`^([a-zA-Z0-9_.-]+(?:/[a-zA-Z0-9_.-]+)+\.go)$`)
	docGoSymRe   = regexp.MustCompile("`([a-zA-Z0-9_.-]+(?:/[a-zA-Z0-9_.-]+)+\\.go)`\\s*(?:的|里的)\\s*`([A-Za-z_][A-Za-z0-9_.]*(?:\\([^`]*\\))?)`")
)

func extractDocTestRefs(doc string) []docTestRef {
	var refs []docTestRef
	for i, cleaned := range docProseLines(doc) {
		for _, m := range inlineCodeRe.FindAllStringSubmatch(cleaned, -1) {
			span := m[1]
			tm := docTestRefRe.FindStringSubmatch(span)
			if tm == nil {
				continue
			}
			refs = append(refs, docTestRef{
				line: i + 1,
				pkg:  tm[1],
				name: tm[2],
				raw:  span,
			})
		}
	}
	return refs
}

func extractDocGoRefs(doc string) ([]docGoFileRef, []docGoSymbolRef) {
	var files []docGoFileRef
	var syms []docGoSymbolRef
	for i, cleaned := range docProseLines(doc) {
		for _, m := range inlineCodeRe.FindAllStringSubmatch(cleaned, -1) {
			span := strings.TrimSpace(m[1])
			if fm := docGoFileRe.FindStringSubmatch(span); fm != nil {
				files = append(files, docGoFileRef{line: i + 1, path: fm[1]})
			}
		}
		for _, m := range docGoSymRe.FindAllStringSubmatch(cleaned, -1) {
			raw := m[2]
			sym := raw
			if cut, _, ok := strings.Cut(sym, "("); ok {
				sym = cut
			}
			syms = append(syms, docGoSymbolRef{
				line: i + 1,
				path: m[1],
				sym:  sym,
				raw:  raw,
			})
		}
	}
	return files, syms
}

func extractDocMarkdownLinks(doc string) []docMarkdownLinkRef {
	var links []docMarkdownLinkRef
	addRaw := func(lineNo int, raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" || strings.HasPrefix(raw, "#") || strings.HasPrefix(raw, "mailto:") {
			return
		}
		lower := strings.ToLower(raw)
		if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
			return
		}
		href := raw
		if cut, _, ok := strings.Cut(href, "#"); ok {
			href = cut
		}
		if cut, _, ok := strings.Cut(href, "?"); ok {
			href = cut
		}
		if href == "" {
			return
		}
		if unescaped, err := url.PathUnescape(href); err == nil {
			href = unescaped
		}
		links = append(links, docMarkdownLinkRef{
			line: lineNo,
			href: href,
			raw:  raw,
		})
	}
	for i, cleaned := range docProseLines(doc) {
		// Strip inline backtick spans before scanning Markdown links so
		// literal `[text](example.md)` inside inline code is not treated as a link.
		noCode := inlineCodeRe.ReplaceAllString(cleaned, "")
		if m := mdRefDefRe.FindStringSubmatch(noCode); m != nil {
			addRaw(i+1, m[1])
			continue
		}
		for _, m := range mdLinkRe.FindAllStringSubmatch(noCode, -1) {
			addRaw(i+1, m[1])
		}
	}
	return links
}

// docProseLines splits doc into lines, replacing fenced code blocks with empty
// lines and stripping struck-through spans so line numbers remain 1-indexed.
func docProseLines(doc string) []string {
	lines := strings.Split(doc, "\n")
	out := make([]string, len(lines))
	inFence := false
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		out[i] = strikeRe.ReplaceAllString(line, "")
	}
	return out
}

// collectRepoTestFuncs parses every *_test.go file under root (including
// nested Go modules such as difftest, e2e-frontend and guard tools) and maps
// each top-level func TestXxx name to the set of package base names declaring
// it (with any _test suffix stripped).
func collectRepoTestFuncs(root string) (map[string]map[string]bool, error) {
	funcs := map[string]map[string]bool{}
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != root && skipDocTestDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, p, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		pkgBase := strings.TrimSuffix(f.Name.Name, "_test")
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || !strings.HasPrefix(fn.Name.Name, "Test") {
				continue
			}
			if funcs[fn.Name.Name] == nil {
				funcs[fn.Name.Name] = map[string]bool{}
			}
			funcs[fn.Name.Name][pkgBase] = true
		}
		return nil
	})
	return funcs, err
}

func skipDocTestDir(name string) bool {
	return name == "testdata" || name == "vendor" || name == "node_modules" || name == "web" ||
		strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")
}

func checkVerificationDocTests(root, doc string) ([]string, error) {
	funcs, err := collectRepoTestFuncs(root)
	if err != nil {
		return nil, err
	}
	return checkDocTestRefs("docs/verification.md", doc, funcs), nil
}

func checkDocTestRefs(docRel, doc string, funcs map[string]map[string]bool) []string {
	var errs []string
	for _, ref := range extractDocTestRefs(doc) {
		pkgs, ok := funcs[ref.name]
		if !ok {
			errs = append(errs, fmt.Sprintf("%s:%d: referenced test %q does not exist", docRel, ref.line, ref.raw))
			continue
		}
		if ref.pkg != "" && !pkgs[ref.pkg] {
			errs = append(errs, fmt.Sprintf("%s:%d: referenced test %q not found in package %s", docRel, ref.line, ref.raw, ref.pkg))
		}
	}
	return errs
}

func checkActiveDocsRefs(root string, historical map[string]string) ([]string, error) {
	docPaths, err := collectActiveDocs(root)
	if err != nil {
		return nil, err
	}
	funcs, err := collectRepoTestFuncs(root)
	if err != nil {
		return nil, err
	}
	internalTops, err := collectInternalTops(root)
	if err != nil {
		return nil, err
	}
	symCache := map[string]map[string]bool{}
	seenHistorical := map[string]bool{}
	var errs []string
	for _, rel := range docPaths {
		body, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return nil, err
		}
		doc := string(body)
		errs = append(errs, checkDocTestRefs(rel, doc, funcs)...)
		if !isLivingPathDoc(rel) {
			continue
		}
		fileRefs, symRefs := extractDocGoRefs(doc)
		for _, ref := range fileRefs {
			if _, ok := historical[ref.path]; ok {
				seenHistorical[ref.path] = true
				continue
			}
			if !isRepoGoRef(ref.path, internalTops) {
				continue
			}
			if resolveRepoGoFile(root, ref.path) == "" {
				errs = append(errs, fmt.Sprintf("%s:%d: referenced Go file %q does not exist", rel, ref.line, ref.path))
			}
		}
		for _, ref := range symRefs {
			if _, ok := historical[ref.path]; ok {
				seenHistorical[ref.path] = true
				continue
			}
			if !isRepoGoRef(ref.path, internalTops) {
				continue
			}
			actual := resolveRepoGoFile(root, ref.path)
			if actual == "" {
				continue // missing file already reported above
			}
			syms, ok := symCache[actual]
			if !ok {
				syms, err = collectGoFileSymbols(actual)
				if err != nil {
					return nil, err
				}
				symCache[actual] = syms
			}
			if !hasGoSymbol(syms, ref.sym) {
				errs = append(errs, fmt.Sprintf("%s:%d: symbol %q not declared in %s", rel, ref.line, ref.raw, ref.path))
			}
		}
		docDir := filepath.Dir(filepath.Join(root, filepath.FromSlash(rel)))
		for _, link := range extractDocMarkdownLinks(doc) {
			target := filepath.Join(docDir, filepath.FromSlash(link.href))
			if _, err := os.Stat(target); err != nil {
				errs = append(errs, fmt.Sprintf("%s:%d: broken markdown link %q", rel, link.line, link.raw))
			}
		}
	}
	for _, p := range sortedKeys(historical) {
		if resolveRepoGoFile(root, p) != "" {
			errs = append(errs, fmt.Sprintf("historicalDeletedDocPaths: %q exists on disk; remove it", p))
		}
		if !seenHistorical[p] {
			errs = append(errs, fmt.Sprintf("historicalDeletedDocPaths: %q is no longer referenced in living docs; remove it", p))
		}
	}
	return errs, nil
}

func collectActiveDocs(root string) ([]string, error) {
	var docs []string
	if st, err := os.Stat(filepath.Join(root, "AGENTS.md")); err == nil && !st.IsDir() {
		docs = append(docs, "AGENTS.md")
	}
	for _, dir := range []string{"docs", "docs/knowledge"} {
		entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(dir)))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
				docs = append(docs, dir+"/"+e.Name())
			}
		}
	}
	sort.Strings(docs)
	return docs, nil
}

func isLivingPathDoc(rel string) bool {
	return livingPathDocs[rel] || strings.HasPrefix(rel, "docs/knowledge/")
}

func collectInternalTops(root string) (map[string]bool, error) {
	tops := map[string]bool{}
	entries, err := os.ReadDir(filepath.Join(root, internalDir))
	if os.IsNotExist(err) {
		return tops, nil
	}
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.IsDir() {
			tops[e.Name()] = true
		}
	}
	return tops, nil
}

// isRepoGoRef reports whether p names a Go file inside this repository
// (excluding external SDK paths like models/components/chatrequest.go or
// internal/config/sdkconfiguration.go whose package root is not part of this
// module).
func isRepoGoRef(p string, internalTops map[string]bool) bool {
	first, rest, ok := strings.Cut(p, "/")
	if !ok {
		return false
	}
	if first == "cmd" || first == "difftest" || first == "scripts" {
		return true
	}
	if first == strings.TrimSuffix(internalDir, "/") {
		second, _, ok := strings.Cut(rest, "/")
		return ok && (internalTops[second] || layers.Known(second) || unlayered[second] != "")
	}
	return internalTops[first] || layers.Known(first) || unlayered[first] != ""
}

func resolveRepoGoFile(root, p string) string {
	for _, cand := range []string{
		filepath.Join(root, filepath.FromSlash(p)),
		filepath.Join(root, internalDir, filepath.FromSlash(p)),
	} {
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand
		}
	}
	return ""
}

// collectGoFileSymbols parses a Go source file and returns the set of declared
// top-level functions, methods (both Method and Type.Method), types, struct
// fields, interface methods, variables and constants.
func collectGoFileSymbols(path string) (map[string]bool, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	syms := map[string]bool{}
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			syms[d.Name.Name] = true
			if d.Recv != nil && len(d.Recv.List) > 0 {
				if recv := recvTypeName(d.Recv.List[0].Type); recv != "" {
					syms[recv+"."+d.Name.Name] = true
				}
			}
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.ValueSpec:
					for _, n := range s.Names {
						syms[n.Name] = true
					}
				case *ast.TypeSpec:
					syms[s.Name.Name] = true
					switch st := s.Type.(type) {
					case *ast.StructType:
						for _, field := range st.Fields.List {
							for _, n := range field.Names {
								syms[n.Name] = true
								syms[s.Name.Name+"."+n.Name] = true
							}
						}
					case *ast.InterfaceType:
						for _, m := range st.Methods.List {
							for _, n := range m.Names {
								syms[n.Name] = true
								syms[s.Name.Name+"."+n.Name] = true
							}
						}
					}
				}
			}
		}
	}
	return syms, nil
}

func recvTypeName(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.StarExpr:
		return recvTypeName(e.X)
	case *ast.IndexExpr:
		return recvTypeName(e.X)
	case *ast.IndexListExpr:
		return recvTypeName(e.X)
	case *ast.Ident:
		return e.Name
	default:
		return ""
	}
}

func hasGoSymbol(syms map[string]bool, sym string) bool {
	return syms[sym]
}

// TestVerificationDocCheck verifies that checkVerificationDocTests catches
// missing and misqualified test references while ignoring wildcards, commands,
// fenced blocks and struck-through text.
func TestVerificationDocCheck(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	files := map[string]string{
		"internal/alpha/alpha_test.go": `package alpha
import "testing"
func TestAlpha(t *testing.T) {}
func Test2FA(t *testing.T) {}
func Test_HTTP(t *testing.T) {}
`,
		"internal/beta/beta_test.go": `package beta_test
import "testing"
func TestBeta(t *testing.T) {}
`,
		"difftest/go.mod": "module example.com/difftest\n\ngo 1.25\n",
		"difftest/diff_test.go": `package difftest
import "testing"
func TestNestedModule(t *testing.T) {}
`,
	}
	for rel, body := range files {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	doc := strings.Join([]string{
		"Existing: `TestAlpha`, `alpha.TestAlpha`, `Test2FA`, `Test_HTTP`, `beta.TestBeta`, `TestNestedModule`.",
		"Wildcard ignored: `TestProcess*`, `TestUnpackTar_*`.",
		"Command ignored: `go test -run TestPrefix ./internal/e2e/...`.",
		"Struck through ignored: ~~`TestRetiredName`~~.",
		"```sh",
		"`TestInsideCodeFence`",
		"```",
		"Missing: `TestDoesNotExist`, `Test2FAMissing`, `Test_HTTPMissing`.",
		"Wrong pkg: `alpha.TestBeta`.",
	}, "\n")

	errs, err := checkVerificationDocTests(dir, doc)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		`docs/verification.md:8: referenced test "TestDoesNotExist" does not exist`,
		`docs/verification.md:8: referenced test "Test2FAMissing" does not exist`,
		`docs/verification.md:8: referenced test "Test_HTTPMissing" does not exist`,
		`docs/verification.md:9: referenced test "alpha.TestBeta" not found in package alpha`,
	}
	if len(errs) != len(want) {
		t.Fatalf("checkVerificationDocTests = %q, want %q", errs, want)
	}
	for i := range want {
		if errs[i] != want[i] {
			t.Fatalf("checkVerificationDocTests[%d] = %q, want %q", i, errs[i], want[i])
		}
	}
}

// TestActiveDocsRefsCheck verifies that checkActiveDocsRefs catches missing
// tests across docs/*.md and docs/knowledge/*.md, missing Go files and
// undeclared Go symbols in living reference docs, and stale historical
// exceptions, while ignoring external SDK paths, fences and strikethrough.
func TestActiveDocsRefsCheck(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	files := map[string]string{
		"internal/alpha/foo.go": `package alpha
const Limit = 42
var table = map[string]int{}
type Worker struct { Ready bool }
func (w *Worker) Run(x int) {}
func Helper(n int) int { return n }
`,
		"internal/alpha/foo_test.go": `package alpha
import "testing"
func TestAlphaOK(t *testing.T) {}
`,
		"cmd/demo/main.go":   "package main\nfunc main() {}\n",
		"docs/with space.md": "ok\n",
		"AGENTS.md": strings.Join([]string{
			"See [decisions](docs/decisions.md), [spaced](docs/with%20space.md), [external](https://example.com), [anchor](#top), and inline `[ignored](docs/nope.md)`.",
			"Bad link: [missing](docs/missing.md).",
			"Bad agents file: `alpha/no_agents_file.go`.",
			"Bad agents test: `TestGoneInAgents`.",
			"[ref-ok]: docs/decisions.md",
			"[ref-bad]: docs/ref_missing.md",
		}, "\n"),
		"docs/decisions.md": strings.Join([]string{
			"Valid refs: `TestAlphaOK`, `alpha/foo.go` 的 `Limit`，`alpha/foo.go` 里的 `table`，`alpha/foo.go` 的 `Worker.Run`，`alpha/foo.go` 的 `Helper(n)`，`cmd/demo/main.go`，[guide](knowledge/guide.md#sec).",
			"External SDK ignored: `models/components/chatrequest.go`, `internal/config/sdkconfiguration.go`.",
			"Historical allowed: `internal/alpha/retired.go` and `internal/alpha/foo.go`.",
			"Struck through ignored: ~~`alpha/gone.go` 的 `Gone`~~.",
			"```go",
			"`alpha/in_fence.go` 的 `Missing`",
			"```",
			"Bad file: `alpha/missing.go` and `cmd/demo/missing.go`.",
			"Bad symbol: `alpha/foo.go` 的 `Switchable` and `alpha/foo.go` 的 `Worker.Missing`.",
			"Bad test: `TestGoneInDecisions` and [broken](./no_such.md).",
		}, "\n"),
		"docs/knowledge/guide.md": strings.Join([]string{
			"Good: `internal/alpha/foo.go` 的 `Worker.Ready`.",
			"Bad knowledge file: `internal/alpha/no_such.go`.",
			"Bad knowledge symbol: `alpha/foo.go` 的 `OldFunc`.",
			"Bad knowledge test: `TestGoneInKnowledge`.",
		}, "\n"),
		"docs/feature.md": "Bad test in feature doc: `TestGoneInFeature`.\n",
	}
	for rel, body := range files {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	historical := map[string]string{
		"internal/alpha/retired.go": "referenced historical marker",
		"internal/alpha/foo.go":     "restored file must be flagged",
		"internal/alpha/unused.go":  "stale historical marker",
	}
	got, err := checkActiveDocsRefs(dir, historical)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		`AGENTS.md:4: referenced test "TestGoneInAgents" does not exist`,
		`AGENTS.md:3: referenced Go file "alpha/no_agents_file.go" does not exist`,
		`AGENTS.md:2: broken markdown link "docs/missing.md"`,
		`AGENTS.md:6: broken markdown link "docs/ref_missing.md"`,
		`docs/decisions.md:10: referenced test "TestGoneInDecisions" does not exist`,
		`docs/decisions.md:8: referenced Go file "alpha/missing.go" does not exist`,
		`docs/decisions.md:8: referenced Go file "cmd/demo/missing.go" does not exist`,
		`docs/decisions.md:9: symbol "Switchable" not declared in alpha/foo.go`,
		`docs/decisions.md:9: symbol "Worker.Missing" not declared in alpha/foo.go`,
		`docs/decisions.md:10: broken markdown link "./no_such.md"`,
		`docs/feature.md:1: referenced test "TestGoneInFeature" does not exist`,
		`docs/knowledge/guide.md:4: referenced test "TestGoneInKnowledge" does not exist`,
		`docs/knowledge/guide.md:2: referenced Go file "internal/alpha/no_such.go" does not exist`,
		`docs/knowledge/guide.md:3: symbol "OldFunc" not declared in alpha/foo.go`,
		`historicalDeletedDocPaths: "internal/alpha/foo.go" exists on disk; remove it`,
		`historicalDeletedDocPaths: "internal/alpha/unused.go" is no longer referenced in living docs; remove it`,
	}
	if !slices.Equal(got, want) {
		t.Fatalf("checkActiveDocsRefs =\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
