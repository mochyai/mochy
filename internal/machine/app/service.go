package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/sealbox"
	"github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/store"
)

// Config wires a Service. Grace defaults when zero.
type Config struct {
	Tx      store.Transactor
	Bind    Binder
	Reader  Reader
	Wakeups Wakeups
	Sealer  *sealbox.Box
	Holds   Holds
	Clock   kernel.Clock
	// Supported is the protocol range; the holder key's holder is the
	// store's process identity.
	Supported domain.Supported
	// Grace is how long calls wait for a disconnected daemon to return;
	// zero is DefaultGrace (GraceOf turns a configured value into one).
	Grace time.Duration
	// StartupWait is how long after New a call to a machine that is not
	// connected waits for its daemon to dial back: daemons of the previous
	// process are still reconnecting. Zero does not wait; a deployment that
	// serves machines passes DefaultStartupWait.
	StartupWait time.Duration
	Pairing     PairingConfig
}

const (
	// DefaultGrace is how long calls wait for a dropped daemon when the
	// deployment does not say (the old machines.pending_grace_seconds).
	DefaultGrace = 120 * time.Second
	// DefaultStartupWait is the client's longest reconnect backoff: within
	// it of a start, a call waits for a machine to dial back.
	DefaultStartupWait = 30 * time.Second
)

// GraceOf is the Config.Grace for a deployment's configured value: nil is
// DefaultGrace, and a configured zero means calls fail at once, which Grace
// cannot say (its zero is the default), so it is the shortest wait there is.
func GraceOf(configured *time.Duration) time.Duration {
	if configured == nil {
		return DefaultGrace
	}
	return max(*configured, time.Nanosecond)
}

// Service runs the machine use cases for one process. Its Connections
// table holds the daemon connections this process owns.
type Service struct {
	tx      store.Transactor
	db      store.DB
	bind    Binder
	read    Reader
	wake    Wakeups
	sealer  *sealbox.Box
	holds   Holds
	clock   kernel.Clock
	support domain.Supported
	grace   time.Duration
	conns   *Connections
	pair    pairing
	// startupUntil is when calls stop waiting for an offline machine.
	startupUntil time.Time
}

func New(cfg Config) (*Service, error) {
	if cfg.Tx == nil || cfg.Bind == nil || cfg.Reader == nil || cfg.Wakeups == nil || cfg.Sealer == nil || cfg.Holds == nil || cfg.Clock == nil {
		return nil, fmt.Errorf("%w: missing port", domain.ErrInvalid)
	}
	if cfg.Supported.Max.Major == 0 || cfg.Supported.Max.Major != cfg.Supported.Min.Major {
		return nil, fmt.Errorf("%w: supported range", domain.ErrInvalid)
	}
	if cfg.Grace == 0 {
		cfg.Grace = DefaultGrace
	}
	var db store.DB
	if d, ok := cfg.Tx.(store.DB); ok {
		db = d
	}
	return &Service{
		tx: cfg.Tx, db: db, bind: cfg.Bind, read: cfg.Reader, wake: cfg.Wakeups, sealer: cfg.Sealer, holds: cfg.Holds, clock: cfg.Clock,
		support: cfg.Supported, grace: cfg.Grace,
		conns: newConnections(), pair: newPairing(cfg.Pairing, cfg.Clock),
		startupUntil: cfg.Clock.Now().Add(cfg.StartupWait),
	}, nil
}

// Connections returns this process's table of held connections.
func (s *Service) Connections() *Connections { return s.conns }

// view reads m's holder key and judges the connection with domain.View.
// The key has no expiry (D-r2-1): it is connected while its holder process
// lives. r must read the snapshot m was read on (a Tx, or one Snapshot):
// a connect committed between the two reads would pair the row from before
// its hello with the key it took.
func (s *Service) view(ctx context.Context, r Reader, m *domain.Machine) (domain.Holding, domain.HolderView, error) {
	h, err := r.Holding(ctx, m.ID())
	if err != nil {
		return domain.Holding{}, domain.HolderView{}, err
	}
	return h, domain.View(m, h, s.grace, s.clock.Now()), nil
}

// viewOf reads machine id and judges its connection on one snapshot.
func (s *Service) viewOf(ctx context.Context, r Reader, id kernel.MachineID) (m *domain.Machine, hv domain.HolderView, err error) {
	err = r.Snapshot(ctx, func(r Reader) error {
		if m, _, err = r.GetMachine(ctx, id); err != nil {
			return err
		}
		_, hv, err = s.view(ctx, r, m)
		return err
	})
	return m, hv, err
}

// heldHere reports whether this process holds id's connection at epoch.
func (s *Service) heldHere(id kernel.MachineID, epoch domain.Epoch) bool {
	_, cur, ok := s.conns.Get(id)
	return ok && cur == epoch
}

// owned reads a machine and checks it belongs to owner.
func (s *Service) owned(ctx context.Context, r Reader, owner kernel.OwnerID, id kernel.MachineID) (*domain.Machine, int64, error) {
	m, ver, err := r.GetMachine(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return nil, 0, domain.ErrNotOwner
	}
	if err != nil {
		return nil, 0, err
	}
	if err := m.CheckOwner(owner); err != nil {
		return nil, 0, err
	}
	return m, ver, nil
}

// leaseRef is the holder lease a connection of epoch holds.
func leaseRef(id kernel.MachineID, epoch domain.Epoch) kernel.LeaseRef {
	return kernel.LeaseRef{Key: domain.LeaseKey(id), Gen: int64(epoch)}
}

// do runs fn as one commit on the Tx bound to it; an Emit that failed to
// register rolls it back.
func (s *Service) do(ctx context.Context, fn func(tx Tx) error) error {
	return s.doWithStore(ctx, func(t Tx, _ store.Tx) error { return fn(t) })
}

func (s *Service) doWithStore(ctx context.Context, fn func(Tx, store.Tx) error) error {
	return s.tx.InTx(ctx, func(_ context.Context, stx store.Tx) error {
		t := s.bind(stx)
		if err := fn(t, stx); err != nil {
			return err
		}
		return t.Err()
	})
}
