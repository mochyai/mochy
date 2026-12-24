package archtest

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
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

type docTestRef struct {
	line int
	pkg  string
	name string
	raw  string
}

var (
	inlineCodeRe = regexp.MustCompile("`([^`]+)`")
	strikeRe     = regexp.MustCompile("~~[^~]+~~")
	docTestRefRe = regexp.MustCompile(`^(?:([a-z][a-z0-9_]*)\.)?(Test[A-Z0-9_][A-Za-z0-9_]*)$`)
)

func extractDocTestRefs(doc string) []docTestRef {
	var refs []docTestRef
	inFence := false
	for i, line := range strings.Split(doc, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		cleaned := strikeRe.ReplaceAllString(line, "")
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
	var errs []string
	for _, ref := range extractDocTestRefs(doc) {
		pkgs, ok := funcs[ref.name]
		if !ok {
			errs = append(errs, fmt.Sprintf("docs/verification.md:%d: referenced test %q does not exist", ref.line, ref.raw))
			continue
		}
		if ref.pkg != "" && !pkgs[ref.pkg] {
			errs = append(errs, fmt.Sprintf("docs/verification.md:%d: referenced test %q not found in package %s", ref.line, ref.raw, ref.pkg))
		}
	}
	return errs, nil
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
