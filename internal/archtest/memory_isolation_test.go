package archtest

import (
	"go/ast"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestMemoryMaintenanceKindConfined enforces that the legacy persistence enum
// KindMemoryMaintenance never leaks back into business special cases across the
// codebase: production code may reference it only inside run/domain (definition
// and RunProps dual-read mapping) and memory/app/maintain.go (admission write
// site). Literal "memory_maintenance" strings outside those files are also
// rejected so string conversions cannot bypass the guard.
func TestMemoryMaintenanceKindConfined(t *testing.T) {
	t.Parallel()
	files, err := moduleProdFiles()
	if err != nil {
		t.Fatal(err)
	}
	allowed := map[string]bool{
		"memory/app/maintain.go": true,
	}
	for _, pf := range files {
		if pf.pkg == "run/domain" || allowed[pf.rel] {
			continue
		}
		ast.Inspect(pf.f, func(n ast.Node) bool {
			switch v := n.(type) {
			case *ast.Ident:
				if v.Name == "KindMemoryMaintenance" {
					t.Errorf("%s: KindMemoryMaintenance is confined to run/domain and memory/app/maintain.go; use generic RunProps (Hidden / Source)",
						pf.fset.Position(v.Pos()))
				}
			case *ast.BasicLit:
				if strings.Contains(v.Value, "memory_maintenance") {
					t.Errorf("%s: literal %s is confined to run/domain and memory/app/maintain.go",
						pf.fset.Position(v.Pos()), v.Value)
				}
			}
			return true
		})
	}
}

// TestNoMemoryStringsOutsideAllowedLayers ensures retired memory-specific
// coupling symbols and MaintenancePresetID never appear in lower-layer or
// compat production files outside memory and run/domain.
func TestNoMemoryStringsOutsideAllowedLayers(t *testing.T) {
	t.Parallel()
	guardedUnits := []string{
		"run", "conversation", "activity", "tools", "toolrt",
		"files", "agent", "inbox", "msg", "execution", "environment",
	}
	banned := []string{
		"OriginMemoryMaintenance",
		"AdmitMaintenance",
		"MaintenanceWorld",
		"WriteCheck",
		"ForkMemoryMaintenance",
		"MaintenancePresetID",
		"builtin:memory_maintenance",
		`"memory_maintenance"`,
	}
	files, err := moduleProdFiles()
	if err != nil {
		t.Fatal(err)
	}
	for _, pf := range files {
		if pf.pkg == "run/domain" {
			continue
		}
		inGuarded := slices.Contains(guardedUnits, unit(pf.pkg)) || strings.HasPrefix(pf.pkg, "host/compat")
		if !inGuarded {
			continue
		}
		full := filepath.Join(moduleRoot, "internal", filepath.FromSlash(pf.rel))
		raw, err := os.ReadFile(full)
		if err != nil {
			t.Fatalf("read %s: %v", full, err)
		}
		src := string(raw)
		for _, tok := range banned {
			if strings.Contains(src, tok) {
				t.Errorf("internal/%s: contains banned memory-coupling token %q", pf.rel, tok)
			}
		}
	}
}
