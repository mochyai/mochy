//go:build windows

package atomicfile

import (
	"fmt"
	"os"
	"syscall"
	"testing"
)

func TestIsTransientRenameErrWindows(t *testing.T) {
	t.Parallel()
	if !isTransientRenameErr(fmt.Errorf("wrap: %w", os.ErrPermission)) {
		t.Fatal("expected os.ErrPermission to be retried on Windows")
	}
	if !isTransientRenameErr(fmt.Errorf("wrap: %w", syscall.Errno(32))) {
		t.Fatal("expected ERROR_SHARING_VIOLATION (32) to be retried on Windows")
	}
	if isTransientRenameErr(os.ErrNotExist) {
		t.Fatal("expected os.ErrNotExist not to be retried")
	}
}
