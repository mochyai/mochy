//go:build darwin || linux || windows

package hostexec

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"time"
	"unicode/utf8"
)

// OpExecRun runs a command bound to its call: the call's timeout or cancel
// kills the whole process group (on Windows its job). It needs the Exec
// capability.
const OpExecRun = "exec.run"

// ExecReq is a bounded command in a world.
type ExecReq struct {
	World  World    `json:"world"`
	Argv   []string `json:"argv,omitempty"`
	Script string   `json:"script,omitempty"`
	Dir    string   `json:"dir,omitempty"`
	Env    []string `json:"env,omitempty"`
	Stdin  []byte   `json:"stdin,omitempty"`
}

// ExecRes has the merged output, cut at maxOutput bytes.
type ExecRes struct {
	Output    []byte `json:"output,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	Exit      Exit   `json:"exit"`
}

// cappedBuffer keeps the first max bytes and drops the rest. It is only a
// Writer: a ReadFrom would let the output's copy bypass the cap.
type cappedBuffer struct {
	max int
	buf bytes.Buffer
	cut bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if room := b.max - b.buf.Len(); len(p) > room {
		b.buf.Write(p[:max(room, 0)])
		b.cut = true
		return len(p), nil
	}
	return b.buf.Write(p)
}

// output is what was kept; a cut output ends on a whole UTF-8 character,
// so its text is never a broken one.
func (b *cappedBuffer) output() []byte {
	out := b.buf.Bytes()
	if !b.cut {
		return out
	}
	return cutUTF8(out)
}

// cutUTF8 drops a last character that b's end splits.
func cutUTF8(b []byte) []byte {
	start := len(b) - 1
	for start > 0 && len(b)-start < utf8.UTFMax && !utf8.RuneStart(b[start]) {
		start--
	}
	if start < 0 || utf8.FullRune(b[start:]) {
		return b
	}
	return b[:start]
}

// waitDelay bounds how long a finished command's descendants may keep its
// output open before the call stops waiting for them.
const waitDelay = time.Second

func (e *Executor) execRun(ctx context.Context, r ExecReq) (ExecRes, error) {
	if len(r.Stdin) > maxStdin {
		return ExecRes{}, refuse(CodeInvalid, "exec takes at most %d stdin bytes", maxStdin)
	}
	argv, err := e.argv(r.Argv, r.Script, "")
	if err != nil {
		return ExecRes{}, err
	}
	w, err := e.lookup(r.World)
	if err != nil {
		return ExecRes{}, err
	}
	dir := resolveIn(w.Root, r.Dir)
	env := commandEnv(e.env, r.Env)
	path, err := lookPath(argv[0], env, dir)
	if err != nil {
		return ExecRes{}, refuse(CodeInvalid, "%v", err)
	}
	out := cappedBuffer{max: maxOutput}
	cmd := exec.Command(path, argv[1:]...)
	cmd.Args, cmd.Dir, cmd.Env = argv, dir, env
	if len(r.Stdin) > 0 {
		cmd.Stdin = bytes.NewReader(r.Stdin)
	}
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := runBound(ctx, cmd); err != nil {
		return ExecRes{}, err
	}
	return ExecRes{Output: out.output(), Truncated: out.cut, Exit: exitOf(cmd.ProcessState)}, nil
}

// runBound runs cmd in a group of its own until it exits or ctx ends: the
// call's timeout or cancel sends TERM, then KILL after StopGrace, and the
// whole group is killed when the command exits. It returns ctx's error
// when ctx ended, a refusal when cmd could not run, and nil for any exit,
// which cmd.ProcessState holds.
func runBound(ctx context.Context, cmd *exec.Cmd) error {
	cmd.WaitDelay = waitDelay // descendants holding the output cannot hang the call
	g, err := startGroup(cmd)
	if err != nil {
		return refuse(CodeInvalid, "%v", err)
	}
	done, watched := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(watched)
		select {
		case <-done:
		case <-ctx.Done():
			g.signal(stopTerm)
			select {
			case <-done:
			case <-time.After(StopGrace):
			}
			g.signal(stopKill)
		}
	}()
	err = cmd.Wait()
	close(done)
	g.signal(stopKill) // the call owns the whole group
	<-watched
	g.close()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var ee *exec.ExitError
	if err != nil && !errors.As(err, &ee) && !errors.Is(err, exec.ErrWaitDelay) {
		return refuse(CodeInvalid, "%v", err)
	}
	return nil
}
