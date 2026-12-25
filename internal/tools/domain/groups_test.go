package domain

import (
	"reflect"
	"testing"

	"github.com/mochyai/mochy/internal/tool"
)

func aliasRegistry(t *testing.T) *Registry[string] {
	t.Helper()
	reg := NewRegistry[string]()
	add := func(name string, tr tool.Traits) {
		tr.Idempotent, tr.Yieldable, tr.ConcurrentSafe = tool.Yes, tool.No, tool.Yes
		if err := reg.Register(name, name, tr, ToolShape{}); err != nil {
			t.Fatal(err)
		}
	}
	add("Read", tool.Traits{Group: "fs"})
	add("Write", tool.Traits{Group: "fs"})
	add("Bash", tool.Traits{Group: "shell"})
	add("update_plan", tool.Traits{Group: "todo"})
	add("WebFetch", tool.Traits{Group: "web"})
	add("activate_skill", tool.Traits{Group: tool.GroupSkills})
	reg.Freeze()
	return reg
}

func setNames(s ToolSet[string]) []string {
	var out []string
	for _, e := range s.Entries() {
		out = append(out, string(e.Name))
	}
	return out
}

// Old group names keep selecting their native tools.
func TestSelectThroughAliases(t *testing.T) {
	reg := aliasRegistry(t)
	got := setNames(Select(reg, tool.Selection{Mode: "agent", Groups: []string{"runner"}}))
	if want := []string{"Read", "Write", "update_plan", "Bash"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("runner = %v, want %v", got, want)
	}
	if got := reg.Groups(); !reflect.DeepEqual(got, []string{"fs", "shell", "todo", "web"}) {
		t.Fatalf("Groups = %v", got)
	}
}
