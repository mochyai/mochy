//go:build windows

package wsclient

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
	yieldPipeBufferBytes = 8192
	firstYieldPipeGrace  = 500 * time.Millisecond
	firstYieldPipeRetry  = 10 * time.Millisecond
)

func yieldPipeName(dir string) (name, sid string, err error) {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", "", fmt.Errorf("yield pipe: current user sid: %w", err)
	}
	sid = tu.User.Sid.String()
	canon := dir
	if abs, aerr := filepath.Abs(canon); aerr == nil {
		canon = abs
	}
	if resolved, rerr := filepath.EvalSymlinks(canon); rerr == nil {
		canon = resolved
	}
	canon = strings.ToLower(filepath.Clean(canon))
	sum := sha256.Sum256([]byte(sid + "\x00" + canon))
	return `\\.\pipe\mochy-yield-` + hex.EncodeToString(sum[:16]), sid, nil
}

func listenYield(ctx context.Context, dir string) (net.Listener, func(), error) {
	name, sid, err := yieldPipeName(dir)
	if err != nil {
		return nil, nil, err
	}
	cfg := &winio.PipeConfig{
		SecurityDescriptor: "D:P(A;;GA;;;" + sid + ")",
		InputBufferSize:    yieldPipeBufferBytes,
		OutputBufferSize:   yieldPipeBufferBytes,
	}
	graceCtx, cancel := context.WithTimeout(ctx, firstYieldPipeGrace)
	defer cancel()
	for {
		l, err := winio.ListenPipe(name, cfg)
		if err == nil {
			return l, func() {}, nil
		}
		if !errors.Is(err, os.ErrExist) && !errors.Is(err, windows.ERROR_ACCESS_DENIED) && !errors.Is(err, windows.ERROR_PIPE_BUSY) {
			return nil, nil, err
		}
		if serr := sleepCtx(graceCtx, firstYieldPipeRetry); serr != nil {
			if ctx.Err() != nil {
				return nil, nil, ctx.Err()
			}
			return nil, nil, err
		}
	}
}

func dialYield(ctx context.Context, dir string) (net.Conn, error) {
	name, _, err := yieldPipeName(dir)
	if err != nil {
		return nil, err
	}
	return winio.DialPipeContext(ctx, name)
}
