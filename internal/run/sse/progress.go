package sse

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"sync"

	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	runapp "github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/tool"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
)

// transferTools are the tools whose foreground transfer progress is relayed on
// the parent run's SSE stream as CUSTOM tool_progress.
var transferTools = []string{toolsdomain.ToolCloudPull, toolsdomain.ToolCloudPush, toolsdomain.ToolCopy}

func tracksProgress(name string) bool {
	return name == runapp.AgentTool || slices.Contains(transferTools, name)
}

type roundProgress struct {
	ToolCallID string `json:"tool_call_id"`
	Done       int    `json:"done"`
	Total      int    `json:"total"`
	Bytes      int64  `json:"bytes"`
	TotalBytes int64  `json:"total_bytes"`
	Round      int    `json:"round,omitempty"`
}

type childFollow struct {
	exec     kernel.ExecID
	transfer bool
	cancel   context.CancelFunc
	done     chan struct{}
	left     bool
	end      int64
	at       int64
}

// progress follows foreground sub-agent runs (runapp.AgentTool) and foreground
// cloud transfers (transferTools), emitting CUSTOM tool_progress frames without
// SSE ids so parent cursor numbering stays strictly on the parent's chunks.
type progress struct {
	exec   *execapp.Service
	caller kernel.Principal
	parent kernel.ExecID
	log    *slog.Logger
	write  emitFn
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu        sync.Mutex
	calls     map[string]*childFollow
	transfers map[string]bool
	running   map[string]kernel.ExecID
	watched   bool
}

func newProgress(ctx context.Context, exec *execapp.Service, caller kernel.Principal, parent kernel.ExecID, write emitFn, log *slog.Logger) *progress {
	if exec == nil {
		return nil
	}
	ctx, cancel := context.WithCancel(ctx)
	return &progress{
		exec:      exec,
		caller:    caller,
		parent:    parent,
		log:       log,
		write:     write,
		ctx:       ctx,
		cancel:    cancel,
		calls:     map[string]*childFollow{},
		transfers: map[string]bool{},
	}
}

func (p *progress) open(name, call string) {
	if p == nil || !tracksProgress(name) {
		return
	}
	transfer := slices.Contains(transferTools, name)
	p.mu.Lock()
	if _, ok := p.calls[call]; ok {
		p.mu.Unlock()
		return
	}
	p.calls[call] = nil
	p.transfers[call] = transfer
	if !p.watched {
		p.watched = true
		p.wg.Go(p.watch)
	}
	left := p.match()
	p.mu.Unlock()
	p.finish(left)
}

func (p *progress) settle(call string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	f := p.calls[call]
	transfer := p.transfers[call]
	delete(p.calls, call)
	delete(p.transfers, call)
	var left []*childFollow
	if f != nil && !f.left {
		f.left, left = true, []*childFollow{f}
	}
	p.mu.Unlock()
	if f == nil && transfer {
		if f = p.late(call); f != nil {
			left = []*childFollow{f}
		}
	}
	p.finish(left)
	if f != nil {
		<-f.done
	}
}

func (p *progress) late(call string) *childFollow {
	for ds, err := range p.exec.ForegroundCalls(p.ctx, p.caller, p.parent, transferTools) {
		if err != nil {
			p.fail("delegations", err)
			return nil
		}
		for _, d := range ds {
			if d.Call == call {
				ctx, cancel := context.WithCancel(p.ctx)
				f := &childFollow{exec: d.Exec, transfer: true, cancel: cancel, done: make(chan struct{}), end: -1, left: true}
				p.wg.Go(func() { p.follow(ctx, call, f) })
				return f
			}
		}
		return nil
	}
	return nil
}

func (p *progress) stop() {
	if p == nil {
		return
	}
	p.cancel()
	p.wg.Wait()
}

// reset stops and awaits every active child follower for the current round
// without tearing down the parent watcher, so a discarded or taken-over round
// never leaks zombie tool_progress events into the next round.
func (p *progress) reset() {
	if p == nil {
		return
	}
	p.mu.Lock()
	var active []*childFollow
	for _, f := range p.calls {
		if f != nil {
			f.cancel()
			active = append(active, f)
		}
	}
	p.calls = map[string]*childFollow{}
	p.transfers = map[string]bool{}
	p.mu.Unlock()
	for _, f := range active {
		<-f.done
	}
}

func (p *progress) watch() {
	for ds, err := range p.exec.ForegroundCalls(p.ctx, p.caller, p.parent, transferTools) {
		if err != nil {
			p.fail("delegations", err)
			return
		}
		p.mu.Lock()
		p.running = map[string]kernel.ExecID{}
		for _, d := range ds {
			p.running[d.Call] = d.Exec
		}
		left := p.match()
		p.mu.Unlock()
		p.finish(left)
	}
}

func (p *progress) match() (left []*childFollow) {
	for call, f := range p.calls {
		execID, ok := p.running[call]
		switch {
		case f != nil && !f.left && (!ok || f.exec != execID):
			f.left = true
			left = append(left, f)
		case f == nil && ok:
			ctx, cancel := context.WithCancel(p.ctx)
			f := &childFollow{exec: execID, transfer: p.transfers[call], cancel: cancel, done: make(chan struct{}), end: -1}
			p.calls[call] = f
			p.wg.Go(func() { p.follow(ctx, call, f) })
		}
	}
	return left
}

func (p *progress) finish(fs []*childFollow) {
	for _, f := range fs {
		h, err := p.exec.Head(p.ctx, p.caller, f.exec)
		if err != nil {
			p.fail("sub-agent head", err)
			f.cancel()
			continue
		}
		p.mu.Lock()
		f.end = h.Tail
		if f.at >= f.end {
			f.cancel()
		}
		p.mu.Unlock()
	}
}

func (p *progress) follow(ctx context.Context, call string, f *childFollow) {
	defer close(f.done)
	h, err := p.exec.Head(ctx, p.caller, f.exec)
	if err != nil {
		p.fail("sub-agent head", err)
		return
	}
	doneRounds, shown := 0, 0
	for it, err := range p.exec.Follow(ctx, p.caller, f.exec, h.RoundCursor()) {
		if err != nil {
			p.fail("sub-agent stream", err)
			return
		}
		if it.Chunk == nil {
			continue
		}
		if f.transfer {
			if v, ok := transferProgress(*it.Chunk); ok && !p.showTransfer(ctx, call, v) {
				return
			}
		} else {
			doneRounds = execdomain.AdvanceRounds(doneRounds, *it.Chunk)
			for ; shown < doneRounds; shown++ {
				if !p.show(ctx, call, shown+1) {
					return
				}
			}
		}
		p.mu.Lock()
		f.at = it.Chunk.Seq
		ended := f.end >= 0 && f.at >= f.end
		p.mu.Unlock()
		if ended {
			return
		}
	}
}

func (p *progress) show(ctx context.Context, call string, round int) bool {
	if ctx.Err() != nil {
		return false
	}
	ev, err := runevent.NewCustom(toolProgressName, roundProgress{ToolCallID: call, Round: round})
	if err != nil {
		p.fail("tool_progress", err)
		return false
	}
	return p.write("", ev) == nil
}

func transferProgress(c execdomain.Chunk) (tool.Progress, bool) {
	if c.Kind != execdomain.ChunkData {
		return tool.Progress{}, false
	}
	var ev runevent.Event
	if json.Unmarshal(c.Payload, &ev) != nil || ev.Type != runevent.Custom || ev.Name != toolProgressName {
		return tool.Progress{}, false
	}
	var v tool.Progress
	if json.Unmarshal(ev.Value, &v) != nil {
		return tool.Progress{}, false
	}
	return v, true
}

func (p *progress) showTransfer(ctx context.Context, call string, v tool.Progress) bool {
	if ctx.Err() != nil {
		return false
	}
	ev, err := runevent.NewCustom(toolProgressName, roundProgress{
		ToolCallID: call, Done: v.Done, Total: v.Total, Bytes: v.Bytes, TotalBytes: v.TotalBytes,
	})
	if err != nil {
		p.fail("tool_progress", err)
		return false
	}
	return p.write("", ev) == nil
}

func (p *progress) fail(what string, err error) {
	if p.ctx.Err() != nil || errors.Is(err, context.Canceled) {
		return
	}
	p.log.WarnContext(p.ctx, "run/sse: sub-agent progress stopped", "read", what, "err", err)
}
