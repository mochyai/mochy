//go:build windows

package data

import (
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func probeControl(t *testing.T, d *Dir) bool {
	t.Helper()
	name, _, err := d.pipeName()
	if err != nil {
		t.Fatal(err)
	}
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(namePtr, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OVERLAPPED, 0)
	if err != nil {
		return false
	}
	if err := windows.CloseHandle(h); err != nil {
		t.Fatal(err)
	}
	return true
}

func prepareControlBeforeListen(*testing.T, *Dir) {}

func checkControlPermissions(t *testing.T, d *Dir) {
	t.Helper()
	name, sid, err := d.pipeName()
	if err != nil {
		t.Fatal(err)
	}
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(namePtr, windows.READ_CONTROL, 0, nil,
		windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatalf("open pipe for security check: %v", err)
	}
	defer func() { _ = windows.CloseHandle(h) }()
	sd, err := windows.GetSecurityInfo(h, windows.SE_KERNEL_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("GetSecurityInfo: %v", err)
	}
	sddl := sd.String()
	trustee := sddlTrustee(t, sid)
	if !strings.HasPrefix(sddl, "D:P(A;;") || strings.Count(sddl, "(") != 1 || !strings.HasSuffix(sddl, ";;;"+trustee+")") {
		t.Errorf("pipe DACL %q should grant only current user %s (%s)", sddl, sid, trustee)
	}
}
