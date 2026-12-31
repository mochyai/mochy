package app_test

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/sealbox"
	"github.com/mochyai/mochy/internal/machine/app"
	"github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/testkit"
)

var (
	t0      = time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	v1      = domain.ProtocolVersion{Major: 1, Minor: 0}
	support = domain.Supported{Min: v1, Max: v1}
	alice   = kernel.Principal{Owner: "alice", Subject: "alice@example.com"}
	allCaps = domain.Capabilities{Exec: true, FS: true, Process: true, HTTPRelay: true}
)

const grace = time.Minute

// world is one shared fake database and clock with any number of processes.
type world struct {
	t     *testing.T
	store *memStore
	clock *clock
	sql   *sqlWorld
}

func newWorld(t *testing.T) *world {
	c := &clock{now: t0}
	st := &state{
		machines: map[kernel.MachineID]machineRow{},
		calls:    map[domain.CallID]callRow{}, bodies: map[domain.CallID][]domain.BodyChunk{},
		leases: map[string]leaseRow{}, dead: map[string]bool{}, dbNow: c.Now, pairings: map[domain.PairingID]pairingRow{},
	}
	return &world{t: t, store: &memStore{st: st, bus: newBus()}, clock: c}
}

// process is service name with the default config.
func (w *world) process(name string) *app.Service { return w.service(name, nil) }

// service is a Service of the world on its engine, changed by change. In
// memory name is the process whose liveness row w.kill expires; on SQL each
// service has a connection of its own and name tells nothing.
func (w *world) service(name string, change func(*app.Config)) *app.Service {
	w.t.Helper()
	cfg := app.Config{Sealer: testSealBox(w.t), Clock: w.clock, Supported: support, Grace: grace}
	if w.sql != nil {
		w.sql.wire(&cfg)
	} else {
		tx := procAtomic{s: w.store, proc: name}
		cfg.Tx, cfg.Bind, cfg.Reader, cfg.Wakeups, cfg.Holds = tx, tx.bind, lockedReader{w.store}, w.store.bus, holds{}
	}
	if change != nil {
		change(&cfg)
	}
	s, err := app.New(cfg)
	if err != nil {
		w.t.Fatal(err)
	}
	if w.sql != nil {
		w.t.Cleanup(func() {
			if err := s.Drain(context.Background()); err != nil {
				w.t.Error(err)
			}
		})
	}
	return s
}

// holds is a Hold that never ends on its own: no process here stops itself.
type holds struct{}

func testSealBox(t *testing.T) *sealbox.Box {
	t.Helper()
	b, err := sealbox.New(bytes.Repeat([]byte{0x5a}, sealbox.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (holds) Hold(ctx context.Context, _ string) (context.Context, func()) { return ctx, func() {} }

// kill makes process p's liveness row expire: the keys it holds lapse.
func (w *world) kill(p string) {
	w.store.mu.Lock()
	defer w.store.mu.Unlock()
	w.store.st.dead[string(p)] = true
}

// local registers alice's desktop host and returns its ID.
func (w *world) local(s *app.Service) kernel.MachineID {
	w.t.Helper()
	id, err := s.RegisterLocal(context.Background(), "alice", "install1", domain.Metadata{Hostname: "mac"})
	if err != nil {
		w.t.Fatal(err)
	}
	return id
}

// connect connects id over inproc to s and dispatches what was queued.
func (w *world) connect(s *app.Service, id kernel.MachineID, c *conn) domain.Epoch {
	w.t.Helper()
	ctx := context.Background()
	e, err := s.Connect(ctx, c, domain.TransportInproc, domain.Nonce{}, domain.HelloFrame{Machine: id, Version: v1, Capabilities: allCaps}, nil)
	if err != nil {
		w.t.Fatal(err)
	}
	if err := s.DispatchQueued(ctx, id); err != nil {
		w.t.Fatal(err)
	}
	return e
}

// hold runs KeepHolding for the connection of e, as the entry does: hints
// on the machine topic reach s until the connection ends or the test does.
func (w *world) hold(s *app.Service, id kernel.MachineID, e domain.Epoch) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = s.KeepHolding(ctx, id, e) }()
	w.t.Cleanup(func() { cancel(); <-done })
}

// queued waits until the call row of id is stored.
func (w *world) queued(id domain.CallID) {
	w.t.Helper()
	testkit.Eventually(w.t, "call stored", testkit.Patience, func() bool {
		_, _, err := w.reader().GetCall(w.t.Context(), id)
		return err == nil
	})
}

// emits counts the committed hints on topic.
func (w *world) emits(topic string) int {
	w.store.mu.Lock()
	defer w.store.mu.Unlock()
	n := 0
	for _, t := range w.store.emitted {
		if t == topic {
			n++
		}
	}
	return n
}

func (w *world) call(id domain.CallID) *domain.Call {
	w.t.Helper()
	c, _, err := w.reader().GetCall(context.Background(), id)
	if err != nil {
		w.t.Fatal(err)
	}
	return c
}

func (w *world) appends() int {
	if w.sql != nil {
		return w.sql.bodyCount()
	}
	w.store.mu.Lock()
	defer w.store.mu.Unlock()
	return w.store.st.appends
}

// collect drains an Invoke stream; it stops at the first error.
func collect(seq func(func(domain.BodyChunk, error) bool)) (data string, end *domain.Outcome, err error) {
	for ch, e := range seq {
		if e != nil {
			return data, end, e
		}
		data += string(ch.Data)
		end = ch.End
	}
	return data, end, nil
}

func frame(id kernel.MachineID, e domain.Epoch, call domain.CallID, seq kernel.Seq, data string, end *domain.Outcome) domain.Frame {
	return domain.Frame{From: id, Epoch: e, CallID: call, Seq: seq, Data: []byte(data), End: end}
}

func completed() *domain.Outcome { o := domain.Completed(); return &o }

func (w *world) reader() app.Reader {
	if w.sql != nil {
		return w.sql.read
	}
	return lockedReader{w.store}
}

func (w *world) fenceCaller() {
	w.t.Helper()
	if w.sql != nil {
		w.sql.tx(func(tx app.Tx) error { return tx.FenceLease(relayCaller.Key) })
		return
	}
	w.store.mu.Lock()
	delete(w.store.st.leases, relayCaller.Key)
	w.store.mu.Unlock()
}
