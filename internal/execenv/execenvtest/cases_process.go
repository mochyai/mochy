package execenvtest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/testkit"
)

var processCases = []testCase{
	{"ArgvNotShell", testArgvNotShell},
	{"StartKeyOnce", testStartKeyOnce},
	{"StartCrashRetry", testStartCrashRetry},
	{"ReadUnknownKeyNotFound", testReadUnknownKeyNotFound},
	{"KillBeforeStartFences", testKillBeforeStartFences},
	{"OutputOffsets", testOutputOffsets},
	{"OutputRotation", testRotation},
	{"LargeOutputReadsInPieces", testLargeOutputReadsInPieces},
	{"ReadBlocksUntilData", testReadBlocksUntilData},
	{"BackgroundDescendantDoesNotHangExit", testBackgroundDescendant},
	{"DescendantOutputWithinSealGrace", testDescendantOutputWithinSealGrace},
	{"CtxCancelDoesNotKill", testCtxCancelDoesNotKill},
	{"KillTree", testKillTree},
	{"KillHonoursTermHandler", testKillHonoursTermHandler},
	{"KillAfterExitIsNoop", testKillAfterExitIsNoop},
	{"RawExitFacts", testRawExitFacts},
	{"Release", testRelease},
	{"ReleaseRunning", testReleaseRunning},
	{"ReleaseRacesReadAndKill", testReleaseRacesReadAndKill},
	{"MergedOutput", testMergedOutput},
	{"KillEscalatesPastTrappedTerm", testKillEscalates},
	{"ConcurrentDistinctKeys", testConcurrentDistinctKeys},
	{"EnvInherited", testEnvInherited},
	{"RelativePathInWorkingDir", testRelativePathInWorkingDir},
	{"UnsupportedCapability", testUnsupportedCapability},
}

func testArgvNotShell(t *testing.T, s Subject) {
	w := ensure(t, s).w
	key := execenv.StartKey(uniq("k-"))
	c := execenv.Cmd{Argv: []string{"printf", `%s\n`, "a;b", "$(id)", "*", "x y"}}
	must(t, "Start", w.Process().Start(testCtx(t), key, c))
	out, e := readAll(t, w, key, 0)
	if want := "a;b\n$(id)\n*\nx y\n"; string(out) != want || e.Code != 0 {
		t.Fatalf("output %q exit %+v, want %q", out, e, want)
	}
}

// countLines returns the number of lines in a world file (0 if missing).
func countLines(t *testing.T, w execenv.World, path string) int {
	t.Helper()
	c, _ := readFile(t, w, path)
	return strings.Count(c, "\n")
}

func testStartKeyOnce(t *testing.T, s Subject) {
	ctx := testCtx(t)
	wd := ensure(t, s)
	worlds := []execenv.World{wd.w, open(t, s.NewPeer(), wd.ref)}
	key := execenv.StartKey(uniq("k-"))
	errs := make([]error, 8)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() { errs[i] = worlds[i%2].Process().Start(ctx, key, sh("echo ran >> count")) })
	}
	wg.Wait()
	for i, err := range errs {
		must(t, fmt.Sprintf("Start #%d", i), err)
	}
	waitExit(t, wd.w, key)
	if n := countLines(t, wd.w, "count"); n != 1 {
		t.Fatalf("command ran %d times, want 1", n)
	}
}

func testStartCrashRetry(t *testing.T, s Subject) {
	ctx := testCtx(t)
	wd := ensure(t, s)
	key := execenv.StartKey(uniq("k-"))
	c := sh("echo ran >> count; echo out")
	_ = open(t, s.Crashing(), wd.ref).Process().Start(ctx, key, c) // the crash is the point
	peer := open(t, s.NewPeer(), wd.ref)
	must(t, "Start retry on a peer", peer.Process().Start(ctx, key, c))
	out, e := readAll(t, peer, key, 0)
	if string(out) != "out\n" || e.Code != 0 {
		t.Fatalf("output %q exit %+v, want out", out, e)
	}
	if n := countLines(t, wd.w, "count"); n != 1 {
		t.Fatalf("command ran %d times, want 1", n)
	}
}

func testReadUnknownKeyNotFound(t *testing.T, s Subject) {
	ctx := testCtx(t)
	w := ensure(t, s).w
	_, err := w.Process().Read(ctx, "never-started", 0, 10)
	wantErr(t, "Read", err, execenv.ErrNotFound)
	_, err = w.Process().Wait(ctx, "never-started")
	wantErr(t, "Wait", err, execenv.ErrNotFound)
}

func testKillBeforeStartFences(t *testing.T, s Subject) {
	ctx := testCtx(t)
	w := ensure(t, s).w
	key := execenv.StartKey(uniq("k-"))
	must(t, "Kill before Start", w.Process().Kill(ctx, key, time.Second))
	must(t, "Start after Kill", w.Process().Start(ctx, key, sh("echo ran > ran")))
	if e := waitExit(t, w, key); !e.Aborted {
		t.Fatalf("Exit = %+v, want Aborted", e)
	}
	if _, ok := readFile(t, w, "ran"); ok {
		t.Fatal("fenced command ran")
	}
}

func testOutputOffsets(t *testing.T, s Subject) {
	w := ensure(t, s).w
	key := start(t, w, `i=0; while [ $i -lt 2000 ]; do echo "line $i"; i=$((i+1)); done`)
	waitExit(t, w, key)
	var want strings.Builder
	for i := range 2000 {
		want.WriteString("line " + strconv.Itoa(i) + "\n")
	}
	var got []byte
	for off := int64(0); ; {
		c, err := w.Process().Read(testCtx(t), key, off, 1000)
		must(t, "Read", err)
		again, err := w.Process().Read(testCtx(t), key, off, 1000)
		must(t, "Read again", err)
		if string(again.Data) != string(c.Data) || again.Next != c.Next {
			t.Fatalf("two reads at %d differ", off)
		}
		got = append(got, c.Data...)
		if end := int(c.Next) == want.Len(); (c.Exit != nil) != end {
			t.Fatalf("Read at %d: Exit %v at Next %d of %d", off, c.Exit, c.Next, want.Len())
		}
		if c.Exit != nil {
			break
		}
		off = c.Next
	}
	if string(got) != want.String() {
		t.Fatalf("concatenated output differs: %d bytes, want %d", len(got), want.Len())
	}
}

func testReadBlocksUntilData(t *testing.T, s Subject) {
	ctx := testCtx(t)
	w := ensure(t, s).w
	// t0 precedes start: the sleep begins at launch, and start may be slow.
	t0 := time.Now()
	key := start(t, w, "sleep 1; echo late; sleep 30")
	c, err := w.Process().Read(ctx, key, 0, 100)
	must(t, "Read", err)
	if len(c.Data) == 0 || time.Since(t0) < 500*time.Millisecond {
		t.Fatalf("Read returned %q after %v, want data after about 1s", c.Data, time.Since(t0))
	}
	short, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	t0 = time.Now()
	_, err = w.Process().Read(short, key, c.Next, 100)
	wantErr(t, "Read with no new data", err, context.DeadlineExceeded)
	if d := time.Since(t0); d > 2*time.Second {
		t.Fatalf("cancelled Read returned after %v", d)
	}
	must(t, "Kill", w.Process().Kill(ctx, key, time.Second))
}

func testBackgroundDescendant(t *testing.T, s Subject) {
	ctx := testCtx(t)
	w := ensure(t, s).w
	key := start(t, w, "sleep 60 & echo x")
	t0 := time.Now()
	e := waitExit(t, w, key)
	if d := time.Since(t0); d > execenv.SealGrace+3*time.Second || e.Code != 0 {
		t.Fatalf("Exit %+v after %v, want code 0 within SealGrace", e, d)
	}
	out, _ := readAll(t, w, key, 0)
	if string(out) != "x\n" {
		t.Fatalf("output %q, want x", out)
	}
	must(t, "Kill the lingering group", w.Process().Kill(ctx, key, time.Second))
}

func testDescendantOutputWithinSealGrace(t *testing.T, s Subject) {
	w := ensure(t, s).w
	fastKey := start(t, w, "echo fast")
	t0 := time.Now()
	if out, e := readAll(t, w, fastKey, 0); string(out) != "fast\n" || e.Code != 0 || time.Since(t0) >= execenv.SealGrace {
		t.Fatalf("fast command: output %q exit %+v in %v, want fast within SealGrace", out, e, time.Since(t0))
	}
	key := start(t, w, "(sleep 0.2; echo late) & echo early")
	if e := waitExit(t, w, key); e.Code != 0 {
		t.Fatalf("Exit = %+v, want code 0", e)
	}
	out, _ := readAll(t, w, key, 0)
	if string(out) != "early\nlate\n" {
		t.Fatalf("sealed output = %q, want %q", out, "early\nlate\n")
	}
}

func testCtxCancelDoesNotKill(t *testing.T, s Subject) {
	w := ensure(t, s).w
	key := start(t, w, "sleep 1; echo survived")
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	_, err := w.Process().Wait(ctx, key)
	cancel()
	wantErr(t, "Wait with a short ctx", err, context.DeadlineExceeded)
	out, e := readAll(t, w, key, 0)
	if string(out) != "survived\n" || e.Code != 0 {
		t.Fatalf("output %q exit %+v, want survived", out, e)
	}
}

func testKillTree(t *testing.T, s Subject) {
	ctx := testCtx(t)
	w := ensure(t, s).w
	key := start(t, w, `sh -c 'sh -c "echo \$\$ > grandchild; exec sleep 60" & echo $$ > child; wait' & wait`)
	child, grand := waitFile(t, w, "child"), waitFile(t, w, "grandchild")
	must(t, "Kill", w.Process().Kill(ctx, key, time.Second))
	if e := waitExit(t, w, key); e.Signal == "" && e.Code == 0 {
		t.Fatalf("Exit after Kill = %+v, want a signal or a non-zero code", e)
	}
	for _, pid := range []string{child, grand} {
		testkit.Eventually(t, "process "+pid+" to end", testkit.Patience, func() bool { return !alive(t, w, pid) })
	}
	must(t, "Kill an exited process", w.Process().Kill(ctx, key, time.Second))
}

func testRawExitFacts(t *testing.T, s Subject) {
	w := ensure(t, s).w
	if _, e := run(t, w, "exit 3"); e != (execenv.Exit{Code: 3}) {
		t.Fatalf("exit 3: Exit = %+v", e)
	}
	_, e := run(t, w, "kill -KILL $$")
	t.Logf("killed by KILL: %+v", e)
	if s.NotApplicable.Has(t, "Signals", e.Signal == "KILL") && (e.Lost || e.Aborted) {
		t.Fatalf("killed by KILL: Exit = %+v", e)
	}
}

func testRelease(t *testing.T, s Subject) {
	ctx := testCtx(t)
	w := ensure(t, s).w
	key := start(t, w, "echo x")
	waitExit(t, w, key)
	must(t, "Release", w.Process().Release(ctx, key))
	_, err := w.Process().Read(ctx, key, 0, 10)
	wantErr(t, "Read after Release", err, execenv.ErrNotFound)
	must(t, "Release again", w.Process().Release(ctx, key))
}

// sentinelEnv is set in the test process once; Run's cases are parallel,
// so t.Setenv cannot be used.
const sentinelEnv = "EXECENVTEST_SENTINEL"

var setSentinel = sync.OnceValue(func() error { return os.Setenv(sentinelEnv, "inherited") })

// A command sees the environment of the user the world runs as, the
// non-interactive defaults (910e189 cmd/mochy/process.go:24-26) and Cmd.Env,
// later entries winning. Where the world is not the server's host
// (HostEnv not applicable), the server's own variables are not seen.
func testEnvInherited(t *testing.T, s Subject) {
	must(t, "set sentinel", setSentinel())
	w := ensure(t, s).w
	probe := execenv.StartKey(uniq("k-"))
	must(t, "Start", w.Process().Start(testCtx(t), probe, sh(`echo "[$`+sentinelEnv+`]"`)))
	out, _ := readAll(t, w, probe, 0)
	inherited := ""
	if s.NotApplicable.Has(t, "HostEnv", string(out) != "[]\n") {
		inherited = "inherited"
	}
	for _, tc := range []struct {
		env  []string
		want string
	}{
		{[]string{"GIVEN=given"}, "[" + inherited + "][given][dumb][cat]\n"},
		{[]string{sentinelEnv + "=mine", "PAGER=less"}, "[mine][][dumb][less]\n"},
	} {
		key := execenv.StartKey(uniq("k-"))
		c := sh(`echo "[$` + sentinelEnv + `][$GIVEN][$TERM][$PAGER]"`)
		c.Env = tc.env
		must(t, "Start", w.Process().Start(testCtx(t), key, c))
		if out, _ := readAll(t, w, key, 0); string(out) != tc.want {
			t.Fatalf("Env %v: world saw %q, want %q", tc.env, out, tc.want)
		}
	}
}

// Relative entries in PATH resolve against the command's working directory
// rather than the world root or the server process's directory.
func testRelativePathInWorkingDir(t *testing.T, s Subject) {
	ctx := testCtx(t)
	w := ensure(t, s).w
	writeFile(t, w, "sub/bin/relpath-tool", "#!/bin/sh\necho from-sub-bin\n")
	writeFile(t, w, "sub/bin/relpath-tool.cmd", "@echo from-sub-bin\r\n")
	if out, e := run(t, w, "chmod +x sub/bin/relpath-tool"); e.Code != 0 {
		t.Fatalf("chmod: %q %+v", out, e)
	}
	key := execenv.StartKey(uniq("k-"))
	must(t, "Start in sub", w.Process().Start(ctx, key, execenv.Cmd{
		Argv: []string{"relpath-tool"},
		Dir:  "sub",
		Env:  []string{"PATH=bin"},
	}))
	out, e := readAll(t, w, key, 0)
	if e.Code != 0 || strings.TrimSpace(string(out)) != "from-sub-bin" {
		t.Fatalf("in sub: output %q exit %+v, want from-sub-bin", out, e)
	}
	miss := execenv.StartKey(uniq("k-"))
	must(t, "Start in root", w.Process().Start(ctx, miss, execenv.Cmd{
		Argv: []string{"relpath-tool"},
		Env:  []string{"PATH=bin"},
	}))
	if _, e := readAll(t, w, miss, 0); e.Code != 127 {
		t.Fatalf("in root without bin: exit %+v, want code 127", e)
	}
}

func testUnsupportedCapability(t *testing.T, s Subject) {
	ctx := testCtx(t)
	w := ensure(t, s).w
	caps := w.Capabilities()
	if !caps.FS {
		_, err := w.FS().Resolve(ctx, "x")
		wantErr(t, "FS without the capability", err, execenv.ErrUnsupported)
	}
	if !caps.Process {
		err := w.Process().Start(ctx, "k", sh("true"))
		wantErr(t, "Process without the capability", err, execenv.ErrUnsupported)
	}
	if caps.FS {
		if _, err := w.FS().Resolve(ctx, "x"); errors.Is(err, execenv.ErrUnsupported) {
			t.Fatal("declared FS returns ErrUnsupported")
		}
	}
	if caps.Process {
		if _, err := w.Process().Read(ctx, "never", 0, 1); errors.Is(err, execenv.ErrUnsupported) {
			t.Fatal("declared Process returns ErrUnsupported")
		}
	}
}
