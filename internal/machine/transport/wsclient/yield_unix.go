//go:build unix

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
	"syscall"
)

const (
	yieldSocketName    = "yield.sock"
	maxUnixSocketBytes = 100
)

func yieldSocketPath(dir string) (sockPath string, fallbackDir string, err error) {
	p := filepath.Join(dir, yieldSocketName)
	if len(p) < maxUnixSocketBytes {
		return p, "", nil
	}
	canon := dir
	if abs, aerr := filepath.Abs(canon); aerr == nil {
		canon = abs
	}
	if resolved, rerr := filepath.EvalSymlinks(canon); rerr == nil {
		canon = resolved
	}
	canon = filepath.Clean(canon)
	sum := sha256.Sum256([]byte(canon))
	parent := filepath.Join(os.TempDir(), fmt.Sprintf("mochy-%d", os.Getuid()))
	return filepath.Join(parent, "y-"+hex.EncodeToString(sum[:8])+".sock"), parent, nil
}

func ensurePrivateTempDir(parent string) error {
	if err := os.Mkdir(parent, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return verifyPrivateTempDir(parent, true)
}

func verifyPrivateTempDir(parent string, fixPerm bool) error {
	fi, err := os.Lstat(parent)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return fmt.Errorf("yield socket dir %s is not a real directory", parent)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != uint32(os.Getuid()) {
		return fmt.Errorf("yield socket dir %s is not owned by current user", parent)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		if !fixPerm {
			return fmt.Errorf("yield socket dir %s has unsafe permissions %o", parent, fi.Mode().Perm())
		}
		if err := os.Chmod(parent, 0o700); err != nil {
			return err
		}
	}
	return nil
}

func listenYield(_ context.Context, dir string) (net.Listener, func(), error) {
	p, fallbackDir, err := yieldSocketPath(dir)
	if err != nil {
		return nil, nil, err
	}
	if fallbackDir != "" {
		if err := ensurePrivateTempDir(fallbackDir); err != nil {
			return nil, nil, err
		}
	} else {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, nil, err
		}
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, nil, err
	}
	l, err := net.Listen("unix", p)
	if err != nil {
		return nil, nil, err
	}
	if err := os.Chmod(p, 0o600); err != nil {
		_ = l.Close()    // close listener after chmod failure
		_ = os.Remove(p) // clean up socket after chmod failure
		return nil, nil, err
	}
	cleanup := func() {
		_ = os.Remove(p) // best-effort removal of yield socket file
	}
	return l, cleanup, nil
}

func dialYield(ctx context.Context, dir string) (net.Conn, error) {
	p, fallbackDir, err := yieldSocketPath(dir)
	if err != nil {
		return nil, err
	}
	if fallbackDir != "" {
		if err := verifyPrivateTempDir(fallbackDir, false); err != nil {
			return nil, err
		}
	}
	var dl net.Dialer
	return dl.DialContext(ctx, "unix", p)
}
