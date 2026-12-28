//go:build darwin || linux

package e2b_test

import (
	"os"
	"syscall"
	"unsafe"
)

func ptyIoctl(f *os.File, req uintptr, arg unsafe.Pointer) error {
	rc, err := f.SyscallConn()
	if err != nil {
		return err
	}
	var errno syscall.Errno
	if err := rc.Control(func(fd uintptr) {
		_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(arg))
	}); err != nil {
		return err
	}
	if errno != 0 {
		return errno
	}
	return nil
}

type ptyWinsize struct{ rows, cols, xpixel, ypixel uint16 }

func setPTYSize(f *os.File, rows, cols uint16) error {
	ws := ptyWinsize{rows: rows, cols: cols}
	return ptyIoctl(f, syscall.TIOCSWINSZ, unsafe.Pointer(&ws))
}
