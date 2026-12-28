package execenvtest

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/testkit"
)

var faultCases = []testCase{
	{"ReconnectAfterRestart", testReconnectAfterRestart},
	{"WorldRestartLosesProcess", testWorldRestartLosesProcess},
	{"Unavailability", testUnavailability},
	{"HolderMovesMidRead", testHolderMovesMidRead},
	{"RevokeDuringRead", testRevokeDuringRead},
}

const tickScript = `for i in 1 2 3 4 5; do echo "tick $i"; sleep 0.2; done`

const tickOutput = "tick 1\ntick 2\ntick 3\ntick 4\ntick 5\n"

// readSome reads from off until at least one byte arrives.
func readSome(t *testing.T, w execenv.World, key execenv.StartKey, off int64) execenv.Chunk {
	t.Helper()
	c, err := w.Process().Read(testCtx(t), key, off, 4096)
	must(t, "Read", err)
	return c
}

func testReconnectAfterRestart(t *testing.T, s Subject) {
	ref := ensure(t, s).ref
	w := open(t, s.NewPeer(), ref)
	key := start(t, w, tickScript)
	first := readSome(t, w, key, 0)
	// The first instance is dropped; a new one resumes from the offset.
	again := open(t, s.NewPeer(), ref)
	rest, e := readAll(t, again, key, first.Next)
	if got := string(first.Data) + string(rest); got != tickOutput || e.Code != 0 {
		t.Fatalf("resumed output %q exit %+v, want %q", got, e, tickOutput)
	}
	if e2 := waitExit(t, again, key); e2 != e {
		t.Fatalf("Wait = %+v, Read said %+v", e2, e)
	}
}

func testWorldRestartLosesProcess(t *testing.T, s Subject) {
	wd := ensure(t, s)
	key := start(t, wd.w, "echo before; exec sleep 60")
	c := readSome(t, wd.w, key, 0)
	must(t, "RestartWorld", s.RestartWorld(testCtx(t), wd.ref))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	e, err := wd.w.Process().Wait(ctx, key)
	must(t, "Wait after RestartWorld", err)
	if !e.Lost {
		t.Fatalf("Exit = %+v, want Lost", e)
	}
	out, _ := readAll(t, wd.w, key, 0)
	if !strings.HasPrefix(string(out), string(c.Data)) {
		t.Fatalf("output after restart %q lost %q", out, c.Data)
	}
}

func testUnavailability(t *testing.T, s Subject) {
	ctx := testCtx(t)
	wd := ensure(t, s)
	key := start(t, wd.w, tickScript)
	first := readSome(t, wd.w, key, 0)
	tg, err := wd.w.FS().Resolve(ctx, "x")
	must(t, "Resolve", err)
	s.MakeUnreachable(wd.ref)
	restored := false
	defer func() {
		if !restored {
			s.Restore(wd.ref)
		}
	}()
	_, err = wd.w.Process().Read(ctx, key, first.Next, 4096)
	wantErr(t, "Read while unreachable", err, execenv.ErrUnavailable)
	_, err = s.Driver.Provisioner.Inspect(ctx, wd.ref)
	wantErr(t, "Inspect while unreachable", err, execenv.ErrUnavailable)
	_, err = wd.w.FS().Resolve(ctx, "x")
	wantErr(t, "Resolve while unreachable", err, execenv.ErrUnavailable)
	_, _, err = wd.w.FS().Read(ctx, tg, 0, 1)
	wantErr(t, "FS Read while unreachable", err, execenv.ErrUnavailable)
	s.Restore(wd.ref)
	restored = true
	rest, e := readAll(t, wd.w, key, first.Next)
	if got := string(first.Data) + string(rest); got != tickOutput || e.Code != 0 {
		t.Fatalf("output after Restore %q exit %+v, want %q", got, e, tickOutput)
	}
}

func testHolderMovesMidRead(t *testing.T, s Subject) {
	s.NotApplicable.Need(t, "MoveHolder", s.MoveHolder != nil)
	wd := ensure(t, s)
	key := start(t, wd.w, tickScript)
	first := readSome(t, wd.w, key, 0)
	must(t, "MoveHolder", s.MoveHolder(testCtx(t), wd.ref))
	rest, e := readAll(t, wd.w, key, first.Next)
	if got := string(first.Data) + string(rest); got != tickOutput || e.Code != 0 {
		t.Fatalf("output across the move %q exit %+v, want %q", got, e, tickOutput)
	}
}

func testRevokeDuringRead(t *testing.T, s Subject) {
	s.NotApplicable.Need(t, "Revoke", s.Revoke != nil)
	ctx := testCtx(t)
	wd := ensure(t, s)
	key := start(t, wd.w, "echo first; exec sleep 60")
	first := readSome(t, wd.w, key, 0)
	if s.ObserveRead == nil {
		t.Fatal("Revoke requires a blocked-read probe")
	}
	reading := s.ObserveRead()
	errc := make(chan error, 1)
	go func() {
		_, err := wd.w.Process().Read(ctx, key, first.Next, 4096)
		errc <- err
	}()
	select {
	case <-reading:
	case <-time.After(testkit.Patience):
		t.Fatal("Read never blocked")
	}
	must(t, "Revoke", s.Revoke(ctx, wd.ref))
	wantErr(t, "blocked Read across Revoke", <-errc, execenv.ErrNotFound)
	_, err := wd.w.Process().Read(ctx, key, 0, 10)
	wantErr(t, "Read after Revoke", err, execenv.ErrNotFound)
}
