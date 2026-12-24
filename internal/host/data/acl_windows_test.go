//go:build windows

package data

import (
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// sddlTrustee returns Windows' canonical SDDL trustee representation for sid
// (for example, "LA" when sid is the built-in Local Administrator RID -500).
func sddlTrustee(t *testing.T, sid string) string {
	t.Helper()
	sd, err := windows.SecurityDescriptorFromString("D:(A;;FA;;;" + sid + ")")
	if err != nil {
		t.Fatalf("SecurityDescriptorFromString(%s): %v", sid, err)
	}
	s := sd.String()
	i := strings.LastIndexByte(s, ';')
	j := strings.LastIndexByte(s, ')')
	if i < 0 || j <= i+1 {
		t.Fatalf("unexpected canonical SDDL %q for %s", s, sid)
	}
	return s[i+1 : j]
}

func assertPrivateFile(t *testing.T, d *Dir, name string) {
	t.Helper()
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatalf("GetTokenUser: %v", err)
	}
	sid := tu.User.Sid.String()
	trustee := sddlTrustee(t, sid)
	p := filepath.Join(d.path, name)
	sd, err := windows.GetNamedSecurityInfo(p, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("GetNamedSecurityInfo(%s): %v", p, err)
	}
	sddl := sd.String()
	if !strings.Contains(sddl, ";;;"+trustee+")") {
		t.Fatalf("%s DACL %q does not grant current user %s (%s)", name, sddl, sid, trustee)
	}
	for _, broad := range []string{";;;WD)", ";;;AU)", ";;;BU)"} {
		if strings.Contains(sddl, broad) {
			t.Fatalf("%s DACL %q grants broad access %s", name, sddl, broad)
		}
	}
}
