package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	einotool "github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// The agent-facing values of an environment's type and of a machine's meta.
const (
	kindUserMachine = "user_machine"
	metaMounted     = "mounted"
)

// EnvDeps are the environment use cases the environment tools call;
// Sandboxes is nil when the deployment runs no sandbox. Current says where
// a branch's next operation runs.
type EnvDeps struct {
	Use       *envapp.UseMachine
	List      *envapp.ListMachines
	Sandboxes *envapp.Sandboxes
	Current   *envapp.ResolveWorld
	Previews  *envapp.Previews
}

// EnvTools exposes environment selection and optional port previews.
func EnvTools(d EnvDeps) []toolrt.Tool {
	ts := []toolrt.Tool{environmentTool(d)}
	if d.Previews != nil {
		ts = append(ts, previewTool(d.Previews, d.Current))
	}
	return ts
}

// containerInfo is a cloud environment as the model reads it.
func containerInfo(v envapp.SandboxView) environmentInfo {
	lifecycle := v.Lifecycle
	if lifecycle == "" {
		if v.Persistent {
			lifecycle = envdomain.LifecyclePersistentWorkspace
		} else if v.Trust != "" || v.WorldID != "" {
			lifecycle = envdomain.LifecycleEphemeralSandbox
		}
	}
	typ := cmp.Or(domain.EnvironmentLabel(lifecycle), "sandbox")
	meta := map[string]string{}
	if v.Name != "" {
		meta["name"] = v.Name
	}
	if v.Image != "" {
		meta["image"] = v.Image
	}
	if v.Profile != "" {
		meta["profile"] = string(v.Profile)
	}
	if v.CapabilityTier != "" {
		meta["capability_tier"] = string(v.CapabilityTier)
	}
	if v.Trust != "" {
		meta["trust"] = string(v.Trust)
	}
	if len(meta) == 0 {
		meta = nil
	}
	return environmentInfo{ID: envapp.SandboxID(v.WorldID, v.ID), Type: typ, WorkDir: v.WorkDir, Meta: meta}
}

// useResultText is the Environment result for info.
func useResultText(info environmentInfo) string {
	return jsonText(struct {
		EnvironmentID string          `json:"environment_id"`
		Info          environmentInfo `json:"info"`
	}{info.ID, info})
}

// envTool is a tool that either answers or parks on a question.
type envTool struct {
	info   *schema.ToolInfo
	traits tool.Traits
	run    func(ctx context.Context, sc toolrt.Scope, args string) (envOut, error)
}

// envOut is an environment tool's text, or the question it parks on, and
// the events the run shows with its result.
type envOut struct {
	text   string
	ask    *tool.Deferred
	events []runevent.Event
}

func (t envTool) Info(context.Context) (*schema.ToolInfo, error) { return t.info, nil }
func (t envTool) Traits() tool.Traits                            { return t.traits }

// InvokableRun runs only with a Scope; a parked call's text is empty, as
// the loop rebuilds the messages from history.
func (t envTool) InvokableRun(ctx context.Context, args string, opts ...einotool.Option) (string, error) {
	sc, ok := toolrt.ScopeOf(opts...)
	if !ok {
		return "", errNoScope
	}
	out, err := t.run(ctx, sc, args)
	return out.text, err
}

var _ einotool.InvokableTool = envTool{}

// execute is Catalog.run for an envTool.
func (t envTool) execute(ctx context.Context, sc toolrt.Scope, args string) (toolrt.Outcome, error) {
	out, err := t.run(ctx, sc, args)
	switch {
	case err != nil:
		return settle(ctx, err)
	case out.ask != nil:
		return toolrt.Outcome{Deferred: out.ask}, nil
	}
	o := textOutcome(out.text)
	o.Events = out.events
	return o, nil
}

// environmentInfo is one environment as the model reads it.
type environmentInfo struct {
	ID      string            `json:"id"`
	Type    string            `json:"type"`
	WorkDir string            `json:"work_dir,omitempty"`
	Meta    map[string]string `json:"meta,omitempty"`
}

// machineDetail is a machine as Environment shows it (old
// infoFromDetail): its platform, and while it is online the work dir and
// shell its client reported.
func machineDetail(v envapp.MachineView) environmentInfo {
	s := v.Status
	meta := map[string]string{}
	facts := map[string]string{"name": s.Name, "os": s.Capabilities.OS, "arch": s.Capabilities.Arch, "hostname": s.Meta.Hostname}
	workDir := ""
	if v.Online() {
		facts["shell"], workDir = s.Meta.Shell, s.Meta.WorkDir
	}
	for k, val := range facts {
		if val != "" {
			meta[k] = val
		}
	}
	return environmentInfo{ID: string(s.ID), Type: kindUserMachine, WorkDir: workDir, Meta: meta}
}

// machineInfo is a machine as Environment list lists it (old
// machineInfo and describeMachineAccess): its detail, whether it is
// online, whether this conversation mounts it and how to get it if not.
func machineInfo(v envapp.MachineView) environmentInfo {
	info := machineDetail(v)
	info.Meta[metaMounted], info.Meta["status"] = fmt.Sprint(v.Mounted), "offline"
	if v.Online() {
		info.Meta["status"] = "online"
	}
	switch {
	case v.Mounted:
	case v.Unasked:
		info.Meta["access"] = "not mounted: Environment mounts it without asking"
	default:
		info.Meta["access"] = "not mounted: Environment asks the user first"
	}
	return info
}

type environmentArgs struct {
	Action        string `json:"action"`
	EnvironmentID string `json:"environment_id"`
	Scope         string `json:"scope"`
}

func environmentToolInfo(hasSandbox bool) *schema.ToolInfo {
	if !hasSandbox {
		return info(domain.ToolEnvironment, "List paired user machines or switch the active execution environment. Reuse the current environment unless the user asks for another.", map[string]*schema.ParameterInfo{
			"action":         {Type: schema.String, Enum: []string{"list", "switch"}, Desc: "list inspects the current (or predicted default) target and paired user machines. switch selects a user_machine (may ask the user for approval)."},
			"environment_id": str("Environment ID from list. Required for switch; optional for list to inspect one environment."),
		}, "action")
	}
	return info(domain.ToolEnvironment, "List execution environments, switch to an existing one, or create a temporary sandbox. Reuse the current environment unless the user asks for another or the task requires isolation.", map[string]*schema.ParameterInfo{
		"action":         {Type: schema.String, Enum: []string{"list", "switch", "create"}, Desc: "list inspects the current (or predicted default) target and discoverable environments without starting a machine. switch selects an environment (user_machine may ask the user for approval). create starts and selects a new temporary sandbox only for isolation or when requested."},
		"environment_id": str("Environment ID from list. Required for switch; optional for list to inspect one environment."),
		"scope":          {Type: schema.String, Enum: []string{"session", "all"}, Desc: `For list without environment_id: "session" (default) lists this session's environments, shared workspaces, and paired user machines; "all" also includes environments from your other sessions.`},
	}, "action")
}

func environmentTool(d EnvDeps) envTool {
	return envTool{
		info:   environmentToolInfo(d.Sandboxes != nil),
		traits: tool.Traits{Idempotent: tool.No, Yieldable: tool.No, ConcurrentSafe: tool.No, Group: GroupShell, Defers: tool.DeferQuestion},
		run: func(ctx context.Context, sc toolrt.Scope, args string) (envOut, error) {
			var in environmentArgs
			dec := json.NewDecoder(strings.NewReader(args))
			dec.DisallowUnknownFields()
			if !json.Valid([]byte(args)) {
				return envOut{}, errors.New("invalid arguments: expected one JSON object")
			}
			if err := dec.Decode(&in); err != nil {
				return envOut{}, fmt.Errorf("invalid arguments: %w", err)
			}
			in.EnvironmentID = strings.TrimSpace(in.EnvironmentID)
			p := kernel.Principal{Owner: sc.Owner}
			if in.Scope != "" {
				if d.Sandboxes == nil {
					return envOut{}, errors.New("scope is not supported when sandboxes are unavailable")
				}
				if in.Action != "list" || in.EnvironmentID != "" {
					return envOut{}, errors.New("scope is only valid for list without an environment_id")
				}
				if in.Scope != "session" && in.Scope != "all" {
					return envOut{}, fmt.Errorf("invalid scope: %q (use 'session' or 'all')", in.Scope)
				}
			}
			switch in.Action {
			case "list":
				text, err := listEnvironments(ctx, p, sc.Branch, d, in)
				return envOut{text: text}, err
			case "switch":
				if in.EnvironmentID == "" {
					return envOut{}, errors.New("switch requires environment_id")
				}
				return switchEnvironment(ctx, sc, d.Use, d.Sandboxes, in.EnvironmentID)
			case "create":
				if in.EnvironmentID != "" {
					return envOut{}, errors.New("create does not accept environment_id")
				}
				if d.Sandboxes == nil {
					return envOut{}, envapp.ErrNoSandbox
				}
				v, err := d.Sandboxes.Create(ctx, p, sc.Branch, sc.Exec)
				if err != nil {
					return envOut{}, err
				}
				return envOut{text: useResultText(containerInfo(v))}, nil
			default:
				if d.Sandboxes == nil {
					return envOut{}, errors.New("action must be list or switch")
				}
				return envOut{}, errors.New("action must be list, switch, or create")
			}
		},
	}
}

func switchEnvironment(ctx context.Context, sc toolrt.Scope, u *envapp.UseMachine, sb *envapp.Sandboxes, id string) (envOut, error) {
	p := kernel.Principal{Owner: sc.Owner}
	out, err := u.Do(ctx, envapp.UseCall{Principal: p, Branch: sc.Branch,
		Run: sc.Run, Pos: sc.Pos, Machine: kernel.MachineID(id)})
	if offline := (*envapp.ErrMachineOffline)(nil); sb != nil && errors.As(err, &offline) {
		// Where a sandbox runs, a container is somewhere else to go.
		return envOut{}, &agentError{msg: envErrorText(err) + ", or switch to a cloud environment", err: err}
	}
	if errors.Is(err, envapp.ErrUnknownEnvironment) && sb != nil {
		v, err := sb.Switch(ctx, p, sc.Branch, id)
		if err != nil {
			return envOut{}, err
		}
		return envOut{text: useResultText(containerInfo(v))}, nil
	}
	if err != nil {
		return envOut{}, err
	}
	if out.Ask != nil {
		d, err := inboxapp.QuestionDeferred(sc.Exec, sc.Pos, *out.Ask)
		return envOut{ask: &d}, err
	}
	return useResult(out)
}

// useResult is the result of a switch to out's machine; one this call's
// approval mounted tells the client, as the old run's machine_mount did.
func useResult(out envapp.UseOutcome) (envOut, error) {
	info := machineDetail(out.Focused)
	res := envOut{text: useResultText(info)}
	if out.Mounted {
		ev, err := runevent.NewCustom(runevent.MachineMountName, runevent.MachineMount{MachineID: info.ID})
		if err != nil {
			return envOut{}, err
		}
		res.events = []runevent.Event{ev}
	}
	return res, nil
}

func listEnvironments(ctx context.Context, p kernel.Principal, branch kernel.BranchID, d EnvDeps, in environmentArgs) (string, error) {
	ctx = d.Current.ForListing(ctx, p.Owner)
	var infos []environmentInfo
	if in.EnvironmentID != "" {
		info, err := queryOne(ctx, d.List, d.Sandboxes, p, branch, in.EnvironmentID)
		if err != nil {
			return "", err
		}
		infos = []environmentInfo{info}
	} else {
		if d.Sandboxes != nil {
			vs, err := d.Sandboxes.List(ctx, p, branch, in.Scope == "all")
			if err != nil {
				return "", err
			}
			for _, v := range vs {
				infos = append(infos, containerInfo(v))
			}
		}
		views, err := d.List.Do(ctx, p, branch)
		if err != nil {
			return "", err
		}
		for _, v := range views {
			infos = append(infos, machineInfo(v))
		}
	}
	if infos == nil {
		infos = []environmentInfo{}
	}
	c, err := d.Current.Current(ctx, p, branch)
	if err != nil {
		return "", err
	}
	scope := ""
	if d.Sandboxes != nil && in.EnvironmentID == "" {
		if in.Scope == "all" {
			scope = "all"
		} else {
			scope = "session"
		}
	}
	return jsonText(struct {
		Scope        string            `json:"scope,omitempty"`
		Environments []environmentInfo `json:"environments"`
		Count        int               `json:"count"`
		Current      *currentEnv       `json:"current"`
		EnvLocked    bool              `json:"env_locked"`
	}{scope, infos, len(infos), currentOf(c), c.EnvLocked}), nil
}

// currentEnv is where the next operation runs, in environmentInfo's terms.
type currentEnv struct {
	ID        string `json:"id,omitempty"`
	Type      string `json:"type"`
	Predicted bool   `json:"predicted,omitempty"`
	Status    string `json:"status,omitempty"`
}

const predictedTargetStatus = "Default target predicted for the first command or environment file operation (not yet attached to this session)."

// currentOf is c for the model, nil for nowhere.
func currentOf(c envapp.Current) *currentEnv {
	switch c.Kind {
	case envapp.CurrentMachine:
		if c.Predicted {
			return &currentEnv{ID: c.ID, Type: kindUserMachine, Predicted: true, Status: predictedTargetStatus}
		}
		return &currentEnv{ID: c.ID, Type: kindUserMachine}
	case envapp.CurrentSandbox:
		id := envapp.SandboxID(c.WorldID, c.ID)
		typ := domain.EnvironmentLabel(c.Lifecycle)
		if typ == "" {
			if id == "" && !c.EnvLocked {
				typ = "workspace"
			} else {
				typ = "sandbox"
			}
		}
		if id == "" {
			target := "the default workspace"
			if c.EnvLocked {
				target = "this session's isolated sandbox"
			}
			return &currentEnv{Type: typ, Status: "No specific environment selected. The first command or environment file operation will use " + target + ", starting it if needed."}
		}
		if c.Predicted {
			return &currentEnv{ID: id, Type: typ, Predicted: true, Status: predictedTargetStatus}
		}
		return &currentEnv{ID: id, Type: typ}
	}
	return nil
}

// queryOne is the environment id: one of the caller's machines, else a
// sandbox world.
func queryOne(ctx context.Context, l *envapp.ListMachines, sb *envapp.Sandboxes, p kernel.Principal, b kernel.BranchID, id string) (environmentInfo, error) {
	v, err := l.Get(ctx, p, b, kernel.MachineID(id))
	if errors.Is(err, envapp.ErrUnknownEnvironment) && sb != nil {
		c, err := sb.Get(ctx, p, b, id)
		return containerInfo(c), err
	}
	return machineInfo(v), err
}

// envErrorText is the model-facing text of an environment error, empty
// for any other error. The wording lives here, at the model boundary.
func envErrorText(err error) string {
	var (
		offline   *envapp.ErrMachineOffline
		unmounted *envdomain.ErrMachineUnmounted
	)
	switch {
	case errors.As(err, &offline) && offline.Local:
		return fmt.Sprintf("user machine %q (%s), the computer this server runs on, is not connected: ask the user to restart the desktop app",
			offline.Name, offline.Machine)
	case errors.As(err, &offline):
		return fmt.Sprintf("user machine %q (%s) is offline: ask the user to reconnect the machine client on it",
			offline.Name, offline.Machine)
	case errors.As(err, &unmounted):
		return fmt.Sprintf("user machine %q was unmounted from this conversation by the user; switch to another environment with Environment",
			unmounted.Machine)
	case errors.Is(err, envapp.ErrSandboxLocked):
		return "cloud container sandbox is not enabled for this account; ask the user to enable cloud sandbox access or mount one of their own computers"
	case errors.Is(err, envapp.ErrIsolationUnavailable):
		return "The server cannot provide an isolated environment. Only the server administrator can resolve this. Do not retry or run the task in another environment."
	case errors.Is(err, envapp.ErrUnknownEnvironment):
		return "environment not found: call Environment with action=list"
	case errors.Is(err, envapp.ErrMountRefused):
		return "the user did not allow this conversation to use that computer; stay where you are or ask the user"
	case errors.Is(err, envdomain.ErrIsolatedBoundaryRefused):
		return "this isolated conversation cannot access the user's personal computer or environments outside its isolation boundary"
	case errors.Is(err, envdomain.ErrIsolationRequiresSandbox):
		return "isolated conversations require a sandbox deployment and cannot run without a sandbox provider"
	case errors.Is(err, envdomain.ErrLegacyNoVolumeUpgrade):
		return "this legacy container has no persistent volume and cannot be upgraded in place; create a new container instead"
	case errors.Is(err, envapp.ErrPolicyDenied):
		return "the requested sandbox profile or capability tier is not allowed by server policy"
	case errors.Is(err, envdomain.ErrWorldBusy):
		return "the environment is currently busy with other active work and cannot be rebuilt right now"
	case errors.Is(err, domain.ErrWorldOffline) && errors.Is(err, execenv.ErrOffline):
		return "the active environment is offline: ask the user to reconnect it, or switch to another environment with Environment"
	case errors.Is(err, domain.ErrWorldOffline):
		return "the active environment is temporarily unreachable; retry shortly or ask the user to check its connection"
	}
	return ""
}

// jsonText is v as the result text; v holds only strings and ints.
func jsonText(v any) string {
	b, _ := json.Marshal(v) // plain values, always marshals
	return string(b)
}
