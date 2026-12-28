//go:build darwin || linux || windows

package execenv_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/execenv/execenvtest"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/app"
	machinesql "github.com/mochyai/mochy/internal/machine/data/sql"
	"github.com/mochyai/mochy/internal/machine/domain"
	machineenv "github.com/mochyai/mochy/internal/machine/execenv"
	"github.com/mochyai/mochy/internal/machine/hostexec"
	"github.com/mochyai/mochy/internal/machine/transport/inproc"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/sqlite"
)

func TestMachineRenamerNative(t *testing.T) {
	db, err := sqlite.Open(t.Context(), "sqlite:"+t.TempDir(), []store.Migrations{machinesql.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	execenvtest.TestRenamer(t, func(t *testing.T) execenvtest.Subject { return newSubject(t, db) })
}

func TestMachineRenamerLegacyFallback(t *testing.T) {
	legacy := domain.ProtoRelayWrote // 1.4: lacks fs.rename
	h := startInprocTreeEnv(t, 1<<20, &legacy)
	ctx := t.Context()
	fsys := h.world.FS()
	ext, err := fsys.Extensions(ctx)
	if err != nil || ext.Renamer == nil {
		t.Fatalf("machine FS.Extensions = (%+v, %v), want Renamer", ext, err)
	}
	ren := ext.Renamer

	src, err := fsys.Resolve(ctx, "old/doc.txt")
	if err != nil {
		t.Fatal(err)
	}
	v1, err := fsys.Write(ctx, src, []byte("legacy-body"), execenv.CreateIfAbsent())
	if err != nil {
		t.Fatal(err)
	}
	dst, err := fsys.Resolve(ctx, "new/doc.txt")
	if err != nil {
		t.Fatal(err)
	}

	// Stale source guard rejected before moving.
	if err := ren.Rename(ctx, src, dst, execenv.IfVersion("stale"), execenv.CreateIfAbsent()); !errors.Is(err, execenv.ErrVersionConflict) {
		t.Fatalf("legacy stale srcGuard = %v, want ErrVersionConflict", err)
	}

	// Valid fallback moves regular file cleanly.
	if err := ren.Rename(ctx, src, dst, execenv.IfVersion(v1), execenv.CreateIfAbsent()); err != nil {
		t.Fatalf("legacy fallback Rename: %v", err)
	}
	if _, err := fsys.Stat(ctx, src); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("src after legacy Rename = %v, want ErrNotExist", err)
	}
	got, _, err := execenv.ReadFile(ctx, fsys, dst, 1024)
	if err != nil || string(got) != "legacy-body" {
		t.Fatalf("dst after legacy Rename = %q, %v", got, err)
	}

	// CreateIfAbsent refuses overwriting existing dst on legacy daemon.
	other, _ := fsys.Resolve(ctx, "other.txt")
	vOther, err := fsys.Write(ctx, other, []byte("other"), execenv.CreateIfAbsent())
	if err != nil {
		t.Fatal(err)
	}
	if err := ren.Rename(ctx, other, dst, execenv.IfVersion(vOther), execenv.CreateIfAbsent()); !errors.Is(err, execenv.ErrVersionConflict) {
		t.Fatalf("legacy CreateIfAbsent over existing dst = %v, want ErrVersionConflict", err)
	}

	// Directory rename on legacy daemon reports ErrUnsupported.
	dirSrc, _ := fsys.Resolve(ctx, "new")
	dirDst, _ := fsys.Resolve(ctx, "moved-dir")
	if err := ren.Rename(ctx, dirSrc, dirDst, execenv.Any(), execenv.CreateIfAbsent()); !errors.Is(err, execenv.ErrUnsupported) {
		t.Fatalf("legacy dir rename = %v, want ErrUnsupported", err)
	}
}

// TestMachineRenamerLegacyFallbackCleansUpPartialCopy verifies that if src is
// modified concurrently between Read and Remove during a legacy fallback
// rename, Remove fails with ErrVersionConflict AND the newly created dst copy
// is cleaned up so no duplicate file is stranded.
func TestMachineRenamerLegacyFallbackCleansUpPartialCopy(t *testing.T) {
	db, err := sqlite.Open(t.Context(), "sqlite:"+t.TempDir(), []store.Migrations{machinesql.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	svc := newService(t, ctx, db)
	x, err := hostexec.New(hostexec.Config{Dir: t.TempDir(), BootID: "boot-1", Shell: worldShell})
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	owner := kernel.OwnerID("o-" + randHex(6))
	link, err := inproc.Start(ctx, svc, x, owner, domain.InstallID("i-"+randHex(6)), domain.Metadata{Hostname: "desk"})
	if err != nil {
		x.Close()
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = link.Close(context.Background())
		x.Close()
		cancel()
	})

	root := filepath.Join(t.TempDir(), "mount")
	mustMkdir(t, root)
	srcDisk := filepath.Join(root, "race.txt")
	if err := os.WriteFile(srcDisk, []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}

	var mutated atomic.Bool
	var m machineenv.Machines = protoOverrideMachines{
		Machines: &interceptMachines{
			m: svc,
			onInvoke: func(req app.InvokeRequest) (app.InvokeRequest, func()) {
				// Mutate src right before the fallback's fs.remove runs.
				if req.Op.Kind == "fs.remove" && mutated.CompareAndSwap(false, true) {
					_ = os.WriteFile(srcDisk, []byte("v2-concurrent"), 0o644)
				}
				return req, nil
			},
		},
		proto: domain.ProtoRelayWrote, // 1.4 legacy daemon
	}
	p := machineenv.New(m, clock{}, 0, 32<<20)
	ref, err := p.Ensure(ctx, machineenv.WorldKey(link.Machine(), "m-race"), execenv.Spec{Owner: owner, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	w, err := p.Open(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	fsys := w.FS()
	src, _ := fsys.Resolve(ctx, "race.txt")
	dst, _ := fsys.Resolve(ctx, "copied.txt")

	ext, err := fsys.Extensions(ctx)
	if err != nil || ext.Renamer == nil {
		t.Fatalf("machine FS.Extensions = (%+v, %v), want Renamer", ext, err)
	}
	err = ext.Renamer.Rename(ctx, src, dst, execenv.Any(), execenv.CreateIfAbsent())
	if !errors.Is(err, execenv.ErrVersionConflict) {
		t.Fatalf("Rename with concurrent src mutation = %v, want ErrVersionConflict", err)
	}
	if _, statErr := os.Stat(filepath.Join(root, "copied.txt")); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("partial destination copy was not cleaned up: %v", statErr)
	}
	gotSrc, err := os.ReadFile(srcDisk)
	if err != nil || string(gotSrc) != "v2-concurrent" {
		t.Fatalf("src content = %q, %v; want v2-concurrent", gotSrc, err)
	}
}
