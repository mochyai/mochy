package envtool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
	"testing"

	einotool "github.com/cloudwego/eino/components/tool"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app/toolbase"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// Port of TestDescribeEnvError_MachineOutcomes and
// TestAgentManager_UseEnvironmentReturnsActionableRefusal: each environment
// outcome reads as what the model can do about it, and any other error
// passes unchanged.
func TestEnvErrorText(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		err  error
		want []string
	}{
		{"offline", &envapp.ErrMachineOffline{Machine: "m-1", Name: "Alice Mac"}, []string{`"Alice Mac"`, "offline", "reconnect the machine client"}},
		{"unmounted by the user", fmt.Errorf("x: %w", &envdomain.ErrMachineUnmounted{Machine: "m-1"}),
			[]string{"m-1", "unmounted", "Environment"}},
		{"unknown", fmt.Errorf("%w: m-9", envapp.ErrUnknownEnvironment), []string{"not found", "Environment"}},
		{"server isolation", fmt.Errorf("%w: firewall probe failed", envapp.ErrIsolationUnavailable), []string{"server administrator", "Do not retry"}},
		{"refused", envapp.ErrMountRefused, []string{"did not allow"}},
		{"bare execenv offline", fmt.Errorf("%w: %w: %w", domain.ErrWorldOffline, execenv.ErrOffline, execenv.ErrUnavailable),
			[]string{"offline", "reconnect", "Environment"}},
		{"transient world unreachable", fmt.Errorf("%w: %w", domain.ErrWorldOffline, execenv.ErrUnavailable),
			[]string{"temporarily unreachable", "retry"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := toolbase.ErrorOutcome(tc.err)
			var env map[string]string
			if err := json.Unmarshal([]byte(toolbase.ResultText(o.Result)), &env); err != nil || len(env) != 1 {
				t.Fatalf("result %q is not the error envelope: %v", toolbase.ResultText(o.Result), err)
			}
			for _, w := range tc.want {
				if !strings.Contains(env["error"], w) {
					t.Fatalf("%q lacks %q", env["error"], w)
				}
			}
			if !errors.Is(o.Err, tc.err) {
				t.Fatalf("Err %v lost %v", o.Err, tc.err)
			}
		})
	}
	offline := toolbase.ErrorOutcome(&envapp.ErrMachineOffline{Machine: "m-1", Name: "Alice Mac"})
	if got := toolbase.ResultText(offline.Result); got != `{"error":"user machine \"Alice Mac\" (m-1) is offline: ask the user to reconnect the machine client on it"}` {
		t.Fatalf("offline = %s", got)
	}
	// A tool's own text for the error stays: Environment adds where a
	// sandbox runs that a container is somewhere else to go.
	own := toolbase.NewAgentError("offline, or switch to a container", &envapp.ErrMachineOffline{Machine: "m-1"})
	if got := toolbase.ResultText(toolbase.ErrorOutcome(own).Result); got != `{"error":"offline, or switch to a container"}` {
		t.Fatalf("tool's own text = %s", got)
	}
	if got := toolbase.ResultText(toolbase.ErrorOutcome(errors.New("docker down")).Result); got != `{"error":"docker down"}` {
		t.Fatalf("plain error = %q", got)
	}
	// A write that was not confirmed keeps its own warning even when its
	// underlying cause is an offline or unavailable environment.
	nc := &domain.NotConfirmedError{Path: "a.go", Err: fmt.Errorf("%w: %w", execenv.ErrOffline, execenv.ErrUnavailable)}
	if got := toolbase.ResultText(toolbase.ErrorOutcome(nc).Result); !strings.Contains(got, "Write not confirmed for a.go; use Read to verify before retrying") {
		t.Fatalf("not confirmed = %s", got)
	}
}

// Port of TestAgentManager_QueryEnvironmentsExplainsMountAccess and
// TestMachine_MetaMountedAndMountFields: a machine is a user_machine with
// typed meta.mounted and meta.mount, and one not mounted says how to get
// it: mounted without asking when the environment says Environment
// needs no approval for it, else asked for.
func TestMachineInfo(t *testing.T) {
	t.Parallel()
	on := machinedomain.StatusView{ID: "m-on", Name: "Mac", Presence: machinedomain.PresenceOnline,
		Meta: machinedomain.Metadata{Hostname: "mbp"}, Capabilities: machinedomain.Capabilities{OS: "darwin", Arch: "arm64"}}
	for _, unasked := range []bool{false, true} {
		mounted := machineInfo(envapp.MachineView{Status: on, Mounted: true, Unasked: unasked})
		if mounted.Type != "user_machine" || mounted.Meta["mounted"] != "true" ||
			mounted.Meta["status"] != "online" || mounted.Meta["os"] != "darwin" || mounted.Meta["hostname"] != "mbp" {
			t.Fatalf("mounted = %+v", mounted)
		}
		if _, hasMount := mounted.Meta["mount"]; hasMount {
			t.Fatalf("deprecated meta.mount must not be present: %+v", mounted.Meta)
		}
		if _, ok := mounted.Meta["access"]; ok {
			t.Fatalf("a mounted machine has no access note: %+v", mounted.Meta)
		}
	}
	off := machineInfo(envapp.MachineView{Status: machinedomain.StatusView{ID: "m-off"}})
	if off.Meta["mounted"] != "false" || off.Meta["status"] != "offline" ||
		off.Meta["access"] != "not mounted: Environment asks the user first" {
		t.Fatalf("unmounted = %+v", off)
	}
	def := machineInfo(envapp.MachineView{Status: on, Unasked: true})
	if def.Meta["mounted"] != "false" || def.Meta["access"] != "not mounted: Environment mounts it without asking" {
		t.Fatalf("unmounted default = %+v", def)
	}
	b, err := json.Marshal(off)
	if err != nil || !strings.Contains(string(b), `"type":"user_machine"`) {
		t.Fatalf("wire = %s %v", b, err)
	}
	ws := containerInfo(envapp.SandboxView{WorldID: "w-1", Name: "Dev", Lifecycle: envdomain.LifecyclePersistentWorkspace, Persistent: true, Image: "debian:12", WorkDir: "/work"})
	if ws.Type != "workspace" || ws.Meta["name"] != "Dev" || ws.Meta["image"] != "debian:12" {
		t.Fatalf("workspace info = %+v", ws)
	}
	if _, has := ws.Meta["lifecycle"]; has {
		t.Fatalf("workspace meta must not duplicate lifecycle: %+v", ws.Meta)
	}
	if _, has := ws.Meta["persistent"]; has {
		t.Fatalf("workspace meta must not duplicate persistent: %+v", ws.Meta)
	}
	sb := containerInfo(envapp.SandboxView{WorldID: "sb-1", Lifecycle: envdomain.LifecycleEphemeralSandbox, Image: "alpine"})
	if sb.Type != "sandbox" {
		t.Fatalf("sandbox info = %+v", sb)
	}
}

// Port of 9fe5a2d Manager.Switch and machine/backend.go detail: the
// machine Environment switched to is its platform and, while online,
// the work dir and shell its client reported, without the listing's
// status and mount fields; Environment lists both.
func TestMachineDetail(t *testing.T) {
	t.Parallel()
	meta := machinedomain.Metadata{Hostname: "mbp", WorkDir: "/Users/me", Shell: "/bin/zsh"}
	caps := machinedomain.Capabilities{OS: "darwin", Arch: "arm64"}
	on := envapp.MachineView{Status: machinedomain.StatusView{ID: "m-on", Name: "Mac", Presence: machinedomain.PresenceOnline,
		Meta: meta, Capabilities: caps}, Mounted: true}
	out, err := useResult(envapp.UseOutcome{Focused: on})
	want := `{"environment_id":"m-on","info":{"id":"m-on","type":"user_machine","work_dir":"/Users/me",` +
		`"meta":{"arch":"arm64","hostname":"mbp","name":"Mac","os":"darwin","shell":"/bin/zsh"}}}`
	if err != nil || out.text != want {
		t.Fatalf("Environment = %s, %v\nwant %s", out.text, err, want)
	}
	listed := machineInfo(on)
	if listed.WorkDir != "/Users/me" || listed.Meta["shell"] != "/bin/zsh" || listed.Meta["status"] != "online" || listed.Meta["mounted"] != "true" {
		t.Fatalf("listed = %+v", listed)
	}
	off := on
	off.Status.Presence = machinedomain.PresenceOffline
	if d := machineDetail(off); d.WorkDir != "" || d.Meta["shell"] != "" || d.Meta["os"] != "darwin" {
		t.Fatalf("offline detail = %+v; the work dir and shell are the connected client's", d)
	}
}

// An explicit create asks for a new container, which this server
// does not run; Environment rejects an unknown scope.
func TestEnvToolArguments(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	if _, err := environmentTool(EnvDeps{}).run(ctx, toolrt.Scope{}, `{"action":"create"}`); !errors.Is(err, envapp.ErrNoSandbox) {
		t.Fatalf("no id = %v", err)
	}
	_, err := environmentTool(EnvDeps{Sandboxes: &envapp.Sandboxes{}}).run(ctx, toolrt.Scope{}, `{"action":"list","scope":"tree"}`)
	if err == nil || err.Error() != `invalid scope: "tree" (use 'session' or 'all')` {
		t.Fatalf("bad scope = %v", err)
	}
	for _, bad := range []string{`{}`, `{"action":"switch"}`, `{"action":"configure"}`, `{"action":"create","profile":"heavy"}`, `{"action":"create","environment_id":"x"}`, `{"action":"switch","scope":"all"}`} {
		if _, err := environmentTool(EnvDeps{}).run(ctx, toolrt.Scope{}, bad); err == nil || errors.Is(err, envapp.ErrNoSandbox) {
			t.Fatalf("invalid Environment request %s: %v", bad, err)
		}
	}
	for _, bad := range []string{`{"scope":1}`, `{`} {
		if _, err := environmentTool(EnvDeps{}).run(ctx, toolrt.Scope{}, bad); err == nil || !strings.Contains(err.Error(), "invalid arguments") {
			t.Fatalf("malformed %s = %v", bad, err)
		}
	}

	noSandboxInfo, err := environmentTool(EnvDeps{}).Info(ctx)
	if err != nil {
		t.Fatal(err)
	}
	noSandboxSchema, err := noSandboxInfo.ParamsOneOf.ToJSONSchema()
	if err != nil {
		t.Fatal(err)
	}
	noSandboxJSON, _ := json.Marshal(struct {
		Desc   string `json:"desc"`
		Params any    `json:"params"`
	}{noSandboxInfo.Desc, noSandboxSchema})
	if strings.Contains(string(noSandboxJSON), `"create"`) || strings.Contains(string(noSandboxJSON), `"scope"`) || strings.Contains(strings.ToLower(string(noSandboxJSON)), "sandbox") {
		t.Fatalf("no-sandbox Environment schema leaked sandbox/create/scope: %s", noSandboxJSON)
	}
	if _, err := environmentTool(EnvDeps{}).run(ctx, toolrt.Scope{}, `{"action":"list","scope":"all"}`); err == nil || !strings.Contains(err.Error(), "scope") {
		t.Fatalf("no-sandbox Environment(list, scope=all) = %v, want scope rejection", err)
	}
	withSandboxInfo := environmentToolInfo(true)
	withSandboxSchema, err := withSandboxInfo.ParamsOneOf.ToJSONSchema()
	if err != nil {
		t.Fatal(err)
	}
	withSandboxJSON, _ := json.Marshal(withSandboxSchema)
	if !strings.Contains(string(withSandboxJSON), `"create"`) {
		t.Fatalf("sandbox Environment schema missing create: %s", withSandboxJSON)
	}
}

// eino's tool node takes only invokable tools: an environment tool that is
// not one fails the agent's assembly before any model call.
func TestEnvToolsAreInvokable(t *testing.T) {
	t.Parallel()
	for _, tl := range EnvTools(EnvDeps{}) {
		if _, ok := tl.(einotool.InvokableTool); !ok {
			info, _ := tl.Info(context.Background())
			t.Fatalf("%s is not an InvokableTool", info.Name)
		}
	}
	if _, err := (envTool{}).InvokableRun(context.Background(), "{}"); !errors.Is(err, toolbase.ErrNoScope) {
		t.Fatalf("InvokableRun without a scope = %v", err)
	}
}

// Port of the stream half of TestMountApproverRun_AllowAndPersist: only a
// switch this call's approval mounted carries machine_mount {machine_id}.
func TestUseResultMachineMount(t *testing.T) {
	t.Parallel()
	v := envapp.MachineView{Status: machinedomain.StatusView{ID: "m-1"}, Mounted: true}
	out, err := useResult(envapp.UseOutcome{Focused: v, Mounted: true})
	if err != nil || len(out.events) != 1 || out.events[0].Name != "machine_mount" ||
		string(out.events[0].Value) != `{"machine_id":"m-1"}` {
		t.Fatalf("mounted = %+v, %v", out, err)
	}
	if out, err := useResult(envapp.UseOutcome{Focused: v}); err != nil || len(out.events) != 0 {
		t.Fatalf("switch = %+v, %v; want no event", out, err)
	}
}

// Only list is safe to replay after an interruption.
func TestEnvToolsIdempotencyTraits(t *testing.T) {
	t.Parallel()
	if tr := environmentTool(EnvDeps{}).Traits(); tr.Idempotent != tool.No || tr.Yieldable != tool.No || tr.Defers != tool.DeferQuestion {
		t.Fatalf("Environment traits = %+v", tr)
	}
	if tr := domain.CallTraits(domain.ToolEnvironment, `{"action":"list"}`, environmentTool(EnvDeps{}).Traits()); tr.Defers != "" || tr.Idempotent != tool.Yes || tr.Yieldable != tool.No {
		t.Fatalf("Environment traits = %+v", tr)
	}
}

// current names where the next operation runs in the listing's terms, and
// is null for nowhere.
func TestCurrentOf(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		in   envapp.Current
		want *currentEnv
	}{
		{envapp.Current{Kind: envapp.CurrentMachine, ID: "m-1"}, &currentEnv{ID: "m-1", Type: kindUserMachine}},
		{envapp.Current{Kind: envapp.CurrentMachine, ID: "m-1", Predicted: true}, &currentEnv{ID: "m-1", Type: kindUserMachine, Predicted: true, Status: predictedTargetStatus}},
		{envapp.Current{Kind: envapp.CurrentSandbox, ID: "abc"}, &currentEnv{ID: "abc", Type: "sandbox"}},
		{envapp.Current{Kind: envapp.CurrentSandbox}, &currentEnv{Type: "workspace", Status: "No specific environment selected. The first command or environment file operation will use the default workspace, starting it if needed."}},
		{envapp.Current{Kind: envapp.CurrentSandbox, EnvLocked: true}, &currentEnv{Type: "sandbox", Status: "No specific environment selected. The first command or environment file operation will use this session's isolated sandbox, starting it if needed."}},
		{envapp.Current{Kind: envapp.CurrentSandbox, WorldID: "existing", Lifecycle: envdomain.LifecyclePersistentWorkspace}, &currentEnv{ID: "existing", Type: "workspace"}},
		{envapp.Current{Kind: envapp.CurrentSandbox, WorldID: "primary", Lifecycle: envdomain.LifecyclePersistentWorkspace, Predicted: true}, &currentEnv{ID: "primary", Type: "workspace", Predicted: true, Status: predictedTargetStatus}},
		{envapp.Current{}, nil},
	} {
		got := currentOf(c.in)
		if (got == nil) != (c.want == nil) || got != nil && *got != *c.want {
			t.Fatalf("currentOf(%+v) = %+v; want %+v", c.in, got, c.want)
		}
	}
}

// An offline machine is explained by where it is and whether a sandbox
// runs: the computer this server runs on comes back with Mochy, a paired
// one with its client; switching to a container is offered only where the
// deployment runs one.
func TestOfflineText(t *testing.T) {
	t.Parallel()
	local := toolbase.EnvErrorText(&envapp.ErrMachineOffline{Machine: "m-h", Name: "Mac", Local: true})
	if !strings.Contains(local, "restart the desktop app") || strings.Contains(local, "mochy run") || strings.Contains(local, "container") {
		t.Fatalf("local offline = %q", local)
	}
	pairedNoSandbox := toolbase.EnvErrorText(&envapp.ErrMachineOffline{Machine: "m-p", Name: "Box"})
	if !strings.Contains(pairedNoSandbox, "reconnect the machine client") || strings.Contains(pairedNoSandbox, "container") || strings.Contains(pairedNoSandbox, "switch") {
		t.Fatalf("paired offline without sandbox = %q", pairedNoSandbox)
	}
}

// ownerMachines is owner o1's paired machines m1 and m2, both online and
// neither mounted on o1's branch b1, with def as o1's choice of default
// ("" a choice of none): the reads Environment makes of the
// environment's ports.
type ownerMachines struct {
	envapp.BranchEnvRepo
	envapp.DefaultsRepo
	envapp.Machines
	def kernel.MachineID
}

var ownerMachineIDs = []kernel.MachineID{"m1", "m2"}

func (ownerMachines) Get(context.Context, kernel.BranchID) (*envdomain.BranchEnv, int64, error) {
	return envdomain.NewBranchEnv("b1", "o1", "t1"), 1, nil
}

func (f ownerMachines) Default(context.Context, kernel.OwnerID) (kernel.MachineID, bool, error) {
	return f.def, true, nil
}

func onlineStatus(o kernel.OwnerID, id kernel.MachineID) machinedomain.StatusView {
	return machinedomain.StatusView{ID: id, Owner: o, Name: string(id), Presence: machinedomain.PresenceOnline}
}

func (ownerMachines) GetStatus(_ context.Context, o kernel.OwnerID, id kernel.MachineID) (machinedomain.StatusView, error) {
	return onlineStatus(o, id), nil
}

func (ownerMachines) ListMachines(_ context.Context, p kernel.Principal) ([]machinedomain.StatusView, error) {
	var out []machinedomain.StatusView
	for _, id := range ownerMachineIDs {
		out = append(out, onlineStatus(p.Owner, id))
	}
	return out, nil
}

func (ownerMachines) OwnedMachines(context.Context, kernel.OwnerID) ([]*machinedomain.Machine, error) {
	var out []*machinedomain.Machine
	for _, id := range ownerMachineIDs {
		out = append(out, machinedomain.RestoreMachine(machinedomain.MachineSnapshot{ID: id, Owner: "o1"}))
	}
	return out, nil
}

// Environment tells the model, listing or inspecting by id, that
// Environment mounts the owner's default machine without asking and
// asks the user first for any other machine not mounted; with no default,
// every one asks.
func TestQueryEnvironmentsNamesTheMachineMountedWithoutAsking(t *testing.T) {
	t.Parallel()
	const (
		asks    = "not mounted: Environment asks the user first"
		unasked = "not mounted: Environment mounts it without asking"
	)
	for _, tc := range []struct {
		name string
		def  kernel.MachineID
		want map[string]string
	}{
		{"default m2", "m2", map[string]string{"m1": asks, "m2": unasked}},
		{"no default", "", map[string]string{"m1": asks, "m2": asks}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := ownerMachines{def: tc.def}
			repos := envapp.Repos{Branches: f, Defaults: f}
			cur, err := envapp.NewResolveWorld(repos, envapp.Worlds{envapp.MachineProvider: execenv.Driver{}}, envapp.SandboxPlan{}, f, f, nil)
			if err != nil {
				t.Fatal(err)
			}
			q := environmentTool(EnvDeps{List: envapp.NewListMachines(f, repos, f, envapp.SandboxPlan{}), Current: cur})
			access := func(args string) map[string]string {
				t.Helper()
				result, err := q.run(context.Background(), toolrt.Scope{Owner: "o1", Branch: "b1"}, args)
				out := result.text
				var got struct{ Environments []environmentInfo }
				if err == nil {
					err = json.Unmarshal([]byte(out), &got)
				}
				if err != nil {
					t.Fatalf("Environment %s = %s, %v", args, out, err)
				}
				notes := map[string]string{}
				for _, e := range got.Environments {
					notes[e.ID] = e.Meta["access"]
				}
				return notes
			}
			if got := access(`{"action":"list"}`); !maps.Equal(got, tc.want) {
				t.Fatalf("listed access = %v; want %v", got, tc.want)
			}
			for id, want := range tc.want {
				if got := access(`{"action":"list","environment_id":"` + id + `"}`); !maps.Equal(got, map[string]string{id: want}) {
					t.Fatalf("%s inspected access = %v; want %q", id, got, want)
				}
			}
		})
	}
}
