package app_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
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

		// Frame 1 flushes immediately (0ms TTFT) and acks seq 1.
		if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 1, "head-", nil)); err != nil {
			t.Fatalf("frame 1: %v", err)
		}
		if _, _, acks, _ := c.snapshot(); len(acks) != 1 || acks[0].Seq != 1 || acks[0].Drop {
			t.Fatalf("acks after frame 1 = %+v, want [{Seq:1}]", acks)
		}

		// Frames 2..4 coalesce in memory until the 15ms window elapses.
		for i, txt := range []string{"a", "b", "c"} {
			if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, kernel.Seq(i+2), txt, nil)); err != nil {
				t.Fatalf("frame %d: %v", i+2, err)
			}
		}
		if _, _, acks, _ := c.snapshot(); len(acks) != 1 {
			t.Fatalf("frames 2..4 acked before commit: %+v", acks)
		}

		// Fire the 15ms coalescing window: all 3 frames commit in ONE batch and
		// emit ONE ack (seq 4) strictly after commit.
		advanceCoalesceWindow(t, w.clock)
		waitAcks(t, c, 2)

		_, _, acks, _ := c.snapshot()
		if len(acks) != 2 || acks[1].Seq != 4 || acks[1].Drop {
			t.Fatalf("acks after batch = %+v, want [{Seq:1} {Seq:4}]", acks)
		}
		mu.Lock()
		gotBatches := append([]int(nil), batchSizes...)
		gotAcksAtAppend := append([]int(nil), acksAtAppend...)
		mu.Unlock()
		if len(gotBatches) != 2 || gotBatches[0] != 1 || gotBatches[1] != 3 {
			t.Fatalf("AppendChunks batch sizes = %v, want [1 3]", gotBatches)
		}
		// During batch 2's AppendChunks (before commit), ack count was still 1
		// (only seq 1 was acked; seq 4 had NOT been acked yet).
		if gotAcksAtAppend[0] != 0 || gotAcksAtAppend[1] != 1 {
			t.Fatalf("acks observed inside AppendChunks before commit = %v, want [0 1]", gotAcksAtAppend)
		}

		// Terminal frame 5 flushes immediately and completes the stream.
		if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 5, "!", completed())); err != nil {
			t.Fatalf("frame 5: %v", err)
		}
		got := <-done
		if got.err != nil {
			t.Fatalf("stream err = %v", got.err)
		}
		data, end := checkBody(t, got.chunks)
		if data != "head-abc!" || end != domain.Completed() {
			t.Fatalf("got %q %+v, want \"head-abc!\" Completed", data, end)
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

		// Frame 1 commits and acks seq 1.
		if err := a.ReceiveFrame(t.Context(), oldConn, frame(id, e1, req.CallID, 1, "one-", nil)); err != nil {
			t.Fatalf("frame 1: %v", err)
		}
		if _, _, acks, _ := oldConn.snapshot(); len(acks) != 1 || acks[0].Seq != 1 {
			t.Fatalf("acks after frame 1 = %+v", acks)
		}

		// Queue frames 2 and 3 into the coalescer on old-holder.
		if err := a.ReceiveFrame(t.Context(), oldConn, frame(id, e1, req.CallID, 2, "two-", nil)); err != nil {
			t.Fatalf("frame 2: %v", err)
		}
		if err := a.ReceiveFrame(t.Context(), oldConn, frame(id, e1, req.CallID, 3, "three-", nil)); err != nil {
			t.Fatalf("frame 3: %v", err)
		}

		// New holder steals the machine lease before old-holder's batch flushes.
		newConn := &conn{}
		e2 := w.reconnect(b, id, newConn, req.CallID)
		w.hold(b, id, e2)

		// Advance the coalescer window so the background flush of [2, 3] runs
		// against the stolen lease: it must fail closed with ErrLeaseLost and
		// NEVER ack frames 2 or 3.
		advanceCoalesceWindow(t, w.clock)

		// Frame 4 (End) hits the latched error (or fails on the stolen lease)
		// with ErrLeaseLost and does not ack.
		if err := a.ReceiveFrame(t.Context(), oldConn, frame(id, e1, req.CallID, 4, "four", completed())); !errors.Is(err, app.ErrLeaseLost) {
			t.Fatalf("stale holder End frame err = %v, want ErrLeaseLost", err)
		}
		if _, _, acks, _ := oldConn.snapshot(); len(acks) != 1 || acks[0].Seq != 1 {
			t.Fatalf("stale holder acked uncommitted frames: %+v", acks)
		}

		// Daemon resends unacked frames 2..4 to new-holder; call completes cleanly.
		for _, f := range []domain.Frame{
			frame(id, e2, req.CallID, 2, "two-", nil),
			frame(id, e2, req.CallID, 3, "three-", nil),
			frame(id, e2, req.CallID, 4, "four", completed()),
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
		if data != "one-two-three-four" || end != domain.Completed() {
			t.Fatalf("got %q %+v, want \"one-two-three-four\" Completed", data, end)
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

			// Frame 1 commits and creates the call coalescer.
			if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 1, "a", nil)); err != nil {
				t.Fatalf("frame 1: %v", err)
			}
			beforeGapReads := getCount(req.CallID)

			// Out-of-order frame 4 fails async coalesced flush with ErrBodyGap (unacked).
			if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 4, "d", nil)); err != nil {
				t.Fatalf("frame 4 submit: %v", err)
			}
			advanceCoalesceWindow(t, w.clock)
			testkit.Eventually(t, "async gap flush judged", testkit.Patience, func() bool {
				return getCount(req.CallID) > beforeGapReads
			})

			// Deliver missing seq 2, 3, and End 4: must recover and not drop seq 2.
			if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 2, "b", nil)); err != nil {
				t.Fatalf("frame 2 after gap: %v", err)
			}
			if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 3, "c", nil)); err != nil {
				t.Fatalf("frame 3 after gap: %v", err)
			}
			if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 4, "d", completed())); err != nil {
				t.Fatalf("frame 4 End after gap: %v", err)
			}
			got := <-done
			if got.err != nil {
				t.Fatalf("stream err = %v", got.err)
			}
			data, end := checkBody(t, got.chunks)
			if data != "abcd" || end != domain.Completed() {
				t.Fatalf("got %q %+v, want \"abcd\" Completed", data, end)
			}
		})

		t.Run("recovers after async gap on End frame", func(t *testing.T) {
			req := execReq("c-gap-recover-end", id)
			done := streamAsync(t, caller, req)
			waitSent(t, c, 2)

			if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 1, "p", nil)); err != nil {
				t.Fatalf("frame 1: %v", err)
			}
			beforeGapReads := getCount(req.CallID)

			if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 5, "gap", nil)); err != nil {
				t.Fatalf("frame 5 submit: %v", err)
			}
			advanceCoalesceWindow(t, w.clock)
			testkit.Eventually(t, "async gap flush judged", testkit.Patience, func() bool {
				return getCount(req.CallID) > beforeGapReads
			})

			if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 2, "q", completed())); err != nil {
				t.Fatalf("frame 2 End after gap: %v", err)
			}
			got := <-done
			if got.err != nil {
				t.Fatalf("stream err = %v", got.err)
			}
			data, end := checkBody(t, got.chunks)
			if data != "pq" || end != domain.Completed() {
				t.Fatalf("got %q %+v, want \"pq\" Completed", data, end)
			}
		})

		t.Run("trailing duplicate in coalesced batch keeps monotonic ackSeq", func(t *testing.T) {
			req := execReq("c-mono-ack", id)
			done := streamAsync(t, caller, req)
			waitSent(t, c, 3)

			if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 1, "x", nil)); err != nil {
				t.Fatalf("frame 1: %v", err)
			}
			_, _, beforeAcks, _ := c.snapshot()
			baseAckCount := len(beforeAcks)

			// Coalesce [Seq 2, Seq 3, Seq 2 (dup)] into one batch.
			if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 2, "y", nil)); err != nil {
				t.Fatalf("frame 2: %v", err)
			}
			if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 3, "z", nil)); err != nil {
				t.Fatalf("frame 3: %v", err)
			}
			if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 2, "y", nil)); err != nil {
				t.Fatalf("dup frame 2: %v", err)
			}
			advanceCoalesceWindow(t, w.clock)
			waitAcks(t, c, baseAckCount+1)

			_, _, acks, _ := c.snapshot()
			lastAck := acks[len(acks)-1]
			if lastAck.ID != req.CallID || lastAck.Seq != 3 || lastAck.Drop {
				t.Fatalf("batch ack = %+v, want {ID:%s Seq:3 Drop:false}", lastAck, req.CallID)
			}

			if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 4, "", completed())); err != nil {
				t.Fatalf("frame 4 End: %v", err)
			}
			got := <-done
			if got.err != nil {
				t.Fatalf("stream err = %v", got.err)
			}
			data, end := checkBody(t, got.chunks)
			if data != "xyz" || end != domain.Completed() {
				t.Fatalf("got %q %+v, want \"xyz\" Completed", data, end)
			}
		})
	})
}
