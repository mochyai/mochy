package docker_test

// Ported from the old runner's
// internal/infra/sandbox/docker/process_integration_test.go: Kill,
// Interrupt and recovery on a real container. The old runner's recovery
// (CleanupProcess on a persisted handle) is a fresh Provider's Kill of
// the key here: the record in the container carries what the handle did.

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/environment/sandbox/docker"
	"github.com/mochyai/mochy/internal/environment/sandbox/docker/dockertest"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/testkit"
)

type box struct {
	p   *docker.Provider
	ref execenv.Ref
	w   execenv.World
}

func newBox(t *testing.T) box {
	t.Helper()
	p := dockertest.New(t)
	ctx := ctxT(t, time.Minute)
	ref, err := p.Ensure(ctx, execenv.WorldKey("w-"+randHex(8)), execenv.Spec{Owner: kernel.OwnerID("o-" + randHex(6)), Label: "process-test"})
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	t.Cleanup(func() {
		if err := p.Destroy(context.Background(), ref); err != nil {
			t.Logf("Destroy: %v", err)
		}
	})
	w, err := p.Open(ctx, ref)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return box{p: p, ref: ref, w: w}
}

func ctxT(t *testing.T, d time.Duration) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	t.Cleanup(cancel)
	return ctx
}

func (b box) start(t *testing.T, script string) execenv.StartKey {
	t.Helper()
	key := execenv.StartKey("k-" + randHex(6))
	if err := b.w.Process().Start(ctxT(t, 30*time.Second), key, execenv.Cmd{Script: script}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	return key
}

// output reads key until its seal.
func (b box) output(t *testing.T, key execenv.StartKey) (string, execenv.Exit) {
	t.Helper()
	var out []byte
	for off := int64(0); ; {
		c, err := b.w.Process().Read(ctxT(t, 30*time.Second), key, off, 1<<16)
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		out, off = append(out, c.Data...), c.Next
		if c.Exit != nil {
			return string(out), *c.Exit
		}
	}
}

// waitFor reads key until its output holds want.
func (b box) waitFor(t *testing.T, key execenv.StartKey, want string) {
	t.Helper()
	var out []byte
	for off := int64(0); !strings.Contains(string(out), want); {
		c, err := b.w.Process().Read(ctxT(t, 30*time.Second), key, off, 1<<16)
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		if c.Exit != nil {
			t.Fatalf("ended %+v before %q: %q", *c.Exit, want, out)
		}
		out, off = append(out, c.Data...), c.Next
	}
}

func (b box) sh(t *testing.T, script string) string {
	t.Helper()
	out, _, err := docker.Exec(ctxT(t, 30*time.Second), b.p, b.ref, "sh", "-c", script)
	if err != nil {
		t.Fatalf("exec %q: %v", script, err)
	}
	return out
}

// tagAlive reports whether a live (not zombie) process carries tag on its
// command line.
func (b box) tagAlive(t *testing.T, tag string) bool {
	t.Helper()
	// The bracket keeps grep's own command line from matching.
	pattern := "[" + tag[:1] + "]" + tag[1:]
	out := b.sh(t, `for f in $(grep -l '`+pattern+`' /proc/[0-9]*/cmdline 2>/dev/null); do
  d=${f%/cmdline}; read -r s < "$d/stat" 2>/dev/null || continue; set -- ${s##*) }; [ "$1" = Z ] || echo "$d"
done`)
	return strings.TrimSpace(out) != ""
}

func (b box) execEnded(t *testing.T, key execenv.StartKey) bool {
	t.Helper()
	ended, err := docker.ExecEnded(ctxT(t, 30*time.Second), b.p, b.ref, key)
	if err != nil {
		t.Fatalf("exec of %s: %v", key, err)
	}
	return ended
}

const killGrace = 2 * time.Second

// A Kill right after Start may run before the command recorded itself; it
// waits for the record instead of missing the tree.
func TestProcessKillRightAfterStartEndsTree(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	const tag = "mochy-early-kill-probe"
	key := b.start(t, `sh -c 'while :; do sleep 0.1; done' `+tag+` & wait`)
	if err := b.w.Process().Kill(ctxT(t, 30*time.Second), key, killGrace); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	b.output(t, key)
	if b.tagAlive(t, tag) {
		t.Fatal("background child survived an early Kill")
	}
}

// Give a racing reader the earliest possible chance to seal the record
// lost when Release kills the runner. The command must still be killed.
func TestReleaseRacedByLostSeal(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	const tag = "mochy-release-probe"
	key := b.start(t, `exec sh -c 'echo ready; sleep 60; wait' `+tag)
	b.waitFor(t, key, "ready")

	const reader = `
rec=$1
read -r shim _ < "$rec/shim" || exit 1
kill() {
  command kill "$@" || return 1
  if [ "$1" = -KILL ] && [ "$2" = "$shim" ]; then seal "$rec" "l 0 0"; fi
}
`
	out, code, err := docker.Exec(ctxT(t, 30*time.Second), b.p, b.ref, "sh", "-c", reader+docker.ReleaseScript, "sh", docker.RecordOf(key))
	if err != nil || code != 0 {
		t.Fatalf("release: %v (exit %d): %s", err, code, out)
	}
	if b.tagAlive(t, tag) {
		t.Fatal("command survived release")
	}
}

// Kill returns only once the runner's exec has ended, as dockerd reports
// it: an ended output stream is not an ended command. The command is the
// backlog's `sleep 1000 & wait`.
func TestProcessKillConfirmsExecEnded(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	key := b.start(t, `sleep 1000 & echo ready; wait`)
	b.waitFor(t, key, "ready")
	if b.execEnded(t, key) {
		t.Fatal("exec ended before Kill")
	}
	if err := b.w.Process().Kill(ctxT(t, 30*time.Second), key, killGrace); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	if !b.execEnded(t, key) {
		t.Fatal("Kill returned while the exec still ran")
	}
	if b.tagAlive(t, "sleep 1000") {
		t.Fatal("sleep 1000 survived Kill")
	}
	if _, e := b.output(t, key); e.Signal == "" && e.Code == 0 {
		t.Fatalf("exit %+v, want a signal", e)
	}
}

func TestProcessInterruptReachesWholeTree(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	key := b.start(t, `trap 'echo parent-int; exit 5' INT
sh -c 'trap "echo child-int; exit 0" INT; echo ready; while :; do sleep 0.1; done'`)
	b.waitFor(t, key, "ready")
	if err := b.w.Process().Interrupt(ctxT(t, 30*time.Second), key); err != nil {
		t.Fatalf("Interrupt: %v", err)
	}
	out, e := b.output(t, key)
	if e.Code != 5 || !strings.Contains(out, "child-int") || !strings.Contains(out, "parent-int") {
		t.Fatalf("output %q exit %+v, want both traps and the parent's exit 5", out, e)
	}
}

func TestProcessPipeSetsNonInteractiveEnv(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	key := b.start(t, `echo "$TERM $NO_COLOR $PAGER $GIT_PAGER $GH_PAGER $LANG"`)
	if out, _ := b.output(t, key); strings.TrimSpace(out) != "dumb 1 cat cat cat C.UTF-8" {
		t.Fatalf("env = %q", out)
	}
}

// A server process that lost a command (it restarted) stops it through a
// fresh Provider by its key alone, and only its tree: another command in
// the same container keeps running.
func TestRecoveryCleansOnlyLostProcessTree(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	lost := b.start(t, `sleep 120 & echo $! > /tmp/lost-child; echo ready; wait`)
	b.waitFor(t, lost, "ready")
	other := b.start(t, `echo ready; exec sleep 120`)
	b.waitFor(t, other, "ready")
	t.Cleanup(func() { _ = b.w.Process().Kill(context.Background(), other, 0) })

	fresh := dockertest.New(t)
	w, err := fresh.Open(ctxT(t, 30*time.Second), b.ref)
	if err != nil {
		t.Fatalf("Open from a fresh Provider: %v", err)
	}
	if err := w.Process().Kill(ctxT(t, 30*time.Second), lost, killGrace); err != nil {
		t.Fatalf("Kill from a fresh Provider: %v", err)
	}
	if out := b.sh(t, `child=$(cat /tmp/lost-child); if [ -r /proc/$child/stat ]; then read -r stat < /proc/$child/stat; set -- ${stat##*) }; [ "$1" = Z ] || exit 1; fi; echo stopped`); !strings.Contains(out, "stopped") {
		t.Fatalf("lost command's child survived: %q", out)
	}
	if b.execEnded(t, other) {
		t.Fatal("the other command was stopped")
	}
	// A repeat is harmless, the command and its record's tree gone.
	if err := w.Process().Kill(ctxT(t, 30*time.Second), lost, killGrace); err != nil {
		t.Fatalf("Kill again: %v", err)
	}
}

// A runner killed on its own is sealed lost at the output's size then, and
// the rotate writer it leaves keeps writing and deleting segments past that
// size. A read from the start still ends at the seal, with Exit Lost.
func TestProcessLostSealOutlivedByRotation(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	key := execenv.StartKey("k-" + randHex(6))
	c := execenv.Cmd{Script: `while :; do echo 0123456789abcdef; done`, Keep: 16 << 10}
	if err := b.w.Process().Start(ctxT(t, 30*time.Second), key, c); err != nil {
		t.Fatalf("Start: %v", err)
	}
	b.waitFor(t, key, "0123")
	r := docker.RecordOf(key)
	b.sh(t, `read -r p _ < `+r+`/shim && kill -KILL "$p"`)
	if e, err := b.w.Process().Wait(ctxT(t, 30*time.Second), key); err != nil || !e.Lost {
		t.Fatalf("Wait after the runner died: %+v, %v; want Lost", e, err)
	}
	testkit.Eventually(t, "segments deleted past the seal", testkit.Patience, func() bool {
		return strings.TrimSpace(b.sh(t, `r=`+r+`; read -r k c sz < $r/exit; lo=
for f in $r/out.*; do s=${f##*/out.}; case $s in ''|*[!0-9]*) continue;; esac
  if [ -z "$lo" ] || [ "$s" -lt "$lo" ]; then lo=$s; fi; done
[ ! -e $r/out ] && [ -n "$lo" ] && [ "$lo" -gt "$sz" ] && echo past`)) == "past"
	})
	if _, e := b.output(t, key); !e.Lost {
		t.Fatalf("read from the start ended %+v, want Lost", e)
	}
}

// A record whose root PID now names another process (its start time
// differs), or whose root is empty or zero, signals nothing.
func TestRecoveryIgnoresReusedPID(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	other := b.start(t, `echo ready; exec sleep 120`)
	b.waitFor(t, other, "ready")
	t.Cleanup(func() { _ = b.w.Process().Kill(context.Background(), other, 0) })
	otherRec := docker.RecordOf(other)
	for name, root := range map[string]string{
		"reused pid": `"$(cut -d' ' -f1 ` + otherRec + `/root) 1"`,
		"zero":       `" 0"`,
		"empty":      `""`,
	} {
		t.Run(name, func(t *testing.T) {
			stale := execenv.StartKey("stale-" + randHex(6))
			r := docker.RecordOf(stale)
			// A runner that is gone (pid 0 never runs here), so the record
			// reads as lost once nothing is signalled.
			b.sh(t, `mkdir -p `+r+`/go && : > `+r+`/out && echo "0 0" > `+r+`/shim && printf '%s\n' `+root+` > `+r+`/root`)
			if err := b.w.Process().Kill(ctxT(t, 30*time.Second), stale, killGrace); err != nil {
				t.Fatalf("Kill a stale record: %v", err)
			}
			if b.execEnded(t, other) {
				t.Fatal("a stale record stopped another command")
			}
		})
	}
}

// The runner publishes shim whole, by a rename. Written in place, a poll
// that met the file between its creation and its content read it as an
// empty record of a dead runner and sealed a live command lost. A FIFO
// planted at shim makes an in-place write block for good, so the command
// never starts; a rename replaces it.
func TestRunnerPublishesShimByRename(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	r := docker.RecordOf(execenv.StartKey("shim-" + randHex(6)))
	b.sh(t, `mkdir -p `+r+` && : > `+r+`/out && mkfifo `+r+`/shim`)
	ctx := ctxT(t, 15*time.Second)
	if _, _, err := docker.Exec(ctx, b.p, b.ref, "sh", "-c", docker.RunnerScript, "mochy-runner", r, docker.RootScript, "echo", "hi"); err != nil {
		t.Fatalf("runner did not finish (shim written in place?): %v", err)
	}
	if got := strings.TrimSpace(b.sh(t, `[ -f `+r+`/shim ] && cat `+r+`/exit`)); !strings.HasPrefix(got, "x 0 ") {
		t.Fatalf("seal = %q, want x 0 ...; shim must be a regular file", got)
	}
}

// Port of TestProcessTerminalCtrlCInterrupts: Ctrl-C typed on a terminal
// process ends the command by SIGINT (the old exit code 130).
func TestProcessTerminalCtrlCInterrupts(t *testing.T) {
	t.Parallel()
	b := newBox(t)
	key := execenv.StartKey("k-" + randHex(6))
	if err := b.w.Process().Start(ctxT(t, 30*time.Second), key, execenv.Cmd{Script: "echo ready; sleep 30", TTY: true}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	b.waitFor(t, key, "ready")
	if err := b.w.Process().Write(ctxT(t, 30*time.Second), key, []byte("\x03")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if _, e := b.output(t, key); e.Signal != "INT" {
		t.Fatalf("exit %+v, want INT", e)
	}
}
