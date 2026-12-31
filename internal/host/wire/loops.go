package wire

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"time"
)

// loops is the Runtime's Worker: work's loops plus the process loops
// beside them (execution's batcher, identity's revocation watch,
// capabilities refresh, hint watchers) and the local-machine
// link desktop's start step opens.
type loops struct {
	work        Worker
	stack       *stack
	watch       func(ctx context.Context)
	capsRefresh func(ctx context.Context)
	mu          sync.Mutex
	started     bool
	drained     bool
	cancel      context.CancelFunc
	bg          sync.WaitGroup
	link        io.Closer
}

func (l *loops) Start(ctx context.Context) {
	bctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	l.mu.Lock()
	if l.started || l.drained {
		l.mu.Unlock()
		cancel()
		return
	}
	l.started = true
	l.cancel = cancel
	l.mu.Unlock()
	bgRuns := []func(context.Context){l.stack.RunBatcher, l.watch}
	if l.capsRefresh != nil {
		bgRuns = append(bgRuns, l.capsRefresh)
	}
	if l.stack.Model.CatalogSync != nil {
		bgRuns = append(bgRuns, l.stack.Model.CatalogSync.Run)
	}
	if l.stack.PreviewHandler != nil {
		bgRuns = append(bgRuns, l.stack.PreviewHandler.WatchHints)
	}
	if l.stack.ResolveWorld != nil {
		bgRuns = append(bgRuns, l.stack.ResolveWorld.WatchHints)
	}
	for _, run := range bgRuns {
		l.bg.Add(1)
		go func(fn func(context.Context)) {
			defer l.bg.Done()
			fn(bctx)
		}(run)
	}
	// A stop, a send-now and a switch-now made on another process must
	// reach the attempts work starts from the first one on. All three
	// subscribe synchronously and stop when bctx is cancelled on Drain.
	l.stack.Exec.StopWatch().Start(bctx)
	l.stack.Batches.Start(bctx, l.stack.DB.Hints())
	l.stack.Model.Router.WatchSwitches(bctx)
	l.stack.JoinPurges(ctx)
	l.work.Start(ctx)
}

// Drain makes attempts yield, drains work, then closes the machine link
// and stops the batcher, which flushes on the way out. Repeat calls only
// wait again.
func (l *loops) Drain(ctx context.Context, grace time.Duration) int {
	l.stack.StartDrain()
	forced := l.work.Drain(ctx, grace)
	l.mu.Lock()
	l.drained = true
	cancel, link := l.cancel, l.link
	l.cancel = nil
	l.link = nil
	l.mu.Unlock()
	if link != nil {
		// Drain reports only a count; the link's error is logged here.
		if err := link.Close(); err != nil {
			slog.WarnContext(ctx, "wire: close local machine link", "err", err)
		}
	}
	// Daemons this process holds go to another one; their calls wait in
	// Grace and deliver there.
	if err := l.stack.Machine.Service.Drain(ctx); err != nil {
		slog.WarnContext(ctx, "wire: hand machine connections over", "err", err)
	}
	if l.stack.ClientExec != nil {
		if err := l.stack.ClientExec.Drain(ctx); err != nil {
			slog.WarnContext(ctx, "wire: drain client executor connections", "err", err)
		}
	}
	if l.stack.PreviewHandler != nil {
		l.stack.PreviewHandler.Close()
	}
	if cancel != nil {
		cancel()
	}
	done := make(chan struct{})
	go func() {
		l.bg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
	return forced
}

// connect opens the machine link once; a later Start keeps the open one.
func (l *loops) connect(ctx context.Context, open func(ctx context.Context) (io.Closer, error)) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.link != nil {
		return nil
	}
	c, err := open(ctx)
	if err != nil {
		return err
	}
	l.link = c
	return nil
}
