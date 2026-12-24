//go:build darwin || linux

package app

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/environment/domain"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/tool"
)

// statusFake is MachineStatus over views, fail-closed as machine's is: an
// empty owner, another owner and an unknown ID are ErrNotOwner.
type statusFake map[kernel.MachineID]machinedomain.StatusView

func (f statusFake) GetStatus(_ context.Context, o kernel.OwnerID, id kernel.MachineID) (machinedomain.StatusView, error) {
	v, ok := f[id]
	if !ok || o == "" || v.Owner != o {
		return machinedomain.StatusView{}, machinedomain.ErrNotOwner
	}
	return v, nil
}

func (f statusFake) ListMachines(_ context.Context, p kernel.Principal) ([]machinedomain.StatusView, error) {
	var out []machinedomain.StatusView
	for _, v := range f {
		if p.Owner != "" && v.Owner == p.Owner {
			out = append(out, v)
		}
	}
	return out, nil
}

// callApprovalsFake answers CallApproval with one state for every call.
type callApprovalsFake struct {
	ref   inboxdomain.ApprovalRef
	state inboxdomain.ApprovalStatus
}

func (f *callApprovalsFake) CallApproval(context.Context, kernel.RunID, tool.Pos) (inboxdomain.ApprovalRef, inboxdomain.ApprovalState, error) {
	return f.ref, inboxdomain.ApprovalState{Status: f.state}, nil
}

func view(id kernel.MachineID, name, host string, p machinedomain.Presence) machinedomain.StatusView {
	return machinedomain.StatusView{ID: id, Owner: owner, Name: name, Meta: machinedomain.Metadata{Hostname: host}, Presence: p}
}

type useRig struct {
	*harness
	status statusFake
	calls  *callApprovalsFake
	use    *UseMachine
}

// newUseRig has o1's branch b1 with nothing mounted, o1's online m1
// "Alice Mac" on alice-mbp and online m2 "Work PC".
func newUseRig(t *testing.T) *useRig {
	h := newHarness(t)
	h.machines["m2"] = domain.MachineInfo{Machine: "m2", Owner: owner}
	r := &useRig{harness: h, calls: &callApprovalsFake{}, status: statusFake{
		laptop: view(laptop, "Alice Mac", "alice-mbp", machinedomain.PresenceOnline),
		"m2":   view("m2", "Work PC", "", machinedomain.PresenceOnline),
	}}
	r.use = NewUseMachine(r.status, h.repos(), h.machines, SandboxPlan{}, r.calls, h.apply, h.clock)
	return r
}

func (r *useRig) do(m kernel.MachineID) (UseOutcome, error) {
	return r.use.Do(context.Background(), UseCall{Principal: me, Branch: root, Run: "r1",
		Pos: tool.Pos{Path: "n1", Index: 0}, Machine: m})
}

// Port of TestMachine_OtherAccountCannotReach, TestMachine_EmptyUserFailsClosed
// and TestMachine_UnknownMachineAndNoMachineBackend: a machine the caller does
// not own reads as unknown, whoever asks, and nothing is mounted or asked.
func TestUseMachineChecksOwnershipFirst(t *testing.T) {
	t.Parallel()
	r := newUseRig(t)
	r.status["m3"] = machinedomain.StatusView{ID: "m3", Owner: "o2", Presence: machinedomain.PresenceOnline}
	r.status["m4"] = view("m4", "gone", "", machinedomain.PresenceRevoked)
	for _, m := range []kernel.MachineID{"m3", "m4", "m9"} {
		if _, err := r.do(m); !errors.Is(err, ErrUnknownEnvironment) {
			t.Fatalf("use %s = %v, want ErrUnknownEnvironment", m, err)
		}
	}
	anon := UseCall{Principal: kernel.Principal{}, Branch: root, Machine: laptop}
	if _, err := r.use.Do(context.Background(), anon); !errors.Is(err, ErrUnknownEnvironment) {
		t.Fatalf("empty owner = %v, want ErrUnknownEnvironment", err)
	}
	if s := r.branches.snap(t, root); len(s.Mounts) != 0 || !s.Focus.None() {
		t.Fatalf("branch changed: %+v", s)
	}
}

// Port of TestMachine_OfflineFocusErrorsWithoutCreatingContainer's switch
// half: an offline machine fails at once, with no approval asked, mounted
// or not.
func TestUseMachineOfflineFailsWithoutAsking(t *testing.T) {
	t.Parallel()
	r := newUseRig(t)
	r.status[laptop] = view(laptop, "Alice Mac", "", machinedomain.PresenceOffline)
	out, err := r.do(laptop)
	var offline *ErrMachineOffline
	if !errors.As(err, &offline) || offline.Machine != laptop || offline.Name != "Alice Mac" || out.Ask != nil {
		t.Fatalf("use offline = %+v, %v", out, err)
	}
	r.status[laptop] = view(laptop, "Alice Mac", "", machinedomain.PresenceReconnecting)
	if _, err := r.do(laptop); !errors.As(err, &offline) {
		t.Fatalf("use reconnecting = %v, want offline", err)
	}
}

// Port of TestMachine_SwitchAsksApproverWhenUnmounted: an unmounted machine
// is asked for with the server's card, and nothing changes until the user
// allows it.
func TestUseMachineAsksForAnUnmountedMachine(t *testing.T) {
	t.Parallel()
	r := newUseRig(t)
	out, err := r.do(laptop)
	if err != nil || out.Ask == nil {
		t.Fatalf("use = %+v, %v; want an approval to ask", out, err)
	}
	a := out.Ask
	if a.Kind != inboxdomain.KindApproval || a.Subject.Kind != inboxdomain.MountMachine || a.Subject.Target != string(laptop) ||
		a.Subject.Label != "Alice Mac（alice-mbp）" || a.Approval == nil {
		t.Fatalf("intent = %+v", a)
	}
	if a.Approval.Question != "是否允许本会话使用你的电脑「Alice Mac（alice-mbp）」？" || a.Approval.Default != MountDeny {
		t.Fatalf("card = %+v", a.Approval)
	}
	if s := r.branches.snap(t, root); len(s.Mounts) != 0 || !s.Focus.None() {
		t.Fatalf("asking changed the branch: %+v", s)
	}
	r.calls.state = inboxdomain.ApprovalPending
	if out, err := r.do(laptop); err != nil || out.Ask == nil {
		t.Fatalf("pending again = %+v, %v; want the same ask", out, err)
	}
}

// Port of TestMountApproverRun_AllowAndPersist and
// TestMachine_ApprovalRechecksAfterTheUserAnswers: an allowed call mounts
// the machine in place of the mounted one and focuses it; the machine is
// checked again, so one gone offline meanwhile is not mounted.
func TestUseMachineAllowedMountsAndFocuses(t *testing.T) {
	t.Parallel()
	r := newUseRig(t)
	if err := r.apply.Do(context.Background(), r.settle(root, "m2")); err != nil {
		t.Fatal(err)
	}
	r.calls.ref, r.calls.state = inboxdomain.ApprovalRef{Run: "r1", ToolCallID: "n1#0"}, inboxdomain.ApprovalApproved
	r.status[laptop] = view(laptop, "Alice Mac", "", machinedomain.PresenceOffline)
	var offline *ErrMachineOffline
	if _, err := r.do(laptop); !errors.As(err, &offline) {
		t.Fatalf("allowed but offline = %v, want offline", err)
	}
	if s := r.branches.snap(t, root); s.Focus.Machine != "m2" || len(s.Mounts) != 1 || s.Mounts[0].Machine != "m2" {
		t.Fatalf("offline machine mounted: %+v", s)
	}
	r.status[laptop] = view(laptop, "Alice Mac", "", machinedomain.PresenceOnline)
	out, err := r.do(laptop)
	if err != nil || out.Ask != nil || out.Focused.Status.ID != laptop || !out.Focused.Mounted || !out.Mounted {
		t.Fatalf("allowed = %+v, %v; want it mounted by this call", out, err)
	}
	if s := r.branches.snap(t, root); s.Focus.Machine != laptop || len(s.Mounts) != 2 || s.Mounts[0].Machine != "m2" || s.Mounts[1].Machine != laptop {
		t.Fatalf("branch = %+v, want m2+m1 mounted and m1 focused", s)
	}
	r.calls.state = inboxdomain.ApprovalNone
	if out, err := r.do(laptop); err != nil || out.Focused.Status.ID != laptop || out.Mounted {
		t.Fatalf("switch to the mounted machine = %+v, %v; want it focused, no mount reported", out, err)
	}
}

// A machine the user unmounted after allowing it is not mounted again by
// the same approval: the call reports it unmounted.
func TestUseMachineAllowedThenUnmounted(t *testing.T) {
	t.Parallel()
	r := newUseRig(t)
	r.calls.ref, r.calls.state = inboxdomain.ApprovalRef{Run: "r1", ToolCallID: "n1#0"}, inboxdomain.ApprovalApproved
	if _, err := r.do(laptop); err != nil {
		t.Fatal(err)
	}
	if err := NewDetachMount(Repos{Branches: r.branches}, allowAllAccess()).Do(context.Background(), me, root, laptop); err != nil {
		t.Fatal(err)
	}
	var unmounted *domain.ErrMachineUnmounted
	if _, err := r.do(laptop); !errors.As(err, &unmounted) {
		t.Fatalf("after unmount = %v, want ErrMachineUnmounted", err)
	}
}

// Only an explicit allow mounts: a refused or unanswered approval reaching
// the tool again is refused, with nothing mounted.
func TestUseMachineRefusedDoesNotMount(t *testing.T) {
	t.Parallel()
	for _, st := range []inboxdomain.ApprovalStatus{inboxdomain.ApprovalDenied, inboxdomain.ApprovalTimedOut, inboxdomain.ApprovalVoid} {
		r := newUseRig(t)
		r.calls.state = st
		if _, err := r.do(laptop); !errors.Is(err, ErrMountRefused) {
			t.Fatalf("%s: %v, want ErrMountRefused", st, err)
		}
		if s := r.branches.snap(t, root); len(s.Mounts) != 0 {
			t.Fatalf("%s mounted: %+v", st, s)
		}
	}
}

// Port of TestMountPrompt_IsFixedByTheServer.
func TestMountPromptIsFixedByTheServer(t *testing.T) {
	t.Parallel()
	m := view(laptop, "Alice Mac", "alice-mbp", machinedomain.PresenceOnline)
	p := mountPrompt(m, nil)
	if p.Default != MountDeny || p.Header != "使用电脑" || p.Question != "是否允许本会话使用你的电脑「Alice Mac（alice-mbp）」？" {
		t.Fatalf("prompt = %+v", p)
	}
	if p.Detail != "允许后，Agent 可以在这台电脑上以你的身份运行命令、读写文件，直到你在面板里卸载它。拒绝后，Agent 会继续在当前环境里工作。" {
		t.Fatalf("detail = %q", p.Detail)
	}
	if len(p.Options) != 2 || p.Options[0].Label != MountAllow || p.Options[1].Label != MountDeny {
		t.Fatalf("options = %+v", p.Options)
	}
	if v, ok := p.Verdict(MountAllow); !ok || !v.Approve {
		t.Fatalf("allow = %+v %v", v, ok)
	}
	if v, ok := p.Verdict(MountDeny); !ok || v.Approve {
		t.Fatalf("deny = %+v %v", v, ok)
	}
	if _, ok := p.Verdict("sure"); ok {
		t.Fatal("a free-text answer was taken as a verdict")
	}
	if got := mountPrompt(machinedomain.StatusView{ID: "m-2"}, nil).Question; !strings.Contains(got, "「m-2」") {
		t.Fatalf("unnamed machine falls back to its id: %q", got)
	}
	if got := mountPrompt(view("m-3", "box", "box", 0), nil).Question; strings.Contains(got, "（") {
		t.Fatalf("hostname equal to the name is not repeated: %q", got)
	}
	if got := mountPrompt(m, &m); got.Detail != p.Detail {
		t.Fatalf("re-approving the mounted machine is not a replacement: %+v", got)
	}
}

// Port of TestMountPrompt_ReplaceSaysWhichMachineGoesAway: approving
// another machine replaces the mounted one, refusing keeps it, and the card
// says which; a mounted machine that cannot be loaded shows by its ID.
func TestMountPromptReplaceSaysWhichMachineGoesAway(t *testing.T) {
	t.Parallel()
	current := view("m-0", "Work PC", "", machinedomain.PresenceOnline)
	p := mountPrompt(view(laptop, "Alice Mac", "alice-mbp", 0), &current)
	want := "允许后，Agent 可以在这台电脑上以你的身份运行命令、读写文件，直到你在面板里卸载它；已挂载的「Work PC」也会保留。拒绝后，本会话仍使用「Work PC」。"
	if p.Detail != want {
		t.Fatalf("detail = %q", p.Detail)
	}
	if !strings.Contains(p.Options[0].Description, "已挂载的「Work PC」也会保留") || !strings.Contains(p.Options[1].Description, "仍使用「Work PC」") {
		t.Fatalf("options = %+v", p.Options)
	}
	r := newUseRig(t)
	if err := r.apply.Do(context.Background(), r.settle(root, "m9")); err == nil {
		t.Fatal("unknown machine applied")
	}
	r.machines["m9"] = domain.MachineInfo{Machine: "m9", Owner: owner}
	if err := r.apply.Do(context.Background(), r.settle(root, "m9")); err != nil {
		t.Fatal(err)
	}
	out, err := r.do(laptop)
	if err != nil || out.Ask == nil || !strings.Contains(out.Ask.Approval.Detail, "「m9」") {
		t.Fatalf("ask with an unloadable mount = %+v, %v", out, err)
	}
}

// Port of TestMachine_MetaMountedAndMountFields and
// TestMachine_InspectDoesNotFocusOrMount: every machine the caller owns is
// listed, revoked ones left out, marked mounted or not; reading changes
// nothing.
func TestListMachines(t *testing.T) {
	t.Parallel()
	r := newUseRig(t)
	r.status["m4"] = view("m4", "gone", "", machinedomain.PresenceRevoked)
	r.status["m5"] = machinedomain.StatusView{ID: "m5", Owner: "o2"}
	r.calls.ref, r.calls.state = inboxdomain.ApprovalRef{Run: "r1", ToolCallID: "n1#0"}, inboxdomain.ApprovalApproved
	if _, err := r.do(laptop); err != nil {
		t.Fatal(err)
	}
	l := NewListMachines(r.status, r.repos(), r.machines, SandboxPlan{})
	got, err := l.Do(context.Background(), me, root)
	if err != nil || len(got) != 2 {
		t.Fatalf("list = %+v, %v", got, err)
	}
	for _, v := range got {
		if v.Mounted != (v.Status.ID == laptop) {
			t.Fatalf("%s mounted = %v", v.Status.ID, v.Mounted)
		}
	}
	saves := r.branches.saves
	v, err := l.Get(context.Background(), me, root, "m2")
	if err != nil || v.Mounted || !v.Online() {
		t.Fatalf("get m2 = %+v, %v", v, err)
	}
	if _, err := l.Get(context.Background(), me, root, "m5"); !errors.Is(err, ErrUnknownEnvironment) {
		t.Fatalf("get another's = %v", err)
	}
	if _, err := l.Do(context.Background(), kernel.Principal{Owner: "o2"}, root); !errors.Is(err, domain.ErrForeignOwner) {
		t.Fatalf("list on another's branch = %v", err)
	}
	if r.branches.saves != saves || r.branches.snap(t, root).Focus.Machine != laptop {
		t.Fatal("reading changed the branch")
	}
}

// ListMachines tells which machines use_environment switches to without
// asking: the mounted one and the owner's default machine, as this
// deployment picks it. Listed or got, a machine marked Unasked is switched
// to without an approval, and one not marked is asked for.
func TestListMachinesMarksTheSwitchesThatDoNotAsk(t *testing.T) {
	t.Parallel()
	none, m2 := kernel.MachineID(""), kernel.MachineID("m2")
	for _, tc := range []struct {
		name    string
		sandbox bool
		only    bool              // m1 is o1's only machine
		def     *kernel.MachineID // nil while never chosen
		mount   kernel.MachineID
		want    map[kernel.MachineID]bool
	}{
		{name: "default chosen", def: &m2, want: map[kernel.MachineID]bool{laptop: false, m2: true}},
		{name: "choice of none", def: &none, want: map[kernel.MachineID]bool{laptop: false, m2: false}},
		{name: "mounted", def: &m2, mount: laptop, want: map[kernel.MachineID]bool{laptop: true, m2: true}},
		{name: "only machine", only: true, want: map[kernel.MachineID]bool{laptop: true}},
		{name: "only machine with a sandbox", sandbox: true, only: true, want: map[kernel.MachineID]bool{laptop: false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			rig := func() (*useRig, *ListMachines) {
				r := newUseRig(t)
				if tc.only {
					delete(r.machines, m2)
					delete(r.status, m2)
				}
				if tc.def != nil {
					r.defaults[owner] = *tc.def
				}
				if tc.mount != "" {
					mountPaths["session panel"](t, r.harness, root, tc.mount)
				}
				plan := SandboxPlan{}
				if tc.sandbox {
					plan.Provider = "docker"
				}
				r.use = NewUseMachine(r.status, r.repos(), r.machines, plan, r.calls, r.apply, r.clock)
				return r, NewListMachines(r.status, r.repos(), r.machines, plan)
			}
			_, l := rig()
			listed, err := l.Do(ctx, me, root)
			if err != nil {
				t.Fatal(err)
			}
			got := map[kernel.MachineID]bool{}
			for _, v := range listed {
				got[v.Status.ID] = v.Unasked
			}
			if !maps.Equal(got, tc.want) {
				t.Fatalf("listed Unasked = %v; want %v", got, tc.want)
			}
			for m, want := range tc.want {
				r, l := rig()
				if v, err := l.Get(ctx, me, root, m); err != nil || v.Unasked != want {
					t.Fatalf("get %s = %+v, %v; want Unasked %v", m, v, err, want)
				}
				if out, err := r.do(m); err != nil || (out.Ask == nil) != want {
					t.Fatalf("use %s = %+v, %v; want asked %v", m, out, err, !want)
				}
			}
		})
	}
}

type failOwnedMachines struct{ Machines }

func (failOwnedMachines) OwnedMachines(context.Context, kernel.OwnerID) ([]*machinedomain.Machine, error) {
	return nil, errors.New("unexpected OwnedMachines read")
}

// ListMachines.Do derives the effective default machine from the status
// snapshot it already fetched, without a second OwnedMachines read that could
// see a different snapshot (for instance, a machine revoked in between).
func TestListMachinesUsesSingleStatusSnapshotForDefault(t *testing.T) {
	t.Parallel()
	r := newUseRig(t)
	l := NewListMachines(r.status, r.repos(), failOwnedMachines{r.machines}, SandboxPlan{})
	listed, err := l.Do(context.Background(), me, root)
	if err != nil {
		t.Fatalf("Do failed: %v", err)
	}
	if len(listed) != 2 {
		t.Fatalf("listed = %d machines, want 2", len(listed))
	}
	for _, v := range listed {
		if v.Unasked {
			t.Fatalf("two machines with no default should both ask, got %+v", listed)
		}
	}

	// Host origin on StatusView is still recognized as the implicit default.
	hostView := r.status[laptop]
	hostView.Origin = machinedomain.OriginLocal
	r.status[laptop] = hostView
	listed, err = l.Do(context.Background(), me, root)
	if err != nil {
		t.Fatalf("Do with local host failed: %v", err)
	}
	for _, v := range listed {
		want := v.Status.ID == laptop
		if v.Unasked != want {
			t.Fatalf("machine %s Unasked = %v, want %v", v.Status.ID, v.Unasked, want)
		}
	}
}
