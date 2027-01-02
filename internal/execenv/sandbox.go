package execenv

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
)

// The optional capabilities of a sandbox provider, beyond Provisioner: the
// user's own view of the worlds (their list and details, the file browser
// and the terminal's exit). Consumers read explicit fields on Driver,
// World.Browser(ctx), or Terminal.Waiter() (nil means unsupported); runtime
// type assertions on execenv interfaces are forbidden.

// Description is one world as the user's environment list shows it.
type Description struct {
	Ref   Ref
	Owner kernel.OwnerID
	Label Label
	// Key is the WorldKey Ensure made the world for; empty when the world
	// was not made by Ensure.
	Key   WorldKey
	Image string
	// State is the provider's raw state word (running, exited, created).
	State       string
	Status      string
	NanoCPUs    int64
	MemoryBytes int64
	WorkDir     string
	Network     string
	Runtime     string
	Created     time.Time
}

// Inventory lists and describes the worlds a provider holds. Describe
// takes a Ref whose Handle may be a unique prefix of the provider's, and
// returns ErrNotFound as Inspect does; the Description carries the full
// Ref.
type Inventory interface {
	Describe(ctx context.Context, ref Ref) (Description, error)
	Owned(ctx context.Context, owner kernel.OwnerID) ([]Description, error)
}

// BrowseEntry is one node the file browser shows: a directory or a regular
// file, symbolic links resolved.
type BrowseEntry struct {
	Name, Path       string
	IsDir, IsRegular bool
	Size             int64
	ModTime          time.Time
}

// BrowseFile is an open regular file; the caller closes it.
type BrowseFile struct {
	io.ReadCloser
	Entry BrowseEntry
}

// Browser is the user's file browser on a world, apart from the agent's
// FS: paths are absolute, the kernel's virtual file systems are refused,
// and symbolic links are resolved one segment at a time. ListFiles reads
// at most scanLimit children and reports whether there were more.
// OpenFileRange opens a regular file starting at offset for at most length
// bytes (length < 0 reads through EOF).
type Browser interface {
	ListFiles(ctx context.Context, path string, scanLimit int) ([]BrowseEntry, bool, error)
	OpenFile(ctx context.Context, path string) (BrowseFile, error)
	OpenFileRange(ctx context.Context, path string, offset, length int64) (BrowseFile, error)
}

var (
	// ErrPathRefused: the browser does not show the path (not absolute,
	// virtual file system, too many links).
	ErrPathRefused = errors.New("execenv: path refused")
	// ErrNotRegular: the path is not the kind of node the call needs.
	ErrNotRegular = errors.New("execenv: unsupported file node")
	// ErrNoShell: the world has no interactive shell for a terminal; it
	// matches ErrUnsupported too.
	ErrNoShell = fmt.Errorf("%w: no interactive shell", ErrUnsupported)
)

// TerminalWaiter is a Terminal that reports its shell's exit code once Read
// returned io.EOF.
type TerminalWaiter interface {
	Wait(ctx context.Context) (int, error)
}

// Suspender stops a running world gracefully without destroying it or its
// persistent volume, so Ensure can wake it again.
type Suspender interface {
	Stop(ctx context.Context, ref Ref, grace time.Duration) error
}

// VolumeCleaner deletes a persistent named volume once its world is
// permanently reclaimed. Destroy removes only the container so spec upgrades
// and crash recovery preserve the volume across container recreation.
type VolumeCleaner interface {
	DeleteVolume(ctx context.Context, name string) error
}

// Dialer connects to a TCP loopback service inside a world (127.0.0.1,
// falling back to [::1] on connection refused).
type Dialer interface {
	DialLoopback(ctx context.Context, ref Ref, port uint16) (net.Conn, error)
}

// DaemonStatus reports raw facts about a sandbox provider's backing daemon
// so higher layers can bind daemon identity and enforce isolation policy.
type DaemonStatus struct {
	ID                string
	BootTime          time.Time
	Runtimes          []string
	ActiveRuntime     string
	IsolationVerified bool
	StrongIsolation   bool
	IsolationError    string
	// UsesNamedVolumes reports whether persistent worlds rely on named volume
	// mounts (true for Docker) versus native rootfs snapshots (false for E2B).
	UsesNamedVolumes bool
}

// DaemonInfo reports daemon identity, runtimes, and network/runtime isolation
// verification status without touching any database.
type DaemonInfo interface {
	DaemonStatus(ctx context.Context) (DaemonStatus, error)
}
