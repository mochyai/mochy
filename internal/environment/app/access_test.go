//go:build darwin || linux

package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/kernel"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/store"
)

func TestSandboxGateMachineConsent(t *testing.T) {
	h := newSandboxHarness(t, true)
	calls := 0
	unlocked := false
	h.resolve.plan.Gate = func(_ context.Context, _ store.Snapshot, o kernel.OwnerID) (bool, error) {
		calls++
		return unlocked && o == owner, nil
	}
	h.sb.plan = h.resolve.plan
	ctx := t.Context()
	e, _, err := h.resolve.branches.Get(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	execution, err := h.resolve.ExecutionContext(ctx, e)
	if err != nil || execution.Target.Kind != "" || execution.CreateKind != "" || !execution.NoSandbox || calls != 1 {
		t.Fatal(execution, err, calls)
	}
	w, err := h.resolve.Do(ctx, root)
	if err != nil || calls != 1 {
		t.Fatal(err, calls)
	}
	if err := PinWorld(ctx, CallWorld(w)); !errors.Is(err, ErrSandboxLocked) {
		t.Fatal(err)
	}
	h.defaults[owner] = ""
	if err := operate(t, h.harness, root); !errors.Is(err, ErrSandboxLocked) || focusedOn(t, h.harness, root, laptop) {
		t.Fatal(err)
	}
	if views, err := h.sb.List(ctx, me, root, true); err != nil || len(views) != 0 {
		t.Fatal(views, err)
	}
	if granted, err := h.sb.trees.CrossSession(ctx, tree); err != nil || granted {
		t.Fatal(granted, err)
	}
	if _, err := h.sb.Create(ctx, me, root, "exec"); !errors.Is(err, ErrSandboxLocked) {
		t.Fatal(err)
	}
	h.defaults[owner] = laptop
	// The environment list and its predicted target share the same decision.
	beforeListing := calls
	listing := h.resolve.ForListing(ctx, owner)
	if _, err := h.sb.List(listing, me, root, false); err != nil {
		t.Fatal(err)
	}
	if got, err := h.resolve.Current(listing, me, root); err != nil || got.Kind != CurrentMachine || got.ID != string(laptop) || calls != beforeListing+1 {
		t.Fatal(got, err, calls-beforeListing)
	}
	if got, err := h.resolve.ExecutionContext(ctx, e); err != nil || got.Target.ID != string(laptop) || !got.NoSandbox || calls != beforeListing+2 {
		t.Fatal(got, err, calls-beforeListing)
	}
	if err := operate(t, h.harness, root); err != nil || !focusedOn(t, h.harness, root, laptop) {
		t.Fatal(err)
	}
	e, _, err = h.resolve.branches.Get(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	// A computer-only turn must not depend on the sandbox policy store.
	beforeContext := calls
	execution, err = h.resolve.ExecutionContextAt(ctx, &struct{ store.Snapshot }{}, e)
	if err != nil || execution.Target.ID != string(laptop) || calls != beforeContext {
		t.Fatal(execution, err, calls-beforeContext)
	}
	set := NewSetFocus(h.repos(), nil).WithLifecycle(&Lifecycle{plan: h.resolve.plan})
	if err := set.DoWorld(ctx, me, root, ""); !errors.Is(err, ErrSandboxLocked) || !focusedOn(t, h.harness, root, laptop) {
		t.Fatal("locked focus changed", err)
	}
	before := calls
	if err := operate(t, h.harness, root); err != nil || calls != before {
		t.Fatal(err, calls)
	}
}

func TestComputerChoiceIsIndependentOfSandboxLookup(t *testing.T) {
	h := newSandboxHarness(t, true)
	ctx := t.Context()
	unavailable := errors.New("policy unavailable")
	calls := 0
	h.resolve.plan.Gate = func(context.Context, store.Snapshot, kernel.OwnerID) (bool, error) {
		calls++
		return false, unavailable
	}

	t.Run("explicit default", func(t *testing.T) {
		withHost(h.harness)
		h.defaults[owner] = laptop
		got, ok, err := pairedDefault(ctx, h.machines, h.defaults, owner, h.resolve.plan)
		if err != nil || !ok || got.Machine != laptop || calls != 0 {
			t.Fatal(got, ok, err, calls)
		}
		h.defaults[owner] = ""
		if _, ok, err := pairedDefault(ctx, h.machines, h.defaults, owner, h.resolve.plan); err != nil || ok || calls != 0 {
			t.Fatal(ok, err, calls)
		}
		delete(h.defaults, owner)
		if _, ok, err := pairedDefault(ctx, h.machines, h.defaults, owner, h.resolve.plan); !errors.Is(err, unavailable) || ok || calls != 1 {
			t.Fatal("implicit host must check admission", ok, err, calls)
		}
	})

	t.Run("focused with a mounted workspace", func(t *testing.T) {
		before := calls
		h.resolve.lifecycle = &Lifecycle{plan: h.resolve.plan}
		e := domain.NewBranchEnv(root, owner, tree)
		if err := e.ApplyApproval(h.machines[laptop], h.clock.Now()); err != nil {
			t.Fatal(err)
		}
		e.MountWorld("workspace")
		v, err := h.resolve.ExecutionContextAt(ctx, &struct{ store.Snapshot }{}, e)
		if err != nil || v.Target.ID != string(laptop) || !v.NoSandbox || len(v.Approved) != 1 || v.Approved[0] != v.Target || calls != before {
			t.Fatal(v, err, calls-before)
		}
	})
}

func TestSandboxPredictionUsesCallerSnapshot(t *testing.T) {
	h := newSandboxHarness(t, true)
	e, _, err := h.resolve.branches.Get(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := &struct{ store.Snapshot }{}
	allowed := true
	h.resolve.plan.Gate = func(_ context.Context, sn store.Snapshot, o kernel.OwnerID) (bool, error) {
		if sn != snapshot || o != owner {
			t.Fatal("wrong snapshot or owner")
		}
		return allowed, nil
	}
	got, err := h.resolve.ExecutionContextAt(t.Context(), snapshot, e)
	if err != nil || got.NoSandbox || got.Target.Kind != domain.LifecycleEphemeralSandbox {
		t.Fatal(got, err)
	}
	allowed = false
	h.defaults[owner] = laptop
	got, err = h.resolve.ExecutionContextAt(t.Context(), snapshot, e)
	if err != nil || !got.NoSandbox || got.Target.ID != string(laptop) {
		t.Fatal(got, err)
	}
}

func TestLockedSandboxPreservesFocus(t *testing.T) {
	h := newSandboxHarness(t, true)
	w, _ := h.call(t, root)
	h.defaults[owner] = laptop
	allowed := false
	h.resolve.plan.Gate = func(context.Context, store.Snapshot, kernel.OwnerID) (bool, error) { return allowed, nil }
	if err := operate(t, h.harness, root); !errors.Is(err, ErrSandboxLocked) {
		t.Fatal(err)
	}
	e, _, err := h.resolve.branches.Get(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := h.resolve.ExecutionContext(t.Context(), e); err != nil || !got.NoSandbox || got.Target.Kind != "" {
		t.Fatal(got, err)
	}
	if _, err := h.resolve.OpenForOwner(t.Context(), owner, w.Ref()); !errors.Is(err, ErrSandboxLocked) {
		t.Fatal(err)
	}
	if _, err := h.resolve.OpenForStop(t.Context(), w.Ref()); err != nil {
		t.Fatal(err)
	}
	calls := 0
	h.resolve.plan.Gate = func(context.Context, store.Snapshot, kernel.OwnerID) (bool, error) { calls++; return allowed, nil }
	scan := h.resolve.ForListing(t.Context(), owner)
	for range 3 {
		if _, err := h.resolve.OpenForOwner(scan, owner, w.Ref()); !errors.Is(err, ErrSandboxLocked) {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatal(calls)
	}
	allowed = true
	if err := operate(t, h.harness, root); err != nil || focusedOn(t, h.harness, root, laptop) {
		t.Fatal(err)
	}
}

func TestAllowsSandbox(t *testing.T) {
	plan := SandboxPlan{Provider: "sandbox"}
	if ok, err := plan.Allows(t.Context(), "a"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	plan.Gate = func(ctx context.Context, _ store.Snapshot, o kernel.OwnerID) (bool, error) {
		return o == "a", ctx.Err()
	}
	if ok, err := plan.Allows(t.Context(), "b"); ok || err != nil {
		t.Fatal(ok, err)
	}
}

func TestLockedLocalHostRequiresExplicitConsent(t *testing.T) {
	r := newUseRig(t)
	host := r.status[laptop]
	host.Origin = machinedomain.OriginLocal
	r.status[laptop] = host
	r.machines[laptop] = domain.MachineInfo{Owner: owner, Machine: laptop, Host: true}
	plan := SandboxPlan{Provider: "sandbox", Gate: func(context.Context, store.Snapshot, kernel.OwnerID) (bool, error) { return false, nil }}
	list := NewListMachines(r.status, r.repos(), r.machines, plan)
	r.use = NewUseMachine(r.status, r.repos(), r.machines, plan, r.calls, r.apply, r.clock)
	for _, allowed := range []bool{false, true} {
		if allowed {
			r.defaults[owner] = laptop
		}
		views, err := list.Do(t.Context(), me, root)
		if err != nil || len(views) != 2 {
			t.Fatal(views, err)
		}
		for _, v := range views {
			if v.Unasked != (allowed && v.Status.ID == laptop) {
				t.Fatal(v)
			}
		}
		v, err := list.Get(t.Context(), me, root, laptop)
		if err != nil || v.Unasked != allowed {
			t.Fatal(v, err)
		}
		out, err := r.do(laptop)
		if err != nil || (out.Ask == nil) != allowed {
			t.Fatal(out, err)
		}
	}
}

type ticketStore struct{ PreviewsStore }

func (ticketStore) Get(context.Context, string) (domain.PreviewGrant, error) {
	return domain.PreviewGrant{Owner: owner, TargetKind: domain.TargetSandbox}, nil
}
func TestLockedSandboxCannotMintTicket(t *testing.T) {
	plan := SandboxPlan{Provider: "sandbox", Gate: func(context.Context, store.Snapshot, kernel.OwnerID) (bool, error) { return false, nil }}
	s := NewPreviews(PreviewsConfig{Store: ticketStore{}, Lifecycle: &Lifecycle{plan: plan}, AuthURL: func(context.Context, string, string, string) (string, error) {
		t.Fatal("issued origin")
		return "", nil
	}})
	if err := s.CheckAccess(t.Context(), domain.PreviewGrant{Owner: owner, TargetKind: domain.TargetLocalHost}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MintOpenTicket(t.Context(), me, "preview", "", time.Time{}, ""); !errors.Is(err, ErrSandboxLocked) {
		t.Fatal(err)
	}
}
