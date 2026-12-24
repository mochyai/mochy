//go:build darwin || linux

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/host/app"
)

// useStubShell isolates tests that call run() from the host's real shell profile.
func useStubShell(t *testing.T) {
	t.Helper()
	sh := filepath.Join(t.TempDir(), "stub-shell")
	script := "#!/bin/sh\nif [ \"$1\" = \"-i\" ] && [ \"$2\" = \"-l\" ] && [ \"$3\" = \"-c\" ]; then exec /bin/sh -c \"$4\"; fi\nexec /bin/sh \"$@\"\n"
	if err := os.WriteFile(sh, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", sh)
}

// Headless desktop launches (run) capture the login shell environment once
// after claiming the instance (so handoffs exit without probing), and pass the
// captured env + resolved shell into the local machine so a profile-only
// executable works via Script without re-running the profile.
func TestRunHeadlessCapturesLoginEnv(t *testing.T) {
	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tool := filepath.Join(binDir, "only-on-login-path")
	if err := os.WriteFile(tool, []byte("#!/bin/sh\necho found\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(tmp, "profile-ran")
	sh := filepath.Join(tmp, "fake-shell")
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = \"-i\" ] && [ \"$2\" = \"-l\" ] && [ \"$3\" = \"-c\" ]; then\n" +
		"  printf 'ran\\n' >> '" + marker + "'\n" +
		"  PATH='" + binDir + "':\"$PATH\"; export PATH\n" +
		"  exec /bin/sh -c \"$4\"\n" +
		"fi\n" +
		"exec /bin/sh \"$@\"\n"
	if err := os.WriteFile(sh, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", sh)

	// 1. run (--headless) probes loginEnv after claim succeeds; a second
	// launch hands off immediately without probing again.
	dir := migratedShortDir(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	cfg := servingConfig(t, dir)
	go func() { done <- run(ctx, cfg, nil, ignoreOpen) }()
	waitServing(t, cfg.Listen, done)

	b, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("headless run did not probe login shell: %v", err)
	}
	if got := strings.Count(string(b), "ran\n"); got != 1 {
		t.Fatalf("login probe count after headless start = %d, want 1", got)
	}
	if err := run(t.Context(), testConfig(dir), []string{"second"}, ignoreOpen); !errors.Is(err, app.ErrHandedOff) {
		t.Fatalf("handoff run = %v, want ErrHandedOff", err)
	}
	b, err = os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(b), "ran\n"); got != 1 {
		t.Fatalf("login probe count after handoff = %d, want 1", got)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("headless run: %v", err)
		}
	case <-time.After(time.Minute):
		t.Fatal("headless run did not return after cancel")
	}

	// 2. The exact loginEnv + localMachine path finds the profile-only
	// executable via Script without re-running the profile.
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	w := openLocalWorld(t, loginEnv(t.Context()))

	// loginEnv probed once during localMachine setup; remove the marker before Script.
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("marker missing after loginEnv: %v", err)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}

	out, exit := runLocalCmd(t, w, "k-login-path", execenv.Cmd{Script: "only-on-login-path"})
	if exit.Code != 0 || string(out) != "found\n" {
		t.Fatalf("Script = exit %+v out %q, want code 0 and found\\n", exit, out)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("profile marker recreated during Script: %v", err)
	}
}
