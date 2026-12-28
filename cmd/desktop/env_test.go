//go:build darwin || linux || windows

package main

import (
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	machineapp "github.com/mochyai/mochy/internal/machine/app"
	machinesql "github.com/mochyai/mochy/internal/machine/data/sql"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	machineenv "github.com/mochyai/mochy/internal/machine/execenv"
	"github.com/mochyai/mochy/internal/machine/proto"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/sqlite"
)

func procEnv() localExecEnv { return localExecEnv{env: os.Environ()} }

type plainMachineSealer struct{}

func (plainMachineSealer) Seal(machinedomain.CallID, http.Header) (machinedomain.SealedHeaders, error) {
	return nil, nil
}
func (plainMachineSealer) Open(machinedomain.CallID, machinedomain.SealedHeaders) (http.Header, error) {
	return nil, nil
}

// openLocalWorld wires a local machine with env into an isolated SQLite store
// and opens an execenv.World backed by it.
func openLocalWorld(t *testing.T, env func() localExecEnv) execenv.World {
	t.Helper()
	db, err := sqlite.Open(t.Context(), "sqlite:"+t.TempDir(), []store.Migrations{machinesql.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	st := machinesql.New(db)
	v := machinedomain.ProtocolVersion(proto.Current)
	svc, err := machineapp.New(machineapp.Config{
		Tx: db, Bind: st.Bind, Reader: st, Wakeups: st, Sealer: plainMachineSealer{},
		Holds: db.Process(), Clock: wallclock.Clock{},
		Supported: machinedomain.Supported{Min: v, Max: v},
	})
	if err != nil {
		t.Fatal(err)
	}
	owner := kernel.OwnerID("local")
	closer, err := localMachine(filepath.Join(t.TempDir(), "exec"), env)(t.Context(), svc, owner, "install-1", nil)
	if err != nil {
		t.Fatalf("localMachine: %v", err)
	}
	t.Cleanup(func() { closer.Close() })
	ms := machines(t, db)
	if len(ms) != 1 {
		t.Fatalf("machines = %v, want 1", ms)
	}
	prov := machineenv.New(svc, wallclock.Clock{}, 0, 32<<20)
	ref, err := prov.Ensure(t.Context(), machineenv.WorldKey(kernel.MachineID(ms[0]), "w1"), execenv.Spec{Owner: owner, Root: t.TempDir()})
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	w, err := prov.Open(t.Context(), ref)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return w
}

// runLocalCmd runs cmd in w and collects its output until exit.
func runLocalCmd(t *testing.T, w execenv.World, key execenv.StartKey, cmd execenv.Cmd) ([]byte, *execenv.Exit) {
	t.Helper()
	if err := w.Process().Start(t.Context(), key, cmd); err != nil {
		t.Fatalf("Start: %v", err)
	}
	var out []byte
	var exit *execenv.Exit
	for exit == nil {
		ch, err := w.Process().Read(t.Context(), key, int64(len(out)), 1<<16)
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		out = append(out, ch.Data...)
		exit = ch.Exit
	}
	return out, exit
}

// The local machine runs in the desktop server's process, so its commands
// must not see the server's own MOCHY_* variables (root key, launch token,
// channel keys); everything else of the user's environment stays.
func TestUserEnvDropsHostVariables(t *testing.T) {
	in := []string{"PATH=/bin", "MOCHY_ROOT_KEY=k", "MOCHY_CHANNEL_KEY_A=s", "MOCHY_LAUNCH_TOKEN=t", "HOME=/h", "XMOCHY_=x"}
	if got, want := userEnv(in), []string{"PATH=/bin", "HOME=/h", "XMOCHY_=x"}; !slices.Equal(got, want) {
		t.Fatalf("userEnv = %v, want %v", got, want)
	}
	if runtime.GOOS == "windows" {
		winIn := []string{"Path=C:\\Windows", "mochy_root_key=k", "Mochy_Launch_Token=t", "USERPROFILE=C:\\Users\\u"}
		if got, want := userEnv(winIn), []string{"Path=C:\\Windows", "USERPROFILE=C:\\Users\\u"}; !slices.Equal(got, want) {
			t.Fatalf("windows userEnv = %v, want %v", got, want)
		}
	}
}
