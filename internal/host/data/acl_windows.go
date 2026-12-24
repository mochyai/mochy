//go:build windows

package data

import (
	"fmt"
	"runtime"

	"golang.org/x/sys/windows"
)

// secureDir applies a protected DACL granting full control (with object and
// container inheritance) only to SYSTEM, Administrators and the current user,
// so a custom --state-dir outside %APPDATA% never leaks root-key or store
// files to other local accounts.
func secureDir(path string) error {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return fmt.Errorf("current user sid: %w", err)
	}
	sid := tu.User.Sid.String()
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;GA;;;SY)(A;OICI;GA;;;BA)(A;OICI;GA;;;" + sid + ")")
	if err != nil {
		return fmt.Errorf("dir acl: %w", err)
	}
	defer runtime.KeepAlive(sd)
	dacl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("dir dacl: %w", err)
	}
	if err := windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, dacl, nil,
	); err != nil {
		return fmt.Errorf("set dir acl: %w", err)
	}
	return nil
}
