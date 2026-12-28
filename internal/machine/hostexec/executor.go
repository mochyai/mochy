//go:build darwin || linux || windows

package hostexec

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"sort"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/machine/app/localroot"
	"github.com/mochyai/mochy/internal/machine/proto"
)

// Config sets up an Executor.
type Config struct {
	// Dir is the state directory: world records and process output live
	// here, never in a world root. It is created when missing.
	Dir string
	// BootID names this host boot; empty reads it from the OS. A process
	// record of another boot cannot be running any more.
	BootID string
	// Root is the working directory of a world ensured without a root of
	// its own; empty makes such an Ensure invalid.
	Root string
	// Shell runs a request's Script with -c; empty discovers the
	// user's default shell once, at New.
	Shell string
	// Env is the user environment every command starts from; nil is this
	// process's own, read at each command. A host that holds secrets of
	// its own in its environment passes it without them.
	Env []string
	// Log hears what the host's user should see in its log; nil is slog's
	// default.
	Log *slog.Logger
	// LogCalls logs each call but the output polls to Log, a refused or
	// failed one as a warning: a host whose own screen does not show the
	// agent's calls still leaves its owner a record of what ran on it.
	LogCalls bool
	// HTTP sends relayed model requests; nil is the environment's proxy
	// settings over the default transport.
	HTTP http.RoundTripper
	// Clock stamps relay transport timings; nil uses the wall clock.
	Clock kernel.Clock
	// ManagedRoot, when non-nil, enforces one-time CallID->PermitID fencing
	// for mutations overlapping the managed directory (refusing rename/put).
	ManagedRoot *localroot.Root
}

// Sender delivers one chunk on the attached connection. It is called with
// the Executor's lock held, so it must not block or call back into the
// Executor.
type Sender func(proto.Chunk)

// Executor runs calls for one host. A call is deduped on its ID; its body is
// kept until acked and resent to the next attached connection.
type Executor struct {
	previews    previewSockets
	dir         string
	boot        string
	root        string
	shell       string
	env         []string
	log         *slog.Logger
	http        http.RoundTripper
	clock       kernel.Clock
	managedRoot *localroot.Root
	// logCalls is Config.LogCalls.
	logCalls bool
	ctx      context.Context
	stop     context.CancelFunc

	mu      sync.Mutex
	epoch   int64
	version proto.Version
	send    Sender
	calls   map[string]*call
	relays  int // relay calls holding a slot
	closed  bool

	wmu sync.RWMutex // world lifecycle against claims
	pmu sync.Mutex   // claims, live supervision and lost judgement
	fmu sync.Mutex   // guarded file replacement
	imu sync.Mutex   // one input frame at a time on a terminal's fifo
	cmu sync.Mutex
	// changed is closed and replaced whenever process state may have moved.
	changed      chan struct{}
	live         map[string]*live
	afterGetOpen func(path string) // test seam invoked between openRegular and readLarge in getFiles
}

type call struct {
	id        string
	cancel    context.CancelFunc
	next      int64
	unacked   []proto.Chunk
	cancelled bool
	dropped   bool
	doneAt    time.Time
	// relay is set while the call holds one of the maxRelays slots.
	relay bool
	// room is closed when an ack frees unacked bytes for a relay.
	room chan struct{}
	// log is what the call's log line says; zero when it is not logged.
	log callLog
}

// New opens the state directory.
func New(cfg Config) (*Executor, error) {
	if cfg.Dir == "" {
		return nil, errors.New("hostexec: state directory required")
	}
	if err := os.MkdirAll(cfg.Dir, 0o700); err != nil {
		return nil, err
	}
	boot := cfg.BootID
	if boot == "" {
		var err error
		if boot, err = bootID(); err != nil {
			return nil, fmt.Errorf("hostexec: boot id: %w", err)
		}
	}
	shell := cfg.Shell
	if shell == "" {
		shell = DiscoverShell()
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.HTTP == nil {
		cfg.HTTP = relayTransport()
	}
	if cfg.Clock == nil {
		cfg.Clock = wallclock.Clock{}
	}
	ctx, stop := context.WithCancel(context.Background())
	return &Executor{
		dir: cfg.Dir, boot: boot, root: cfg.Root, shell: shell, env: cfg.Env, log: cfg.Log, http: cfg.HTTP, clock: cfg.Clock, managedRoot: cfg.ManagedRoot, logCalls: cfg.LogCalls, ctx: ctx, stop: stop,
		calls: map[string]*call{}, changed: make(chan struct{}), live: map[string]*live{},
	}, nil
}

// Close stops taking calls and stops supervising. Processes keep running;
// an Executor opened later on the same directory reports those that end
// unsupervised as Lost.
func (e *Executor) Close() {
	defer e.previews.closeAll(true)
	e.mu.Lock()
	e.closed, e.send = true, nil
	e.stop()
	e.mu.Unlock()
}

// Attach makes send the connection of epoch under the negotiated protocol
// version and resends every unacked chunk on it, in seq order per call.
func (e *Executor) Attach(epoch int64, version proto.Version, send Sender) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return
	}
	e.epoch, e.version, e.send = epoch, version, send
	ids := make([]string, 0, len(e.calls))
	for id := range e.calls {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		for _, ch := range e.calls[id].unacked {
			ch.Epoch = epoch
			send(ch)
		}
	}
}

// Detach drops the connection of epoch; a newer one stays attached.
func (e *Executor) Detach(epoch int64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.epoch == epoch {
		e.previews.closeAll(false)
		e.send = nil
	}
}
