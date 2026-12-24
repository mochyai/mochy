//go:build darwin || linux

package app_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	einotool "github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app"
)

// waitTool is a plain tool; started closes when it begins to run.
type waitTool struct {
	started chan struct{}
	run     func(ctx context.Context) (string, error)
}

func (waitTool) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{Name: "wait", Desc: "waits"}, nil
}

func (waitTool) Traits() tool.Traits {
	return tool.Traits{Idempotent: tool.No, Yieldable: tool.No, ConcurrentSafe: tool.No, Group: app.GroupWeb}
}

func (w waitTool) InvokableRun(ctx context.Context, _ string, _ ...einotool.Option) (string, error) {
	close(w.started)
	return w.run(ctx)
}

// A plain tool cut by a user stop has no result: Execute returns its error,
// so the loop closes the call as cancelled and no "context canceled" text
// reaches history (code:chat#75). The tool's own failure, its own sub-ctx
// cancel included, stays an error result; a result returned after the stop
// is kept.
func TestStoppedPlainTool(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		run     func(ctx context.Context) (string, error)
		stop    bool
		wantErr bool
		isError bool
		text    string
	}{
		{"ctx error on user stop", func(ctx context.Context) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		}, true, true, false, ""},
		{"own sub-ctx cancel", func(ctx context.Context) (string, error) {
			sub, cancel := context.WithCancel(ctx)
			cancel()
			return "", sub.Err()
		}, false, false, true, "context canceled"},
		{"result after the stop", func(ctx context.Context) (string, error) {
			<-ctx.Done()
			return "partial", nil
		}, true, false, false, "partial"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			started := make(chan struct{})
			e := newEnv(t, []toolrt.Tool{waitTool{started: started, run: c.run}})
			ctx, cancel := context.WithCancelCause(testCtx(t))
			defer cancel(nil)
			if c.stop {
				go func() {
					<-started
					cancel(execdomain.Stopped(execdomain.StopUser))
				}()
			}
			inv := e.inv("wait", "{}")
			inv.World = nil
			o, err := e.cat.Execute(ctx, inv)
			if c.wantErr {
				if err == nil || o.Result != nil {
					t.Fatalf("Execute = %+v, %v; want an error and no result", o, err)
				}
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("err = %v, want the tool's ctx error", err)
				}
				return
			}
			if err != nil || o.IsError != c.isError || !strings.Contains(text(o), c.text) {
				t.Fatalf("Execute = %q isError=%v, %v; want %q isError=%v", text(o), o.IsError, err, c.text, c.isError)
			}
		})
	}
}
