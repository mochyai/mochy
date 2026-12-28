package execenv_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"iter"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/app"
	"github.com/mochyai/mochy/internal/machine/domain"
	machineenv "github.com/mochyai/mochy/internal/machine/execenv"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

// What the provider makes of the daemon's reply is checked without a
// daemon: a scripted Machines answers each op with the bytes and the outcome
// the case names. The daemon is the user's own binary, but a reply it
// garbles (a version skew, a bug) must come back as an error naming the op,
// never as a panic, a partial result or a success.

type reply func() iter.Seq2[domain.BodyChunk, error]

// body is a completed call whose body arrives in parts.
func body(parts ...string) reply {
	return func() iter.Seq2[domain.BodyChunk, error] {
		return func(yield func(domain.BodyChunk, error) bool) {
			for i, p := range parts {
				c := domain.BodyChunk{Seq: kernel.Seq(i + 1), Data: []byte(p)}
				if !yield(c, nil) {
					return
				}
			}
			end := domain.Completed()
			yield(domain.BodyChunk{Seq: kernel.Seq(len(parts) + 1), End: &end}, nil)
		}
	}
}

// ends is a call that ends with o and no body.
func ends(o domain.Outcome) reply {
	return func() iter.Seq2[domain.BodyChunk, error] {
		return func(yield func(domain.BodyChunk, error) bool) {
			yield(domain.BodyChunk{Seq: 1, End: &o}, nil)
		}
	}
}

// fails is an Invoke that returns err.
func fails(err error) reply {
	return func() iter.Seq2[domain.BodyChunk, error] {
		return func(yield func(domain.BodyChunk, error) bool) { yield(domain.BodyChunk{}, err) }
	}
}

// silent is an Invoke whose stream ends with no outcome at all.
func silent() reply {
	return func() iter.Seq2[domain.BodyChunk, error] { return func(func(domain.BodyChunk, error) bool) {} }
}

type scripted struct {
	clock kernel.Clock
	proto domain.ProtocolVersion
	noFS  bool
	mu    sync.Mutex
	ops   map[domain.OpKind]func(n int) reply
	reqs  map[domain.OpKind][]app.InvokeRequest
	// kept are the ops handed to Defer: the orders the daemon gets at its
	// next connection.
	kept []domain.OpKind
}

func newScripted() *scripted {
	s := &scripted{clock: logicalclock.New(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)),
		ops: map[domain.OpKind]func(int) reply{}, reqs: map[domain.OpKind][]app.InvokeRequest{}}
	s.on("world.ensure", func(int) reply { return body(`{"result":{"inc":"i1"}}`) })
	return s
}

func (s *scripted) on(kind domain.OpKind, r func(n int) reply) { s.ops[kind] = r }

func (s *scripted) once(kind domain.OpKind, r reply) { s.on(kind, func(int) reply { return r }) }

func (s *scripted) GetStatus(_ context.Context, owner kernel.OwnerID, id kernel.MachineID) (domain.StatusView, error) {
	return domain.StatusView{ID: id, Owner: owner, Presence: domain.PresenceOnline,
		ProtocolVersion: s.proto,
		Capabilities:    domain.Capabilities{FS: !s.noFS, Process: true}}, nil
}

func (s *scripted) provider() *machineenv.Provider {
	return machineenv.New(s, s.clock, 0, 32<<20)
}

func TestMachineDriverAndNoFSBrowser(t *testing.T) {
	s := newScripted()
	d := s.provider().Driver()
	if d.Provisioner == nil || d.Dialer == nil || d.Deferrer == nil {
		t.Fatalf("machine Driver() missing expected capability: %+v", d)
	}
	if d.Inventory != nil || d.Suspender != nil || d.VolumeCleaner != nil || d.DaemonInfo != nil {
		t.Fatalf("machine Driver() exposed unexpected capability: %+v", d)
	}
	s.noFS = true
	w := s.world(t)
	br, err := w.Browser(t.Context())
	if err != nil || br != nil {
		t.Fatalf("Browser without FS capability = (%v, %v), want (nil, nil)", br, err)
	}
	ext, err := w.FS().Extensions(t.Context())
	if err != nil || ext != (execenv.FSExtensions{}) {
		t.Fatalf("unsupportedFS.Extensions = (%+v, %v), want zero", ext, err)
	}
}

func (s *scripted) Defer(_ context.Context, _ kernel.OwnerID, _ kernel.MachineID, _ domain.CallID, op domain.Op) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.kept = append(s.kept, op.Kind)
	return nil
}

func (s *scripted) deferred() []domain.OpKind {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]domain.OpKind(nil), s.kept...)
}

func (s *scripted) Invoke(_ context.Context, req app.InvokeRequest) iter.Seq2[domain.BodyChunk, error] {
	s.mu.Lock()
	kind := req.Op.Kind
	s.reqs[kind] = append(s.reqs[kind], req)
	n := len(s.reqs[kind])
	script := s.ops[kind]
	s.mu.Unlock()
	if script == nil {
		return fails(errors.New("scripted: no reply for " + string(kind)))()
	}
	return script(n)()
}

func (s *scripted) requests(kind domain.OpKind) []app.InvokeRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]app.InvokeRequest(nil), s.reqs[kind]...)
}

func (s *scripted) world(t *testing.T) execenv.World { return s.worldTimeout(t, 0) }

// worldTimeout is a world whose provider bounds a call by timeout beyond its
// own wait; zero is the provider's default.
func (s *scripted) worldTimeout(t *testing.T, timeout time.Duration) execenv.World {
	t.Helper()
	p := machineenv.New(s, s.clock, timeout, 32<<20)
	const owner = kernel.OwnerID("o1")
	ref, err := p.Ensure(t.Context(), machineenv.WorldKey("m1", "mount"), execenv.Spec{Owner: owner, Root: "/mount"})
	if err != nil {
		t.Fatal(err)
	}
	w, err := p.Open(t.Context(), ref)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// op is one provider operation with the result it must not produce when the
// reply is garbled: zero reports whether the result is the zero value.
type op struct {
	kind string
	do   func(ctx context.Context, w execenv.World) (zero bool, err error)
}

var (
	opRead = op{"fs.read", func(ctx context.Context, w execenv.World) (bool, error) {
		data, v, err := w.FS().Read(ctx, execenv.Target{Path: "f"}, 0, 10)
		return data == nil && v == "", err
	}}
	opStat = op{"fs.stat", func(ctx context.Context, w execenv.World) (bool, error) {
		i, err := w.FS().Stat(ctx, execenv.Target{Path: "f"})
		return i == execenv.Info{}, err
	}}
	opReadDir = op{"fs.readdir", func(ctx context.Context, w execenv.World) (bool, error) {
		es, err := w.FS().ReadDir(ctx, execenv.Target{Path: "d"})
		return es == nil, err
	}}
	opWalk = op{"fs.walk", func(ctx context.Context, w execenv.World) (bool, error) {
		r, err := w.FS().Walk(ctx, execenv.Target{Path: "d"}, execenv.WalkSpec{})
		return len(r.Entries) == 0 && !r.Truncated, err
	}}
	opWrite = op{"fs.write", func(ctx context.Context, w execenv.World) (bool, error) {
		v, err := w.FS().Write(ctx, execenv.Target{Path: "f"}, []byte("x"), execenv.Any())
		return v == "", err
	}}
	opProcRead = op{"process.read", func(ctx context.Context, w execenv.World) (bool, error) {
		c, err := w.Process().Read(ctx, "k", 0, 10)
		return c.Data == nil && c.Exit == nil && c.Next == 0, err
	}}
	opProcWait = op{"process.wait", func(ctx context.Context, w execenv.World) (bool, error) {
		e, err := w.Process().Wait(ctx, "k")
		return e == execenv.Exit{}, err
	}}
)

// A reply that is not the op's result is an error that names the op and
// leaves nothing of it in the result. A daemon that answers is not gone and
// not unreachable, so neither error class of those applies: the first would
// let a stop count as done, the second would defer it for a retry.
func TestMalformedDaemonRepliesAreErrorsNamingTheOp(t *testing.T) {
	for _, tc := range []struct {
		name  string
		op    op
		reply reply
	}{
		{"not json", opRead, body(`not json`)},
		{"empty body", opRead, body()},
		{"cut in the middle", opRead, body(`{"result":{"data":"`)},
		{"result is a string", opRead, body(`{"result":"oops"}`)},
		{"data is not base64", opRead, body(`{"result":{"data":"!!not base64!!"}}`)},
		{"size is text", opStat, body(`{"result":{"size":"big"}}`)},
		{"size overflows", opStat, body(`{"result":{"size":99999999999999999999}}`)},
		{"entries are numbers", opReadDir, body(`{"result":{"entries":[1,2]}}`)},
		{"walk entries are numbers", opWalk, body(`{"result":{"entries":[1,2]}}`)},
		{"write result is a list", opWrite, body(`{"result":[]}`)},
		{"next is text", opProcRead, body(`{"result":{"next":"x"}}`)},
		{"exit is text", opProcWait, body(`{"result":{"exit":"gone"}}`)},
		{"error is a string", opRead, body(`{"err":"boom"}`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newScripted()
			w := m.world(t)
			m.once(domain.OpKind(tc.op.kind), tc.reply)
			zero, err := tc.op.do(t.Context(), w)
			if err == nil {
				t.Fatal("a garbled reply was accepted")
			}
			if !zero {
				t.Fatal("a garbled reply left part of a result")
			}
			if !strings.Contains(err.Error(), tc.op.kind) {
				t.Fatalf("error %q does not name %s", err, tc.op.kind)
			}
			for _, class := range []error{execenv.ErrNotFound, execenv.ErrUnavailable, execenv.ErrOffline, execenv.ErrDeferred} {
				if errors.Is(err, class) {
					t.Fatalf("error %q reads as %v", err, class)
				}
			}
		})
	}
}

// A body that arrives in several chunks is one reply: the cut falls inside a
// token as well as between them.
func TestReplyBodyIsJoinedAcrossChunks(t *testing.T) {
	m := newScripted()
	w := m.world(t)
	m.once("fs.read", body(`{"res`, `ult":{"da`, `ta":"aGk=","version":"v`, `7"}}`))
	data, v, err := w.FS().Read(t.Context(), execenv.Target{Path: "f"}, 0, 10)
	if err != nil || string(data) != "hi" || v != "v7" {
		t.Fatalf("read %q version %q: %v", data, v, err)
	}
}

// The daemon's answer decides the class of the error: how the call ended on
// the machine's side, or the error the machine context itself returns.
func TestCallEndingsMapToTheProviderVocabulary(t *testing.T) {
	for _, tc := range []struct {
		name    string
		reply   reply
		want    error // nil: any error carrying the text, none of the classes
		offline bool
		text    string
	}{
		{name: "op failed", reply: ends(domain.OpFailed("disk on fire")), text: "disk on fire"},
		{name: "revoked", reply: ends(domain.Failed(domain.FailureRevoked)), want: execenv.ErrNotFound},
		{name: "offline", reply: ends(domain.Failed(domain.FailureOffline)), want: execenv.ErrUnavailable, offline: true},
		{name: "timed out", reply: ends(domain.TimedOut()), want: execenv.ErrUnavailable},
		{name: "lost with its holder", reply: ends(domain.Lost()), want: execenv.ErrUnavailable},
		{name: "no outcome", reply: silent(), want: execenv.ErrUnavailable},
		{name: "machine offline", reply: fails(domain.ErrMachineOffline), want: execenv.ErrUnavailable, offline: true},
		{name: "stale epoch", reply: fails(domain.ErrStaleEpoch), want: execenv.ErrUnavailable},
		{name: "connection closed", reply: fails(app.ErrConnClosed), want: execenv.ErrUnavailable},
		{name: "lease lost", reply: fails(app.ErrLeaseLost), want: execenv.ErrUnavailable},
		{name: "machine revoked", reply: fails(domain.ErrMachineRevoked), want: execenv.ErrNotFound},
		{name: "not the owner", reply: fails(domain.ErrNotOwner), want: execenv.ErrNotFound},
		{name: "unknown call", reply: fails(app.ErrNotFound), want: execenv.ErrNotFound},
		{name: "no such capability", reply: fails(domain.ErrCapabilityMissing), want: execenv.ErrUnsupported},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newScripted()
			w := m.world(t)
			m.once("fs.stat", tc.reply)
			_, err := w.FS().Stat(t.Context(), execenv.Target{Path: "f"})
			if err == nil {
				t.Fatal("no error")
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("error %q, want %v", err, tc.want)
			}
			if got := errors.Is(err, execenv.ErrOffline); got != tc.offline {
				t.Fatalf("error %q ErrOffline = %v, want %v", err, got, tc.offline)
			}
			if tc.text != "" {
				if !strings.Contains(err.Error(), tc.text) {
					t.Fatalf("error %q lost the daemon's text %q", err, tc.text)
				}
				for _, class := range []error{execenv.ErrNotFound, execenv.ErrUnavailable, execenv.ErrOffline} {
					if errors.Is(err, class) {
						t.Fatalf("a failed op reads as %v: %q", class, err)
					}
				}
			}
		})
	}
}

// The error a daemon names in its reply becomes the provider's error of that
// class, with the daemon's text kept; one it does not know is an error that
// carries the code and the text.
func TestDaemonErrorCodesMapToTheProviderVocabulary(t *testing.T) {
	for _, tc := range []struct {
		code string
		want error
	}{
		{"world_gone", execenv.ErrNotFound},
		{"no_key", execenv.ErrNotFound},
		{"not_exist", fs.ErrNotExist},
		{"conflict", execenv.ErrVersionConflict},
		{"unavailable", execenv.ErrUnavailable},
	} {
		t.Run(tc.code, func(t *testing.T) {
			m := newScripted()
			w := m.world(t)
			m.once("fs.stat", body(`{"err":{"code":"`+tc.code+`","msg":"the daemon says so"}}`))
			_, err := w.FS().Stat(t.Context(), execenv.Target{Path: "f"})
			if !errors.Is(err, tc.want) || !strings.Contains(err.Error(), "the daemon says so") {
				t.Fatalf("code %s gave %v, want %v with the daemon's text", tc.code, err, tc.want)
			}
		})
	}

	t.Run("no_stdin", func(t *testing.T) {
		m := newScripted()
		w := m.world(t)
		m.once("process.input", body(`{"err":{"code":"no_stdin"}}`))
		if err := w.Process().Write(t.Context(), "k", []byte("x")); !errors.Is(err, execenv.ErrStdinClosed) {
			t.Fatalf("Write: %v, want ErrStdinClosed", err)
		}
	})
	t.Run("search", func(t *testing.T) {
		m := newScripted()
		w := m.world(t)
		m.once("fs.grep", body(`{"err":{"code":"search","msg":"bad pattern: missing )"}}`))
		ext, err := w.FS().Extensions(t.Context())
		if err != nil || ext.Searcher == nil {
			t.Fatalf("Extensions = %+v, %v", ext, err)
		}
		_, err = ext.Searcher.Grep(t.Context(), execenv.GrepQuery{Pattern: "("})
		if err == nil || err.Error() != "bad pattern: missing )" {
			t.Fatalf("Grep: %v, want the search's own reason alone", err)
		}
	})
	t.Run("unknown code", func(t *testing.T) {
		m := newScripted()
		w := m.world(t)
		m.once("fs.stat", body(`{"err":{"code":"from_the_future","msg":"new rule"}}`))
		_, err := w.FS().Stat(t.Context(), execenv.Target{Path: "f"})
		if err == nil || !strings.Contains(err.Error(), "from_the_future") || !strings.Contains(err.Error(), "new rule") {
			t.Fatalf("Stat: %v, want the code and the text", err)
		}
		for _, class := range []error{execenv.ErrNotFound, execenv.ErrUnavailable, execenv.ErrVersionConflict, fs.ErrNotExist} {
			if errors.Is(err, class) {
				t.Fatalf("an unknown code reads as %v", class)
			}
		}
	})
}

// A long poll that comes back empty is asked again at the same offset with
// a fresh call, and each call outlives the wait it asks the daemon for.
// Without that a quiet command would time out its own read.
func TestEmptyLongPollsAreAskedAgain(t *testing.T) {
	m := newScripted()
	w := m.worldTimeout(t, time.Second) // far under the wait, so only the wait can make room
	m.on("process.read", func(n int) reply {
		if n < 4 {
			return body(`{"result":{"next":0}}`)
		}
		return body(`{"result":{"data":"bGF0ZQ==","next":4}}`)
	})
	c, err := w.Process().Read(t.Context(), "k", 0, 100)
	if err != nil || string(c.Data) != "late" || c.Next != 4 || c.Exit != nil {
		t.Fatalf("chunk %+v: %v", c, err)
	}
	reqs := m.requests("process.read")
	if len(reqs) != 4 {
		t.Fatalf("%d calls for 3 empty polls and one with data, want 4", len(reqs))
	}
	seen := map[domain.CallID]bool{}
	for _, r := range reqs {
		if seen[r.CallID] {
			t.Fatalf("call id %s used twice: a later poll would attach to an ended call", r.CallID)
		}
		seen[r.CallID] = true
		var p struct {
			Off    int64 `json:"off"`
			WaitMS int64 `json:"wait_ms"`
		}
		if err := json.Unmarshal(r.Op.Payload, &p); err != nil {
			t.Fatal(err)
		}
		if p.Off != 0 || p.WaitMS <= 0 {
			t.Fatalf("poll at offset %d waiting %dms, want offset 0 and a wait", p.Off, p.WaitMS)
		}
		if room := r.Deadline.Sub(m.clock.Now()); room <= time.Duration(p.WaitMS)*time.Millisecond {
			t.Fatalf("the call may run %v, no more than the %dms the daemon is asked to wait", room, p.WaitMS)
		}
	}
}

// A reader that gives up during an empty poll gets its own ctx error, not
// one from the reply, and the provider asks no more.
func TestEmptyLongPollEndsWithTheCallersContext(t *testing.T) {
	m := newScripted()
	w := m.world(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	m.on("process.read", func(n int) reply {
		if n == 3 {
			cancel()
		}
		return body(`{"result":{"next":0}}`)
	})
	if _, err := w.Process().Read(ctx, "k", 0, 100); !errors.Is(err, context.Canceled) {
		t.Fatalf("Read: %v, want context.Canceled", err)
	}
	if n := len(m.requests("process.read")); n != 3 {
		t.Fatalf("%d polls, want 3 (none after the cancel)", n)
	}
}

// A kill or a release the daemon never got is kept for its next connection
// as a deferred release, which stops the command and frees its record
// whichever of the two was asked. One the daemon answered, with a refusal as
// well, is not kept: its answer is final and a retry would only repeat it.
func TestStopNotReachedIsKeptForTheDaemon(t *testing.T) {
	stops := map[string]struct {
		op  domain.OpKind // the daemon op the call makes
		run func(execenv.World, context.Context) error
	}{
		"kill": {"process.kill", func(w execenv.World, ctx context.Context) error {
			return w.Process().Kill(ctx, "k", time.Second)
		}},
		"release": {"process.release", func(w execenv.World, ctx context.Context) error {
			return w.Process().Release(ctx, "k")
		}},
	}
	for name, stop := range stops {
		t.Run(name, func(t *testing.T) {
			t.Run("daemon refuses", func(t *testing.T) {
				m := newScripted()
				w := m.world(t)
				m.once(stop.op, body(`{"err":{"code":"invalid","msg":"no"}}`))
				err := stop.run(w, t.Context())
				if err == nil || errors.Is(err, execenv.ErrDeferred) || len(m.deferred()) != 0 {
					t.Fatalf("a refused %s: %v, kept %v, want the refusal and nothing kept", name, err, m.deferred())
				}
			})
			t.Run("machine offline", func(t *testing.T) {
				m := newScripted()
				w := m.world(t)
				m.once(stop.op, fails(domain.ErrMachineOffline))
				err := stop.run(w, t.Context())
				if !errors.Is(err, execenv.ErrDeferred) || !errors.Is(err, execenv.ErrUnavailable) || len(m.deferred()) != 1 || m.deferred()[0] != "process.release" {
					t.Fatalf("a %s to an offline machine: %v, kept %v, want it deferred once", name, err, m.deferred())
				}
			})
			t.Run("caller gives up", func(t *testing.T) {
				m := newScripted()
				w := m.world(t)
				ctx, cancel := context.WithCancel(t.Context())
				m.once(stop.op, func() iter.Seq2[domain.BodyChunk, error] {
					return func(yield func(domain.BodyChunk, error) bool) {
						cancel()
						yield(domain.BodyChunk{}, ctx.Err())
					}
				})
				err := stop.run(w, ctx)
				if !errors.Is(err, execenv.ErrDeferred) || !errors.Is(err, context.Canceled) || len(m.deferred()) != 1 || m.deferred()[0] != "process.release" {
					t.Fatalf("a %s cut short by its caller: %v, kept %v, want it deferred once", name, err, m.deferred())
				}
			})
		})
	}
}
