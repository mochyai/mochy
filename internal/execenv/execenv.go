// Package execenv defines the execution-world seam: an isolated place that
// can read and write files and start processes (a docker container, an
// approved mount on a user's machine, a scratch directory).
//
// Provisioner is the single owner of a provider's world lifecycle; World is
// an opened world that any process may borrow. Every provider implements
// Provisioner directly with exactly these signatures, and a consumer port
// copies a subset of its methods verbatim. Providers must pass the contract
// suite in execenv/execenvtest.
//
// The contract reports raw facts only: it has no timeouts, no background
// classification, no retries and no lease fencing. Side-effect dedup rests on
// StartKey alone.
package execenv

import (
	"context"
	"errors"
	"io"

	"github.com/mochyai/mochy/internal/kernel"
)

// Provisioner manages the worlds of one provider. All methods are safe for
// concurrent use and may be called from any process.
type Provisioner interface {
	// Ensure creates or returns the world for key idempotently; concurrent
	// and cross-process calls converge on one Ref. It returns ErrNotFound when
	// spec.Owner does not own the resource key points at.
	Ensure(ctx context.Context, key WorldKey, spec Spec) (Ref, error)
	// Inspect reports raw status. A missing world or a stale incarnation
	// returns ErrNotFound.
	Inspect(ctx context.Context, ref Ref) (Status, error)
	List(ctx context.Context, label Label) ([]Ref, error)
	// Destroy releases idempotently: it terminates every process the world
	// started and reclaims what the provider created. With RootOwned=false it
	// never deletes the root's content. After it, Open(ref) returns ErrNotFound.
	Destroy(ctx context.Context, ref Ref) error
	// Open opens an existing world and never creates one. It works from any
	// process and after restarts.
	Open(ctx context.Context, ref Ref) (World, error)
	AttachTerminal(ctx context.Context, ref Ref, t TermSpec) (Terminal, error)
}

// WorldKey is the caller's idempotency key for Ensure.
type WorldKey string

// Label is an opaque tag set at creation; the caller encodes its scope (owner
// included) in it and reconciles orphans with List.
type Label string

// Spec is the only place the owner enters the contract.
type Spec struct {
	Owner          kernel.OwnerID
	Label          Label
	Image          string // docker
	Root           string // machine working directory
	ContainerName  string // opaque container name persisted before creation
	Profile        string // named resource profile ("default" | "heavy")
	CapabilityTier string // capability tier ("standard" | "elevated")
	Persistent     bool   // persistent world (non-destructive heal when VolumeName != "")
	VolumeName     string // named volume mounted at HomeDir
	HomeDir        string // probed $HOME inside container
	MachineID      string // stable 32-hex /etc/machine-id
	MacAddress     string // stable locally administered MAC address
	NetworkMode    string // managed bridge, "none", or legacy network
	StartupCmd     string // optional command run on start/wake
	MemoryBytes    int64
	NanoCPUs       int64
	ShmSize        int64
	PidsLimit      int64
	Init           bool
}

// Ref is the only persisted environment reference. Handle is encoded by the
// provider and carries the incarnation; a stale incarnation is ErrNotFound.
type Ref struct{ Provider, Handle string }

// Status is the raw state of a world. RootOwned reports whether the provider
// created the root (and so may delete its content).
type Status struct{ Alive, RootOwned bool }

// TermSpec starts an interactive PTY session. Argv is not interpreted by a
// shell; Env is added to the world's environment as Cmd.Env is.
type TermSpec struct {
	Argv       []string
	Env        []string
	Rows, Cols uint16
}

// Terminal is a live PTY byte stream; it is neither persisted nor resumable.
// Read returns io.EOF once the session ends; Close ends the session.
type Terminal interface {
	io.ReadWriteCloser
	Resize(ctx context.Context, rows, cols uint16) error
	// Waiter returns the optional exit-status waiter for this terminal, or nil
	// when the provider does not report shell exit codes.
	Waiter() TerminalWaiter
}

var (
	// ErrNotFound: the world, incarnation or key permanently does not exist
	// (destroyed, released, machine revoked, owner mismatch).
	ErrNotFound = errors.New("execenv: not found")
	// ErrUnavailable: temporarily impossible, retryable (offline past grace,
	// daemon down, file in use).
	ErrUnavailable = errors.New("execenv: unavailable")
	// ErrOffline comes with ErrUnavailable when a world's host is offline past
	// its reconnect grace, so the operation was never sent and had no effect.
	// Optional: only providers that distinguish a confirmed offline host
	// return it.
	ErrOffline = errors.New("execenv: offline")
	// ErrVersionConflict: a Guard did not hold.
	ErrVersionConflict = errors.New("execenv: version conflict")
	// ErrOutsideRoot: a path normalizes outside the root of a world that
	// confines paths (scratch).
	ErrOutsideRoot = errors.New("execenv: outside root")
	// ErrUnsupported: the world does not declare the capability.
	ErrUnsupported = errors.New("execenv: unsupported")
	// ErrStdinClosed: input to a process that has no terminal.
	ErrStdinClosed = errors.New("execenv: stdin closed")
	// ErrDeferred comes with ErrUnavailable from a Kill or Release the world
	// could not take now: the provider kept it and releases the key once the
	// world is reachable again, so the caller need not retry.
	ErrDeferred = errors.New("execenv: deferred until reachable")
)
