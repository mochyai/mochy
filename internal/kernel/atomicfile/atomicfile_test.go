package atomicfile

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestWriteCreatesAndReplacesAtomically(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")

	if err := Write(path, []byte(`{"v":1}`), 0o600); err != nil {
		t.Fatalf("first Write: %v", err)
	}
	if err := Write(path, []byte(`{"v":2}`), 0o600); err != nil {
		t.Fatalf("second Write: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(got) != `{"v":2}` {
		t.Fatalf("content = %q, want %q", got, `{"v":2}`)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("Stat: %v", err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("mode = %o, want 600", info.Mode().Perm())
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "state.json" {
		t.Fatalf("unexpected temp files left behind: %d entries", len(entries))
	}
}

func TestRetryRename(t *testing.T) {
	t.Parallel()
	transient := errors.New("transient sharing violation")
	permanent := errors.New("invalid path")

	t.Run("succeeds after transient failures", func(t *testing.T) {
		var calls, waits int
		err := retryRename(
			func() error {
				calls++
				if calls < 3 {
					return transient
				}
				return nil
			},
			func(err error) bool { return errors.Is(err, transient) },
			func() { waits++ },
		)
		if err != nil {
			t.Fatalf("retryRename err = %v, want nil", err)
		}
		if calls != 3 || waits != 2 {
			t.Fatalf("calls=%d waits=%d, want 3 and 2", calls, waits)
		}
	})

	t.Run("returns permanent error immediately", func(t *testing.T) {
		var calls, waits int
		err := retryRename(
			func() error {
				calls++
				return permanent
			},
			func(err error) bool { return errors.Is(err, transient) },
			func() { waits++ },
		)
		if !errors.Is(err, permanent) {
			t.Fatalf("retryRename err = %v, want %v", err, permanent)
		}
		if calls != 1 || waits != 0 {
			t.Fatalf("calls=%d waits=%d, want 1 and 0", calls, waits)
		}
	})

	t.Run("returns final error after exhausting attempts", func(t *testing.T) {
		var calls, waits int
		err := retryRename(
			func() error {
				calls++
				return transient
			},
			func(err error) bool { return errors.Is(err, transient) },
			func() { waits++ },
		)
		if !errors.Is(err, transient) {
			t.Fatalf("retryRename err = %v, want %v", err, transient)
		}
		if calls != renameAttempts || waits != renameAttempts-1 {
			t.Fatalf("calls=%d waits=%d, want %d and %d", calls, waits, renameAttempts, renameAttempts-1)
		}
	})
}
