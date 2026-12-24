//go:build darwin || linux

package app_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	einotool "github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/tools/app"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// skillTool stands for agent/skilltool: in the skill group, with a static
// declaration independent of the selected skills list.
type skillTool struct{}

func (skillTool) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{Name: "activate_skill", Desc: "Load a skill from conversation context."}, nil
}
func (skillTool) Traits() tool.Traits {
	return tool.Traits{Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.Yes, Group: domain.GroupSkills}
}
func (skillTool) InvokableRun(context.Context, string, ...einotool.Option) (string, error) {
	return "activated", nil
}

func skillEnv(t *testing.T) *env {
	return newEnv(t, append(generalTools(app.GeneralDeps{}), skillTool{}))
}

func TestCatalogGroupsAliasesAndSkills(t *testing.T) {
	t.Parallel()
	e := skillEnv(t)
	if got := e.cat.Groups(); !slices.Equal(got, []string{app.GroupFS, app.GroupShell, app.GroupTodo}) {
		t.Fatalf("Groups = %v", got)
	}
	for _, g := range []string{"runner", app.GroupFS} {
		if err := e.cat.KnownGroups([]string{g}); err != nil {
			t.Fatalf("KnownGroups(%s) = %v", g, err)
		}
	}
	for _, g := range []string{"web", "agent", "s3", "nope"} {
		if err := e.cat.KnownGroups([]string{g}); !errors.Is(err, domain.ErrUnknownToolGroup) {
			t.Fatalf("KnownGroups(%s) = %v, want ErrUnknownToolGroup", g, err)
		}
	}
	selA := tool.Selection{Mode: "agent", Groups: []string{"runner"}, Skills: []string{"b", "a"}}
	selB := tool.Selection{Mode: "agent", Groups: []string{"runner"}, Skills: []string{"c"}}
	snapsA, _ := e.cat.Select(owner, selA)
	snapsB, _ := e.cat.Select(owner, selB)
	var hashA, hashB string
	for _, s := range snapsA {
		if s.Name == "activate_skill" {
			hashA = s.Hash
		}
	}
	for _, s := range snapsB {
		if s.Name == "activate_skill" {
			hashB = s.Hash
		}
	}
	if hashA == "" || hashA != hashB {
		t.Fatalf("activate_skill snapshot hash differed across skill selections: %q vs %q", hashA, hashB)
	}
	if names := snapNames(snapsA); !slices.Contains(names, app.ToolExecCommand) || !slices.Contains(names, "update_plan") {
		t.Fatalf("runner did not select its tools: %v", names)
	}
	noSkills := snapNames(first(e.cat.Select(owner, tool.Selection{Mode: "agent", Groups: []string{"runner"}})))
	if slices.Contains(noSkills, "activate_skill") {
		t.Fatalf("activate_skill selected without Skills: %v", noSkills)
	}
}

func first[A, B any](a A, _ B) A { return a }
