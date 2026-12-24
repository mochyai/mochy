package archtest

import (
	"encoding/csv"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The ledger records which surviving test owns each old behavioral guarantee.
// A renamed or removed replacement must update its entry in the same change.
func TestLegacyTestsHaveOwners(t *testing.T) {
	t.Parallel()
	f, err := os.Open(filepath.Join(moduleRoot, "docs", "legacy-tests.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for _, err := range checkMigrations(moduleRoot, f) {
		t.Error(err)
	}
}

func checkMigrations(root string, src io.Reader) []error {
	r := csv.NewReader(src)
	r.Comma, r.Comment, r.FieldsPerRecord = '\t', '#', 4
	rows, err := r.ReadAll()
	if err != nil {
		return []error{err}
	}
	if len(rows) == 0 {
		return []error{fmt.Errorf("legacy test ledger is empty")}
	}
	seen := map[string]bool{}
	var out []error
	for _, row := range rows {
		old, owner, targets, why := row[0], row[1], row[2], row[3]
		if seen[old] {
			out = append(out, fmt.Errorf("%s: listed twice", old))
		}
		seen[old] = true
		if _, name, ok := strings.Cut(old, "#"); !ok || !strings.HasPrefix(name, "Test") || owner == "" || why == "" {
			out = append(out, fmt.Errorf("%s: old test, owner and explanation are required", old))
			continue
		}
		if targets == "-" {
			ref, _, _ := strings.Cut(why, " ")
			path, decision, ok := strings.Cut(ref, "#")
			body, err := os.ReadFile(filepath.Join(root, path))
			if !ok || !strings.HasPrefix(decision, "D-") || err != nil || !strings.Contains(string(body), decision) {
				out = append(out, fmt.Errorf("%s: omitted behavior needs an existing decision document#D-id before its explanation", old))
			}
			continue
		}
		for ref := range strings.SplitSeq(targets, ";") {
			if err := migratedTestExists(root, ref); err != nil {
				out = append(out, fmt.Errorf("%s: %w", old, err))
			}
		}
	}
	return out
}

func migratedTestExists(root, ref string) error {
	path, name, ok := strings.Cut(ref, "#")
	if !ok || !strings.HasSuffix(path, "_test.go") || !strings.HasPrefix(name, "Test") {
		return fmt.Errorf("%q: want test_file.go#TestName", ref)
	}
	f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(root, path), nil, parser.SkipObjectResolution)
	if err != nil {
		return err
	}
	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == name {
			return nil
		}
	}
	return fmt.Errorf("%s: replacement test does not exist", ref)
}

func TestMigrationLedger(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for path, body := range map[string]string{
		"new_test.go":  "package p\nimport \"testing\"\nfunc TestNew(t *testing.T) {}\n",
		"decisions.md": "D-history-1: removed by product decision\n",
	} {
		if err := os.WriteFile(filepath.Join(root, path), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const migrated = "old_test.go#TestOld\tconversation\tnew_test.go#TestNew\tsame behavior\n"
	for _, tt := range []struct {
		name, ledger string
		want         int
	}{
		{"replacement", migrated, 0},
		{"decision", "old_test.go#TestOld\tconversation\t-\tdecisions.md#D-history-1 removed\n", 0},
		{"empty", "# header\n", 1},
		{"duplicate", migrated + migrated, 1},
		{"missing owner", strings.Replace(migrated, "conversation", "", 1), 1},
		{"missing replacement", strings.Replace(migrated, "#TestNew", "#TestGone", 1), 1},
		{"missing decision", "old_test.go#TestOld\tconversation\t-\tdecisions.md#D-missing-1 removed\n", 1},
		{"missing columns", "old_test.go#TestOld\tconversation\n", 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if errs := checkMigrations(root, strings.NewReader(tt.ledger)); len(errs) != tt.want {
				t.Fatalf("errors = %v, want %d", errs, tt.want)
			}
		})
	}
}
