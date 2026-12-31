//go:build darwin || linux || windows

package execenv_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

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
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/testkit/contract"
)

// grace is short so an unreachable machine turns Offline quickly.
const grace = 300 * time.Millisecond

var _ execenv.Provisioner = (*machineenv.Provider)(nil)

// TestContract runs execenvtest against the machine provider as desktop
// wires it: the host registered as a local machine, connected in-process to
// hostexec, with two server processes sharing one store so calls take both
// the Local and the Remote (queued, hinted) route.
func TestContract(t *testing.T) {
	matrix.Run(t, []store.Migrations{machinesql.Migrations()}, func(t *testing.T, db store.DB) {
		// The group returns only after the suite's parallel cases, so db
		// stays open for them.
		t.Run("suite", func(t *testing.T) {
			execenvtest.Run(t, func(t *testing.T) execenvtest.Subject { return newSubject(t, db) })
		})
	})
}

type desk struct {
	t     *testing.T
	ctx   context.Context
	dir   string
	svcs  [2]*app.Service
	owner kernel.OwnerID
	id    kernel.MachineID

	mu   sync.Mutex
	x    *hostexec.Executor
	link *inproc.Link
	at   int // index of the service holding the link
	boot int
}

func newService(t *testing.T, ctx context.Context, db store.DB) *app.Service {
	t.Helper()
	st := machinesql.New(db)
	svc, err := app.New(app.Config{
		Tx: db, Bind: st.Bind, Reader: st, Wakeups: st, Sealer: testSealBox(t), Holds: db.Process(), Clock: clock{},
		Supported: domain.Supported{Min: domain.ProtocolVersion{Major: 1}, Max: domain.ProtocolVersion{Major: 1, Minor: 9}},
		Grace:     grace,
	})
	if err != nil {
		t.Fatal(err)
	}
	sweeper(ctx, svc)
	return svc
}

func newSubject(t *testing.T, db store.DB) execenvtest.Subject {
	ctx, cancel := context.WithCancel(context.Background())
	d := &desk{t: t, ctx: ctx, dir: t.TempDir(), owner: kernel.OwnerID("o-" + randHex(6))}
	d.svcs = [2]*app.Service{newService(t, ctx, db), newService(t, ctx, db)}
	d.restartHost()
	link, err := inproc.Start(ctx, d.svcs[0], d.x, d.owner, domain.InstallID("i-"+randHex(6)), domain.Metadata{Hostname: "desk"})
	if err != nil {
		t.Fatal(err)
	}
	d.link, d.id = link, link.Machine()
	t.Cleanup(func() {
		d.mu.Lock()
		if d.link != nil {
			_ = d.link.Close(context.Background())
		}
		d.x.Close()
		d.mu.Unlock()
		cancel()
	})
	provider := func(i int) *machineenv.Provider { return machineenv.New(d.svcs[i], clock{}, 0, 32<<20) }
	peers := 0
	return execenvtest.Subject{
		Driver: provider(0).Driver(),
		NewPeer: func() execenv.Provisioner {
			peers++
			return provider(peers % 2)
		},
		Crashing: func() execenv.Provisioner { return machineenv.New(crashing{d.svcs[1]}, clock{}, 0, 32<<20) },
		NewWorld: func(label execenv.Label) (execenv.WorldKey, execenv.Spec) {
			root := filepath.Join(t.TempDir(), "mount")
			mustMkdir(t, root)
			return machineenv.WorldKey(d.id, "m-"+randHex(6)), execenv.Spec{Owner: d.owner, Label: label, Root: root}
		},
		Stranger:        kernel.OwnerID("stranger"),
		RestartWorld:    d.restartWorld,
		MakeUnreachable: func(execenv.Ref) { d.unplug() },
		Restore:         func(execenv.Ref) { d.redial() },
		MoveHolder:      d.moveHolder,
		NotApplicable:   notApplicable(),
	}
}

func notApplicable() contract.NotApplicable {
	na := contract.NotApplicable{
		"List":       "the server keeps no world rows to list by label",
		"Revoke":     "open: the harness has no hook that revokes the machine",
		"LoginShell": "scripts run in a non-login shell -c; the host captures the login shell's environment once at startup",
	}
	for k, v := range notApplicableOnOS {
		na[k] = v
	}
	return na
}

func mustMkdir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
}

// restartHost opens a new Executor on the state directory as a new boot;
// d.mu is held or the desk is not shared yet.
func (d *desk) restartHost() {
	d.boot++
	x, err := hostexec.New(hostexec.Config{Dir: d.dir, BootID: fmt.Sprintf("boot-%d", d.boot), Shell: worldShell})
	if err != nil {
		d.t.Fatal(err)
	}
	d.x = x
}

// dial connects the host to service i; d.mu is held.
func (d *desk) dialLocked(i int) error {
	link, err := inproc.Dial(d.ctx, d.svcs[i], d.x, d.id)
	if err != nil {
		return err
	}
	d.link, d.at = link, i
	return nil
}

// redial reconnects the host to the service it was last connected to.
func (d *desk) redial() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.dialLocked(d.at); err != nil {
		d.t.Errorf("dial: %v", err)
	}
}

// unplug drops the connection and waits out Grace, so calls see the
// machine Offline instead of queueing for a reconnect.
func (d *desk) unplug() {
	d.mu.Lock()
	if d.link != nil {
		_ = d.link.Close(context.Background())
		d.link = nil
	}
	d.mu.Unlock()
	testkit.Eventually(d.t, "machine offline", testkit.Patience, func() bool {
		st, err := d.svcs[0].GetStatus(d.ctx, d.owner, d.id)
		return err == nil && st.Presence == domain.PresenceOffline
	})
}

// moveHolder connects the host to the other service; it steals the lease.
func (d *desk) moveHolder(context.Context, execenv.Ref) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	old := d.link
	if err := d.dialLocked(1 - d.at); err != nil {
		return err
	}
	if old != nil {
		return old.Close(context.Background())
	}
	return nil
}

// restartWorld reboots the host: everything it ran dies without an exit
// record, and the daemon comes back as a new boot on the same state.
func (d *desk) restartWorld(ctx context.Context, _ execenv.Ref) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.link != nil {
		_ = d.link.Close(ctx)
		d.link = nil
	}
	d.x.Close()
	killRecorded(d.t, d.dir)
	d.restartHost()
	return d.dialLocked(d.at)
}
