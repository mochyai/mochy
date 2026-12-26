package toolbase

import (
	"context"
	"fmt"
	"log/slog"
	"runtime/debug"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// Recovered runs fn and turns a panic in it into an error, logged once
// with its stack. Every goroutine a tool starts to run world or file-space
// code goes through it: that code is not ours, and a panic on a goroutine
// nobody recovers ends the whole process.
func Recovered(fn func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("tools: goroutine panic", "panic", r, "stack", string(debug.Stack()))
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return fn()
}

// Release drops a finished process (a search, a command whose result is
// durable) in the background: the call's end, a stopped run's too, does
// not wait for the world to reap it, which a silent machine connection
// holds for up to 30s. A failure, a panic in the world's Release too, is
// only logged; a machine that is offline gets the release on its next
// connection.
func Release(ctx context.Context, p execenv.Process, key execenv.StartKey) {
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), domain.ReleaseTimeout)
		defer cancel()
		if err := Recovered(func() error { return p.Release(ctx, key) }); err != nil {
			slog.Warn("tools: release a process", "key", key, "err", err)
		}
	}()
}
