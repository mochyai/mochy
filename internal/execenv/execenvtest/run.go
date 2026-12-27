// Package execenvtest is the contract suite every execenv.Provisioner
// provider must pass. Cases run POSIX sh and coreutils inside the world.
package execenvtest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/testkit/contract"
)

// Subject is one provider backend under test.
type Subject struct {
	// Driver is the provider descriptor under test.
	Driver execenv.Driver
	// NewPeer returns another instance on the same backend with its own
	// identity, like a second server process. Dropping an instance and
	// calling NewPeer is how a restart is simulated.
	NewPeer func() execenv.Provisioner
	// Crashing returns an instance on the same backend whose Process.Start
	// claims the key and starts the process, then fails as if the caller
	// died before seeing the result.
	Crashing func() execenv.Provisioner
	// NewWorld returns a fresh key and a valid Spec (with Label = label) for
	// a world that does not exist yet.
	NewWorld func(label execenv.Label) (execenv.WorldKey, execenv.Spec)
	// Stranger owns no resource of this provider.
	Stranger kernel.OwnerID

	// Fault hooks, required for every provider.
	RestartWorld    func(ctx context.Context, ref execenv.Ref) error
	MakeUnreachable func(ref execenv.Ref)
	Restore         func(ref execenv.Ref)

	// MoveHolder moves the world's holder to another instance (machine).
	MoveHolder func(ctx context.Context, ref execenv.Ref) error
	// Revoke revokes the resource behind the world (machine).
	Revoke func(ctx context.Context, ref execenv.Ref) error
	// ObserveRead subscribes to the next blocked read; required with Revoke.
	ObserveRead func() <-chan struct{}

	// NotApplicable says why the provider lacks each optional capability:
	// MoveHolder and Revoke above, List (Provisioner.List answers rather
	// than ErrUnsupported), HostEnv (a command sees the server process's
	// own environment, as on the user's machine), LoginShell (a Script
	// runs in a login shell, so a profile's PATH is seen), and what a POSIX
	// host has and a Windows one does not: Signals (a stop is TERM, then
	// KILL; Interrupt is INT; a signal death reads as its name), FileModes
	// (chmod's mode bits are kept and reported), Symlinks (ln -s makes a
	// link that FS writes through) and PosixPaths (an absolute path the
	// world's tools print is one FS takes as given).
	NotApplicable contract.NotApplicable
}

var capabilities = []string{"List", "MoveHolder", "Revoke", "HostEnv", "LoginShell",
	"Signals", "FileModes", "Symlinks", "PosixPaths"}

type testCase struct {
	name string
	fn   func(t *testing.T, s Subject)
}

// Run runs every contract case, each against a Subject from newSubject.
func Run(t *testing.T, newSubject func(t *testing.T) Subject) {
	t.Helper()
	var all []testCase
	for _, group := range [][]testCase{worldCases, fsCases, hostCases, processCases, inputCases, faultCases, terminalCases} {
		all = append(all, group...)
	}
	for _, c := range all {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := newSubject(t)
			s.NotApplicable.Known(t, capabilities...)
			c.fn(t, s)
		})
	}
}

// timeout bounds each contract wait, so none may hang a test. A case that
// makes many calls takes a fresh bound per call: one shared by a loop of
// them would bound their sum, which grows with the machine's load.
const timeout = 30 * time.Second

func testCtx(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	t.Cleanup(cancel)
	return ctx
}

func uniq(prefix string) string {
	b := make([]byte, 6)
	rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

// world is an ensured and opened world, destroyed at cleanup.
type world struct {
	ref  execenv.Ref
	key  execenv.WorldKey
	spec execenv.Spec
	w    execenv.World
}

func ensure(t *testing.T, s Subject) world {
	t.Helper()
	key, spec := s.NewWorld(execenv.Label(uniq("l-")))
	return ensureKey(t, s.Driver.Provisioner, key, spec)
}

func ensureKey(t *testing.T, p execenv.Provisioner, key execenv.WorldKey, spec execenv.Spec) world {
	t.Helper()
	ctx := testCtx(t)
	ref, err := p.Ensure(ctx, key, spec)
	if err != nil {
		t.Fatalf("Ensure(%q): %v", key, err)
	}
	t.Cleanup(func() { _ = p.Destroy(context.Background(), ref) }) // best effort; Destroy is idempotent
	return world{ref: ref, key: key, spec: spec, w: open(t, p, ref)}
}

func open(t *testing.T, p execenv.Provisioner, ref execenv.Ref) execenv.World {
	t.Helper()
	w, err := p.Open(testCtx(t), ref)
	if err != nil {
		t.Fatalf("Open(%v): %v", ref, err)
	}
	return w
}

func wantErr(t *testing.T, what string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("%s: err = %v, want %v", what, err, want)
	}
}

func must(t *testing.T, what string, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}
