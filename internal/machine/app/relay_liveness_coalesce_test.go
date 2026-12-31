package app_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/app"
	machinesql "github.com/mochyai/mochy/internal/machine/data/sql"
	"github.com/mochyai/mochy/internal/machine/domain"
	relayapp "github.com/mochyai/mochy/internal/relay/app"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit"
)

// advanceCoalesceWindow waits until the log coalescer arms its 15ms timer on c
// and advances c to that exact instant, without touching longer resync/deadline
// timers.
func advanceCoalesceWindow(t *testing.T, c *clock) {
	t.Helper()
	var target time.Time
	testkit.Eventually(t, "coalescer window timer armed", testkit.Patience, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		cutoff := c.now.Add(50 * time.Millisecond)
		for _, tm := range c.timers {
			if !tm.done && !tm.at.After(cutoff) {
				target = tm.at
				return true
			}
		}
		return false
	})
	c.Set(target)
}

// holdDisposableCaller acquires a caller lease whose holder process can be
// crashed (!Live) independently of the holder service's DB connection.
func holdDisposableCaller(t *testing.T, w *world, key string) (ref kernel.LeaseRef, crash func()) {
	t.Helper()
	if w.sql != nil {
		callerDB := w.sql.open(t)
		_, done := callerDB.Process().Hold(t.Context(), key)
		t.Cleanup(done)
		if err := callerDB.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
			var err error
			ref, err = callerDB.Leases().Acquire(tx, key, store.Steal())
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return ref, func() {
			if err := callerDB.Process().Retire(t.Context()); err != nil {
				t.Fatalf("retire caller process: %v", err)
			}
		}
	}
	proc := "caller-" + key
	w.store.mu.Lock()
	l := w.store.st.leases[key]
	l.gen++
	l.holder = proc
	w.store.st.leases[key] = l
	ref = kernel.LeaseRef{Key: key, Gen: l.gen}
	w.store.mu.Unlock()
	return ref, func() { w.kill(proc) }
}

// (a) A Queued call whose Caller lease was taken over (Gen changed) or whose
// requesting process crashed (!Live) before dispatchOne must be aborted in
// storage as CancelCallerLost without ever sending the call to the daemon.
func TestDispatchOneAbortsDeadOrTakenOverCallerWithoutSending(t *testing.T) {
	t.Run("taken over before dispatch", func(t *testing.T) {
		onEngines(t, func(t *testing.T, w *world) {
			a, b := w.process("holder"), w.process("caller")
			id := w.local(a)
			c1 := &conn{}
			e1 := w.connect(a, id, c1)
			if err := a.Disconnect(t.Context(), id, e1); err != nil {
				t.Fatal(err)
			}
			holdRelayCaller(w)
			req := app.InvokeRequest{
				Owner: "alice", Machine: id, CallID: "c-disp-takeover",
				Op: domain.Op{Kind: domain.OpHTTPRelay}, Caller: relayCaller, Deadline: t0.Add(time.Minute),
			}
			res := invokeAsync(b, req)
			w.queued(req.CallID)

			// Take over caller lease (Gen moves) before daemon reconnects.
			if w.sql != nil {
				w.sql.tx(func(tx app.Tx) error {
					_, err := tx.AcquireLease(relayCaller.Key)
					return err
				})
			} else {
				w.store.mu.Lock()
				l := w.store.st.leases[relayCaller.Key]
				l.gen++
				w.store.st.leases[relayCaller.Key] = l
				w.store.mu.Unlock()
			}

			c2 := &conn{}
			w.connect(a, id, c2)
			if calls, _, _, _ := c2.snapshot(); len(calls) != 0 {
				t.Fatalf("daemon received %d calls after caller takeover, want 0", len(calls))
			}
			if got := <-res; got.err != nil || got.end == nil || *got.end != domain.Cancelled(domain.CancelCallerLost) {
				t.Fatalf("invoke result = %+v, want CancelCallerLost", got)
			}
			if call := w.call(req.CallID); !call.Ended() || call.WasDispatched() || call.Outcome() != domain.Cancelled(domain.CancelCallerLost) {
				t.Fatalf("call = %+v, want Ended/!Dispatched/CancelCallerLost", call.Snapshot())
			}
		})
	})

	t.Run("crashed caller process before dispatch", func(t *testing.T) {
		run := func(t *testing.T, w *world) {
			a, b := w.process("holder"), w.process("caller")
			id := w.local(a)
			c1 := &conn{}
			e1 := w.connect(a, id, c1)
			if err := a.Disconnect(t.Context(), id, e1); err != nil {
				t.Fatal(err)
			}
			callerRef, crashCaller := holdDisposableCaller(t, w, "egress:req:disp-crash")
			req := app.InvokeRequest{
				Owner: "alice", Machine: id, CallID: "c-disp-crash",
				Op: domain.Op{Kind: domain.OpHTTPRelay}, Caller: callerRef, Deadline: t0.Add(time.Minute),
			}
			res := invokeAsync(b, req)
			w.queued(req.CallID)

			// Caller process crashes (!Live) while Gen stays unchanged.
			crashCaller()

			c2 := &conn{}
			w.connect(a, id, c2)
			if calls, _, _, _ := c2.snapshot(); len(calls) != 0 {
				t.Fatalf("daemon received %d calls after caller crash, want 0", len(calls))
			}
			if got := <-res; got.err != nil || got.end == nil || *got.end != domain.Cancelled(domain.CancelCallerLost) {
				t.Fatalf("invoke result = %+v, want CancelCallerLost", got)
			}
			if call := w.call(req.CallID); !call.Ended() || call.WasDispatched() || call.Outcome() != domain.Cancelled(domain.CancelCallerLost) {
				t.Fatalf("call = %+v, want Ended/!Dispatched/CancelCallerLost", call.Snapshot())
			}
		}
		t.Run("mem", func(t *testing.T) { run(t, newWorld(t)) })
		t.Run("pg", func(t *testing.T) { run(t, pgWorld(t)) })
	})
}

// (b) When a caller process crashes (!Live) during the silent TTFT period after
// dispatch (before any response frames arrive), OnMachineHint detects the dead
// caller via DeadCallers, aborts the call as CancelCallerLost, and sends a
// cancel frame to the daemon.
func TestOnMachineHintAbortsDispatchedCallWhenCallerCrashesDuringSilentPeriod(t *testing.T) {
	run := func(t *testing.T, w *world) {
		a, b := w.process("holder"), w.process("caller")
		id := w.local(a)
		c := &conn{}
		epoch := w.connect(a, id, c)
		w.hold(a, id, epoch)

		callerRef, crashCaller := holdDisposableCaller(t, w, "egress:req:silent-crash")
		req := app.InvokeRequest{
			Owner: "alice", Machine: id, CallID: "c-silent-crash",
			Op: domain.Op{Kind: domain.OpHTTPRelay}, Caller: callerRef, Deadline: t0.Add(time.Minute),
		}
		res := invokeAsync(b, req)
		waitSent(t, c, 1)

		// No frames sent yet (silent TTFT period). Caller process crashes (!Live).
		crashCaller()

		if err := a.OnMachineHint(t.Context(), id, epoch); err != nil {
			t.Fatalf("OnMachineHint: %v", err)
		}

		if got := <-res; got.err != nil || got.end == nil || *got.end != domain.Cancelled(domain.CancelCallerLost) {
			t.Fatalf("invoke result = %+v, want CancelCallerLost", got)
		}
		if call := w.call(req.CallID); !call.Ended() || call.Outcome() != domain.Cancelled(domain.CancelCallerLost) {
			t.Fatalf("call = %+v, want Ended CancelCallerLost", call.Snapshot())
		}
		_, cancels, _, _ := c.snapshot()
		if len(cancels) != 1 || cancels[0] != req.CallID {
			t.Fatalf("cancels = %v, want [%s]", cancels, req.CallID)
		}
	}
	t.Run("mem", func(t *testing.T) { run(t, newWorld(t)) })
	t.Run("pg", func(t *testing.T) { run(t, pgWorld(t)) })
}

type recordingAppendTx struct {
	app.Tx
	onAppend func(chunks []domain.BodyChunk) error
}

func (tx recordingAppendTx) AppendChunks(id domain.CallID, expected kernel.Seq, lease kernel.LeaseRef, chunks []domain.BodyChunk) error {
	if err := tx.onAppend(chunks); err != nil {
		return err
	}
	return tx.Tx.AppendChunks(id, expected, lease, chunks)
}

// (c) Coalesced multi-frame log writes flush frame 1 immediately, batch frames
// 2..4 into a single AppendChunks transaction after the 15ms window, and send
// the daemon Ack strictly AFTER the commit completes.
func TestCoalescedLogBatchCommitsTogetherAndAcksStrictlyAfterCommit(t *testing.T) {
	onEngines(t, func(t *testing.T, w *world) {
		var (
			mu           sync.Mutex
			batchSizes   []int
			acksAtAppend []int
			c            = &conn{}
		)
		a := w.service("holder", func(cfg *app.Config) {
			bind := cfg.Bind
			cfg.Bind = func(stx store.Tx) app.Tx {
				return recordingAppendTx{
					Tx: bind(stx),
					onAppend: func(chunks []domain.BodyChunk) error {
						_, _, acks, _ := c.snapshot()
						mu.Lock()
						batchSizes = append(batchSizes, len(chunks))
						acksAtAppend = append(acksAtAppend, len(acks))
						mu.Unlock()
						return nil
					},
				}
			}
		})
		b := w.process("caller")
		id := w.local(a)
		epoch := w.connect(a, id, c)
		w.hold(a, id, epoch)

		req := execReq("c-coalesce-ok", id)
		done := streamAsync(t, b, req)
		waitSent(t, c, 1)

		// Frames 1 and 2 flush immediately (0ms TTFT for head + first body chunk)
		// and ack seq 1 and seq 2.
		if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 1, "head-", nil)); err != nil {
			t.Fatalf("frame 1: %v", err)
		}
		if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 2, "first-", nil)); err != nil {
			t.Fatalf("frame 2: %v", err)
		}
		if _, _, acks, _ := c.snapshot(); len(acks) != 2 || acks[0].Seq != 1 || acks[1].Seq != 2 {
			t.Fatalf("acks after frames 1..2 = %+v, want [{Seq:1} {Seq:2}]", acks)
		}

		// Frames 3..5 coalesce in memory until the 15ms window elapses.
		for i, txt := range []string{"a", "b", "c"} {
			if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, kernel.Seq(i+3), txt, nil)); err != nil {
				t.Fatalf("frame %d: %v", i+3, err)
			}
		}
		if _, _, acks, _ := c.snapshot(); len(acks) != 2 {
			t.Fatalf("frames 3..5 acked before commit: %+v", acks)
		}

		// Fire the 15ms coalescing window: all 3 frames commit in ONE batch and
		// emit ONE ack (seq 5) strictly after commit.
		advanceCoalesceWindow(t, w.clock)
		waitAcks(t, c, 3)

		_, _, acks, _ := c.snapshot()
		if len(acks) != 3 || acks[2].Seq != 5 || acks[2].Drop {
			t.Fatalf("acks after batch = %+v, want [{Seq:1} {Seq:2} {Seq:5}]", acks)
		}
		mu.Lock()
		gotBatches := append([]int(nil), batchSizes...)
		gotAcksAtAppend := append([]int(nil), acksAtAppend...)
		mu.Unlock()
		if len(gotBatches) != 3 || gotBatches[0] != 1 || gotBatches[1] != 1 || gotBatches[2] != 3 {
			t.Fatalf("AppendChunks batch sizes = %v, want [1 1 3]", gotBatches)
		}
		// During batch 3's AppendChunks (before commit), ack count was still 2
		// (only seq 1..2 were acked; seq 5 had NOT been acked yet).
		if gotAcksAtAppend[0] != 0 || gotAcksAtAppend[1] != 1 || gotAcksAtAppend[2] != 2 {
			t.Fatalf("acks observed inside AppendChunks before commit = %v, want [0 1 2]", gotAcksAtAppend)
		}

		// Terminal frame 6 flushes immediately and completes the stream.
		if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 6, "!", completed())); err != nil {
			t.Fatalf("frame 6: %v", err)
		}
		got := <-done
		if got.err != nil {
			t.Fatalf("stream err = %v", got.err)
		}
		data, end := checkBody(t, got.chunks)
		if data != "head-first-abc!" || end != domain.Completed() {
			t.Fatalf("got %q %+v, want \"head-first-abc!\" Completed", data, end)
		}
	})
}

// (c2) When a coalesced log flush fails (holder lease lost or commit failure),
// uncommitted frames are NEVER acked, the coalescer latches the error
// fail-closed for subsequent frames, and a reconnecting daemon resending from
// the last committed Ack completes the call with zero data loss.
func TestCoalescedLogBatchDoesNotAckOnLeaseLossAndResumesOnReconnect(t *testing.T) {
	onEngines(t, func(t *testing.T, w *world) {
		a, b, caller := w.process("old-holder"), w.process("new-holder"), w.process("caller")
		id := w.local(a)
		oldConn := &conn{}
		e1 := w.connect(a, id, oldConn)

		req := execReq("c-coalesce-fail", id)
		done := streamAsync(t, caller, req)
		if err := a.DispatchQueued(t.Context(), id); err != nil {
			t.Fatalf("DispatchQueued: %v", err)
		}
		// Wait until caller creates the queued row and old-holder dispatches it.
		testkit.Eventually(t, "old-holder dispatched", testkit.Patience, func() bool {
			if err := a.DispatchQueued(t.Context(), id); err != nil {
				return false
			}
			calls, _, _, _ := oldConn.snapshot()
			return len(calls) >= 1
		})

		// Frames 1 and 2 commit and ack immediately (head + first body chunk).
		if err := a.ReceiveFrame(t.Context(), oldConn, frame(id, e1, req.CallID, 1, "one-", nil)); err != nil {
			t.Fatalf("frame 1: %v", err)
		}
		if err := a.ReceiveFrame(t.Context(), oldConn, frame(id, e1, req.CallID, 2, "two-", nil)); err != nil {
			t.Fatalf("frame 2: %v", err)
		}
		if _, _, acks, _ := oldConn.snapshot(); len(acks) != 2 || acks[1].Seq != 2 {
			t.Fatalf("acks after frames 1..2 = %+v", acks)
		}

		// Queue frames 3 and 4 into the coalescer on old-holder.
		if err := a.ReceiveFrame(t.Context(), oldConn, frame(id, e1, req.CallID, 3, "three-", nil)); err != nil {
			t.Fatalf("frame 3: %v", err)
		}
		if err := a.ReceiveFrame(t.Context(), oldConn, frame(id, e1, req.CallID, 4, "four-", nil)); err != nil {
			t.Fatalf("frame 4: %v", err)
		}

		// New holder steals the machine lease before old-holder's batch flushes.
		newConn := &conn{}
		e2 := w.reconnect(b, id, newConn, req.CallID)
		w.hold(b, id, e2)

		// Advance the coalescer window so the background flush of [3, 4] runs
		// against the stolen lease: it must fail closed with ErrLeaseLost and
		// NEVER ack frames 3 or 4.
		advanceCoalesceWindow(t, w.clock)

		// Frame 5 (End) hits the latched error (or fails on the stolen lease)
		// with ErrLeaseLost and does not ack.
		if err := a.ReceiveFrame(t.Context(), oldConn, frame(id, e1, req.CallID, 5, "five", completed())); !errors.Is(err, app.ErrLeaseLost) {
			t.Fatalf("stale holder End frame err = %v, want ErrLeaseLost", err)
		}
		if _, _, acks, _ := oldConn.snapshot(); len(acks) != 2 || acks[1].Seq != 2 {
			t.Fatalf("stale holder acked uncommitted frames: %+v", acks)
		}

		// Daemon resends unacked frames 3..5 to new-holder; call completes cleanly.
		for _, f := range []domain.Frame{
			frame(id, e2, req.CallID, 3, "three-", nil),
			frame(id, e2, req.CallID, 4, "four-", nil),
			frame(id, e2, req.CallID, 5, "five", completed()),
		} {
			if err := b.ReceiveFrame(t.Context(), newConn, f); err != nil {
				t.Fatalf("resend seq %d: %v", f.Seq, err)
			}
		}
		got := <-done
		if got.err != nil {
			t.Fatalf("stream err = %v", got.err)
		}
		data, end := checkBody(t, got.chunks)
		if data != "one-two-three-four-five" || end != domain.Completed() {
			t.Fatalf("got %q %+v, want \"one-two-three-four-five\" Completed", data, end)
		}
	})
}

// Service.Relay acquires a private caller lease (egress:req:<id>) when
// RelayCall.Caller is zero and RequestID is non-empty, keeps it held through
// Send + Body, and releases/forgets it on completion or pre-head error.
func TestRelayPrivateCallerLeaseLifecycle(t *testing.T) {
	matrix.Reopen(t, []store.Migrations{machinesql.Migrations()}, "", func(t *testing.T, open func(*testing.T) store.DB) {
		w := newSQLWorld(t, open)
		a := w.process("holder")
		id := w.local(a)
		dialDaemon(t, w, a, newExecutor(t), id, allCaps)

		t.Run("held through body and released on completion", func(t *testing.T) {
			releaseBody := make(chan struct{})
			up := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
				if _, werr := io.WriteString(rw, "part1-"); werr != nil {
					return
				}
				rw.(http.Flusher).Flush()
				select {
				case <-releaseBody:
				case <-r.Context().Done():
					return
				}
				if _, werr := io.WriteString(rw, "part2"); werr != nil {
					return
				}
			}))
			t.Cleanup(up.Close)

			reqID := kernel.RequestID("priv-ok-" + string(id))
			r, err := a.Relay(t.Context(), app.RelayCall{
				Owner:     "alice",
				Machine:   id,
				RequestID: reqID,
				Request:   domain.RelayRequest{Method: http.MethodGet, URL: up.URL + "/v1"},
				Deadline:  t0.Add(time.Hour),
			})
			if err != nil {
				t.Fatalf("Relay: %v", err)
			}

			// While body is open, private caller lease must be held and Live.
			key := relayapp.PrivateCallerKey(reqID)
			var infos []store.LeaseInfo
			if err := w.sql.db.Read(t.Context(), func(_ context.Context, s store.Snapshot) error {
				var rerr error
				infos, rerr = w.sql.db.Leases().Get(s, key)
				return rerr
			}); err != nil {
				t.Fatal(err)
			}
			if len(infos) != 1 || !infos[0].Live || infos[0].Holder == "" {
				t.Fatalf("private caller lease while streaming = %+v, want live held lease", infos)
			}

			close(releaseBody)
			body, err := readRelayed(r)
			if err != nil || body != "part1-part2" {
				t.Fatalf("body=%q err=%v", body, err)
			}

			// After Body finishes, private caller lease must be released and forgotten.
			if err := w.sql.db.Read(t.Context(), func(_ context.Context, s store.Snapshot) error {
				var rerr error
				infos, rerr = w.sql.db.Leases().Get(s, key)
				return rerr
			}); err != nil {
				t.Fatal(err)
			}
			if len(infos) != 0 {
				t.Fatalf("private caller lease after body = %+v, want forgotten", infos)
			}
		})

		t.Run("released on pre-head error", func(t *testing.T) {
			var hit atomic.Int32
			closedUp := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				hit.Add(1)
			}))
			closedUp.Close()

			reqID := kernel.RequestID("priv-err-" + string(id))
			_, err := a.Relay(t.Context(), app.RelayCall{
				Owner:     "alice",
				Machine:   id,
				RequestID: reqID,
				Request:   domain.RelayRequest{Method: http.MethodGet, URL: closedUp.URL + "/v1"},
				Deadline:  t0.Add(time.Hour),
			})
			if err == nil {
				t.Fatal("expected relay error against closed upstream")
			}
			key := relayapp.PrivateCallerKey(reqID)
			var infos []store.LeaseInfo
			if err := w.sql.db.Read(t.Context(), func(_ context.Context, s store.Snapshot) error {
				var rerr error
				infos, rerr = w.sql.db.Leases().Get(s, key)
				return rerr
			}); err != nil {
				t.Fatal(err)
			}
			if len(infos) != 0 {
				t.Fatalf("private caller lease after pre-head error = %+v, want forgotten", infos)
			}
		})
	})
}

type countingGetCallTx struct {
	app.Tx
	onGet func(id domain.CallID)
}

func (tx countingGetCallTx) GetCall(ctx context.Context, id domain.CallID) (*domain.Call, int64, error) {
	c, ver, err := tx.Tx.GetCall(ctx, id)
	if err == nil && tx.onGet != nil {
		tx.onGet(id)
	}
	return c, ver, err
}

// When an async coalesced frame hits domain.ErrBodyGap (unacked), the next
// valid frame (whether non-End or End) must recover by replacing the dead
// coalescer and processing the incoming frame instead of silently dropping it.
// Also verifies that a trailing duplicate seq inside a coalesced batch never
// regresses the committed Ack seq backwards.
func TestCoalescedLogGapRecoveryAndMonotonicAck(t *testing.T) {
	onEngines(t, func(t *testing.T, w *world) {
		var (
			getMu     sync.Mutex
			getCounts = map[domain.CallID]int{}
		)
		a := w.service("holder", func(cfg *app.Config) {
			bind := cfg.Bind
			cfg.Bind = func(stx store.Tx) app.Tx {
				return countingGetCallTx{
					Tx: bind(stx),
					onGet: func(cid domain.CallID) {
						getMu.Lock()
						getCounts[cid]++
						getMu.Unlock()
					},
				}
			}
		})
		getCount := func(cid domain.CallID) int {
			getMu.Lock()
			defer getMu.Unlock()
			return getCounts[cid]
		}
		caller := w.process("caller")
		id := w.local(a)
		c := &conn{}
		epoch := w.connect(a, id, c)
		w.hold(a, id, epoch)

		t.Run("recovers after async gap on non-End frame", func(t *testing.T) {
			req := execReq("c-gap-recover", id)
			done := streamAsync(t, caller, req)
			waitSent(t, c, 1)

			// Frames 1 and 2 commit immediately so frame 3+ enter async coalescing.
			if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 1, "a", nil)); err != nil {
				t.Fatalf("frame 1: %v", err)
			}
			if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 2, "b", nil)); err != nil {
				t.Fatalf("frame 2: %v", err)
			}
			beforeGapReads := getCount(req.CallID)

			// Out-of-order frame 5 hits recoverable ErrBodyGap on async flush without
			// closing the coalescer or Acking.
			if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 5, "e", nil)); err != nil {
				t.Fatalf("frame 5 submit: %v", err)
			}
			advanceCoalesceWindow(t, w.clock)
			testkit.Eventually(t, "async gap flush judged", testkit.Patience, func() bool {
				return getCount(req.CallID) > beforeGapReads
			})

			// Deliver missing seq 3, 4, and End 5: coalescer stays alive and processes them.
			if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 3, "c", nil)); err != nil {
				t.Fatalf("frame 3 after gap: %v", err)
			}
			if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 4, "d", nil)); err != nil {
				t.Fatalf("frame 4 after gap: %v", err)
			}
			if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 5, "e", completed())); err != nil {
				t.Fatalf("frame 5 End after gap: %v", err)
			}
			got := <-done
			if got.err != nil {
				t.Fatalf("stream err = %v", got.err)
			}
			data, end := checkBody(t, got.chunks)
			if data != "abcde" || end != domain.Completed() {
				t.Fatalf("got %q %+v, want \"abcde\" Completed", data, end)
			}
		})

		t.Run("recovers after async gap on End frame", func(t *testing.T) {
			req := execReq("c-gap-recover-end", id)
			done := streamAsync(t, caller, req)
			waitSent(t, c, 2)

			if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 1, "p", nil)); err != nil {
				t.Fatalf("frame 1: %v", err)
			}
			if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 2, "q", nil)); err != nil {
				t.Fatalf("frame 2: %v", err)
			}
			beforeGapReads := getCount(req.CallID)

			if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 5, "gap", nil)); err != nil {
				t.Fatalf("frame 5 submit: %v", err)
			}
			advanceCoalesceWindow(t, w.clock)
			testkit.Eventually(t, "async gap flush judged", testkit.Patience, func() bool {
				return getCount(req.CallID) > beforeGapReads
			})

			if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 3, "r", completed())); err != nil {
				t.Fatalf("frame 3 End after gap: %v", err)
			}
			got := <-done
			if got.err != nil {
				t.Fatalf("stream err = %v", got.err)
			}
			data, end := checkBody(t, got.chunks)
			if data != "pqr" || end != domain.Completed() {
				t.Fatalf("got %q %+v, want \"pqr\" Completed", data, end)
			}
		})

		t.Run("trailing duplicate in coalesced batch keeps monotonic ackSeq", func(t *testing.T) {
			req := execReq("c-mono-ack", id)
			done := streamAsync(t, caller, req)
			waitSent(t, c, 3)

			if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 1, "w", nil)); err != nil {
				t.Fatalf("frame 1: %v", err)
			}
			if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 2, "x", nil)); err != nil {
				t.Fatalf("frame 2: %v", err)
			}
			_, _, beforeAcks, _ := c.snapshot()
			baseAckCount := len(beforeAcks)

			// Coalesce [Seq 3, Seq 4, Seq 3 (dup)] into one batch.
			if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 3, "y", nil)); err != nil {
				t.Fatalf("frame 3: %v", err)
			}
			if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 4, "z", nil)); err != nil {
				t.Fatalf("frame 4: %v", err)
			}
			if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 3, "y", nil)); err != nil {
				t.Fatalf("dup frame 3: %v", err)
			}
			advanceCoalesceWindow(t, w.clock)
			waitAcks(t, c, baseAckCount+1)

			_, _, acks, _ := c.snapshot()
			lastAck := acks[len(acks)-1]
			if lastAck.ID != req.CallID || lastAck.Seq != 4 || lastAck.Drop {
				t.Fatalf("batch ack = %+v, want {ID:%s Seq:4 Drop:false}", lastAck, req.CallID)
			}

			if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 5, "", completed())); err != nil {
				t.Fatalf("frame 5 End: %v", err)
			}
			got := <-done
			if got.err != nil {
				t.Fatalf("stream err = %v", got.err)
			}
			data, end := checkBody(t, got.chunks)
			if data != "wxyz" || end != domain.Completed() {
				t.Fatalf("got %q %+v, want \"wxyz\" Completed", data, end)
			}
		})
	})
}

// Dead or taken-over callers must be rejected at enqueue time in both
// startLocal and startRemote without creating a call row or sending to the daemon.
func TestDeadCallerRejectedAtEnqueueLocalAndRemote(t *testing.T) {
	onEngines(t, func(t *testing.T, w *world) {
		a, b := w.process("holder"), w.process("caller")
		id := w.local(a)
		c := &conn{}
		epoch := w.connect(a, id, c)
		w.hold(a, id, epoch)

		holdRelayCaller(w)
		w.fenceCaller()
		staleCaller := relayCaller

		for _, tc := range []struct {
			name string
			svc  *app.Service
			cid  domain.CallID
		}{
			{"startLocal", a, "c-enqueue-dead-local"},
			{"startRemote", b, "c-enqueue-dead-remote"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				req := execReq(tc.cid, id)
				req.Caller = staleCaller
				var gotErr error
				for _, err := range tc.svc.Invoke(t.Context(), req) {
					if err != nil {
						gotErr = err
						break
					}
				}
				if !errors.Is(gotErr, domain.ErrCallerLost) {
					t.Fatalf("%s err = %v, want domain.ErrCallerLost", tc.name, gotErr)
				}
				if calls, _, _, _ := c.snapshot(); len(calls) != 0 {
					t.Fatalf("%s sent %d calls to daemon, want 0", tc.name, len(calls))
				}
				if _, _, err := w.reader().GetCall(t.Context(), tc.cid); !errors.Is(err, app.ErrNotFound) {
					t.Fatalf("%s GetCall = %v, want ErrNotFound (call must not be persisted)", tc.name, err)
				}
			})
		}
	})
}

// OpHTTPRelay must flush both RelayHead AND the first body chunk immediately
// (0ms coalescing delay) for both protocol < 1.4 and protocol >= 1.4 (where
// Seq 1 is an empty write-progress frame), while subsequent chunks coalesce.
func TestHTTPRelayFirstBodyChunkFlushesImmediately(t *testing.T) {
	onEngines(t, func(t *testing.T, w *world) {
		a, caller := w.process("holder"), w.process("caller")
		id := w.local(a)
		c := &conn{}
		epoch := w.connect(a, id, c)
		w.hold(a, id, epoch)

		for _, tc := range []struct {
			name       string
			cid        domain.CallID
			emptySeq1  bool
			wantSentNo int
		}{
			{"proto_pre_1_4", "c-ttft-pre14", false, 1},
			{"proto_1_4_empty_seq1", "c-ttft-14", true, 2},
		} {
			t.Run(tc.name, func(t *testing.T) {
				req := execReq(tc.cid, id)
				req.Op = domain.Op{Kind: domain.OpHTTPRelay, Payload: []byte(`{"method":"GET","url":"https://api.example.com/v1"}`)}
				done := streamAsync(t, caller, req)
				waitSent(t, c, tc.wantSentNo)

				_, _, beforeAcks, _ := c.snapshot()
				baseAcks := len(beforeAcks)

				seq := kernel.Seq(1)
				if tc.emptySeq1 {
					if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, seq, "", nil)); err != nil {
						t.Fatalf("empty seq 1: %v", err)
					}
					if _, _, acks, _ := c.snapshot(); len(acks) != baseAcks+1 || acks[len(acks)-1].Seq != seq {
						t.Fatalf("empty seq 1 was not flushed immediately: %+v", acks[baseAcks:])
					}
					seq++
				}

				// First non-empty frame: RelayHead JSON -> must flush & Ack immediately.
				headSeq := seq
				if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, headSeq, `{"status":200}`, nil)); err != nil {
					t.Fatalf("head frame: %v", err)
				}
				if _, _, acks, _ := c.snapshot(); acks[len(acks)-1].Seq != headSeq {
					t.Fatalf("RelayHead was not flushed immediately: %+v", acks[baseAcks:])
				}
				seq++

				// Second non-empty frame: first body chunk -> must ALSO flush & Ack immediately (0ms TTFT).
				firstBodySeq := seq
				if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, firstBodySeq, "token-1", nil)); err != nil {
					t.Fatalf("first body chunk: %v", err)
				}
				if _, _, acks, _ := c.snapshot(); acks[len(acks)-1].Seq != firstBodySeq {
					t.Fatalf("first body chunk was not flushed immediately (TTFT regression): %+v", acks[baseAcks:])
				}
				_, _, acksAfterFirstBody, _ := c.snapshot()
				seq++

				// Third non-empty frame: second body chunk -> coalesces (not acked yet without advancing clock).
				if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, seq, "-token-2", nil)); err != nil {
					t.Fatalf("second body chunk: %v", err)
				}
				if _, _, acks, _ := c.snapshot(); len(acks) != len(acksAfterFirstBody) {
					t.Fatalf("second body chunk should coalesce before window elapses: %+v", acks[len(acksAfterFirstBody):])
				}
				seq++

				// End flushes remaining queued chunk and finishes cleanly.
				if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, seq, "", completed())); err != nil {
					t.Fatalf("end frame: %v", err)
				}
				got := <-done
				if got.err != nil {
					t.Fatalf("stream err = %v", got.err)
				}
				data, end := checkBody(t, got.chunks)
				if data != `{"status":200}token-1-token-2` || end != domain.Completed() {
					t.Fatalf("got %q %+v", data, end)
				}
			})
		}
	})
}

// Connect during Drain refuses new daemon connections with CloseReconnect and ErrLeaseLost.
func TestConnectDuringDrainRefusesWithReconnect(t *testing.T) {
	onEngines(t, func(t *testing.T, w *world) {
		a := w.process("draining")
		id := w.local(a)
		if err := a.Drain(t.Context()); err != nil {
			t.Fatalf("Drain: %v", err)
		}
		hello := domain.HelloFrame{
			Version:      v1,
			Machine:      id,
			Capabilities: allCaps,
		}
		c := &conn{}
		if _, err := a.Connect(t.Context(), c, domain.TransportInproc, domain.Nonce{}, hello, nil); !errors.Is(err, app.ErrLeaseLost) {
			t.Fatalf("Connect during Drain err = %v, want ErrLeaseLost", err)
		}
		_, _, _, closed := c.snapshot()
		if closed != app.CloseReconnect {
			t.Fatalf("closed reason = %v, want CloseReconnect", closed)
		}
	})
}

// When an asynchronously coalesced middle frame fails permanently (e.g.
// ErrBodyTooLarge), the coalescer settles the call as OpFailed and cancels the
// daemon so waiting callers wake up promptly instead of hanging until deadline.
func TestCoalescedLogAsyncOversizedChunkSettlesCallAndCancelsDaemon(t *testing.T) {
	onEngines(t, func(t *testing.T, w *world) {
		a, caller := w.process("holder"), w.process("caller")
		id := w.local(a)
		c := &conn{}
		epoch := w.connect(a, id, c)
		w.hold(a, id, epoch)

		req := execReq("c-async-oversized", id)
		req.Deadline = t0.Add(time.Minute)
		done := streamAsync(t, caller, req)
		waitSent(t, c, 1)

		// Frames 1 and 2 flush synchronously; frame 3 enters async Submit.
		if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 1, "a", nil)); err != nil {
			t.Fatalf("frame 1: %v", err)
		}
		if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 2, "b", nil)); err != nil {
			t.Fatalf("frame 2: %v", err)
		}

		huge := strings.Repeat("x", domain.MaxChunkBytes+1)
		if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 3, huge, nil)); err != nil {
			t.Fatalf("async submit of oversized frame 3 = %v, want nil", err)
		}

		// Frame 3 exceeds logCoalesceMaxBytes so the background coalescer flushes
		// it immediately without advancing the clock toward the 1-minute deadline.
		got := <-done
		if got.err != nil {
			t.Fatalf("stream err = %v", got.err)
		}
		data, end := checkBody(t, got.chunks)
		if data != "ab" || end.Kind != domain.OutcomeFailed || end.Failure != domain.FailureOp {
			t.Fatalf("got data=%q end=%+v, want data=\"ab\" OutcomeFailed(FailureOp)", data, end)
		}
		testkit.Eventually(t, "daemon cancel sent", testkit.Patience, func() bool {
			_, cancels, _, _ := c.snapshot()
			return len(cancels) == 1 && cancels[0] == req.CallID
		})
		if _, _, acks, _ := c.snapshot(); len(acks) != 2 || acks[1].Seq != 2 {
			t.Fatalf("oversized frame 3 must not be acked: %+v", acks)
		}
	})
}
