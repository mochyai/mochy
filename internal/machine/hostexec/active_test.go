//go:build darwin || linux

package hostexec_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/machine/hostexec"
	"github.com/mochyai/mochy/internal/machine/proto"
	"github.com/mochyai/mochy/internal/testkit"
)

func TestActiveCountsForegroundBackgroundAndShutdown(t *testing.T) {
	t.Run("idle", func(t *testing.T) {
		h := newHost(t, t.TempDir(), "boot")
		if got := h.x.Active(); got != 0 {
			t.Fatalf("idle Active() = %d, want 0", got)
		}
		h.world()
		if got := h.x.Active(); got != 0 {
			t.Fatalf("after world.ensure Active() = %d, want 0", got)
		}
	})

	t.Run("foreground exec", func(t *testing.T) {
		h := newHost(t, t.TempDir(), "boot")
		w, root := h.world()
		gate := filepath.Join(root, "release")
		id := callID()
		b, err := json.Marshal(hostexec.ExecReq{
			World:  w,
			Script: `echo $$ > pid; while [ ! -f release ]; do sleep 0.05; done; echo done`,
		})
		if err != nil {
			t.Fatal(err)
		}
		h.x.Call(proto.Call{ID: id, Kind: hostexec.OpExecRun, Payload: b, Epoch: 1, TimeoutMS: 20000})
		_ = pidIn(t, filepath.Join(root, "pid"))
		testkit.Eventually(t, "Active() == 1 during foreground exec", testkit.Patience, func() bool {
			return h.x.Active() == 1
		})
		if err := os.WriteFile(gate, []byte("go"), 0o600); err != nil {
			t.Fatal(err)
		}
		end, rep := h.result(id)
		if end.Outcome != proto.OutcomeCompleted || rep.Err != nil {
			t.Fatalf("exec end %+v err %v", end, rep.Err)
		}
		testkit.Eventually(t, "Active() == 0 after foreground exec", testkit.Patience, func() bool {
			return h.x.Active() == 0
		})
	})

	t.Run("yielded background exec", func(t *testing.T) {
		h := newHost(t, t.TempDir(), "boot")
		w, root := h.world()
		gate := filepath.Join(root, "release")
		h.ok(hostexec.OpProcessStart, hostexec.StartReq{
			World:  w,
			Key:    "bg",
			Script: `echo $$ > pid; while [ ! -f release ]; do sleep 0.05; done; echo bye`,
		}, nil)
		_ = pidIn(t, filepath.Join(root, "pid"))
		testkit.Eventually(t, "Active() == 1 while background process is alive", testkit.Patience, func() bool {
			return h.x.Active() == 1
		})
		if err := os.WriteFile(gate, []byte("go"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, exit := h.readOut(w, "bg")
		if exit.Code != 0 {
			t.Fatalf("bg exit = %+v", exit)
		}
		testkit.Eventually(t, "Active() == 0 after background process exits", testkit.Patience, func() bool {
			return h.x.Active() == 0
		})
	})

	t.Run("shutdown", func(t *testing.T) {
		dir := t.TempDir()
		x, err := hostexec.New(hostexec.Config{Dir: dir, BootID: "boot", Shell: "/bin/sh"})
		if err != nil {
			t.Fatal(err)
		}
		h := &host{t: t, x: x, sink: newSink(), dir: dir}
		x.Attach(1, proto.Current, func(ch proto.Chunk) {
			h.sink.send(ch)
			go x.Ack(1, proto.Ack{ID: ch.ID, Seq: ch.Seq})
		})
		w, root := h.world()
		h.ok(hostexec.OpProcessStart, hostexec.StartReq{
			World:  w,
			Key:    "long",
			Script: `echo $$ > pid; while :; do sleep 0.05; done`,
		}, nil)
		_ = pidIn(t, filepath.Join(root, "pid"))
		testkit.Eventually(t, "Active() == 1 before Shutdown", testkit.Patience, func() bool {
			return h.x.Active() == 1
		})
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		h.x.Shutdown(ctx)
		testkit.Eventually(t, "Active() == 0 after Shutdown", testkit.Patience, func() bool {
			return h.x.Active() == 0
		})
	})
}

func TestTryCloseIdleAtomicallyGuardsBusyAndClosesIdle(t *testing.T) {
	h := newHost(t, t.TempDir(), "boot")
	w, root := h.world()
	gate := filepath.Join(root, "release")
	id := callID()
	b, err := json.Marshal(hostexec.ExecReq{
		World:  w,
		Script: `echo $$ > pid; while [ ! -f release ]; do sleep 0.05; done; echo ok`,
	})
	if err != nil {
		t.Fatal(err)
	}
	h.x.Call(proto.Call{ID: id, Kind: hostexec.OpExecRun, Payload: b, Epoch: 1, TimeoutMS: 20000})
	_ = pidIn(t, filepath.Join(root, "pid"))
	testkit.Eventually(t, "Active() == 1 while busy", testkit.Patience, func() bool {
		return h.x.Active() == 1
	})

	// While busy, TryCloseIdle must refuse and leave the executor open.
	if active, closed := h.x.TryCloseIdle(); closed || active != 1 {
		t.Fatalf("TryCloseIdle while busy = (%d, %v), want (1, false)", active, closed)
	}
	if err := os.WriteFile(gate, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}
	end, rep := h.result(id)
	if end.Outcome != proto.OutcomeCompleted || rep.Err != nil {
		t.Fatalf("busy exec after refused TryCloseIdle = (%+v, %v)", end, rep.Err)
	}
	testkit.Eventually(t, "Active() == 0 once finished", testkit.Patience, func() bool {
		return h.x.Active() == 0
	})

	// Once idle, TryCloseIdle closes the executor atomically so further calls do not run.
	if active, closed := h.x.TryCloseIdle(); !closed || active != 0 {
		t.Fatalf("TryCloseIdle while idle = (%d, %v), want (0, true)", active, closed)
	}
	marker := filepath.Join(root, "after-close")
	afterPayload, err := json.Marshal(hostexec.ExecReq{
		World:  w,
		Script: `touch after-close`,
	})
	if err != nil {
		t.Fatal(err)
	}
	h.x.Call(proto.Call{ID: callID(), Kind: hostexec.OpExecRun, Payload: afterPayload, Epoch: 1, TimeoutMS: 5000})
	if h.x.Active() != 0 {
		t.Fatalf("Active() after closed Call = %d, want 0", h.x.Active())
	}
	if _, statErr := os.Stat(marker); !os.IsNotExist(statErr) {
		t.Fatalf("closed executor ran command: stat=%v", statErr)
	}
}
