//go:build unix

package data

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
)

const controlFile = "control.sock"

// listenControl binds control.sock, removing any stale socket file left by a
// crashed lock holder first.
func (d *Dir) listenControl(_ context.Context) (net.Listener, error) {
	p := filepath.Join(d.path, controlFile)
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	l, err := net.Listen("unix", p)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(p, 0o600); err != nil {
		_ = l.Close()
		return nil, err
	}
	return l, nil
}

func (d *Dir) dialControl(ctx context.Context) (net.Conn, error) {
	var dl net.Dialer
	return dl.DialContext(ctx, "unix", filepath.Join(d.path, controlFile))
}
