//go:build windows

package data

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"

	"github.com/mochyai/mochy/internal/host/app"
)

// TryLock takes a non-blocking exclusive byte-range lock on instance.lock.
// Windows releases the lock when the process dies, so a crash never leaves the
// directory locked, while external readers (e.g. AV scanners) are not blocked.
func (d *Dir) TryLock() (release func(), err error) {
	f, err := os.OpenFile(filepath.Join(d.path, lockFile), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("statedir: %w", err)
	}
	err = windows.LockFileEx(windows.Handle(f.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0, 1, 0, &windows.Overlapped{})
	if err != nil {
		_ = f.Close()
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			return nil, fmt.Errorf("%w: %s", app.ErrInstanceLocked, d.path)
		}
		return nil, fmt.Errorf("statedir: lock: %w", err)
	}
	return func() { _ = f.Close() }, nil
}
