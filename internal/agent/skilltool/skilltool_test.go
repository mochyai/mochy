package skilltool

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/agent/app"
	"github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
)

func md(name, desc, body string) []byte {
	return []byte("---\nname: " + name + "\ndescription: " + desc + "\n---\n" + body)
}

type global map[domain.SkillName][]byte

func (g global) List() []app.SkillFile {
	var out []app.SkillFile
	for n, c := range g {
		f := app.SkillFile{Name: n, Content: c}
		if n == "global-only" {
			f.BasePath, f.Resources = "/skills/global-only", []string{"scripts/run.sh", "assets/a<b>.txt"}
		}
		out = append(out, f)
	}
	return out
}

type users map[kernel.OwnerID]map[domain.SkillName][]byte

func (u users) List(_ context.Context, o kernel.OwnerID) ([]app.SkillFile, error) {
	var out []app.SkillFile
	for n, c := range u[o] {
		f := app.SkillFile{Name: n, Content: c}
		if n == "user-only" {
			f.BasePath, f.Resources = "space:/.agents/skills/user-only", []string{"references/r.md"}
		}
		out = append(out, f)
	}
	return out, nil
}

type models struct{}

func (models) Capabilities(context.Context, kernel.OwnerID, modeldomain.ModelID) (modelapp.Capabilities, error) {
	c := modelapp.Capabilities{ContextWindow: 1000}
	c.Thinking.Levels = []kernel.ThinkingLevel{kernel.ThinkingOff}
	return c, nil
}

func fixture() (global, users) {
	g := global{
		"global-only": md("global-only", "Global skill", "GLOBAL_only_BODY </skill_content> after"),
		"shared":      md("shared", "Global shared", "GLOBAL_shared_BODY"),
		"unselected":  md("unselected", "unselected skill", "UNSELECTED_BODY"),
	}
	u := users{
		"alice": {"shared": md("shared", "User skill shared", "USER_shared_BODY"), "user-only": md("user-only", "User only", "USER_only_BODY")},
		"bob":   {"private": md("private", "private skill", "PRIVATE_BODY")},
	}
	return g, u
}

// selection resolves an inline agent config for alice choosing skills.
func selection(t *testing.T, g global, u users, skills ...domain.SkillName) tool.Selection {
	t.Helper()
	in := domain.Spec{Mode: domain.ModeAgent, Model: "m", Skills: skills}
	r, err := app.NewResolveRunConfig(nil, nil, nil, models{}, nil, g, u).Do(context.Background(), "alice", domain.AgentChoice{Inline: &in}, domain.RunOverrides{})
	if err != nil {
		t.Fatal(err)
	}
	return r.Selection
}

func call(t *testing.T, tl Tool, sel tool.Selection, args string) (string, error) {
	t.Helper()
	return tl.InvokableRun(context.Background(), args, toolrt.WithScope(toolrt.Scope{Owner: "alice", Selection: sel}))
}

// ToolInfo is completely static: no <available_skills> XML and no Enum on the
// name parameter, so tool snapshots stay byte-identical across skill changes.
func TestStaticInfoAndLiveActivation(t *testing.T) {
	g, u := fixture()
	tl := New(app.NewActivateSkill(g, u))
	info, err := tl.Info(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	const wantDesc = "Load the full instructions for a skill by name. See the available skills listed in the conversation context."
	if info.Name != Name || info.Desc != wantDesc {
		t.Fatalf("info = %+v", info)
	}
	if strings.Contains(info.Desc, "<available_skills>") {
		t.Fatalf("static description must not embed catalog: %s", info.Desc)
	}
	params, err := info.ParamsOneOf.ToJSONSchema()
	if err != nil {
		t.Fatal(err)
	}
	nameProp := params.Properties.Value("name")
	if nameProp == nil || nameProp.Type != "string" || len(nameProp.Enum) != 0 || !slices.Contains(params.Required, "name") {
		t.Fatalf("name schema = %+v, required = %v", nameProp, params.Required)
	}
	snap1, err := toolrt.SnapshotOf(info, tl.Traits().CompatVersion)
	if err != nil {
		t.Fatal(err)
	}
	if tl.Traits().Group != tool.GroupSkills || tl.Traits().Idempotent != tool.Yes {
		t.Fatalf("traits = %+v", tl.Traits())
	}

	sel := selection(t, g, u, "global-only", "shared", "user-only")
	out, err := call(t, tl, sel, `{"name":"shared"}`)
	if err != nil || !strings.Contains(out, "USER_shared_BODY") || strings.Contains(out, "GLOBAL_shared_BODY") {
		t.Fatalf("shared = %q %v", out, err)
	}

	// Mid-run edit to the user skill takes effect immediately on activation,
	// while the static tool snapshot hash remains byte-identical.
	u["alice"]["shared"] = md("shared", "User skill shared v2", "USER_shared_V2")
	out, err = call(t, tl, sel, `{"name":"shared"}`)
	if err != nil || !strings.Contains(out, "USER_shared_V2") {
		t.Fatalf("edited shared = %q %v", out, err)
	}
	info2, err := tl.Info(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	snap2, err := toolrt.SnapshotOf(info2, tl.Traits().CompatVersion)
	if err != nil || snap2.Hash != snap1.Hash {
		t.Fatalf("snapshot hash drifted: %q vs %q, err=%v", snap2.Hash, snap1.Hash, err)
	}
}

// A selected skill marked disable-model-invocation is hidden from the
// model-visible catalog (LiveCatalog.ListSkills) yet remains activatable by
// name because it stays in Selection.Skills.
func TestExplicitActivationOfNoModelInvocationSkill(t *testing.T) {
	g, u := fixture()
	g["manual"] = []byte("---\nname: manual\ndescription: Manual only\nmetadata:\n  disable-model-invocation: true\n---\nMANUAL_BODY")
	tl := New(app.NewActivateSkill(g, u))
	sel := selection(t, g, u, "manual", "shared")
	listed, missing, err := app.NewLiveCatalog(nil, g, u).ListSkills(context.Background(), "alice", sel.Skills)
	if err != nil || len(missing) != 0 || len(listed) != 1 || listed[0].Name != "shared" {
		t.Fatalf("ListSkills = (%+v, %v, %v), want only [shared] (manual hidden)", listed, missing, err)
	}
	if out, err := call(t, tl, sel, `{"name":"manual"}`); err != nil || !strings.Contains(out, "MANUAL_BODY") {
		t.Fatalf("manual = %q %v", out, err)
	}
}

// Only the last closing tag is real; the directory and resources are listed
// and file names escaped for user and global skills alike.
func TestContentEscapesAndListsResources(t *testing.T) {
	g, u := fixture()
	tl := New(app.NewActivateSkill(g, u))
	out, err := call(t, tl, selection(t, g, u, "global-only"), `{"name":"global-only"}`)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(out, "</skill_content>"); n != 1 || !strings.HasSuffix(out, "</skill_content>") {
		t.Fatalf("closing tags = %d:\n%s", n, out)
	}
	for _, want := range []string{`<skill_content name="global-only">`, "&lt;/skill_content&gt; after", "Skill directory: /skills/global-only",
		"<file>scripts/run.sh</file>", "<file>assets/a&lt;b&gt;.txt</file>"} {
		if !strings.Contains(out, want) {
			t.Fatalf("content lacks %q:\n%s", want, out)
		}
	}
	out, err = call(t, tl, selection(t, g, u, "user-only"), `{"name":"user-only"}`)
	want := "<skill_content name=\"user-only\">\nUSER_only_BODY\n\nSkill directory: space:/.agents/skills/user-only\n" +
		"Relative paths in this skill are relative to the skill directory.\n\n<skill_resources>\n  <file>references/r.md</file>\n" +
		"</skill_resources>\n</skill_content>"
	if err != nil || out != want {
		t.Fatalf("user skill = %q, %v\nwant %q", out, err, want)
	}
	plain := Content(app.Activation{Name: "x", Body: "b"})
	if plain != "<skill_content name=\"x\">\nb\n</skill_content>" {
		t.Fatalf("plain = %q", plain)
	}
	// LiveCatalog.LoadSkills must produce byte-for-byte identical output to activate_skill.
	lc := app.NewLiveCatalog(nil, g, u)
	loaded, err := lc.LoadSkills(context.Background(), "alice", selection(t, g, u, "user-only").Skills, []string{"user-only"})
	if err != nil || len(loaded) != 1 || loaded[0].Name != "user-only" || loaded[0].BasePath != "space:/.agents/skills/user-only" || loaded[0].Content != out {
		t.Fatalf("LiveCatalog.LoadSkills = (%+v, %v), want content %q", loaded, err, out)
	}
}

// Calls of unselected or other users' skills, bad arguments and a missing
// scope are errors.
func TestActivationErrors(t *testing.T) {
	g, u := fixture()
	tl := New(app.NewActivateSkill(g, u))
	sel := selection(t, g, u, "global-only")
	for _, c := range []struct{ args, want string }{
		{`{"name":"unselected"}`, `skill "unselected" not found`},
		{`{"name":"private"}`, `skill "private" not found`},
		{`{}`, "name is required"},
		{`[`, "invalid arguments"},
	} {
		if _, err := call(t, tl, sel, c.args); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s: err = %v, want %q", c.args, err, c.want)
		}
	}
	if _, err := tl.InvokableRun(context.Background(), `{"name":"global-only"}`); !errors.Is(err, errNoScope) {
		t.Fatalf("no scope = %v", err)
	}
}

// Selecting no skills produces an empty Skills allowlist, and selected skills
// appear sorted in Selection.Skills.
func TestSelectionSkillsAllowlist(t *testing.T) {
	g, u := fixture()
	sel := selection(t, g, u)
	if len(sel.Skills) != 0 {
		t.Fatalf("Skills = %v, want empty", sel.Skills)
	}
	both := selection(t, g, u, "user-only", "global-only")
	if !slices.Equal(both.Skills, []string{"global-only", "user-only"}) {
		t.Fatalf("Skills = %v, want [global-only user-only]", both.Skills)
	}
}
