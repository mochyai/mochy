package app_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/app"
	"github.com/mochyai/mochy/internal/machine/domain"
)

var relayCaller = kernel.LeaseRef{Key: "egress/req1", Gen: 1}

// daemon answers every call on c with the given chunks then End(Completed).
func daemon(s *app.Service, id kernel.MachineID, c *conn, chunks ...string) {
	c.onCall = func(sc sentCall) {
		for i, d := range chunks {
			_ = s.ReceiveFrame(context.Background(), c, frame(id, sc.Epoch, sc.ID, kernel.Seq(i+1), d, nil))
		}
		_ = s.ReceiveFrame(context.Background(), c, frame(id, sc.Epoch, sc.ID, kernel.Seq(len(chunks)+1), "", completed()))
	}
}

func holdRelayCaller(w *world) {
	if w.sql != nil {
		_, done := w.sql.db.Process().Hold(w.t.Context(), relayCaller.Key)
		w.t.Cleanup(done)
		w.sql.tx(func(tx app.Tx) error {
			ref, err := tx.AcquireLease(relayCaller.Key)
			if err == nil && ref != relayCaller {
				w.t.Fatalf("caller lease = %+v", ref)
			}
			return err
		})
		return
	}
	w.store.mu.Lock()
	defer w.store.mu.Unlock()
	w.store.st.leases[relayCaller.Key] = leaseRow{gen: relayCaller.Gen, holder: "egress"}
}

// Held in this process: the call row is stored, the body is not, whatever
// the op: its reader waits here, so nothing else reads the log.
func TestLocalHolderKeepsBodyInMemory(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		op     domain.OpKind
		caller kernel.LeaseRef
	}{{"httprelay.request", relayCaller}, {"exec.run", kernel.LeaseRef{}}, {"fs.read", kernel.LeaseRef{}}} {
		t.Run(string(tt.op), func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			a := w.process("pa")
			id := w.local(a)
			c := &conn{}
			daemon(a, id, c, "a", "b")
			w.connect(a, id, c)
			holdRelayCaller(w)
			hints := w.emits(app.MachineTopic(id))

			data, end, err := collect(a.Invoke(context.Background(), app.InvokeRequest{
				Owner: "alice", Machine: id, CallID: "c1", Op: domain.Op{Kind: tt.op},
				Headers: http.Header{"Authorization": {"Bearer x"}}, Caller: tt.caller, Deadline: t0.Add(time.Minute),
			}))
			if err != nil || data != "ab" || end == nil || *end != domain.Completed() {
				t.Fatalf("got %q %v %v", data, end, err)
			}
			// The reader can see End before Report commits. ReceiveFrame
			// acks End only after the commit.
			waitAcks(t, c, 3)
			if n := w.appends(); n != 0 {
				t.Fatalf("body appends = %d, want 0", n)
			}
			call := w.call("c1")
			if call.Route() != domain.RouteLocal || !call.Ended() || call.Outcome() != domain.Completed() {
				t.Fatalf("call row %+v", call.Snapshot())
			}
			calls, _, acks, _ := c.snapshot()
			if len(calls) != 1 || calls[0].Headers.Get("Authorization") != "Bearer x" || len(acks) != 3 {
				t.Fatalf("sent %+v acks %+v", calls, acks)
			}
			if w.emits(app.MachineTopic(id)) != hints {
				t.Fatal("local call hinted the holder")
			}
		})
	}
}

// A call the connection did not take was never sent: it reads as a closed
// connection, so the caller retries it, and the transport's write error is
// kept only in the text.
func TestUnsentCallReadsAsClosedConnection(t *testing.T) {
	w := newWorld(t)
	a := w.process("pa")
	id := w.local(a)
	write := errors.New("write tcp 127.0.0.1:1->127.0.0.1:2: write: broken pipe")
	c := &conn{sendErr: write}
	w.connect(a, id, c)

	_, _, err := collect(a.Invoke(context.Background(), app.InvokeRequest{
		Owner: "alice", Machine: id, CallID: "c1", Op: domain.Op{Kind: "exec.run"}, Deadline: t0.Add(time.Minute),
	}))
	if !errors.Is(err, app.ErrConnClosed) || !errors.Is(err, write) {
		t.Fatalf("err = %v, want a closed connection and the write error", err)
	}
}

// Held elsewhere: the caller writes a Queued row with sealed headers and
// hints the machine topic, on which the holder dispatches it; the body
// travels through the log.
func TestCrossProcessQueuesRowAndHints(t *testing.T) {
	w := newWorld(t)
	a, b := w.process("pa"), w.process("pb")
	id := w.local(a)
	c := &conn{}
	daemon(a, id, c, "out")
	w.hold(a, id, w.connect(a, id, c))
	hints := w.emits(app.MachineTopic(id))

	data, end, err := collect(b.Invoke(context.Background(), app.InvokeRequest{
		Owner: "alice", Machine: id, CallID: "c2", Op: domain.Op{Kind: "exec.run"},
		Headers: http.Header{"X-Env": {"1"}}, Deadline: t0.Add(time.Minute),
	}))
	if err != nil || data != "out" || end == nil || *end != domain.Completed() {
		t.Fatalf("got %q %v %v", data, end, err)
	}
	call := w.call("c2")
	if call.Route() != domain.RouteRemote || call.DispatchEpoch() != 1 || !call.Ended() {
		t.Fatalf("call row %+v", call.Snapshot())
	}
	if w.emits(app.MachineTopic(id)) == hints {
		t.Fatal("no hint to the holder")
	}
	if n := w.appends(); n != 2 {
		t.Fatalf("body appends = %d, want 2", n)
	}
	calls, _, _, _ := c.snapshot()
	if len(calls) != 1 || calls[0].Headers.Get("X-Env") != "1" || calls[0].Epoch != 1 {
		t.Fatalf("sent %+v", calls)
	}
	w.store.mu.Lock()
	body := w.store.st.bodies["c2"]
	w.store.mu.Unlock()
	if !slices.Equal(body[0].Data, []byte("out")) {
		t.Fatal("body not stored")
	}
}

// Non-durable calls drop op_payload on dispatch (both RouteLocal on insert
// and RouteRemote on dispatch SaveCall) while the daemon still receives the
// full original payload; durable deferred orders keep op_payload for retry.
func TestDispatchClearsStoredPayloadUnlessDurable(t *testing.T) {
	onEngines(t, func(t *testing.T, w *world) {
		a, b := w.process("pa"), w.process("pb")
		id := w.local(a)
		c := &conn{}
		daemon(a, id, c, "ok")
		w.hold(a, id, w.connect(a, id, c))

		localPayload := []byte(`{"path":"local.txt","data":"abc"}`)
		data, end, err := collect(a.Invoke(t.Context(), app.InvokeRequest{
			Owner: "alice", Machine: id, CallID: "c-local-payload",
			Op:       domain.Op{Kind: "fs.write", Payload: localPayload},
			Deadline: t0.Add(time.Minute),
		}))
		if err != nil || data != "ok" || end == nil || *end != domain.Completed() {
			t.Fatalf("local invoke: %q %v %v", data, end, err)
		}
		if got := w.call("c-local-payload"); got.Op().Payload != nil {
			t.Fatalf("local stored payload = %q, want nil", got.Op().Payload)
		}
		if w.sql != nil && !w.sql.payloadIsNull("c-local-payload") {
			t.Fatal("local op_payload column is not NULL")
		}

		remotePayload := []byte(`{"path":"remote.txt","data":"xyz"}`)
		data, end, err = collect(b.Invoke(t.Context(), app.InvokeRequest{
			Owner: "alice", Machine: id, CallID: "c-remote-payload",
			Op:       domain.Op{Kind: "fs.write", Payload: remotePayload},
			Deadline: t0.Add(time.Minute),
		}))
		if err != nil || data != "ok" || end == nil || *end != domain.Completed() {
			t.Fatalf("remote invoke: %q %v %v", data, end, err)
		}
		if got := w.call("c-remote-payload"); got.Op().Payload != nil {
			t.Fatalf("remote stored payload = %q, want nil", got.Op().Payload)
		}
		if w.sql != nil && !w.sql.payloadIsNull("c-remote-payload") {
			t.Fatal("remote op_payload column is not NULL")
		}

		deferPayload := []byte(`{"world":{"key":"w","inc":"i"},"key":"k1"}`)
		if err := a.Defer(t.Context(), "alice", id, "c-defer-payload", domain.Op{Kind: "process.release", Payload: deferPayload}); err != nil {
			t.Fatalf("defer: %v", err)
		}
		// Defer dispatches asynchronously through the holder; wait for the
		// daemon to receive and finish all three calls before checking storage
		// and tearing down the store.
		waitSent(t, c, 3)
		waitAcks(t, c, 6)
		if got := w.call("c-defer-payload"); string(got.Op().Payload) != string(deferPayload) {
			t.Fatalf("deferred stored payload = %q, want %q", got.Op().Payload, deferPayload)
		}
		if w.sql != nil && w.sql.payloadIsNull("c-defer-payload") {
			t.Fatal("deferred op_payload column is unexpectedly NULL")
		}

		calls, _, _, _ := c.snapshot()
		wantSent := map[domain.CallID][]byte{
			"c-local-payload":  localPayload,
			"c-remote-payload": remotePayload,
			"c-defer-payload":  deferPayload,
		}
		if len(calls) != len(wantSent) {
			t.Fatalf("daemon received %d calls, want %d", len(calls), len(wantSent))
		}
		for _, sc := range calls {
			want, ok := wantSent[sc.ID]
			if !ok {
				t.Fatalf("unexpected call %q sent to daemon", sc.ID)
			}
			if string(sc.Op.Payload) != string(want) {
				t.Fatalf("daemon received payload for %s = %q, want %q", sc.ID, sc.Op.Payload, want)
			}
		}
	})
}
