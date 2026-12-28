package archtest

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The resource URI rules (docs/decisions.md, "全站资源 URI"), on the value
// of every string constant of the server's production packages under
// internal/, so a concatenation or a named constant is seen too:
//   - a retired form appears nowhere;
//   - a registered scheme's prefix starts no constant outside resourceuri,
//     so references are parsed and written only there. A sentence may still
//     name the form in passing.
var (
	retiredURIs    = []string{"files://", "image://", "mochy-blob:", "memory:/", "cloud:/"}
	registeredURIs = []string{"space:/", "attachment:/"}
)

// uriHome is the package that owns the grammar and the retired forms'
// replacement hints.
const uriHome = "resourceuri"

func TestResourceURIConstants(t *testing.T) {
	t.Parallel()
	sum, err := moduleTypedSummary()
	if err != nil {
		t.Fatal(err)
	}
	banFound(t, sum.uriViolations)
}

// uriConstants is one finding per offending constant expression.
func uriConstants(ty *typed) []string {
	var out []string
	for _, c := range ty.strs {
		if c.pkg == uriHome || strings.HasPrefix(c.pkg, "cmd/") {
			continue
		}
		v := strings.ToLower(c.val)
		for _, r := range retiredURIs {
			if strings.Contains(v, r) {
				out = append(out, fmt.Sprintf("resource uri: %s: %q holds the retired %q", c.pos, c.val, r))
			}
		}
		for _, r := range registeredURIs {
			if strings.HasPrefix(v, r) {
				out = append(out, fmt.Sprintf("resource uri: %s: %q starts with %q; use resourceuri", c.pos, c.val, r))
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// uriFixture holds one case of each rule; only the lines marked bad may
// be found.
var uriFixture = map[string]string{
	"go.mod": "module example.com/m\n\ngo 1.25\n",
	"internal/tools/app/a.go": `package app

import "strings"

const scheme = "files:"

var (
	joined = scheme + "//"                                      // bad: retired, built up
	cased  = "Image://t1/0"                                     // bad: retired, any case
	blob   = "mochy-blob:u/o/k"                                 // bad: retired
	root   = "space:/"                                          // bad: registered prefix
	att    = "attachment:/n1/0"                                 // bad: registered prefix
	prose  = "a file_path starting with space:/ reads the space" // fine: a sentence
	web    = "https://example.com/a"                            // fine: not ours
	pg     = "postgres://localhost/db"                          // fine: not ours
	drive  = "C:/Users/a.png"                                   // fine: a path
)

func cut(s string) bool { return strings.HasPrefix(s, "space:/") } // bad: hand-cut prefix
`,
	"cmd/tool/main.go": `package main

const usage = "space:/notes.txt" // fine: the binaries are outside the rule

func main() { _ = usage }
`,
	"internal/resourceuri/uri.go": `package resourceuri

var hints = map[string]string{"files://": "space:/"} // fine: the grammar's home
`,
}

func TestResourceURIRuleCases(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for name, body := range uriFixture {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ty, err := loadTyped(dir)
	if err != nil {
		t.Fatal(err)
	}
	var lines []int
	for _, f := range uriConstants(ty) {
		var line, col int
		_, pos, _ := strings.Cut(f, "a.go:")
		if _, err := fmt.Sscanf(pos, "%d:%d", &line, &col); err != nil {
			t.Fatalf("finding outside a.go: %s", f)
		}
		lines = append(lines, line)
	}
	slices.Sort(lines)
	lines = slices.Compact(lines)
	src := strings.Split(uriFixture["internal/tools/app/a.go"], "\n")
	var want []int
	for i, l := range src {
		if strings.Contains(l, "// bad:") {
			want = append(want, i+1)
		}
	}
	if !slices.Equal(lines, want) {
		t.Errorf("findings on lines %v, want %v:\n%s", lines, want, strings.Join(uriConstants(ty), "\n"))
	}
}
