package domain

import (
	"reflect"
	"testing"

	"github.com/mochyai/mochy/internal/tool"
)

func TestExpandGroups(t *testing.T) {
	cases := []struct{ in, want []string }{
		{nil, nil},
		{[]string{"web"}, []string{"web"}},
		{[]string{"runner", "web"}, []string{"fs", "shell", "todo", "web"}},
		{[]string{"fs", "s3", "runner"}, []string{"fs", "s3", "shell", "todo"}},
		{[]string{"agent"}, []string{"delegation", "sessions"}},
		{[]string{"delegation"}, []string{"delegation", "sessions"}},
		{[]string{"sessions"}, []string{"sessions"}},
		{[]string{"memories", "web"}, []string{"web"}},
	}
	for _, c := range cases {
		if got := ExpandGroups(c.in); !reflect.DeepEqual(got, c.want) {
			t.Fatalf("ExpandGroups(%v) = %v, want %v", c.in, got, c.want)
		}
	}
}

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
	add("activate_skill", tool.Traits{Group: GroupSkills})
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

func TestSwitchableGroups(t *testing.T) {
	want := []string{"agent", "image", "runner", "s3", "web"}
	for _, groups := range [][]string{
		{"delegation", "fs", "image", "interaction", "s3", "sessions", "shell", "skills", "todo", "web"},
		{"delegation", "fs", "image", "interaction", "s3", "shell", "skills", "todo", "web"},
	} {
		got := SwitchableGroups(groups, []string{"interaction"})
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("SwitchableGroups(%v) = %v, want %v", groups, got, want)
		}
	}
	if got := SwitchableGroups(nil, nil); got == nil || len(got) != 0 {
		t.Fatalf("empty SwitchableGroups = %#v, want non-nil empty slice", got)
	}
	if GroupSkills != tool.GroupSkills || GroupDelegation != tool.GroupDelegation || GroupSessions != tool.GroupSessions {
		t.Fatalf("group constants diverged from internal/tool")
	}
}
