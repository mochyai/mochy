//go:build darwin || linux

package app_test

import (
	"context"
	"testing"

	"github.com/cloudwego/eino/schema"

	einotool "github.com/cloudwego/eino/components/tool"

	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/tools/app"
)

// optional is a tool whose parameters are all optional.
type optional struct{}

func (optional) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{Name: "Optional", Desc: "all optional"}, nil
}

func (optional) Traits() tool.Traits {
	return tool.Traits{Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.Yes, Group: app.GroupTodo}
}

func (optional) InvokableRun(_ context.Context, args string, _ ...einotool.Option) (string, error) {
	return "args " + args, nil
}

// Row 15: ” and whitespace arguments of an all-optional tool are {}.
func TestBlankArgumentsAreEmptyObject(t *testing.T) {
	t.Parallel()
	e := newEnv(t, append(generalTools(app.GeneralDeps{}), optional{}))
	for _, a := range []string{"", "  \n", "{}"} {
		wantExact(t, e.exec(t, e.inv("Optional", a)), false, "args {}")
	}
	wantExact(t, e.exec(t, e.inv(app.ToolGlob, " ")), true, errText("pattern is required"))
}
