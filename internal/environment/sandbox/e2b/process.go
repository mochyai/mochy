package e2b

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/environment/sandbox/posix"
	"github.com/mochyai/mochy/internal/execenv"
)

const e2bPollMaxWait = 2 * time.Second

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

type ttyKey struct{ sid, rec string }

type ttyProc struct {
	p      *Provider
	pr     procs
	key    execenv.StartKey
	conn   sandboxConn
	pid    uint32
	stream *envdStream
	cancel context.CancelFunc
	buf    *posix.TTYBuffer
}

func mergeEnvMap(base, extra []string) map[string]string {
	m := make(map[string]string, len(base)+len(extra))
	for _, kv := range append(append([]string(nil), base...), extra...) {
		name, val, ok := strings.Cut(kv, "=")
		if ok && name != "" {
			m[name] = val
		}
	}
	return m
}

func (pr procs) argv(ctx context.Context, conn sandboxConn, c execenv.Cmd) ([]string, string, error) {
	workDir, shell, err := pr.w.p.probe(ctx, conn)
	if err != nil {
		return nil, "", err
	}
	argv, err := posix.ResolveArgv("e2b", shell, c)
	if err != nil {
		return nil, "", err
	}
	return argv, workDir, nil
}

func (pr procs) Start(ctx context.Context, key execenv.StartKey, c execenv.Cmd) error {
	p := pr.w.p
	if err := posix.ValidateCmd("e2b", c); err != nil {
		return err
	}
	conn, err := p.connFor(ctx, pr.w.id)
	if err != nil {
		return err
	}
	argv, workDir, err := pr.argv(ctx, conn, c)
	if err != nil {
		return err
	}
	dir := posix.ResolveWorkDir(workDir, c.Dir)
	r := posix.RecDir(key)
	var in []byte
	if c.Stdin != nil {
		in = c.Stdin
	}
	claim, err := p.sh(ctx, conn, posix.ClaimScript, in, r, posix.BoolFlag(c.TTY), posix.BoolFlag(c.Stdin != nil),
		strconv.FormatInt(c.Keep, 10), strconv.FormatInt(execenv.SegmentSize(c.Keep), 10))
	if err != nil {
		return err
	}
	switch strings.TrimSpace(string(claim.Stdout)) {
	case "dup":
		return nil
	case "new":
	default:
		return fmt.Errorf("e2b: claim %s: %s", key, bytes.TrimSpace(claim.Stderr))
	}

	req := envdStartReq{
		Process: envdProcessConfig{
			Cmd:  "/bin/sh",
			Args: append([]string{"-c", posix.RunnerScript, "mochy-runner", r, posix.RootScript}, argv...),
			Envs: mergeEnvMap(posix.DefaultProcessEnv(), c.Env),
			Cwd:  dir,
		},
		Tag: string(key),
	}
	if c.TTY {
		req.PTY = &envdPTY{Size: envdPTYSize{Cols: 200, Rows: 50}}
		return p.startTTY(ctx, conn, pr, key, r, req)
	}

	// Detached start: open stream, wait for StartEvent{PID}, then close stream
	// so the process continues running independently in the microVM.
	startCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	stream, err := p.envdOpenStream(startCtx, conn, "/process.Process/Start", req)
	if err != nil {
		return p.failStart(ctx, conn, r, err)
	}
	var pid uint32
	for {
		ev, err := stream.Next()
		if err != nil {
			stream.Close()
			if errors.Is(err, io.EOF) && pid != 0 {
				break
			}
			return p.failStart(ctx, conn, r, err)
		}
		if ev.Start != nil {
			pid = ev.Start.PID
			break
		}
		if ev.End != nil {
			break
		}
	}
	stream.Close()
	if pid != 0 {
		if _, err := p.sh(ctx, conn, posix.SetExecScript, nil, r, strconv.FormatUint(uint64(pid), 10)); err != nil {
			p.log.DebugContext(ctx, "e2b: setExecScript failed", "key", key, "err", err)
		}
	}
	return nil
}

func (p *Provider) failStart(ctx context.Context, conn sandboxConn, r string, cause error) error {
	if errors.Is(cause, execenv.ErrUnavailable) || errors.Is(cause, execenv.ErrNotFound) || ctx.Err() != nil {
		return cause
	}
	if _, err := p.sh(ctx, conn, posix.FailScript, nil, r, "e2b: "+cause.Error()); err != nil {
		return err
	}
	return nil
}

func (p *Provider) startTTY(ctx context.Context, conn sandboxConn, pr procs, key execenv.StartKey, r string, req envdStartReq) error {
	streamCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stream, err := p.envdOpenStream(streamCtx, conn, "/process.Process/Start", req)
	if err != nil {
		cancel()
		return p.failStart(ctx, conn, r, err)
	}
	var pid uint32
	for {
		ev, err := stream.Next()
		if err != nil {
			stream.Close()
			cancel()
			return p.failStart(ctx, conn, r, err)
		}
		if ev.Start != nil {
			pid = ev.Start.PID
			break
		}
	}
	tp := &ttyProc{
		p:      p,
		pr:     pr,
		key:    key,
		conn:   conn,
		pid:    pid,
		stream: stream,
		cancel: cancel,
		buf:    posix.NewTTYBuffer(p.cfg.MaxOutputBytes),
	}
	p.mu.Lock()
	p.ttys[ttyKey{conn.sandboxID, r}] = tp
	p.mu.Unlock()
	go tp.pump()
	p.startStreamKeepAlive(streamCtx, conn.sandboxID)
	return nil
}

// pump drains the PTY stream, keeping at most max bytes in memory so the
// remote process never blocks on a full PTY. Real exit codes are read from the
// runner's seal file on clean stream end, while non-EOF transport errors mark
// the process Lost instead of reporting exit code 0.
func (t *ttyProc) pump() {
	defer func() {
		if r := recover(); r != nil {
			t.finishLost()
		}
	}()
	for {
		ev, err := t.stream.Next()
		if err != nil {
			if errors.Is(err, io.EOF) || t.buf.Closed() {
				t.markEOF()
				return
			}
			t.finishLost()
			return
		}
		if ev.Data != nil {
			var chunk []byte
			var derr error
			if ev.Data.PTY != "" {
				chunk, derr = base64.StdEncoding.DecodeString(ev.Data.PTY)
			} else if ev.Data.Stdout != "" {
				chunk, derr = base64.StdEncoding.DecodeString(ev.Data.Stdout)
			}
			if derr != nil {
				t.p.log.Warn("e2b: process chunk base64 decode failed", "sandbox", t.conn.sandboxID, "err", derr)
			}
			if len(chunk) > 0 {
				t.buf.Append(chunk)
			}
		}
		if ev.End != nil {
			t.markEOF()
			return
		}
	}
}

func (t *ttyProc) markEOF() {
	t.buf.MarkEOF()
	t.stream.Close()
	t.cancel()
}

func (t *ttyProc) finishLost() {
	t.buf.FinishLost()
	t.stream.Close()
	t.cancel()
}

func (t *ttyProc) close() {
	if !t.buf.Close() {
		return
	}
	t.cancel()
	t.stream.Close()
}

func (t *ttyProc) waitSeal(ctx context.Context) (execenv.Exit, error) {
	x, err := t.pr.waitSeal(ctx, t.key)
	if err != nil {
		return execenv.Exit{}, err
	}
	return x.Exit(), nil
}

func (t *ttyProc) read(ctx context.Context, off int64, maxBytes int) (execenv.Chunk, error) {
	return t.buf.Read(ctx, "e2b", off, maxBytes, t.waitSeal)
}

func (t *ttyProc) wait(ctx context.Context) (execenv.Exit, error) {
	return t.buf.Wait(ctx, t.waitSeal)
}

func (t *ttyProc) write(ctx context.Context, data []byte) error {
	if t.buf.Ended() {
		return nil
	}
	t.p.touchTTL(ctx, t.conn.sandboxID)
	return t.p.envdSendInput(ctx, t.conn, t.pid, nil, data)
}

func (p *Provider) tty(sid, r string) *ttyProc {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ttys[ttyKey{sid, r}]
}

func (p *Provider) dropTTY(sid, r string) {
	p.mu.Lock()
	t := p.ttys[ttyKey{sid, r}]
	delete(p.ttys, ttyKey{sid, r})
	p.mu.Unlock()
	if t != nil {
		t.close()
	}
}

func (pr procs) poll(ctx context.Context, key execenv.StartKey, off int64, maxBytes int, wait time.Duration) (posix.Polled, error) {
	conn, err := pr.w.p.connFor(ctx, pr.w.id)
	if err != nil {
		return posix.Polled{}, err
	}
	capBytes := max(pr.w.p.cfg.MaxOutputBytes, maxBytes+4096)
	r, err := pr.w.p.shWithCap(ctx, conn, capBytes, posix.PollScript, nil,
		posix.RecDir(key),
		strconv.FormatInt(off, 10),
		strconv.Itoa(maxBytes),
		strconv.FormatInt(wait.Milliseconds(), 10),
		strconv.FormatInt(int64(posix.PendingLimit/time.Second), 10))
	if err != nil {
		return posix.Polled{}, err
	}
	if r.Code != 0 {
		return posix.Polled{}, fmt.Errorf("e2b: poll %s: %s", key, bytes.TrimSpace(r.Stderr))
	}
	return posix.ParsePollReply("e2b", key, off, maxBytes, r.Stdout, r.Stderr)
}

func (pr procs) Read(ctx context.Context, key execenv.StartKey, off int64, maxBytes int) (execenv.Chunk, error) {
	if off < 0 || maxBytes <= 0 {
		return execenv.Chunk{}, fmt.Errorf("e2b: read off %d max %d", off, maxBytes)
	}
	if t := pr.w.p.tty(pr.w.id, posix.RecDir(key)); t != nil {
		return t.read(ctx, off, maxBytes)
	}
	maxBytes = min(maxBytes, posix.MaxRead)
	for {
		wait, ok := posix.PollWait(ctx, pr.w.p.clock, e2bPollMaxWait)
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

func (pr procs) waitSeal(ctx context.Context, key execenv.StartKey) (posix.Polled, error) {
	for {
		wait, ok := posix.PollWait(ctx, pr.w.p.clock, e2bPollMaxWait)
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

func (pr procs) Kill(ctx context.Context, key execenv.StartKey, grace time.Duration) error {
	conn, err := pr.w.p.connFor(ctx, pr.w.id)
	if err != nil {
		return err
	}
	r, err := pr.w.p.sh(ctx, conn, posix.KillScript, nil, posix.RecDir(key), "100", posix.KillGraceTenths(grace))
	if err != nil {
		return err
	}
	needsConfirm, err := posix.ClassifyKillOutput("e2b", key, r.Stdout, r.Stderr)
	if err != nil || !needsConfirm {
		return err
	}
	_, err = pr.Wait(ctx, key)
	return err
}

func (pr procs) Release(ctx context.Context, key execenv.StartKey) error {
	conn, err := pr.w.p.connFor(ctx, pr.w.id)
	if err != nil {
		return err
	}
	r, err := pr.w.p.sh(ctx, conn, posix.ReleaseScript, nil, posix.RecDir(key))
	if err != nil {
		return err
	}
	if out := string(r.Stdout); !strings.Contains(out, "released") && !strings.Contains(out, "gone") {
		return fmt.Errorf("e2b: release %s: %q %s", key, out, bytes.TrimSpace(r.Stderr))
	}
	pr.w.p.dropTTY(pr.w.id, posix.RecDir(key))
	return nil
}

func (pr procs) Write(ctx context.Context, key execenv.StartKey, data []byte) error {
	if t := pr.w.p.tty(pr.w.id, posix.RecDir(key)); t != nil {
		return t.write(ctx, data)
	}
	conn, err := pr.w.p.connFor(ctx, pr.w.id)
	if err != nil {
		return err
	}
	r, err := pr.w.p.sh(ctx, conn, posix.StdinScript, nil, posix.RecDir(key))
	if err != nil {
		return err
	}
	return posix.ClassifyStdinOutput(key, r.Stdout)
}

func (pr procs) Interrupt(ctx context.Context, key execenv.StartKey) error {
	if t := pr.w.p.tty(pr.w.id, posix.RecDir(key)); t != nil {
		return t.write(ctx, []byte{0x03})
	}
	conn, err := pr.w.p.connFor(ctx, pr.w.id)
	if err != nil {
		return err
	}
	r, err := pr.w.p.sh(ctx, conn, posix.InterruptScript, nil, posix.RecDir(key), "20")
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(r.Stdout)) == "gone" {
		return fmt.Errorf("%w: key %s", execenv.ErrNotFound, key)
	}
	return nil
}
