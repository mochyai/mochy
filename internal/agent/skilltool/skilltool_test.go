package skilltool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

type manyResourcesGlobal struct {
	resources []string
}

func (g manyResourcesGlobal) List() []app.SkillFile {
	return []app.SkillFile{{
		Name:      "big",
		Content:   md("big", "Big skill", "BODY"),
		BasePath:  "/skills/big",
		Resources: g.resources,
	}}
}

func TestOutcomeRunnerStructuredDisplayAndBudget(t *testing.T) {
	g, u := fixture()
	tl := New(app.NewActivateSkill(g, u))
	sel := selection(t, g, u, "global-only", "shared")
	sc := toolrt.Scope{Owner: "alice", Selection: sel}

	// Bundled skill returns structured display with raw (non-XML-escaped) resource names.
	out, err := tl.Run(context.Background(), sc, `{"name":"global-only"}`)
	if err != nil || out.IsError {
		t.Fatalf("Run bundled = (%+v, %v)", out, err)
	}
	var env struct {
		ToolDisplay struct {
			Kind      string   `json:"kind"`
			Target    string   `json:"target"`
			Directory string   `json:"directory"`
			HasBundle bool     `json:"has_bundle"`
			Resources []string `json:"resources"`
			Truncated bool     `json:"truncated"`
		} `json:"tool_display"`
	}
	if err := json.Unmarshal(out.Display, &env); err != nil {
		t.Fatalf("unmarshal display %s: %v", out.Display, err)
	}
	if env.ToolDisplay.Kind != "skill" || env.ToolDisplay.Target != "global-only" ||
		env.ToolDisplay.Directory != "/skills/global-only" || !env.ToolDisplay.HasBundle ||
		!slices.Equal(env.ToolDisplay.Resources, []string{"scripts/run.sh", "assets/a<b>.txt"}) ||
		env.ToolDisplay.Truncated {
		t.Fatalf("unexpected bundled skill display: %+v", env.ToolDisplay)
	}

	// Instruction-only skill has has_bundle=false and no directory/resources.
	out2, err := tl.Run(context.Background(), sc, `{"name":"shared"}`)
	if err != nil || out2.IsError {
		t.Fatalf("Run plain = (%+v, %v)", out2, err)
	}
	env = struct {
		ToolDisplay struct {
			Kind      string   `json:"kind"`
			Target    string   `json:"target"`
			Directory string   `json:"directory"`
			HasBundle bool     `json:"has_bundle"`
			Resources []string `json:"resources"`
			Truncated bool     `json:"truncated"`
		} `json:"tool_display"`
	}{}
	if err := json.Unmarshal(out2.Display, &env); err != nil {
		t.Fatalf("unmarshal display %s: %v", out2.Display, err)
	}
	if env.ToolDisplay.Kind != "skill" || env.ToolDisplay.Target != "shared" ||
		env.ToolDisplay.HasBundle || env.ToolDisplay.Directory != "" || len(env.ToolDisplay.Resources) != 0 {
		t.Fatalf("unexpected plain skill display: %+v", env.ToolDisplay)
	}

	// Validation/not-found errors return ErrorOutcome (err==nil, IsError==true, Display==nil).
	errOut, err := tl.Run(context.Background(), sc, `{"name":"unselected"}`)
	if err != nil || !errOut.IsError || errOut.Display != nil {
		t.Fatalf("not found Run = (%+v, %v), want ErrorOutcome with nil error", errOut, err)
	}

	// Canceled context propagates context error directly.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := tl.Run(cctx, sc, `{"name":"global-only"}`); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Run err = %v, want context.Canceled", err)
	}

	// Context canceled during load must propagate cancellation even if load returns err==nil.
	cancelMidCause := errors.New("canceled mid-load")
	mctx, mcancel := context.WithCancelCause(context.Background())
	defer mcancel(nil)
	midTool := New(app.NewActivateSkill(g, cancelingUsers{cancel: func() { mcancel(cancelMidCause) }}))
	if _, err := midTool.Run(mctx, sc, `{"name":"global-only"}`); !errors.Is(err, cancelMidCause) {
		t.Fatalf("mid-load canceled Run err = %v, want %v", err, cancelMidCause)
	}

	// Resources exceeding 32 KiB are truncated at whole-item boundaries.
	bigRes := make([]string, 1500)
	for i := range bigRes {
		bigRes[i] = fmt.Sprintf("scripts/long_resource_subdir/item_%04d.py", i)
	}
	bigGlobal := manyResourcesGlobal{resources: bigRes}
	bigTool := New(app.NewActivateSkill(bigGlobal, users{}))
	bigOut, err := bigTool.Run(context.Background(), toolrt.Scope{Owner: "alice", Selection: tool.Selection{Skills: []string{"big"}}}, `{"name":"big"}`)
	if err != nil || bigOut.IsError {
		t.Fatalf("big Run = (%+v, %v)", bigOut, err)
	}
	var raw struct {
		ToolDisplay json.RawMessage `json:"tool_display"`
	}
	if err := json.Unmarshal(bigOut.Display, &raw); err != nil || len(raw.ToolDisplay) > maxSkillDisplayBytes {
		t.Fatalf("big skill tool_display len = %d (err=%v), want <= %d", len(raw.ToolDisplay), err, maxSkillDisplayBytes)
	}
	if !strings.Contains(string(raw.ToolDisplay), `"truncated":true`) {
		t.Fatalf("expected truncated:true in %s", raw.ToolDisplay)
	}

	// Fixed fields alone exceeding 32 KiB omit tool_display cleanly while keeping LLM content intact.
	hugeDirOut := encodeSkillDisplay(app.Activation{
		Name:     "huge",
		BasePath: "/" + strings.Repeat("d", maxSkillDisplayBytes+64),
	})
	if hugeDirOut != nil {
		t.Fatalf("expected nil display when BasePath exceeds 32 KiB, got %d bytes", len(hugeDirOut))
	}
}

type cancelingUsers struct {
	cancel func()
}

func (u cancelingUsers) List(_ context.Context, _ kernel.OwnerID) ([]app.SkillFile, error) {
	u.cancel()
	return nil, nil
}
