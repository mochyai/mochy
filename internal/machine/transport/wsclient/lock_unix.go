//go:build unix

package wsclient

import (
	"errors"
	"os"
	"syscall"
)

// lockFile takes an exclusive, non-blocking flock that the kernel releases
// when the process exits, however it exits.
func lockFile(f *os.File) error {
	err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return ErrDirLocked
	}
	return err
}
