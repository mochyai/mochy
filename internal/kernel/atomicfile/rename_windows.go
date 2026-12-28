//go:build windows

package atomicfile

import (
	"errors"
	"os"
	"syscall"
)

// errSharingViolation is Windows ERROR_SHARING_VIOLATION (32), which os.ErrPermission
// does not match when os.Rename collides with a concurrent reader or scanner.
const errSharingViolation syscall.Errno = 32

func isTransientRenameErr(err error) bool {
	return errors.Is(err, os.ErrPermission) || errors.Is(err, errSharingViolation)
}
