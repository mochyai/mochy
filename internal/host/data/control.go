package data

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"time"

	"github.com/mochyai/mochy/internal/host/app"
)

const (
	lockFile = "instance.lock"
	// dialRetry paces Ask while the lock holder has not bound its control endpoint yet.
	dialRetry = 50 * time.Millisecond
)

var (
	_ app.InstanceLock   = (*Dir)(nil)
	_ app.ControlChannel = (*Dir)(nil)
)

type ack struct {
	OK bool `json:"ok"`
}

// Listen serves the state directory's control channel until ctx ends. Only the
// instance lock holder calls it.
func (d *Dir) Listen(ctx context.Context, serve func(app.OpenWindow) error) error {
	l, err := d.listenControl(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("statedir: control: %w", err)
	}
	defer l.Close()
	stop := context.AfterFunc(ctx, func() { _ = l.Close() })
	defer stop()
	for {
		c, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("statedir: control: %w", err)
		}
		go handle(ctx, c, serve)
	}
}

func (d *Dir) dial(ctx context.Context) (net.Conn, error) {
	for {
		c, err := d.dialControl(ctx)
		if err == nil {
			return c, nil
		}
		t := time.NewTimer(dialRetry)
		select {
		case <-ctx.Done():
			t.Stop()
			return nil, err
		case <-t.C:
		}
	}
}

// handle reads one request and acknowledges it once serve accepts it.
func handle(ctx context.Context, c net.Conn, serve func(app.OpenWindow) error) {
	defer c.Close()
	ctx, cancel := context.WithTimeout(ctx, app.ControlTimeout)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	var req app.OpenWindow
	if err := json.NewDecoder(c).Decode(&req); err != nil {
		return
	}
	if serve(req) != nil {
		return
	}
	if err := json.NewEncoder(c).Encode(ack{OK: true}); err != nil {
		return
	}
	// Wait for the client to finish reading the ack and close its end, bounded
	// by ctx, so closing a Windows named pipe handle never races unread bytes.
	var drain [1]byte
	_, _ = c.Read(drain[:]) // EOF or ctx-triggered close ends the wait
}

// Ask sends req over the control channel and waits for the acknowledgement
// until ctx ends. It redials while the endpoint is not bound yet: the holder
// takes the lock before it starts listening.
func (d *Dir) Ask(ctx context.Context, req app.OpenWindow) error {
	c, err := d.dial(ctx)
	if err != nil {
		return fmt.Errorf("%w: %w", app.ErrNotResponding, err)
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	var a ack
	err = json.NewEncoder(c).Encode(req)
	if err == nil {
		err = json.NewDecoder(c).Decode(&a)
	}
	if err != nil || !a.OK {
		return fmt.Errorf("%w: no acknowledgement", app.ErrNotResponding)
	}
	return nil
}
