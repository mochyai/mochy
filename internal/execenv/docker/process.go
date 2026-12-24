package docker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/moby/moby/client"

	"github.com/mochyai/mochy/internal/execenv"
)

// processEnv makes commands behave with no human at a terminal: pagers
// print instead of waiting for keys, output stays free of colour, and text
// is UTF-8 (containers are Linux). Cmd.Env comes after it and wins.
var processEnv = []string{"TERM=dumb", "NO_COLOR=1", "PAGER=cat", "GIT_PAGER=cat", "GH_PAGER=cat", "LANG=C.UTF-8"}

// pendingLimit is how long a claimed record may wait for its runner before
// a reader seals it lost: the claiming process died before it started it.
const pendingLimit = 15 * time.Second

// maxRead bounds one Read's data.
const maxRead = 1 << 20

// world is one container opened through Open.
type world struct {
	p   *Provider
	id  string
	ref execenv.Ref
}

func (w *world) Capabilities() execenv.Capabilities {
	return execenv.Capabilities{FS: true, Process: true}
}
func (w *world) FS() execenv.FS           { return fsys{w} }
func (w *world) Process() execenv.Process { return procs{w} }
func (w *world) Ref() execenv.Ref         { return w.ref }

type procs struct{ w *world }

// rec is key's record directory.
func rec(key execenv.StartKey) string {
	sum := sha256.Sum256([]byte(key))
	return recBase + "/" + hex.EncodeToString(sum[:16])
}

// mergeEnv is base with extra appended, a later entry replacing an earlier
// one of the same name.
func mergeEnv(base, extra []string) []string {
	out := make([]string, 0, len(base)+len(extra))
	idx := map[string]int{}
	for _, kv := range append(append([]string(nil), base...), extra...) {
		name, _, _ := strings.Cut(kv, "=")
		if i, ok := idx[name]; ok {
			out[i] = kv
			continue
		}
		idx[name] = len(out)
		out = append(out, kv)
	}
	return out
}

// argv is c's command line: Argv as given, or Script in Shell or the
// container's shell with -c, as the old runner ran it.
func (pr procs) argv(ctx context.Context, c execenv.Cmd) ([]string, string, error) {
	workDir, shell, err := pr.w.p.probe(ctx, pr.w.id)
	if err != nil {
		return nil, "", err
	}
	switch {
	case len(c.Argv) > 0 && c.Script == "":
		return c.Argv, workDir, nil
	case len(c.Argv) > 0 || c.Script == "":
		return nil, "", errors.New("docker: a command is exactly one of Argv and Script")
	}
	if c.Shell != "" {
		shell = c.Shell
	}
	if shell == "" {
		return nil, "", fmt.Errorf("%w: the container has no shell for a script", execenv.ErrUnsupported)
	}
	return []string{shell, "-c", c.Script}, workDir, nil
}

// Start claims key's record and starts the runner as a detached exec, so
// the command outlives this process and its output lands in the record. A
// terminal process is attached instead, and this process holds its
// terminal. A claim that exists starts nothing.
func (pr procs) Start(ctx context.Context, key execenv.StartKey, c execenv.Cmd) error {
	p := pr.w.p
	if len(c.Stdin) > execenv.MaxStdin || c.TTY && len(c.Stdin) > 0 {
		return fmt.Errorf("docker: stdin is %d bytes, over %d or on a terminal", len(c.Stdin), execenv.MaxStdin)
	}
	if c.Keep < 0 || c.TTY && c.Keep > 0 {
		return fmt.Errorf("docker: keep %d is negative or on a terminal", c.Keep)
	}
	argv, workDir, err := pr.argv(ctx, c)
	if err != nil {
		return err
	}
	dir := c.Dir
	if dir == "" {
		dir = workDir
	} else if !strings.HasPrefix(dir, "/") {
		dir = workDir + "/" + dir
	}
	r := rec(key)
	var in []byte
	if c.Stdin != nil {
		in = c.Stdin
	}
	claim, err := p.sh(ctx, pr.w.id, claimScript, in, r, flag(c.TTY), flag(c.Stdin != nil),
		strconv.FormatInt(c.Keep, 10), strconv.FormatInt(execenv.SegmentSize(c.Keep), 10))
	if err != nil {
		return err
	}
	switch strings.TrimSpace(string(claim.stdout)) {
	case "dup":
		return nil
	case "new":
	default:
		return fmt.Errorf("docker: claim %s: %s", key, bytes.TrimSpace(claim.stderr))
	}
	opts := client.ExecCreateOptions{
		Cmd:        append([]string{"/bin/sh", "-c", runnerScript, "mochy-runner", r, rootScript}, argv...),
		WorkingDir: dir,
		Env:        mergeEnv(processEnv, c.Env),
	}
	if c.TTY {
		opts.TTY, opts.AttachStdin, opts.AttachStdout, opts.AttachStderr = true, true, true, true
		opts.ConsoleSize = client.ConsoleSize{Height: 50, Width: 200}
	}
	ex, err := p.cli.ExecCreate(ctx, pr.w.id, opts)
	if err != nil {
		return p.failStart(ctx, pr.w.id, r, err)
	}
	if _, err := p.sh(ctx, pr.w.id, setExecScript, nil, r, ex.ID); err != nil {
		return err
	}
	if c.TTY {
		return p.startTTY(ctx, pr.w.id, key, ex.ID)
	}
	if _, err := p.cli.ExecStart(ctx, ex.ID, client.ExecStartOptions{Detach: true}); err != nil {
		return p.failStart(ctx, pr.w.id, r, err)
	}
	return nil
}

// failStart seals a claimed record whose runner could not start, unless
// the daemon or container is gone (a peer's retry, or the pending limit,
// settles it then).
func (p *Provider) failStart(ctx context.Context, cid, r string, cause error) error {
	if c := classify(cause); errors.Is(c, execenv.ErrUnavailable) || errors.Is(c, execenv.ErrNotFound) || ctx.Err() != nil {
		return c
	}
	if _, err := p.sh(ctx, cid, failScript, nil, r, "docker: "+cause.Error()); err != nil {
		return err
	}
	return nil
}

func flag(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// pollWait is the wait of one poll under ctx: up to 5s, ending a little
// before ctx's deadline so the reply comes back in time.
func pollWait(ctx context.Context) (time.Duration, bool) {
	wait := 5 * time.Second
	if dl, ok := ctx.Deadline(); ok {
		left := time.Until(dl) - 150*time.Millisecond
		if left < 20*time.Millisecond {
			return 0, false
		}
		wait = min(wait, left)
	}
	return wait, true
}

func (pr procs) Read(ctx context.Context, key execenv.StartKey, off int64, max int) (execenv.Chunk, error) {
	if off < 0 || max <= 0 {
		return execenv.Chunk{}, fmt.Errorf("docker: read off %d max %d", off, max)
	}
	if t := pr.w.p.tty(pr.w.id, rec(key)); t != nil {
		return t.read(ctx, off, max)
	}
	max = min(max, maxRead)
	for {
		wait, ok := pollWait(ctx)
		if !ok {
			<-ctx.Done()
			return execenv.Chunk{}, ctx.Err()
		}
		x, err := pr.poll(ctx, key, off, max, wait)
		if err != nil {
			return execenv.Chunk{}, err
		}
		c := execenv.Chunk{Data: x.data, Next: x.from + int64(len(x.data))}
		if x.sealed() && c.Next == x.size {
			e := x.exit()
			c.Exit = &e
		}
		if len(c.Data) > 0 || c.Exit != nil {
			return c, nil
		}
		if err := ctx.Err(); err != nil {
			return execenv.Chunk{}, err
		}
	}
}

// Wait polls the seal with no data.
func (pr procs) Wait(ctx context.Context, key execenv.StartKey) (execenv.Exit, error) {
	if t := pr.w.p.tty(pr.w.id, rec(key)); t != nil {
		return t.wait(ctx)
	}
	x, err := pr.waitSeal(ctx, key)
	if err != nil {
		return execenv.Exit{}, err
	}
	return x.exit(), nil
}

// waitSeal polls key's record until it is sealed.
func (pr procs) waitSeal(ctx context.Context, key execenv.StartKey) (polled, error) {
	for {
		wait, ok := pollWait(ctx)
		if !ok {
			<-ctx.Done()
			return polled{}, ctx.Err()
		}
		x, err := pr.poll(ctx, key, 0, 0, wait)
		if err != nil {
			return polled{}, err
		}
		if x.sealed() {
			return x, nil
		}
		if err := ctx.Err(); err != nil {
			return polled{}, err
		}
	}
}

// Kill stops the command tree (TERM, grace, KILL) and then confirms the
// exec has ended: a stopped output stream is not a stopped command.
func (pr procs) Kill(ctx context.Context, key execenv.StartKey, grace time.Duration) error {
	tenths := strconv.Itoa(int((grace + 99*time.Millisecond) / (100 * time.Millisecond)))
	r, err := pr.w.p.sh(ctx, pr.w.id, killScript, nil, rec(key), "100", tenths)
	if err != nil {
		return err
	}
	switch out := strings.TrimSpace(string(r.stdout)); out {
	case "fenced", "done":
		return nil
	case "killed", "none":
	default:
		return fmt.Errorf("docker: kill %s: %q %s", key, out, bytes.TrimSpace(r.stderr))
	}
	return pr.confirm(ctx, key)
}

// confirm waits for key's seal and for its runner's exec to end.
func (pr procs) confirm(ctx context.Context, key execenv.StartKey) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	x, err := pr.waitSeal(ctx, key)
	if err != nil {
		return fmt.Errorf("docker: confirm %s stopped: %w", key, err)
	}
	if x.exec == "" || x.exec == "-" {
		return nil
	}
	if _, err := pr.w.p.execExit(ctx, x.exec); err != nil && !errors.Is(err, execenv.ErrNotFound) && !noSuchExec(err) {
		return fmt.Errorf("docker: confirm %s stopped: %w", key, err)
	}
	return nil
}

// noSuchExec is an exec the daemon forgot, as it forgets a stopped
// container's execs.
func noSuchExec(err error) bool {
	return strings.Contains(strings.ToLower(err.Error()), "no such exec")
}

func (pr procs) Release(ctx context.Context, key execenv.StartKey) error {
	r, err := pr.w.p.sh(ctx, pr.w.id, releaseScript, nil, rec(key))
	if err != nil {
		return err
	}
	if out := string(r.stdout); !strings.Contains(out, "released") && !strings.Contains(out, "gone") {
		return fmt.Errorf("docker: release %s: %q %s", key, out, bytes.TrimSpace(r.stderr))
	}
	pr.w.p.dropTTY(pr.w.id, rec(key))
	return nil
}

func (pr procs) Write(ctx context.Context, key execenv.StartKey, data []byte) error {
	if t := pr.w.p.tty(pr.w.id, rec(key)); t != nil {
		return t.write(data)
	}
	r, err := pr.w.p.sh(ctx, pr.w.id, stdinScript, nil, rec(key))
	if err != nil {
		return err
	}
	switch strings.TrimSpace(string(r.stdout)) {
	case "gone":
		return fmt.Errorf("%w: key %s", execenv.ErrNotFound, key)
	case "sealed":
		return nil
	case "pipe":
		return execenv.ErrStdinClosed
	}
	// A terminal whose attach another process holds: only it can type.
	return fmt.Errorf("%w: the terminal of %s is held by another process", execenv.ErrUnavailable, key)
}

func (pr procs) Interrupt(ctx context.Context, key execenv.StartKey) error {
	r, err := pr.w.p.sh(ctx, pr.w.id, interruptScript, nil, rec(key), "20")
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(r.stdout)) == "gone" {
		return fmt.Errorf("%w: key %s", execenv.ErrNotFound, key)
	}
	return nil
}

// linuxSignals names the Linux signal numbers; the server may run on
// another OS, so its own syscall table does not apply.
var linuxSignals = map[int]string{1: "HUP", 2: "INT", 3: "QUIT", 4: "ILL", 5: "TRAP", 6: "ABRT", 7: "BUS", 8: "FPE",
	9: "KILL", 10: "USR1", 11: "SEGV", 12: "USR2", 13: "PIPE", 14: "ALRM", 15: "TERM", 16: "STKFLT", 17: "CHLD",
	18: "CONT", 19: "STOP", 20: "TSTP", 21: "TTIN", 22: "TTOU", 23: "URG", 24: "XCPU", 25: "XFSZ", 26: "VTALRM",
	27: "PROF", 28: "WINCH", 29: "IO", 30: "PWR", 31: "SYS"}

func signalName(n int) string {
	if s, ok := linuxSignals[n]; ok {
		return s
	}
	return strconv.Itoa(n)
}
