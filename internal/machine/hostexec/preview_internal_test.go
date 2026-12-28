package hostexec

import (
	"context"
	"strings"
	"testing"
)

func TestOpenPreviewRejectsPrivilegedPorts(t *testing.T) {
	t.Parallel()
	e := &Executor{}
	for _, port := range []uint16{0, 22, 80, 443, 1023} {
		err := e.openPreview(context.Background(), "p1", port)
		if err == nil {
			t.Fatalf("openPreview(port=%d) = nil, want error", port)
		}
		if port == 0 && !strings.Contains(err.Error(), "missing port") {
			t.Fatalf("openPreview(0) = %v, want missing port", err)
		}
		if port > 0 && !strings.Contains(err.Error(), "privileged port") {
			t.Fatalf("openPreview(%d) = %v, want privileged port error", port, err)
		}
	}
}
