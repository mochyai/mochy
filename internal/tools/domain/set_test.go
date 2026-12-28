package domain

import (
	"errors"
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/tool"
)

func testRegistry(t *testing.T) *Registry[string] {
	t.Helper()
	r := NewRegistry[string]()
	add := func(name string, tr tool.Traits) {
		tr.Idempotent, tr.Yieldable, tr.ConcurrentSafe = tool.Yes, tool.No, tool.Yes
		if err := r.Register(name, name, tr, ToolShape{}); err != nil {
			t.Fatal(err)
		}
	}
	add("Write", tool.Traits{Group: "fs", Needs: tool.Needs{World: true}})
	add("Read", tool.Traits{Group: "fs", Needs: tool.Needs{World: true}})
	add("Search", tool.Traits{Group: "web"})
	add("Fetch", tool.Traits{Group: "web"})
	add("Todo", tool.Traits{Group: "todo", Modes: []string{"agent"}})
	add("Skill", tool.Traits{Group: tool.GroupSkills})
	add("Cloud", tool.Traits{Group: "fs"})
	r.Freeze()
	return r
}

func names(s ToolSet[string]) []string {
	var out []string
	for _, e := range s.Entries() {
		out = append(out, string(e.Name))
	}
	return out
}

func TestSelect(t *testing.T) {
	r := testRegistry(t)
	for _, tc := range []struct {
		name string
		sel  tool.Selection
		want []string
	}{
		{"listed tools first, the rest by name", tool.Selection{Mode: "agent", Groups: []string{"web", "fs", "todo"}},
			[]string{"Read", "Write", "Cloud", "Fetch", "Search", "Todo"}},
		{"ignores Needs.World", tool.Selection{Groups: []string{"fs"}}, []string{"Read", "Write", "Cloud"}},
		{"web tools bring Read viaWeb", tool.Selection{Groups: []string{"web"}}, []string{"Read", "Fetch", "Search"}},
		{"mode filters", tool.Selection{Mode: "chat", Groups: []string{"todo"}}, nil},
		{"skills by explicit allowlist", tool.Selection{Skills: []string{"s"}}, []string{"Skill"}},
		{"skills group name alone", tool.Selection{Groups: []string{tool.GroupSkills}}, nil},
		{"empty selection", tool.Selection{}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := names(Select(r, tc.sel))
			if !slices.Equal(got, tc.want) {
				t.Fatalf("Select = %v, want %v", got, tc.want)
			}
		})
	}
}

// The model sees the tools in the old system's order whatever order they
// were registered in or the selection names their groups in; a tool the
// order does not list comes after the listed ones, by name. The web group
// brings Read and Grep, after its own tools, when nothing else chose them.
func TestModelOrder(t *testing.T) {
	groups := map[string]string{
		"exec_command": "shell", "Environment": "shell",
		"Read": "fs", "Edit": "fs", "Write": "fs", "Glob": "fs", "Tree": "fs", "Grep": "fs", "update_plan": "todo",
		"WebSearch": "web", "WebFetch": "web", "activate_skill": tool.GroupSkills,
		"TaskStop": "shell", "write_stdin": "shell", "AskUserQuestion": "interaction",
		"Zeta": "fs", "Alpha": "web",
	}
	want := []string{"exec_command", "Environment",
		"Read", "Edit", "Write", "Glob", "Tree", "Grep", "update_plan", "WebSearch", "WebFetch",
		"activate_skill", "TaskStop", "write_stdin", "AskUserQuestion", "Alpha", "Zeta"}
	sel := tool.Selection{Groups: []string{"interaction", "web", "runner"}, Skills: []string{"pdf"}}
	reversed := slices.Clone(want)
	slices.Reverse(reversed)
	for _, order := range [][]string{want, reversed} {
		r := NewRegistry[string]()
		for _, n := range order {
			every := n == "TaskStop" || n == "write_stdin" || n == "AskUserQuestion"
			tr := tool.Traits{Group: groups[n], Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.Yes, Needs: tool.Needs{World: n == "Grep"}, EveryRun: every}
			if err := r.Register(n, n, tr, ToolShape{}); err != nil {
				t.Fatal(err)
			}
		}
		r.Freeze()
		set := Select(r, sel)
		if got := names(set); !slices.Equal(got, want) {
			t.Fatalf("registered %v: got %v, want %v", order, got, want)
		}
		for i, n := range want {
			if e, ok := set.Lookup(n); !ok || set.Entries()[i].Name != e.Name {
				t.Fatalf("Lookup(%q) = %v, %v; entry %d is %q", n, e.Name, ok, i, set.Entries()[i].Name)
			}
		}
		for _, tc := range []struct {
			name string
			got  []string
			want []string
		}{
			{"web brings the readers", names(Select(r, tool.Selection{Groups: []string{"web", "interaction"}})),
				[]string{"WebSearch", "WebFetch", "Read", "Grep", "TaskStop", "write_stdin", "AskUserQuestion", "Alpha"}},
			{"fs keeps its readers in its place", names(Select(r, tool.Selection{Groups: []string{"web", "fs"}})),
				[]string{"Read", "Edit", "Write", "Glob", "Tree", "Grep", "WebSearch", "WebFetch", "TaskStop", "write_stdin", "AskUserQuestion", "Alpha", "Zeta"}},
			{"no web, no readers", names(Select(r, tool.Selection{Groups: []string{"interaction"}})),
				[]string{"TaskStop", "write_stdin", "AskUserQuestion"}},
		} {
			if !slices.Equal(tc.got, tc.want) {
				t.Fatalf("%s: %v, want %v", tc.name, tc.got, tc.want)
			}
		}
	}
}

// An EveryRun tool is in every non-chat set: empty mode, no groups, a group of
// its own not selected, a mode it does not list. Chat mode selects no tools.
func TestEveryRun(t *testing.T) {
	r := NewRegistry[string]()
	for _, e := range []struct {
		name string
		tr   tool.Traits
	}{
		{"Read", tool.Traits{Group: "fs"}},
		{"Stop", tool.Traits{Group: "shell", EveryRun: true}},
		{"AgentOnly", tool.Traits{Group: "x", Modes: []string{"agent"}, EveryRun: true}},
		{"NeedsWorld", tool.Traits{Group: "x", Needs: tool.Needs{World: true}, EveryRun: true}},
	} {
		e.tr.Idempotent, e.tr.Yieldable, e.tr.ConcurrentSafe = tool.Yes, tool.No, tool.Yes
		if err := r.Register(e.name, e.name, e.tr, ToolShape{}); err != nil {
			t.Fatal(err)
		}
	}
	r.Freeze()
	every := []string{"AgentOnly", "NeedsWorld", "Stop"}
	for _, sel := range []tool.Selection{{}, {Mode: "agent", Groups: []string{"web"}}} {
		if got := names(Select(r, sel)); !slices.Equal(got, every) {
			t.Errorf("Select(%+v) = %v, want %v", sel, got, every)
		}
	}
	if got := names(Select(r, tool.Selection{Mode: "chat"})); len(got) != 0 {
		t.Errorf("Select(chat) = %v, want empty", got)
	}
	if got := names(Select(r, tool.Selection{Mode: "chat", Groups: []string{"fs", "shell"}})); len(got) != 0 {
		t.Errorf("Select(chat with groups) = %v, want empty", got)
	}
	if got := names(Select(r, tool.Selection{Mode: "agent", Groups: []string{"fs"}})); !slices.Equal(got, []string{"Read", "AgentOnly", "NeedsWorld", "Stop"}) {
		t.Errorf("with fs: %v", got)
	}
}

func TestAdmit(t *testing.T) {
	set := Select(testRegistry(t), tool.Selection{Groups: []string{"web"}})
	for _, tc := range []struct {
		name, tool, args string
		want             error
	}{
		{"ok", "Fetch", `{"url":"x"}`, nil},
		{"empty object", "Fetch", `{}`, nil},
		{"not in set", "Write", `{}`, ErrToolNotInSet},
		{"unknown", "Nope", `{}`, ErrToolNotInSet},
		{"array", "Fetch", `[1]`, ErrInvalidArgs},
		{"null", "Fetch", `null`, ErrInvalidArgs},
		{"empty", "Fetch", ``, ErrInvalidArgs},
		{"broken", "Fetch", `{"a":`, ErrInvalidArgs},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, err := Admit(set, tc.tool, tc.args)
			if !errors.Is(err, tc.want) || (err == nil) != (tc.want == nil) {
				t.Fatalf("Admit = %v, want %v", err, tc.want)
			}
			if err == nil && string(e.Name) != tc.tool {
				t.Fatalf("Admit entry %q", e.Name)
			}
		})
	}
}

// Row 15 (commits-2#11): blank arguments are {}, anything else is kept.
func TestCallArgs(t *testing.T) {
	for in, want := range map[string]string{"": "{}", " \n\t": "{}", `{"a":1}`: `{"a":1}`, `"ls"`: `"ls"`} {
		if got := CallArgs(in); got != want {
			t.Errorf("CallArgs(%q) = %q, want %q", in, got, want)
		}
	}
}

// Read is the one reader of attachment:/ references: an agent whose main
// model sees images, or that generates images, gets it without the file
// tools, in the slot the web group brings it to. A text-only agent with
// neither keeps the tool list it had, and chat mode gets none of them.
func TestAgentBringsReadForAttachments(t *testing.T) {
	r := NewRegistry[string]()
	plain := tool.Traits{Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.Yes}
	for name, group := range map[string]string{"Read": GroupFS, "Grep": GroupFS, "WebSearch": GroupWeb} {
		tr := plain
		tr.Group = group
		if err := r.Register(name, name, tr, ToolShape{}); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Register(ToolGenerateImage, ToolGenerateImage, tool.Traits{
		Group: GroupImage, Modes: []string{"agent"}, Idempotent: tool.No, Yieldable: tool.No, ConcurrentSafe: tool.Yes, NoSpill: true,
	}, ToolShape{}); err != nil {
		t.Fatal(err)
	}
	r.Freeze()

	cases := []struct {
		name string
		sel  tool.Selection
		want []string
	}{
		{"vision agent without groups gets Read", tool.Selection{Mode: "agent", MainAcceptsImages: true}, []string{"Read"}},
		{"vision agent with image group", tool.Selection{Mode: "agent", Groups: []string{GroupImage}, MainAcceptsImages: true}, []string{"Read", ToolGenerateImage}},
		{"text-only agent with image group", tool.Selection{Mode: "agent", Groups: []string{GroupImage}}, []string{"Read", ToolGenerateImage}},
		{"text-only agent without fs or image", tool.Selection{Mode: "agent"}, nil},
		{"text-only agent with web keeps its order", tool.Selection{Mode: "agent", Groups: []string{GroupWeb}}, []string{"WebSearch", "Read", "Grep"}},
		{"vision agent with web gets Read once", tool.Selection{Mode: "agent", Groups: []string{GroupWeb}, MainAcceptsImages: true}, []string{"WebSearch", "Read", "Grep"}},
		{"vision agent with fs reads directly", tool.Selection{Mode: "agent", Groups: []string{"runner"}, MainAcceptsImages: true}, []string{"Read", "Grep"}},
		{"vision chat gets none", tool.Selection{Mode: "chat", Groups: []string{GroupImage}, MainAcceptsImages: true}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := names(Select(r, tc.sel)); !slices.Equal(got, tc.want) {
				t.Fatalf("Select(%+v) = %v, want %v", tc.sel, got, tc.want)
			}
		})
	}
	if got := r.Groups(); !slices.Equal(got, []string{GroupFS, GroupImage, GroupWeb}) {
		t.Fatalf("Groups() = %v, want [fs image web]", got)
	}
}

func TestFSPermissionsAndS3Selection(t *testing.T) {
	cases := []struct {
		name        string
		sel         tool.Selection
		cloudOn     bool
		want        FSPerms
		wantCanCopy bool
	}{
		{"fs with cloud", tool.Selection{Mode: "agent", Groups: []string{GroupFS}}, true,
			FSPerms{AllowNativeFS: true, AllowSpaceFS: true, AllowAttachments: true}, true},
		{"fs desktop without cloud", tool.Selection{Mode: "agent", Groups: []string{GroupFS}}, false,
			FSPerms{AllowNativeFS: true, AllowSpaceFS: false, AllowAttachments: true}, true},
		{"runner alias with cloud", tool.Selection{Mode: "agent", Groups: []string{"runner"}}, true,
			FSPerms{AllowNativeFS: true, AllowSpaceFS: true, AllowAttachments: true}, true},
		{"legacy s3-only with cloud", tool.Selection{Mode: "agent", Groups: []string{GroupS3}}, true,
			FSPerms{AllowNativeFS: false, AllowSpaceFS: true, AllowAttachments: true}, true},
		{"legacy s3-only desktop without cloud", tool.Selection{Mode: "agent", Groups: []string{GroupS3}}, false,
			FSPerms{AllowNativeFS: false, AllowSpaceFS: false, AllowAttachments: true}, false},
		{"s3+fs with cloud", tool.Selection{Mode: "agent", Groups: []string{GroupS3, GroupFS}}, true,
			FSPerms{AllowNativeFS: true, AllowSpaceFS: true, AllowAttachments: true}, true},
		{"vision agent without fs/s3", tool.Selection{Mode: "agent", MainAcceptsImages: true}, true,
			FSPerms{AllowNativeFS: false, AllowSpaceFS: false, AllowAttachments: true}, false},
		{"chat mode denies all", tool.Selection{Mode: "chat", Groups: []string{GroupFS, GroupS3}}, true,
			FSPerms{}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := FSPermissions(tc.sel, tc.cloudOn); got != tc.want {
				t.Fatalf("FSPermissions = %+v, want %+v", got, tc.want)
			}
			if got := AgentCanCopyAttachments(tc.sel, tc.cloudOn); got != tc.wantCanCopy {
				t.Fatalf("AgentCanCopyAttachments = %v, want %v", got, tc.wantCanCopy)
			}
		})
	}

	r := NewRegistry[string]()
	plain := tool.Traits{Group: GroupFS, Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.Yes}
	for _, name := range []string{ToolRead, ToolEdit, ToolWrite, ToolDelete, ToolGlob, ToolTree, "Grep", ToolCopy, ToolMove, ToolFileInfo} {
		if err := r.Register(name, name, plain, ToolShape{}); err != nil {
			t.Fatal(err)
		}
	}
	r.Freeze()

	// Legacy s3-only selects all space-capable FS tools in modelOrder and excludes Grep.
	gotS3 := names(Select(r, tool.Selection{Mode: "agent", Groups: []string{GroupS3}}))
	wantS3 := []string{ToolRead, ToolEdit, ToolWrite, ToolDelete, ToolGlob, ToolTree, ToolCopy, ToolMove, ToolFileInfo}
	if !slices.Equal(gotS3, wantS3) {
		t.Fatalf("Select(s3) = %v, want %v", gotS3, wantS3)
	}
	// Full fs includes Grep as well.
	gotFS := names(Select(r, tool.Selection{Mode: "agent", Groups: []string{GroupFS}}))
	wantFS := []string{ToolRead, ToolEdit, ToolWrite, ToolDelete, ToolGlob, ToolTree, "Grep", ToolCopy, ToolMove, ToolFileInfo}
	if !slices.Equal(gotFS, wantFS) {
		t.Fatalf("Select(fs) = %v, want %v", gotFS, wantFS)
	}
}

func TestRetiredFileDownloadLinkCompatibility(t *testing.T) {
	if !IsCloudTool(ToolFileDownloadLink) {
		t.Fatalf("IsCloudTool(%q) = false, want true for historical transcript compatibility", ToolFileDownloadLink)
	}
	if isS3LegacyTool(ToolFileDownloadLink) {
		t.Fatalf("isS3LegacyTool(%q) = true, want false after retirement", ToolFileDownloadLink)
	}
	if rank := modelRank(slot{name: ToolFileDownloadLink}); rank != len(modelOrder) {
		t.Fatalf("modelRank(%q) = %d, want unlisted (%d)", ToolFileDownloadLink, rank, len(modelOrder))
	}
	r := NewRegistry[string]()
	plain := tool.Traits{Group: GroupFS, Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.Yes}
	for _, name := range []string{ToolFileInfo, ToolFileDownloadLink} {
		if err := r.Register(name, name, plain, ToolShape{}); err != nil {
			t.Fatal(err)
		}
	}
	r.Freeze()
	gotS3 := names(Select(r, tool.Selection{Mode: "agent", Groups: []string{GroupS3}}))
	if !slices.Equal(gotS3, []string{ToolFileInfo}) {
		t.Fatalf("Select(s3) = %v, want [%s] only", gotS3, ToolFileInfo)
	}
}

func TestEnvironmentFocusChanges(t *testing.T) {
	for _, tc := range []struct {
		name, args string
		want       bool
	}{
		{"use_environment", `{"environment_id":"m-1"}`, true},
		{"Environment", `{"action":"switch","environment_id":"m-1"}`, true},
		{"Environment", `{"action":"create"}`, true},
		{"Environment", `{"action":"list"}`, false},
		{"Environment", `{"action":"configure"}`, false},
		{"Preview", `{"action":"create"}`, false},
	} {
		if got := ChangesEnvironment(tc.name, tc.args); got != tc.want {
			t.Errorf("%s %s: focus change=%v, want %v", tc.name, tc.args, got, tc.want)
		}
	}
}
