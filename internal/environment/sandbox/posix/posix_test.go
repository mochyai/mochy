package posix

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"math"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

func TestParsePollReply(t *testing.T) {
	t.Parallel()
	t.Run("GoneAndBad", func(t *testing.T) {
		if _, err := ParsePollReply("docker", "k1", 0, 100, []byte("gone\n"), nil); !errors.Is(err, execenv.ErrNotFound) {
			t.Fatalf("gone err = %v, want ErrNotFound", err)
		}
		if _, err := ParsePollReply("docker", "k1", 10, 100, []byte("bad 5\n"), nil); err == nil {
			t.Fatal("bad reply succeeded, want error")
		}
	})

	t.Run("ValidAndRotated", func(t *testing.T) {
		p, err := ParsePollReply("docker", "k1", 0, 10, []byte("x 0 5 ex1 5 0\nhello"), nil)
		if err != nil {
			t.Fatalf("valid reply: %v", err)
		}
		if !p.Sealed() || p.Exit() != (execenv.Exit{Code: 0}) || p.Exec != "ex1" || string(p.Data) != "hello" || p.From != 0 || p.Size != 5 {
			t.Fatalf("polled = %+v", p)
		}
		// Rotated output: from > off is allowed when off <= from <= size.
		r, err := ParsePollReply("e2b", "k1", 0, 10, []byte("r 0 20 - 4 16\nabcd"), nil)
		if err != nil {
			t.Fatalf("rotated reply: %v", err)
		}
		if r.Sealed() || r.From != 16 || string(r.Data) != "abcd" {
			t.Fatalf("rotated = %+v", r)
		}
	})

	t.Run("MalformedRejected", func(t *testing.T) {
		cases := []struct {
			name string
			off  int64
			max  int
			out  string
		}{
			{"missing newline", 0, 10, "x 0 0 - 0 0"},
			{"unknown kind", 0, 10, "z 0 0 - 0 0\n"},
			{"bad code int", 0, 10, "x abc 0 - 0 0\n"},
			{"bad size int", 0, 10, "x 0 nope - 0 0\n"},
			{"bad n int", 0, 10, "x 0 5 - nope 0\n"},
			{"bad from int", 0, 10, "x 0 5 - 0 nope\n"},
			{"negative n", 0, 10, "r 0 5 - -1 0\n"},
			{"n exceeds max", 0, 3, "r 0 5 - 4 0\nabcd"},
			{"n mismatch body", 0, 10, "r 0 5 - 5 0\nabc"},
			{"from before off", 5, 10, "r 0 10 - 2 3\nab"},
			{"from past size", 0, 10, "r 0 5 - 0 6\n"},
			{"negative size", 0, 10, "r 0 -1 - 0 0\n"},
			{"n exceeds size minus from", 0, 10, "r 0 5 - 4 3\nabcd"},
		}
		for _, tc := range cases {
			if _, err := ParsePollReply("docker", "k1", tc.off, tc.max, []byte(tc.out), nil); err == nil {
				t.Errorf("%s: ParsePollReply(%q) succeeded, want error", tc.name, tc.out)
			}
		}
	})
}

func TestExitFromCode(t *testing.T) {
	t.Parallel()
	cases := []struct {
		code int
		want execenv.Exit
	}{
		{0, execenv.Exit{Code: 0}},
		{127, execenv.Exit{Code: 127}},
		{128, execenv.Exit{Code: 128}},
		{129, execenv.Exit{Code: -1, Signal: "HUP"}},
		{137, execenv.Exit{Code: -1, Signal: "KILL"}},
		{143, execenv.Exit{Code: -1, Signal: "TERM"}},
		{191, execenv.Exit{Code: -1, Signal: "63"}},
		{192, execenv.Exit{Code: -1, Signal: "64"}},
		{193, execenv.Exit{Code: 193}},
	}
	for _, tc := range cases {
		if got := ExitFromCode(tc.code); got != tc.want {
			t.Errorf("ExitFromCode(%d) = %+v, want %+v", tc.code, got, tc.want)
		}
	}
}

func TestKillGraceTenths(t *testing.T) {
	t.Parallel()
	cases := []struct {
		grace time.Duration
		want  string
	}{
		{-5 * time.Millisecond, "0"},
		{0, "0"},
		{time.Nanosecond, "1"},
		{100 * time.Millisecond, "1"},
		{100*time.Millisecond + 500*time.Microsecond, "2"},
		{200 * time.Millisecond, "2"},
	}
	for _, tc := range cases {
		if got := KillGraceTenths(tc.grace); got != tc.want {
			t.Errorf("KillGraceTenths(%v) = %q, want %q", tc.grace, got, tc.want)
		}
	}
}

func TestPollWait(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	clk := logicalclock.New(t0)

	// No deadline uses provider maxWait (Docker 5s, E2B 2s).
	if w, ok := PollWait(context.Background(), clk, 5*time.Second); !ok || w != 5*time.Second {
		t.Fatalf("no deadline 5s = (%v, %v)", w, ok)
	}
	if w, ok := PollWait(context.Background(), clk, 2*time.Second); !ok || w != 2*time.Second {
		t.Fatalf("no deadline 2s = (%v, %v)", w, ok)
	}

	// Deadline near clock.Now() respects 150ms margin and 20ms floor.
	ctx, cancel := context.WithDeadline(context.Background(), t0.Add(time.Second))
	defer cancel()
	if w, ok := PollWait(ctx, clk, 5*time.Second); !ok || w != 850*time.Millisecond {
		t.Fatalf("1s deadline = (%v, %v), want (850ms, true)", w, ok)
	}

	// Advancing logical clock past deadline - 170ms returns ok=false.
	clk.AdvanceTo(t0.Add(840 * time.Millisecond))
	if w, ok := PollWait(ctx, clk, 5*time.Second); ok || w != 0 {
		t.Fatalf("near expired = (%v, %v), want (0, false)", w, ok)
	}
}

func TestTTYBufferSemantics(t *testing.T) {
	t.Parallel()
	t.Run("PrefixRetentionAndOverflowSafeRead", func(t *testing.T) {
		b := NewTTYBuffer(5)
		b.Append([]byte("abc"))
		b.Append([]byte("defgh")) // only "de" fits; "fgh" drained
		b.MarkEOF()

		sealCalls := 0
		waitSeal := func(context.Context) (execenv.Exit, error) {
			sealCalls++
			return execenv.Exit{Code: 7}, nil
		}
		// Huge maxBytes must not overflow off + int64(maxBytes).
		c, err := b.Read(context.Background(), "docker", 2, math.MaxInt, waitSeal)
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		if string(c.Data) != "cde" || c.Next != 5 || c.Exit == nil || c.Exit.Code != 7 {
			t.Fatalf("chunk = %+v", c)
		}
		// Mutating returned Data must not affect internal buffer.
		c.Data[0] = 'Z'
		c2, err := b.Read(context.Background(), "docker", 0, 5, waitSeal)
		if err != nil || string(c2.Data) != "abcde" {
			t.Fatalf("immutable check = %q, %v", c2.Data, err)
		}
		if sealCalls != 1 {
			t.Fatalf("waitSeal calls = %d, want 1 (cached)", sealCalls)
		}
	})

	t.Run("FinishLostAndIdempotentClose", func(t *testing.T) {
		b := NewTTYBuffer(16)
		b.FinishLost()
		ex, err := b.Wait(context.Background(), func(context.Context) (execenv.Exit, error) {
			t.Fatal("waitSeal must not be called after FinishLost")
			return execenv.Exit{}, nil
		})
		if err != nil || !ex.Lost {
			t.Fatalf("Wait after FinishLost = %+v, %v", ex, err)
		}
		if !b.Close() {
			t.Fatal("first Close = false, want true")
		}
		if b.Close() {
			t.Fatal("second Close = true, want false")
		}
	})

	t.Run("InvalidBoundsRejected", func(t *testing.T) {
		b := NewTTYBuffer(16)
		b.Append([]byte("hi"))
		if _, err := b.Read(context.Background(), "docker", -1, 10, nil); err == nil {
			t.Fatal("Read with negative off succeeded, want error")
		}
		if _, err := b.Read(context.Background(), "docker", 0, 0, nil); err == nil {
			t.Fatal("Read with maxBytes=0 succeeded, want error")
		}
		if _, err := b.Read(context.Background(), "docker", 0, -5, nil); err == nil {
			t.Fatal("Read with negative maxBytes succeeded, want error")
		}
	})

	t.Run("ConcurrentReaders", func(t *testing.T) {
		b := NewTTYBuffer(64)
		var wg sync.WaitGroup
		for range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				c, err := b.Read(context.Background(), "e2b", 0, 64, func(context.Context) (execenv.Exit, error) {
					return execenv.Exit{Code: 0}, nil
				})
				if err != nil || string(c.Data) != "ping" {
					t.Errorf("concurrent read = %q, %v", c.Data, err)
				}
			}()
		}
		b.Append([]byte("ping"))
		b.MarkEOF()
		wg.Wait()
	})
}

func TestDeferredQueueConcurrent(t *testing.T) {
	t.Parallel()
	var q DeferredQueue
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			q.Record("w1", execenv.StartKey("k"+string(rune('0'+n))))
		}(i)
	}
	wg.Wait()
	keys := q.Take("w1")
	if len(keys) != 8 {
		t.Fatalf("Take(w1) len = %d, want 8", len(keys))
	}
	if again := q.Take("w1"); len(again) != 0 {
		t.Fatalf("second Take(w1) = %v, want empty", again)
	}
	q.Record("w2", "k1")
	q.Forget("w2")
	if got := q.Take("w2"); len(got) != 0 {
		t.Fatalf("Take(w2) after Forget = %v, want empty", got)
	}

	// Concurrent Record + Take + Forget across overlapping IDs must stay race-free.
	var raceWG sync.WaitGroup
	for i := range 8 {
		raceWG.Add(3)
		go func(n int) {
			defer raceWG.Done()
			for j := range 20 {
				q.Record("shared", execenv.StartKey("k"+string(rune('0'+n))+string(rune('a'+j))))
			}
		}(i)
		go func() {
			defer raceWG.Done()
			for range 20 {
				_ = q.Take("shared")
			}
		}()
		go func() {
			defer raceWG.Done()
			for range 10 {
				q.Forget("shared")
			}
		}()
	}
	raceWG.Wait()
}

func TestWalkAndHashCollectors(t *testing.T) {
	t.Parallel()
	t.Run("BudgetAndEscape", func(t *testing.T) {
		wc := NewWalkCollector(nil, 2, 0)
		// Includes parent escape "../escape", valid entries, split chunks, and 3rd entry hitting budget.
		in := []byte("10 100 ./b/file.txt\x005 101 ./../escape\x004 102 ./a.txt\x009 103 ./c.txt\x00")
		var stopErr error
		for i := 0; i < len(in); i += 5 {
			if _, err := wc.Write(in[i:min(i+5, len(in))]); err != nil {
				stopErr = err
				break
			}
		}
		if !errors.Is(stopErr, ErrStopStream) {
			t.Fatalf("err = %v, want ErrStopStream", stopErr)
		}
		res := wc.Finish(false)
		if !res.Truncated {
			t.Fatal("Truncated = false, want true")
		}
		wantRels := []string{"a.txt", "b/file.txt"}
		var gotRels []string
		for _, e := range res.Entries {
			gotRels = append(gotRels, e.Rel)
		}
		if !slices.Equal(gotRels, wantRels) {
			t.Fatalf("rels = %v, want %v", gotRels, wantRels)
		}
		stdin := BuildHashStdin(res.Entries, 10)
		if !bytes.Contains(stdin, []byte("./a.txt\x00")) || !bytes.Contains(stdin, []byte("./b/file.txt\x00")) {
			t.Fatalf("stdin = %q", stdin)
		}
		sumA := string(bytes.Repeat([]byte("ab"), 32))
		sumB := string(bytes.Repeat([]byte("cd"), 32))
		hc := NewHashCollector(res.Entries)
		// Feed chunked hash writes across record boundaries plus escape and unterminated tail.
		hashPayload := []byte(sumA + "  ./a.txt\x00" + sumB + "  ./../escape\x00" + sumB + "  ./b/file.txt\x00trailing_no_nul")
		for i := 0; i < len(hashPayload); i += 11 {
			if _, err := hc.Write(hashPayload[i:min(i+11, len(hashPayload))]); err != nil {
				t.Fatalf("HashCollector.Write: %v", err)
			}
		}
		if gotA := hex.EncodeToString(res.Entries[0].SHA256); gotA != sumA {
			t.Fatalf("a.txt SHA256 = %q, want %q", gotA, sumA)
		}
		if gotB := hex.EncodeToString(res.Entries[1].SHA256); gotB != sumB {
			t.Fatalf("b/file.txt SHA256 = %q, want %q", gotB, sumB)
		}
	})

	t.Run("UnterminatedTailDroppedWithoutBudgetHit", func(t *testing.T) {
		wc := NewWalkCollector(nil, 10, 0)
		in := []byte("4 102 ./ok.txt\x007 104 ./partial_no_nul")
		if _, err := wc.Write(in); err != nil {
			t.Fatalf("Write: %v", err)
		}
		res := wc.Finish(false)
		if res.Truncated || len(res.Entries) != 1 || res.Entries[0].Rel != "ok.txt" {
			t.Fatalf("Finish = %+v, want single ok.txt and Truncated=false", res)
		}
	})
}

func TestResolveBrowserPathEdgeCases(t *testing.T) {
	t.Parallel()
	// Empty LinkTarget on symlink must fail closed with ErrPathRefused.
	if _, _, err := ResolveBrowserPath("/badlink", func(string) (BrowserStat, error) {
		return BrowserStat{IsSymlink: true, LinkTarget: ""}, nil
	}); !errors.Is(err, execenv.ErrPathRefused) {
		t.Fatalf("empty symlink target err = %v, want ErrPathRefused", err)
	}
	// Exactly MaxSymlinkHops succeeds; MaxSymlinkHops+1 fails.
	chain := func(n int) func(string) (BrowserStat, error) {
		return func(v string) (BrowserStat, error) {
			for i := range n {
				if v == "/l"+string(rune('0'+i)) {
					return BrowserStat{IsSymlink: true, LinkTarget: "/l" + string(rune('0'+i+1))}, nil
				}
			}
			return BrowserStat{IsRegular: true, Size: 1}, nil
		}
	}
	if got, _, err := ResolveBrowserPath("/l0", chain(MaxSymlinkHops)); err != nil || got != "/l8" {
		t.Fatalf("8 hops = (%q, %v), want (/l8, nil)", got, err)
	}
	if _, _, err := ResolveBrowserPath("/l0", chain(MaxSymlinkHops+1)); !errors.Is(err, execenv.ErrPathRefused) {
		t.Fatalf("9 hops err = %v, want ErrPathRefused", err)
	}
	// Cycle rejected.
	if _, _, err := ResolveBrowserPath("/a", func(v string) (BrowserStat, error) {
		if v == "/a" {
			return BrowserStat{IsSymlink: true, LinkTarget: "/b"}, nil
		}
		return BrowserStat{IsSymlink: true, LinkTarget: "/a"}, nil
	}); !errors.Is(err, execenv.ErrPathRefused) {
		t.Fatalf("cycle err = %v, want ErrPathRefused", err)
	}
	// Virtual FS via symlink (/proc, /sys, /dev and /proc/../escape) rejected before stat.
	for _, target := range []string{"/proc/1/status", "/sys/kernel", "/dev/null", "/proc/../etc/passwd"} {
		if _, _, err := ResolveBrowserPath("/ok/link", func(v string) (BrowserStat, error) {
			switch v {
			case "/ok":
				return BrowserStat{IsDir: true}, nil
			case "/ok/link":
				return BrowserStat{IsSymlink: true, LinkTarget: target}, nil
			default:
				t.Fatalf("forbidden path %q reached stat for target %q", v, target)
				return BrowserStat{}, nil
			}
		}); !errors.Is(err, execenv.ErrPathRefused) {
			t.Fatalf("target %q err = %v, want ErrPathRefused", target, err)
		}
	}
	// Symlink target containing ".." after another symlink must resolve step-by-step
	// (/a/link -> jump/../secret, /a/jump -> /b/c => /b/secret, NOT /a/secret).
	got, st, err := ResolveBrowserPath("/a/link", func(v string) (BrowserStat, error) {
		switch v {
		case "/a", "/b", "/b/c":
			return BrowserStat{IsDir: true}, nil
		case "/a/link":
			return BrowserStat{IsSymlink: true, LinkTarget: "jump/../secret"}, nil
		case "/a/jump":
			return BrowserStat{IsSymlink: true, LinkTarget: "/b/c"}, nil
		case "/b/secret":
			return BrowserStat{IsRegular: true, Size: 42}, nil
		default:
			t.Fatalf("unexpected stat %q", v)
			return BrowserStat{}, nil
		}
	})
	if err != nil || got != "/b/secret" || !st.IsRegular || st.Size != 42 {
		t.Fatalf("jump/../secret = (%q, %+v, %v), want (/b/secret, size=42, nil)", got, st, err)
	}
}

func TestLimitedWriterBytesAndString(t *testing.T) {
	t.Parallel()
	w := NewLimitedWriter(4)
	if n, err := w.Write([]byte("ab中文")); err != nil || n != 8 {
		t.Fatalf("Write = (%d, %v)", n, err)
	}
	if !w.Truncated() {
		t.Fatal("Truncated = false, want true")
	}
	if len(w.Bytes()) != 4 {
		t.Fatalf("Bytes len = %d, want 4", len(w.Bytes()))
	}
	if got := w.String(); got != "ab\n... [output truncated]" {
		t.Fatalf("String() = %q", got)
	}
}
