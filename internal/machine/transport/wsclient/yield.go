package wsclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"time"
)

const (
	maxYieldMessageBytes = 4096
	yieldDecodeTimeout   = 2 * time.Second
	yieldWriteTimeout    = 2 * time.Second
	yieldEOFTimeout      = 2 * time.Second
	yieldBusyEOFTimeout  = 500 * time.Millisecond
	yieldDialTimeout     = 1 * time.Second
	yieldDialRetries     = 3
	yieldDialRetryDelay  = 25 * time.Millisecond
	yieldRPCTimeout      = 15 * time.Second
	yieldAcquireTimeout  = 1 * time.Second
	yieldAcquireRetry    = 10 * time.Millisecond
)

// YieldRequest asks the current directory-lock holder (Mochy desktop) to yield
// the shared machine directory to a CLI caller.
type YieldRequest struct {
	Takeover bool `json:"takeover"`
}

// YieldResponse reports whether the holder released the directory lock or
// refused because active commands are still running.
type YieldResponse struct {
	Yielded bool `json:"yielded"`
	Active  int  `json:"active,omitempty"`
}

// DesktopBusyError reports that Mochy desktop refused to yield because it is
// currently executing commands and --takeover was not passed.
type DesktopBusyError struct {
	Active int
}

func (e *DesktopBusyError) Error() string {
	if e.Active == 1 {
		return "Mochy desktop is currently running 1 active command; wait for it to finish, pause the local executor in Mochy, or pass --takeover to interrupt it"
	}
	return fmt.Sprintf("Mochy desktop is currently running %d active commands; wait for them to finish, pause the local executor in Mochy, or pass --takeover to interrupt them", e.Active)
}

// ServeYield listens on a per-directory local yield endpoint (Unix socket on
// Unix, per-user DACL named pipe on Windows) and handles requests sequentially.
// When onYield returns Yielded: true, the listener is closed immediately, the
// response is written, and ServeYield waits at an EOF barrier until the caller
// acquires LockDir(dir) and closes the connection (bounded by 2s or ctx.Done).
func ServeYield(ctx context.Context, dir string, onYield func(YieldRequest) YieldResponse) error {
	if onYield == nil {
		return errors.New("serve yield: nil callback")
	}
	l, cleanup, err := listenYield(ctx, dir)
	if err != nil {
		return err
	}
	stopAccept := context.AfterFunc(ctx, func() {
		_ = l.Close() // unblock Accept when ctx cancels
	})
	defer func() {
		stopAccept()
		_ = l.Close() // idempotent close on exit
		cleanup()
	}()

	for {
		conn, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		yielded, stop := handleYieldConn(ctx, l, cleanup, conn, onYield)
		if yielded || stop {
			return nil
		}
	}
}

func handleYieldConn(ctx context.Context, l net.Listener, cleanup func(), conn net.Conn, onYield func(YieldRequest) YieldResponse) (yielded, stop bool) {
	defer func() {
		_ = conn.Close() // always close handled yield connection
	}()

	var req YieldRequest
	readCtx, cancelRead := context.WithTimeout(ctx, yieldDecodeTimeout)
	stopRead := context.AfterFunc(readCtx, func() {
		_ = conn.Close() // bound Decode against slow/stalled client
	})
	decErr := json.NewDecoder(io.LimitReader(conn, maxYieldMessageBytes)).Decode(&req)
	timedOut := !stopRead()
	cancelRead()
	if decErr != nil || timedOut {
		return false, ctx.Err() != nil
	}

	resp := onYield(req)
	payload, err := json.Marshal(resp)
	if err != nil {
		return resp.Yielded, ctx.Err() != nil
	}
	payload = append(payload, '\n')

	if resp.Yielded {
		// Stop accepting new yield requests before releasing the client so a
		// second CLI caller cannot queue behind a holder that already yielded.
		_ = l.Close() // stop accepting before replying
		cleanup()
		writeConnBounded(ctx, conn, payload, yieldWriteTimeout)
		waitConnEOF(ctx, conn, yieldEOFTimeout)
		return true, true
	}

	writeConnBounded(ctx, conn, payload, yieldBusyEOFTimeout)
	waitConnEOF(ctx, conn, yieldBusyEOFTimeout)
	return false, ctx.Err() != nil
}

func writeConnBounded(ctx context.Context, conn net.Conn, data []byte, timeout time.Duration) {
	wCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	stop := context.AfterFunc(wCtx, func() {
		_ = conn.Close() // bound Write against unresponsive peer
	})
	defer stop()
	_, _ = conn.Write(data) // best-effort reply on local yield socket
}

func waitConnEOF(ctx context.Context, conn net.Conn, timeout time.Duration) {
	eCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	stop := context.AfterFunc(eCtx, func() {
		_ = conn.Close() // bound EOF barrier wait
	})
	defer stop()
	var buf [1]byte
	_, _ = conn.Read(buf[:]) // EOF barrier until peer closes connection
}

// AcquireDirLock acquires the exclusive OS lock on dir. When another process
// holds it and serves the local yield channel (Mochy desktop), it requests a
// yield and takes the lock cleanly while holding the yield connection open at
// the EOF barrier. When no yield listener exists (another CLI instance holds
// the lock), it fails fast with ErrDirLocked.
func AcquireDirLock(ctx context.Context, dir string, takeover bool) (*os.File, error) {
	f, err := LockDir(dir)
	if err == nil || !errors.Is(err, ErrDirLocked) {
		return f, err
	}

	conn, derr := dialYieldWithRetry(ctx, dir)
	if derr != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// Re-check lock once in case the previous holder just exited.
		if f, lerr := LockDir(dir); lerr == nil {
			return f, nil
		}
		return nil, ErrDirLocked
	}
	defer func() {
		_ = conn.Close() // release Desktop EOF barrier on any exit path
	}()

	resp, rerr := sendYieldRequest(ctx, conn, YieldRequest{Takeover: takeover})
	if rerr != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if f, lerr := LockDir(dir); lerr == nil {
			return f, nil
		}
		return nil, ErrDirLocked
	}
	if !resp.Yielded {
		return nil, &DesktopBusyError{Active: resp.Active}
	}

	// Keep conn open while acquiring LockDir so Desktop remains at its EOF
	// barrier and cannot re-grab <dir>/lock ahead of us.
	f, lerr := acquireLockRetry(ctx, dir, yieldAcquireTimeout, yieldAcquireRetry)
	if lerr != nil {
		return nil, lerr
	}
	return f, nil
}

func dialYieldWithRetry(ctx context.Context, dir string) (net.Conn, error) {
	var lastErr error
	for attempt := 0; attempt <= yieldDialRetries; attempt++ {
		dCtx, cancel := context.WithTimeout(ctx, yieldDialTimeout)
		c, err := dialYield(dCtx, dir)
		cancel()
		if err == nil {
			return c, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if attempt == yieldDialRetries {
			break
		}
		if err := sleepCtx(ctx, yieldDialRetryDelay); err != nil {
			return nil, err
		}
	}
	return nil, lastErr
}

func sendYieldRequest(ctx context.Context, conn net.Conn, req YieldRequest) (YieldResponse, error) {
	rpcCtx, cancel := context.WithTimeout(ctx, yieldRPCTimeout)
	defer cancel()
	stop := context.AfterFunc(rpcCtx, func() {
		_ = conn.Close() // bound yield RPC round trip
	})
	defer stop()

	data, err := json.Marshal(req)
	if err != nil {
		return YieldResponse{}, err
	}
	data = append(data, '\n')
	if _, err := conn.Write(data); err != nil {
		return YieldResponse{}, err
	}
	var resp YieldResponse
	if err := json.NewDecoder(io.LimitReader(conn, maxYieldMessageBytes)).Decode(&resp); err != nil {
		return YieldResponse{}, err
	}
	return resp, nil
}

func acquireLockRetry(ctx context.Context, dir string, timeout, retry time.Duration) (*os.File, error) {
	wCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for {
		f, err := LockDir(dir)
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, ErrDirLocked) {
			return nil, err
		}
		if err := sleepCtx(wCtx, retry); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, ErrDirLocked
		}
	}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
