//go:build windows

package data

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

const (
	pipeBufferBytes = 8192
	// firstPipeGrace bounds waiting for a dying client handle from a crashed
	// holder to close before failing closed against pipe squatting.
	firstPipeGrace = 500 * time.Millisecond
	firstPipeRetry = 10 * time.Millisecond
)

// pipeName derives a per-user, per-state-directory named pipe path and returns
// the current user's SID string for the pipe DACL.
func (d *Dir) pipeName() (name, sid string, err error) {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", "", fmt.Errorf("statedir: current user sid: %w", err)
	}
	sid = tu.User.Sid.String()
	canon := d.path
	if abs, err := filepath.Abs(canon); err == nil {
		canon = abs
	}
	if resolved, err := filepath.EvalSymlinks(canon); err == nil {
		canon = resolved
	}
	canon = strings.ToLower(filepath.Clean(canon))
	sum := sha256.Sum256([]byte(sid + "\x00" + canon))
	return `\\.\pipe\mochy-control-` + hex.EncodeToString(sum[:16]), sid, nil
}

// listenControl opens the state directory's named pipe. go-winio opens the
// first instance with FILE_CREATE and FILE_PIPE_REJECT_REMOTE_CLIENTS, and the
// current-user-only DACL keeps other local users from squatting or dialing.
func (d *Dir) listenControl(ctx context.Context) (net.Listener, error) {
	name, sid, err := d.pipeName()
	if err != nil {
		return nil, err
	}
	cfg := &winio.PipeConfig{
		SecurityDescriptor: "D:P(A;;GA;;;" + sid + ")",
		InputBufferSize:    pipeBufferBytes,
		OutputBufferSize:   pipeBufferBytes,
	}
	return listenFirstPipe(ctx, name, cfg)
}

func listenFirstPipe(ctx context.Context, name string, cfg *winio.PipeConfig) (net.Listener, error) {
	graceCtx, cancel := context.WithTimeout(ctx, firstPipeGrace)
	defer cancel()
	for {
		l, err := winio.ListenPipe(name, cfg)
		if err == nil || (!errors.Is(err, os.ErrExist) && !errors.Is(err, windows.ERROR_ACCESS_DENIED) && !errors.Is(err, windows.ERROR_PIPE_BUSY)) {
			return l, err
		}
		t := time.NewTimer(firstPipeRetry)
		select {
		case <-graceCtx.Done():
			t.Stop()
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, err
		case <-t.C:
		}
	}
}

func (d *Dir) dialControl(ctx context.Context) (net.Conn, error) {
	name, _, err := d.pipeName()
	if err != nil {
		return nil, err
	}
	// DialPipeContext retries ERROR_PIPE_BUSY internally, and returns
	// ERROR_FILE_NOT_FOUND while the holder has not bound its pipe yet.
	return winio.DialPipeContext(ctx, name)
}
