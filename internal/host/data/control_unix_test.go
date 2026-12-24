//go:build unix

package data

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

func probeControl(t *testing.T, d *Dir) bool {
	t.Helper()
	c, err := net.Dial("unix", filepath.Join(d.path, controlFile))
	if err != nil {
		return false
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	return true
}

func prepareControlBeforeListen(t *testing.T, d *Dir) {
	t.Helper()
	// A socket file left by a crashed holder does not stop Listen.
	if err := os.WriteFile(filepath.Join(d.path, controlFile), nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func checkControlPermissions(t *testing.T, d *Dir) {
	t.Helper()
	// Listen accepts only after setting the socket permissions.
	if m := mode(t, d, controlFile); m != 0o600 {
		t.Errorf("control.sock mode = %v, want 0600", m)
	}
}
