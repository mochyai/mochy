package domain

import (
	"errors"
	"testing"
	"time"
)

func builtPlan(t *testing.T) DeploymentPlan {
	t.Helper()
	p, err := Plan(BinaryDesktop, RawConfig{DSN: "sqlite:/s/db", BlobDir: "/b", Listen: "127.0.0.1:0", Timings: DefaultTimings()})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestProcessLifecycle(t *testing.T) {
	d1 := time.Unix(100, 0)
	tests := []struct {
		name      string
		steps     func(t *testing.T, p *Process) error
		wantErr   error
		wantState State
		reason    StopReason
	}{
		{"serve after boot", func(t *testing.T, p *Process) error {
			if err := p.Boot(builtPlan(t)); err != nil {
				return err
			}
			return p.MarkServing()
		}, nil, StateServing, ""},
		{"serve without boot", func(t *testing.T, p *Process) error { return p.MarkServing() }, ErrInvalidTransition, StateBooting, ""},
		{"boot twice", func(t *testing.T, p *Process) error {
			_ = p.Boot(builtPlan(t))
			return p.Boot(builtPlan(t))
		}, ErrInvalidTransition, StateBooting, ""},
		{"boot unbuilt plan", func(t *testing.T, p *Process) error { return p.Boot(DeploymentPlan{Form: FormDesktop}) }, ErrPlanNotBuilt, StateBooting, ""},
		{"boot failed", func(t *testing.T, p *Process) error { return p.MarkStopped(StopBootFailed) }, nil, StateStopped, StopBootFailed},
		{"booting cannot stop drained", func(t *testing.T, p *Process) error { return p.MarkStopped(StopDrained) }, ErrInvalidTransition, StateBooting, ""},
		{"drain while booting", func(t *testing.T, p *Process) error { return p.BeginDrain(d1) }, nil, StateDraining, ""},
		{"drain then stop drained", func(t *testing.T, p *Process) error {
			_ = p.BeginDrain(d1)
			return p.MarkStopped(StopDrained)
		}, nil, StateStopped, StopDrained},
		{"drain then stop deadline", func(t *testing.T, p *Process) error {
			_ = p.BeginDrain(d1)
			return p.MarkStopped(StopDeadline)
		}, nil, StateStopped, StopDeadline},
		{"draining cannot stop boot-failed", func(t *testing.T, p *Process) error {
			_ = p.BeginDrain(d1)
			return p.MarkStopped(StopBootFailed)
		}, ErrInvalidTransition, StateDraining, ""},
		{"draining never serves again", func(t *testing.T, p *Process) error {
			_ = p.Boot(builtPlan(t))
			_ = p.BeginDrain(d1)
			return p.MarkServing()
		}, ErrInvalidTransition, StateDraining, ""},
		{"serving cannot stop directly", func(t *testing.T, p *Process) error {
			_ = p.Boot(builtPlan(t))
			_ = p.MarkServing()
			return p.MarkStopped(StopDrained)
		}, ErrInvalidTransition, StateServing, ""},
		{"stopped cannot drain", func(t *testing.T, p *Process) error {
			_ = p.MarkStopped(StopBootFailed)
			return p.BeginDrain(d1)
		}, ErrInvalidTransition, StateStopped, StopBootFailed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewProcess()
			err := tt.steps(t, p)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if p.State() != tt.wantState || p.Reason() != tt.reason {
				t.Fatalf("state %s reason %q, want %s %q", p.State(), p.Reason(), tt.wantState, tt.reason)
			}
			if p.Ready() != (tt.wantState == StateServing) {
				t.Fatalf("Ready() = %v in %s", p.Ready(), p.State())
			}
		})
	}
}

func TestBeginDrainKeepsFirstDeadline(t *testing.T) {
	p := NewProcess()
	_ = p.Boot(builtPlan(t))
	_ = p.MarkServing()
	d1, d2 := time.Unix(100, 0), time.Unix(200, 0)
	if err := p.BeginDrain(d1); err != nil {
		t.Fatal(err)
	}
	if err := p.BeginDrain(d2); err != nil {
		t.Fatalf("repeat BeginDrain = %v, want nil", err)
	}
	if !p.Deadline().Equal(d1) || p.State() != StateDraining {
		t.Fatalf("deadline %v state %s, want %v draining", p.Deadline(), p.State(), d1)
	}
}

func TestDeriveCapabilities(t *testing.T) {
	plan := builtPlan(t)
	c := DeriveCapabilities(plan, Optional{WebSearch: true, CloudSpace: true, Memory: true, Push: true})
	if c.Form != FormDesktop || c.Identity != "local" || !c.WebSearch || !c.CloudSpace || !c.Memory || !c.Push || c.BlobPublicURL || len(c.Sandboxes) != 0 {
		t.Fatalf("caps = %+v", c)
	}
	plan.Sandbox = SandboxDocker
	if e := DeriveCapabilities(plan, Optional{}); len(e.Sandboxes) != 1 || e.Sandboxes[0] != SandboxDocker || e.WebSearch || e.CloudSpace || e.Memory || e.Push {
		t.Fatalf("caps with a sandbox = %+v", e)
	}
}
