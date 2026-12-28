//go:build darwin || linux

package toolrttest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
)

// Names of the sample tools a Subject must register.
const (
	Movable    = "rt_movable"
	Echo       = "rt_echo"     // plain; returns args.text, or fails when args.fail
	NeedsWorld = "rt_world"    // plain; Traits.Needs.World
	Ask        = "rt_ask"      // Intent; question
	Delegate   = "rt_delegate" // Intent; delegation
	Shell      = "rt_shell"    // Resumable; runs args.script with sh -c
	Note       = "rt_note"     // plain; writes its own state under the lease
)

var errNoScope = errors.New("toolrttest: called without WithScope")

// state is what the sample tools observe and write, shared by every Subject
// of one Fixture so a peer sees the same tool state.
type state struct {
	mu        sync.Mutex
	scopes    map[string]toolrt.Scope // by args.text, as rt_echo saw it
	runs      map[string]int          // InvokableRun calls by tool name
	intents   int
	notes     []string
	noteGen   int64 // the generation a valid lease must carry
	startRefs map[string]string
}

func (s *state) countRun(name string) {
	s.mu.Lock()
	s.runs[name]++
	s.mu.Unlock()
}

type args struct {
	Text   string `json:"text"`
	Fail   bool   `json:"fail"`
	Panic  bool   `json:"panic"`
	Script string `json:"script"`
}

func parseArgs(raw string) (args, error) {
	var a args
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		return args{}, fmt.Errorf("toolrttest: bad args: %w", err)
	}
	return a, nil
}

type base struct {
	name   string
	traits tool.Traits
}

func (b base) Info(context.Context) (*llm.ToolInfo, error) {
	return &llm.ToolInfo{Name: b.name, Desc: "toolrttest sample " + b.name}, nil
}

func (b base) Traits() tool.Traits { return b.traits }

var plainTraits = tool.Traits{Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.Yes}

type echoTool struct {
	base
	st *state
}

func (e echoTool) InvokableRun(_ context.Context, raw string, opts ...llm.ToolOption) (string, error) {
	e.st.countRun(e.name)
	sc, ok := toolrt.ScopeOf(opts...)
	if !ok {
		return "", errNoScope
	}
	a, err := parseArgs(raw)
	if err != nil {
		return "", err
	}
	e.st.mu.Lock()
	e.st.scopes[a.Text] = sc
	e.st.mu.Unlock()
	if a.Panic {
		panic("sample tool failed")
	}
	if a.Fail {
		return "", errors.New("toolrttest: asked to fail")
	}
	return a.Text, nil
}

type worldTool struct {
	base
	st *state
}

func (w worldTool) InvokableRun(_ context.Context, _ string, opts ...llm.ToolOption) (string, error) {
	w.st.countRun(w.name)
	sc, ok := toolrt.ScopeOf(opts...)
	if !ok {
		return "", errNoScope
	}
	if sc.World == nil {
		return "", errors.New("toolrttest: no world")
	}
	return "world " + sc.World.Ref().Provider, nil
}
