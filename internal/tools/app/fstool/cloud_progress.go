package fstool

import (
	"log/slog"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
)

// progressInterval caps a transfer's live progress reports: a sync of
// thousands of files would otherwise report once per file.
const progressInterval = 300 * time.Millisecond

// progress reports a transfer's files and bytes done to the call's
// Emitter. A nil *progress reports nothing, so a transfer never branches
// on whether anyone listens.
type progress struct {
	emit  toolrt.Emitter
	exec  kernel.ExecID
	clock kernel.Clock

	mu     sync.Mutex
	cur    tool.Progress
	last   time.Time
	sent   *tool.Progress // the last report; a repeat is dropped
	warned bool
}

// newProgress reports the first state at once; it is nil without an
// Emitter. total and totalBytes may be 0 when not known.
func newProgress(sc toolrt.Scope, clock kernel.Clock, total int, totalBytes int64) *progress {
	if sc.Emit == nil {
		return nil
	}
	p := &progress{emit: sc.Emit, exec: sc.Exec, clock: clock, cur: tool.Progress{Total: total, TotalBytes: totalBytes}}
	p.mu.Lock()
	p.report(true)
	p.mu.Unlock()
	return p
}

// add counts files that finished: moved, unchanged or failed.
func (p *progress) add(files int, bytes int64) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cur.Done += files
	p.cur.Bytes += bytes
	p.report(p.cur.Total > 0 && p.cur.Done >= p.cur.Total)
}

// finish reports the final state whatever the throttle says.
func (p *progress) finish() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.report(true)
}

func (p *progress) report(force bool) {
	if p.sent != nil && *p.sent == p.cur {
		return
	}
	now := p.clock.Now()
	if !force && now.Sub(p.last) < progressInterval {
		return
	}
	cur := p.cur
	p.last, p.sent = now, &cur
	// Progress is best effort: a lost report never fails the transfer.
	if err := p.emit.Progress(p.exec, cur); err != nil && !p.warned {
		p.warned = true
		slog.Warn("tools: transfer progress not reported", "exec", p.exec, "err", err)
	}
}
