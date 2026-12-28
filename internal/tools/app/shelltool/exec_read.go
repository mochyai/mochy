package shelltool

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app/toolbase"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// follow reads key's output from tl.End() into tl, reporting each chunk
// to sc.Emit when set, until the command exits or ctx ends. watch, when
// set, runs once the output past offset seen went quiet for
// AwaitInputSilence on what looks like a prompt; its error ends follow.
func follow(ctx context.Context, sc toolrt.Scope, key execenv.StartKey, tl *domain.Tail, clock kernel.Clock,
	seen int64, watch func(*domain.Tail) error) (*execenv.Exit, error) {
	prompt := domain.PromptAfter(seen)
	last, check := clock.Now(), watch != nil
	for {
		rctx, cancel := ctx, context.CancelFunc(func() {})
		if check {
			rctx, cancel = kernel.ClockTimeout(ctx, clock, last.Add(domain.AwaitInputSilence).Sub(clock.Now()))
		}
		c, err := sc.World.Process().Read(rctx, key, tl.End(), 1<<16)
		cancel()
		if err != nil && ctx.Err() == nil && rctx.Err() != nil {
			// Quiet for the silence: judge it once, then wait for output.
			check = false
			if prompt.Due(tl, clock.Now().Sub(last)) {
				if err := watch(tl); err != nil {
					return nil, err
				}
			}
			continue
		}
		if err != nil && errors.Is(err, execenv.ErrUnavailable) {
			// The world is there but could not be reached now: the read is
			// from a fixed offset, so another round loses nothing. A call
			// that stays unreachable past its yield goes to the background,
			// where the machine's own offline wait takes over.
			if err := kernel.Pause(ctx, clock, domain.WorldRetry); err != nil {
				return nil, err
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		if len(c.Data) > 0 {
			tl.Add(c.Data)
			last, check = clock.Now(), watch != nil
			if sc.Emit != nil {
				if err := sc.Emit.Output(sc.Exec, c.Data); err != nil {
					return nil, err
				}
				if err := sc.Emit.Progress(sc.Exec, tool.Progress{Bytes: tl.End()}); err != nil {
					return nil, err
				}
			}
		}
		if c.Exit != nil {
			return c.Exit, nil
		}
	}
}

// saveTimeout bounds saving a read's full output (910e189 execEnvTimeout).
const saveTimeout = 30 * time.Second

// saveOutput saves out, the output a read of session took from offset
// from, when it is over the budget, and returns the saved file path (when
// saved) plus the line that says where it went or why it could not be saved;
// both empty when it fits.
func saveOutput(ctx context.Context, w execenv.World, session string, from int64, out string, maxTokens int) (savedPath, savedLine string) {
	if !domain.NeedsTruncation(out, maxTokens) {
		return "", ""
	}
	if w == nil || !w.Capabilities().FS {
		return "", domain.UnsavedNote(domain.UnsavedNoWorld)
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), saveTimeout)
	defer cancel()
	path := execSpillPath(ctx, w, session, from)
	if err := toolbase.Spill(ctx, w, path, out); err != nil {
		return "", domain.UnsavedNote(err.Error())
	}
	return path, domain.SavedNote(path)
}

// execSpillPath chooses the spill file path for the target world's OS: Unix
// worlds keep /tmp/tool-results/<session>-<from>.txt while Windows worlds use
// a Windows temp directory instead of a hardcoded POSIX /tmp path.
func execSpillPath(ctx context.Context, w execenv.World, session string, from int64) string {
	if cwd, err := w.FS().Resolve(ctx, "."); err == nil && isWindowsWorldPath(cwd.Path) {
		name := fmt.Sprintf("%s-%d.txt", session, from)
		if dir := windowsTempDir(cwd.Path); dir != "" {
			return dir + `\tool-results\` + name
		}
		return strings.TrimRight(cwd.Path, `\/`) + `\.tool-results\` + name
	}
	return domain.ExecSpillPath(session, from)
}

func isWindowsWorldPath(p string) bool {
	if strings.HasPrefix(p, `\\`) {
		return true
	}
	return len(p) >= 2 && p[1] == ':' && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z'))
}

func windowsTempDir(cwd string) string {
	if runtime.GOOS == "windows" {
		if dir := strings.TrimRight(os.TempDir(), `\/`); dir != "" {
			return dir
		}
	}
	norm := strings.ReplaceAll(cwd, "/", `\`)
	parts := strings.Split(norm, `\`)
	// Match "<Drive>:\Users\<name>\..." to target the user's writable Local Temp.
	if len(parts) >= 3 && len(parts[0]) == 2 && parts[0][1] == ':' && strings.EqualFold(parts[1], "Users") && parts[2] != "" {
		return parts[0] + `\Users\` + parts[2] + `\AppData\Local\Temp`
	}
	return ""
}
