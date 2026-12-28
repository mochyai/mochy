package pg

import (
	"context"
	stdsql "database/sql"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

const (
	// maxPending bounds the Hints waiting for the next flush; beyond it the
	// queue sends one Resync in place of the Hints it drops.
	maxPending = 4096
	// maxNotify is PG's NOTIFY payload limit, less a margin.
	maxNotify  = 7900
	maxBackoff = 2 * time.Second
	// closeFlush bounds Close's last send of what is still queued.
	closeFlush = time.Second
)

// bus is the PG HintBus of one instance. Publish delivers to this process
// at once and queues the Hint; a sender sends each flush interval's
// distinct Hints in one pg_notify statement on the pool, never inside a
// business Tx. One dedicated connection LISTENs, drops this bus's own
// messages and sends every subscriber a Resync after reconnecting.
type bus struct {
	local   *fanout
	pool    *stdsql.DB
	listen  *pgx.ConnConfig
	channel string
	source  string
	flush   time.Duration

	mu      sync.Mutex
	pending map[[2]string]bool
	order   []store.Hint
	kick    chan struct{}

	cancel context.CancelFunc
	wg     sync.WaitGroup
	once   sync.Once
}

// wire is one Hint on the channel.
type wire struct {
	Src     string `json:"s"`
	Topic   string `json:"t"`
	Payload []byte `json:"p,omitempty"`
}

// startBus returns once the first LISTEN is in place, so no Hint committed
// after Open is missed.
func startBus(ctx context.Context, pool *stdsql.DB, listen *pgx.ConnConfig, channel string, flush time.Duration) (*bus, error) {
	runCtx, cancel := context.WithCancel(context.Background())
	b := &bus{
		local: newFanout(), pool: pool, listen: listen, channel: channel, source: kernel.RandomHex(8),
		flush: flush, pending: map[[2]string]bool{}, kick: make(chan struct{}, 1), cancel: cancel,
	}
	ready := make(chan error, 1)
	b.wg.Add(2)
	go b.sendLoop(runCtx)
	go b.listenLoop(runCtx, ready)
	select {
	case err := <-ready:
		if err != nil {
			_ = b.Close()
			return nil, err
		}
	case <-ctx.Done():
		_ = b.Close()
		return nil, ctx.Err()
	}
	return b, nil
}

func (b *bus) Publish(hs []store.Hint) {
	b.local.deliver(hs...)
	b.queue(hs)
}

// queue adds hs to the next send and kicks the sender.
func (b *bus) queue(hs []store.Hint) {
	b.mu.Lock()
	for _, h := range hs {
		if len(b.order) >= maxPending {
			h = store.Hint{Topic: store.ResyncTopic}
		}
		k := [2]string{h.Topic, string(h.Payload)}
		if b.pending[k] {
			continue
		}
		b.pending[k] = true
		b.order = append(b.order, h)
	}
	b.mu.Unlock()
	select {
	case b.kick <- struct{}{}:
	default:
	}
}

func (b *bus) Subscribe(ctx context.Context, topics ...string) <-chan store.Hint {
	return b.local.subscribe(ctx, topics)
}

// Resync tells this process's subscribers only.
func (b *bus) Resync() { b.local.deliver(store.Hint{Topic: store.ResyncTopic}) }

// Close stops the loops, then sends what is still queued (Retire's Hint,
// the last ends' ready Hints) once on its own bounded ctx: peers must not
// wait a renewal period for them (D-r2-9).
func (b *bus) Close() error {
	b.once.Do(func() {
		b.cancel()
		b.wg.Wait()
		if hs := b.take(); len(hs) > 0 {
			ctx, cancel := context.WithTimeout(context.Background(), closeFlush)
			if err := b.send(ctx, hs); err != nil {
				slog.Warn("store/pg: hints lost at close", "count", len(hs), "err", err)
			}
			cancel()
		}
		b.local.close()
	})
	return nil
}

func (b *bus) take() []store.Hint {
	b.mu.Lock()
	defer b.mu.Unlock()
	hs := b.order
	b.order, b.pending = nil, map[[2]string]bool{}
	return hs
}

// sendLoop sends at most once per flush interval; Hints published in
// between coalesce into the next send. A failed send queues its Hints again
// and backs off: no reader polls, so a live sender must not lose them.
func (b *bus) sendLoop(ctx context.Context) {
	defer b.wg.Done()
	wait := b.flush
	for {
		select {
		case <-ctx.Done():
			return
		case <-b.kick:
		}
		if hs := b.take(); len(hs) > 0 {
			if err := b.send(ctx, hs); err != nil {
				if ctx.Err() == nil {
					slog.Warn("store/pg: hint send failed; retrying", "err", err)
				}
				b.queue(hs)
				wait = min(max(2*wait, 50*time.Millisecond), maxBackoff)
			} else {
				wait = b.flush
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func (b *bus) send(ctx context.Context, hs []store.Hint) error {
	msgs := make([]string, 0, len(hs))
	for _, h := range hs {
		m, _ := json.Marshal(wire{Src: b.source, Topic: h.Topic, Payload: h.Payload}) // plain fields always marshal
		if len(m) > maxNotify {
			slog.Warn("store/pg: hint dropped, topic too long for NOTIFY", "topic_bytes", len(h.Topic))
			continue
		}
		msgs = append(msgs, string(m))
	}
	arr, _ := json.Marshal(msgs) // []string always marshals
	_, err := b.pool.ExecContext(ctx,
		"SELECT pg_notify($1, m) FROM jsonb_array_elements_text(CAST($2 AS jsonb)) AS m", b.channel, string(arr))
	return err
}

// listenLoop keeps one LISTEN connection. The first attempt reports to
// ready; after that every reconnect is followed by a Resync.
func (b *bus) listenLoop(ctx context.Context, ready chan<- error) {
	defer b.wg.Done()
	first, backoff := true, 50*time.Millisecond
	for ctx.Err() == nil {
		conn, err := b.connect(ctx)
		if err != nil {
			if first {
				ready <- err
				return
			}
			slog.Warn("store/pg: hint listener reconnecting", "err", err)
			select {
			case <-ctx.Done():
			case <-time.After(backoff):
			}
			backoff = min(2*backoff, maxBackoff)
			continue
		}
		if first {
			ready <- nil
			first = false
		} else {
			b.local.deliver(store.Hint{Topic: store.ResyncTopic})
		}
		backoff = 50 * time.Millisecond
		b.receive(ctx, conn)
		_ = conn.Close(context.Background())
	}
}

func (b *bus) connect(ctx context.Context) (*pgx.Conn, error) {
	conn, err := pgx.ConnectConfig(ctx, b.listen)
	if err != nil {
		return nil, err
	}
	if _, err := conn.Exec(ctx, "LISTEN "+pgx.Identifier{b.channel}.Sanitize()); err != nil {
		_ = conn.Close(context.Background())
		return nil, err
	}
	return conn, nil
}

// receive returns when the connection fails or ctx ends.
func (b *bus) receive(ctx context.Context, conn *pgx.Conn) {
	for {
		n, err := conn.WaitForNotification(ctx)
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("store/pg: hint listener lost its connection", "err", err)
			}
			return
		}
		var w wire
		if json.Unmarshal([]byte(n.Payload), &w) != nil || w.Src == b.source {
			continue
		}
		b.local.deliver(store.Hint{Topic: w.Topic, Payload: w.Payload})
	}
}
