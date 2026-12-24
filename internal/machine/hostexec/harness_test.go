//go:build darwin || linux || windows

package hostexec_test

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/machine/hostexec"
	"github.com/mochyai/mochy/internal/machine/proto"
	"github.com/mochyai/mochy/internal/testkit"
)

// sink collects the chunks an Executor sends, per call.
type sink struct {
	mu     sync.Mutex
	chunks map[string][]proto.Chunk
	more   chan struct{}
}

func newSink() *sink { return &sink{chunks: map[string][]proto.Chunk{}, more: make(chan struct{}, 1)} }

func (s *sink) send(ch proto.Chunk) {
	s.mu.Lock()
	s.chunks[ch.ID] = append(s.chunks[ch.ID], ch)
	s.mu.Unlock()
	select {
	case s.more <- struct{}{}:
	default:
	}
}

func (s *sink) of(id string) []proto.Chunk {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]proto.Chunk(nil), s.chunks[id]...)
}

// ended waits for the End of id and returns all its chunks.
func (s *sink) ended(t *testing.T, id string) []proto.Chunk {
	t.Helper()
	return s.endedWithin(t, id, 20*time.Second)
}

func (s *sink) endedWithin(t *testing.T, id string, wait time.Duration) []proto.Chunk {
	t.Helper()
	deadline := time.After(wait)
	for {
		cs := s.of(id)
		if n := len(cs); n > 0 && cs[n-1].End != nil {
			return cs
		}
		select {
		case <-s.more:
		case <-time.After(50 * time.Millisecond):
		case <-deadline:
			t.Fatalf("call %s did not end", id)
		}
	}
}

// testShell runs scripts: POSIX sh on Unix, cmd.exe on Windows, whose
// dialect the Windows cases write in.
func testShell() string {
	if runtime.GOOS == "windows" {
		return os.Getenv("ComSpec")
	}
	return "/bin/sh"
}

type host struct {
	t    *testing.T
	x    *hostexec.Executor
	sink *sink
	dir  string
}

func newHost(t *testing.T, dir, boot string) *host {
	t.Helper()
	x, err := hostexec.New(hostexec.Config{Dir: dir, BootID: boot, Shell: testShell()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(x.Close)
	h := &host{t: t, x: x, sink: newSink(), dir: dir}
	x.Attach(1, proto.Current, h.sink.send)
	return h
}

func callID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return "c" + hex.EncodeToString(b)
}

// call runs op and returns its End and decoded Reply.
func (h *host) call(id, kind string, req any, timeout time.Duration) (proto.End, hostexec.Reply) {
	h.t.Helper()
	b, err := json.Marshal(req)
	if err != nil {
		h.t.Fatal(err)
	}
	h.x.Call(proto.Call{ID: id, Kind: kind, Payload: b, Epoch: 1, TimeoutMS: timeout.Milliseconds()})
	return h.resultWithin(id, max(20*time.Second, timeout+10*time.Second))
}

func (h *host) result(id string) (proto.End, hostexec.Reply) {
	h.t.Helper()
	return h.resultWithin(id, 20*time.Second)
}

func (h *host) resultWithin(id string, wait time.Duration) (proto.End, hostexec.Reply) {
	h.t.Helper()
	cs := h.sink.endedWithin(h.t, id, wait)
	var body []byte
	for i, c := range cs {
		if c.Seq != int64(i+1) {
			h.t.Fatalf("chunk %d has seq %d", i, c.Seq)
		}
		body = append(body, c.Data...)
	}
	var r hostexec.Reply
	if len(body) > 0 {
		if err := json.Unmarshal(body, &r); err != nil {
			h.t.Fatalf("reply %q: %v", body, err)
		}
	}
	return *cs[len(cs)-1].End, r
}

// ok runs op, requires a successful reply and decodes its result into out.
func (h *host) ok(kind string, req, out any) {
	h.t.Helper()
	end, r := h.call(callID(), kind, req, 20*time.Second)
	if end.Outcome != proto.OutcomeCompleted || r.Err != nil {
		h.t.Fatalf("%s: end %+v err %v", kind, end, r.Err)
	}
	if out != nil {
		if err := json.Unmarshal(r.Result, out); err != nil {
			h.t.Fatalf("%s result: %v", kind, err)
		}
	}
}

// refused runs op and returns the refusal code.
func (h *host) refused(kind string, req any) string {
	h.t.Helper()
	end, r := h.call(callID(), kind, req, 20*time.Second)
	if end.Outcome != proto.OutcomeCompleted || r.Err == nil {
		h.t.Fatalf("%s: end %+v reply %+v, want a refusal", kind, end, r)
	}
	return r.Err.Code
}

// world ensures a world over a fresh root.
func (h *host) world() (hostexec.World, string) {
	h.t.Helper()
	root := h.t.TempDir()
	key := "w-" + callID()
	var res hostexec.EnsureRes
	h.ok(hostexec.OpWorldEnsure, hostexec.EnsureReq{Key: key, Root: root}, &res)
	real, _ := filepath.EvalSymlinks(root)
	return hostexec.World{Key: key, Inc: res.Inc}, real
}

func (h *host) readOut(w hostexec.World, key string) (string, hostexec.Exit) {
	h.t.Helper()
	var out []byte
	var off int64
	for {
		var res hostexec.ProcReadRes
		h.ok(hostexec.OpProcessRead, hostexec.ProcReadReq{World: w, Key: key, Off: off, Max: 4096, WaitMS: 5000}, &res)
		out, off = append(out, res.Data...), res.Next
		if res.Exit != nil {
			return string(out), *res.Exit
		}
	}
}

func (h *host) exec(r hostexec.ExecReq, timeout time.Duration) (proto.End, hostexec.ExecRes) {
	h.t.Helper()
	end, rep := h.call(callID(), hostexec.OpExecRun, r, timeout)
	var res hostexec.ExecRes
	if end.Outcome == proto.OutcomeCompleted && rep.Err == nil {
		if err := json.Unmarshal(rep.Result, &res); err != nil {
			h.t.Fatal(err)
		}
	}
	return end, res
}

func pidIn(t *testing.T, path string) int {
	t.Helper()
	var pid int
	testkit.Eventually(t, "a pid in "+path, testkit.Patience, func() bool {
		b, _ := os.ReadFile(path)
		n, err := strconv.Atoi(strings.TrimSpace(string(b)))
		pid = n
		return err == nil && n > 0
	})
	return pid
}
