package docker_test

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/environment/sandbox/docker"
	"github.com/mochyai/mochy/internal/environment/sandbox/docker/dockertest"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
)

// A world is described with its owner, tree label, key, image and the old
// limits, listed for its owner only, and found by a unique ID prefix.
func TestInventory(t *testing.T) {
	t.Parallel()
	ctx := ctxT(t, time.Minute)
	p := dockertest.New(t)
	owner := kernel.OwnerID("o-" + randHex(6))
	key := execenv.WorldKey("branch/" + randHex(6))
	ref, err := p.Ensure(ctx, key, execenv.Spec{Owner: owner, Label: "tree-1"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Destroy(context.Background(), ref) })
	d, err := p.Describe(ctx, execenv.Ref{Provider: ref.Provider, Handle: ref.Handle[:12]})
	if err != nil {
		t.Fatal(err)
	}
	if d.Ref != ref || d.Owner != owner || d.Label != "tree-1" || d.Key != key || d.Image != docker.Defaults.Image ||
		d.State != "running" || !strings.HasPrefix(d.Status, "Up since ") || d.Created.IsZero() {
		t.Fatalf("Describe = %+v", d)
	}
	limits, _, err := docker.Exec(ctx, p, ref, "sh", "-c", "cat /sys/fs/cgroup/memory.max /sys/fs/cgroup/pids.max /sys/fs/cgroup/cpu.max")
	if err != nil || strings.Fields(limits)[0] != "2147483648" || strings.Fields(limits)[1] != "1024" || strings.Fields(limits)[2] != "200000" {
		t.Fatalf("limits = %q, %v; want 2GiB, 1024 pids, 2.0 cores", limits, err)
	}
	owned, err := p.Owned(ctx, owner)
	if err != nil || len(owned) != 1 || owned[0].Ref != ref || owned[0].Key != key {
		t.Fatalf("Owned = %+v, %v", owned, err)
	}
	if others, err := p.Owned(ctx, "o-nobody"); err != nil || len(others) != 0 {
		t.Fatalf("another owner's = %+v, %v", others, err)
	}
	if _, err := p.Describe(ctx, execenv.Ref{Provider: ref.Provider, Handle: "ffffffffffff"}); !errors.Is(err, execenv.ErrNotFound) {
		t.Fatalf("unknown = %v", err)
	}
}

// A stopped world is started again by Ensure, and a removed one made anew
// under a new Ref: the focus heals.
func TestEnsureHeals(t *testing.T) {
	t.Parallel()
	ctx := ctxT(t, 2*time.Minute)
	b := newBox(t)
	key, spec := execenv.WorldKey("heal/"+randHex(6)), execenv.Spec{Owner: "o-heal", Label: "t"}
	ref, err := b.p.Ensure(ctx, key, spec)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.p.Destroy(context.Background(), ref) })
	if err := docker.Stop(ctx, b.p, ref); err != nil {
		t.Fatal(err)
	}
	if again, err := b.p.Ensure(ctx, key, spec); err != nil || again != ref {
		t.Fatalf("after a stop: %v %v, want %v", again, err, ref)
	}
	if st, err := b.p.Inspect(ctx, ref); err != nil || !st.Alive {
		t.Fatalf("not running again: %+v %v", st, err)
	}
	if err := b.p.Destroy(ctx, ref); err != nil {
		t.Fatal(err)
	}
	healed, err := b.p.Ensure(ctx, key, spec)
	if err != nil || healed == ref {
		t.Fatalf("after a removal: %v %v", healed, err)
	}
	t.Cleanup(func() { _ = b.p.Destroy(context.Background(), healed) })
}

// The browser lists directories and regular files, links resolved, and
// refuses /proc, /sys, /dev and a link into them; a file opens for reading.
func TestBrowser(t *testing.T) {
	t.Parallel()
	ctx := ctxT(t, time.Minute)
	b := newBox(t)
	b.sh(t, `mkdir -p /tmp/br/sub && printf hello > /tmp/br/a.txt && ln -s /tmp/br/a.txt /tmp/br/link.txt &&
ln -s /proc /tmp/br/proc-link && ln -s /tmp/br/sub /tmp/br/dirlink && mkfifo /tmp/br/fifo`)
	br, err := b.w.Browser(ctx)
	if err != nil || br == nil {
		t.Fatalf("Browser = %v, %v", br, err)
	}
	entries, more, err := br.ListFiles(ctx, "/tmp/br", 100)
	if err != nil || more {
		t.Fatalf("ListFiles: %v %v", more, err)
	}
	got := map[string]execenv.BrowseEntry{}
	for _, e := range entries {
		got[e.Name] = e
	}
	if len(got) != 4 || !got["sub"].IsDir || !got["dirlink"].IsDir || got["a.txt"].Size != 5 || !got["link.txt"].IsRegular {
		t.Fatalf("entries = %+v", entries)
	}
	if _, more, err := br.ListFiles(ctx, "/tmp/br", 2); err != nil || !more {
		t.Fatalf("a short scan: %v %v", more, err)
	}
	for _, p := range []string{"/proc", "/sys/fs", "/dev/null", "/tmp/br/proc-link/self", "tmp"} {
		if _, _, err := br.ListFiles(ctx, p, 10); !errors.Is(err, execenv.ErrPathRefused) {
			t.Fatalf("%s: %v, want ErrPathRefused", p, err)
		}
	}
	f, err := br.OpenFile(ctx, "/tmp/br/link.txt")
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(f)
	if cerr := f.Close(); err != nil || cerr != nil || string(data) != "hello" || f.Entry.Name != "link.txt" {
		t.Fatalf("OpenFile = %q %+v %v %v", data, f.Entry, err, cerr)
	}
	if _, err := br.OpenFile(ctx, "/tmp/br/sub"); !errors.Is(err, execenv.ErrNotRegular) {
		t.Fatalf("a directory: %v", err)
	}
	if _, err := br.OpenFile(ctx, "/tmp/br/missing"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing: %v", err)
	}
}

// A terminal's shell exit code is reported once its output ended.
func TestTerminalWait(t *testing.T) {
	t.Parallel()
	ctx := ctxT(t, time.Minute)
	b := newBox(t)
	term, err := b.p.AttachTerminal(ctx, b.ref, execenv.TermSpec{Rows: 24, Cols: 80})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	if _, err := term.Write([]byte("exit 7\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(io.Discard, term); err != nil {
		t.Fatal(err)
	}
	tw := term.Waiter()
	if tw == nil {
		t.Fatal("docker terminal Waiter() = nil")
	}
	code, err := tw.Wait(ctx)
	if err != nil || code != 7 {
		t.Fatalf("Wait = %d %v, want 7", code, err)
	}
}

// Concurrent first calls on a fresh client (no Ping before) negotiate the
// API version once; run with -race, this reproduces the client's lazy
// negotiation racing its readers when the guard is missing.
func TestConcurrentFirstCallsNegotiateOnce(t *testing.T) {
	t.Parallel()
	dockertest.New(t) // skips without a daemon
	p, err := docker.New(dockertest.Config(), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	ctx := ctxT(t, time.Minute)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			var err error
			if i%2 == 0 {
				_, err = p.List(ctx, "nothing-"+execenv.Label(randHex(4)))
			} else {
				_, err = p.Owned(ctx, "o-nobody")
			}
			if err != nil {
				t.Errorf("first call: %v", err)
			}
		})
	}
	wg.Wait()
}
