//go:build darwin || linux

package app

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/kernel"
	machineapp "github.com/mochyai/mochy/internal/machine/app"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/store"
)

// machinesFake serves machines in order; an unknown id fails the way the
// machine store does.
type machinesFake []*machinedomain.Machine

func (f machinesFake) Machine(_ context.Context, id kernel.MachineID) (*machinedomain.Machine, error) {
	for _, m := range f {
		if m.ID() == id {
			return m, nil
		}
	}
	return nil, fmt.Errorf("%w: %w", machineapp.ErrNotFound, store.ErrNotFound)
}

func (f machinesFake) OwnedMachines(_ context.Context, o kernel.OwnerID) ([]*machinedomain.Machine, error) {
	var out []*machinedomain.Machine
	for _, m := range f {
		if m.Owner() == o {
			out = append(out, m)
		}
	}
	return out, nil
}

func (f machinesFake) MachineAt(ctx context.Context, _ store.Snapshot, id kernel.MachineID) (*machinedomain.Machine, error) {
	return f.Machine(ctx, id)
}

func (f machinesFake) OwnedMachinesAt(ctx context.Context, _ store.Snapshot, o kernel.OwnerID) ([]*machinedomain.Machine, error) {
	return f.OwnedMachines(ctx, o)
}

// TestMachines: paired leaves revoked machines out; a revoked machine's
// info says so, and an unknown one is store.ErrNotFound.
func TestMachines(t *testing.T) {
	t.Parallel()
	m := func(id kernel.MachineID, revoked bool) *machinedomain.Machine {
		s := machinedomain.MachineSnapshot{ID: id, Owner: "o1"}
		if revoked {
			s.RevokedAt = time.Now()
		}
		return machinedomain.RestoreMachine(s)
	}
	ms := machinesFake{m("m1", false), m("m2", true), m("m3", false)}
	got, err := paired(t.Context(), ms, "o1")
	want := []domain.MachineInfo{{Machine: "m1", Owner: "o1"}, {Machine: "m3", Owner: "o1"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("paired = %+v, %v; want %+v", got, err, want)
	}
	info, err := machineInfo(t.Context(), ms, "m2")
	if err != nil || info != (domain.MachineInfo{Machine: "m2", Owner: "o1", Revoked: true}) {
		t.Fatalf("machineInfo(revoked) = %+v, %v", info, err)
	}
	if _, err := machineInfo(t.Context(), ms, "m9"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("machineInfo(unknown) = %v, want store.ErrNotFound", err)
	}
}
