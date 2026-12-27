package docker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/moby/moby/client"

	"github.com/mochyai/mochy/internal/environment/sandbox/posix"
	"github.com/mochyai/mochy/internal/execenv"
)

const dockerPollMaxWait = 5 * time.Second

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
func (w *world) Browser(context.Context) (execenv.Browser, error) {
	return w, nil
}
func (w *world) Ref() execenv.Ref { return w.ref }

type procs struct{ w *world }

// mergeEnv is base with extra appended, a later entry replacing an earlier
// one of the same name. Preserves bare names as passed to Docker.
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

func (pr procs) argv(ctx context.Context, c execenv.Cmd) ([]string, string, error) {
	workDir, shell, err := pr.w.p.probe(ctx, pr.w.id)
	if err != nil {
		return nil, "", err
	}
	argv, err := posix.ResolveArgv("docker", shell, c)
	if err != nil {
		return nil, "", err
	}
	return argv, workDir, nil
}

// Start claims key's record and starts the runner as a detached exec, so
// the command outlives this process and its output lands in the record. A
// terminal process is attached instead, and this process holds its
// terminal. A claim that exists starts nothing.
func (pr procs) Start(ctx context.Context, key execenv.StartKey, c execenv.Cmd) error {
	p := pr.w.p
	if err := posix.ValidateCmd("docker", c); err != nil {
		return err
	}
	argv, workDir, err := pr.argv(ctx, c)
	if err != nil {
		return err
	}
	dir := posix.ResolveWorkDir(workDir, c.Dir)
	r := posix.RecDir(key)
	var in []byte
	if c.Stdin != nil {
		in = c.Stdin
	}
	claim, err := p.sh(ctx, pr.w.id, posix.ClaimScript, in, r, posix.BoolFlag(c.TTY), posix.BoolFlag(c.Stdin != nil),
		strconv.FormatInt(c.Keep, 10), strconv.FormatInt(execenv.SegmentSize(c.Keep), 10))
	if err != nil {
		return err
	}
	switch strings.TrimSpace(string(claim.Stdout)) {
	case "dup":
		return nil
	case "new":
	default:
		return fmt.Errorf("docker: claim %s: %s", key, bytes.TrimSpace(claim.Stderr))
	}
	opts := client.ExecCreateOptions{
		Cmd:        append([]string{"/bin/sh", "-c", posix.RunnerScript, "mochy-runner", r, posix.RootScript}, argv...),
		WorkingDir: dir,
		Env:        mergeEnv(posix.DefaultProcessEnv(), c.Env),
	}
	if c.TTY {
		opts.TTY, opts.AttachStdin, opts.AttachStdout, opts.AttachStderr = true, true, true, true
		opts.ConsoleSize = client.ConsoleSize{Height: 50, Width: 200}
	}
	ex, err := p.cli.ExecCreate(ctx, pr.w.id, opts)
	if err != nil {
		return p.failStart(ctx, pr.w.id, r, err)
	}
	if _, err := p.sh(ctx, pr.w.id, posix.SetExecScript, nil, r, ex.ID); err != nil {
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
	if _, err := p.sh(ctx, cid, posix.FailScript, nil, r, "docker: "+cause.Error()); err != nil {
		return err
	}
	return nil
}

func (pr procs) poll(ctx context.Context, key execenv.StartKey, off int64, maxBytes int, wait time.Duration) (posix.Polled, error) {
	r, err := pr.w.p.sh(ctx, pr.w.id, posix.PollScript, nil,
		posix.RecDir(key),
		strconv.FormatInt(off, 10),
		strconv.Itoa(maxBytes),
		strconv.FormatInt(wait.Milliseconds(), 10),
		strconv.Itoa(int(posix.PendingLimit/time.Second)))
	if err != nil {
		return posix.Polled{}, err
	}
	return posix.ParsePollReply("docker", key, off, maxBytes, r.Stdout, r.Stderr)
}

func (pr procs) Read(ctx context.Context, key execenv.StartKey, off int64, maxBytes int) (execenv.Chunk, error) {
	if off < 0 || maxBytes <= 0 {
		return execenv.Chunk{}, fmt.Errorf("docker: read off %d max %d", off, maxBytes)
	}
	if t := pr.w.p.tty(pr.w.id, posix.RecDir(key)); t != nil {
		return t.read(ctx, off, maxBytes)
	}
	maxBytes = min(maxBytes, posix.MaxRead)
	for {
		wait, ok := posix.PollWait(ctx, pr.w.p.clock, dockerPollMaxWait)
		if !ok {
			<-ctx.Done()
			return execenv.Chunk{}, ctx.Err()
		}
		x, err := pr.poll(ctx, key, off, maxBytes, wait)
		if err != nil {
			return execenv.Chunk{}, err
		}
		c := execenv.Chunk{Data: x.Data, Next: x.From + int64(len(x.Data))}
		if x.Sealed() && c.Next == x.Size {
			e := x.Exit()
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
	if t := pr.w.p.tty(pr.w.id, posix.RecDir(key)); t != nil {
		return t.wait(ctx)
	}
	x, err := pr.waitSeal(ctx, key)
	if err != nil {
		return execenv.Exit{}, err
	}
	return x.Exit(), nil
}

// waitSeal polls key's record until it is sealed.
func (pr procs) waitSeal(ctx context.Context, key execenv.StartKey) (posix.Polled, error) {
	for {
		wait, ok := posix.PollWait(ctx, pr.w.p.clock, dockerPollMaxWait)
		if !ok {
			<-ctx.Done()
			return posix.Polled{}, ctx.Err()
		}
		x, err := pr.poll(ctx, key, 0, 0, wait)
		if err != nil {
			return posix.Polled{}, err
		}
		if x.Sealed() {
			return x, nil
		}
		if err := ctx.Err(); err != nil {
			return posix.Polled{}, err
		}
	}
}

// Kill stops the command tree (TERM, grace, KILL) and then confirms the
// exec has ended: a stopped output stream is not a stopped command.
func (pr procs) Kill(ctx context.Context, key execenv.StartKey, grace time.Duration) error {
	r, err := pr.w.p.sh(ctx, pr.w.id, posix.KillScript, nil, posix.RecDir(key), "100", posix.KillGraceTenths(grace))
	if err != nil {
		return err
	}
	needsConfirm, err := posix.ClassifyKillOutput("docker", key, r.Stdout, r.Stderr)
	if err != nil || !needsConfirm {
		return err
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
	if x.Exec == "" || x.Exec == "-" {
		return nil
	}
	if _, err := pr.w.p.execExit(ctx, x.Exec); err != nil && !errors.Is(err, execenv.ErrNotFound) && !noSuchExec(err) {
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
	r, err := pr.w.p.sh(ctx, pr.w.id, posix.ReleaseScript, nil, posix.RecDir(key))
	if err != nil {
		return err
	}
	if out := string(r.Stdout); !strings.Contains(out, "released") && !strings.Contains(out, "gone") {
		return fmt.Errorf("docker: release %s: %q %s", key, out, bytes.TrimSpace(r.Stderr))
	}
	pr.w.p.dropTTY(pr.w.id, posix.RecDir(key))
	return nil
}

func (pr procs) Write(ctx context.Context, key execenv.StartKey, data []byte) error {
	if t := pr.w.p.tty(pr.w.id, posix.RecDir(key)); t != nil {
		return t.write(data)
	}
	r, err := pr.w.p.sh(ctx, pr.w.id, posix.StdinScript, nil, posix.RecDir(key))
	if err != nil {
		return err
	}
	return posix.ClassifyStdinOutput(key, r.Stdout)
}

func (pr procs) Interrupt(ctx context.Context, key execenv.StartKey) error {
	r, err := pr.w.p.sh(ctx, pr.w.id, posix.InterruptScript, nil, posix.RecDir(key), "20")
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(r.Stdout)) == "gone" {
		return fmt.Errorf("%w: key %s", execenv.ErrNotFound, key)
	}
	return nil
}
