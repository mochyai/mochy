//go:build darwin || linux

package app_test

import (
	"context"
	"testing"

	einotool "github.com/cloudwego/eino/components/tool"

	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/toolrt/toolrttest"
	"github.com/mochyai/mochy/internal/tools/app"
)

// The suite's sample tools declare no group; these wrappers give them one,
// keeping each tool's shape, so the registry accepts them.
const sampleGroup = "rt"

type invokable interface {
	toolrt.Tool
	einotool.InvokableTool
}

type plainG struct {
	invokable
	tr tool.Traits
}

func (g plainG) Traits() tool.Traits { return g.tr }

// intentG names its field: an embedded toolrt.Intent field would shadow
// the Intent method it is meant to promote.
type intentG struct {
	toolrt.Tool
	in toolrt.Intent
	tr tool.Traits
}

func (g intentG) Traits() tool.Traits { return g.tr }

func (g intentG) Intent(ctx context.Context, sc toolrt.Scope, args string) (tool.Deferred, error) {
	return g.in.Intent(ctx, sc, args)
}

type resumableG struct {
	toolrt.Resumable
	tr tool.Traits
}

func (g resumableG) Traits() tool.Traits { return g.tr }

func grouped(t *testing.T, tl toolrt.Tool) toolrt.Tool {
	tr := tl.Traits()
	tr.Group = sampleGroup
	switch x := tl.(type) {
	case toolrt.Intent:
		return intentG{x, x, tr}
	case toolrt.Resumable:
		return resumableG{x, tr}
	case invokable:
		return plainG{x, tr}
	}
	t.Fatalf("sample tool %T has no known shape", tl)
	return nil
}

func TestContract(t *testing.T) {
	t.Parallel()
	toolrttest.Run(t, func(t *testing.T, f *toolrttest.Fixture) toolrttest.Subject {
		var tools []toolrt.Tool
		for _, tl := range f.Tools {
			tools = append(tools, grouped(t, tl))
		}
		cat, err := app.RegisterTools(testCtx(t), app.Deps{Clock: wallClock{}, Worlds: f.Worlds()}, tools)
		if err != nil {
			t.Fatal(err)
		}
		return toolrttest.Subject{
			Exec: cat.Execute, Await: cat.AwaitCall,
			Selection: tool.Selection{Groups: []string{sampleGroup}},
		}
	})
}

// Every plain general tool refuses to run without a Scope.
func TestGeneralToolsNeedScope(t *testing.T) {
	t.Parallel()
	for _, tl := range generalTools(app.GeneralDeps{}) {
		inv, ok := tl.(einotool.InvokableTool)
		if !ok {
			continue
		}
		info, err := tl.Info(testCtx(t))
		if err != nil {
			t.Fatal(err)
		}
		t.Run(info.Name, func(t *testing.T) {
			toolrttest.CheckNeedsScope(t, inv, `{"todos":[],"file_path":"x","path":"x","pattern":"x","command":"true"}`, func() int { return 0 })
		})
	}
}
