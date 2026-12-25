package difftest

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/mochyai/difftest/newsys"
)

// The harness talks to the server only through processes, HTTP and SSE.
func TestIsolation(t *testing.T) {
	cmd := exec.Command("go", "list", "-deps", "-test", "./...")
	cmd.Env = append(os.Environ(), "GOWORK=off")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	for _, dep := range strings.Fields(string(out)) {
		if strings.HasPrefix(dep, "devops-backend") || strings.HasPrefix(dep, "github.com/mochyai/mochy") {
			t.Errorf("difftest depends on %s", dep)
		}
	}
}

func TestSharedServerIsRefused(t *testing.T) {
	tests := []struct {
		dsn  string
		want error
	}{
		{"postgres://u:p@127.0.0.1:55449/x?sslmode=disable", newsys.ErrSharedServer},
		{"postgres://u:p@localhost:55449/x", newsys.ErrSharedServer},
		{newsys.DefaultAdminDSN, nil},
	}
	for _, tt := range tests {
		if err := newsys.CheckAdminDSN(tt.dsn); !errors.Is(err, tt.want) {
			t.Errorf("%s: %v, want %v", tt.dsn, err, tt.want)
		}
	}
	if _, _, err := newsys.CreateDB(context.Background(), "postgres://u:p@127.0.0.1:55449/x", "guard"); !errors.Is(err, newsys.ErrSharedServer) {
		t.Fatalf("create db on 55449: %v", err)
	}
}
