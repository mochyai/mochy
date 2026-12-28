package docker

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	sandboxhelper "github.com/mochyai/mochy/internal/environment/sandbox/helper"
)

func runRenameScript(t *testing.T, src, dst, noClobber string) (int, string) {
	t.Helper()
	cmd := exec.Command("sh", "-c", sandboxhelper.RenameScript, "sh", src, dst, noClobber)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return 0, string(out)
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode(), string(out)
	}
	t.Fatalf("exec sh: %v", err)
	return -1, ""
}

func TestRenameScript(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "a.txt")
	dst := filepath.Join(root, "sub", "b.txt")

	// Missing source exits 3.
	if code, _ := runRenameScript(t, src, dst, "0"); code != 3 {
		t.Fatalf("missing src exit = %d, want 3", code)
	}

	if err := os.WriteFile(src, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Successful move creates parent dir.
	if code, out := runRenameScript(t, src, dst, "1"); code != 0 {
		t.Fatalf("no-clobber rename exit = %d (%s), want 0", code, out)
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatalf("src still exists: %v", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil || string(got) != "hello" {
		t.Fatalf("dst = %q, %v", got, err)
	}

	// No-clobber against existing dst exits 4 and preserves both files.
	src2 := filepath.Join(root, "c.txt")
	if err := os.WriteFile(src2, []byte("other"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _ := runRenameScript(t, src2, dst, "1"); code != 4 {
		t.Fatalf("no-clobber existing dst exit = %d, want 4", code)
	}
	if got, _ := os.ReadFile(dst); string(got) != "hello" {
		t.Fatalf("dst overwritten under no-clobber: %q", got)
	}

	// Overwrite allowed when noClobber == 0.
	if code, out := runRenameScript(t, src2, dst, "0"); code != 0 {
		t.Fatalf("overwrite rename exit = %d (%s), want 0", code, out)
	}
	if got, _ := os.ReadFile(dst); string(got) != "other" {
		t.Fatalf("dst after overwrite = %q, want other", got)
	}

	// Refuses nesting a file into an existing directory dst.
	existingDir := filepath.Join(root, "existing_dir")
	if err := os.MkdirAll(existingDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if code, _ := runRenameScript(t, dst, existingDir, "0"); code == 0 {
		t.Fatal("renaming file over directory succeeded, want failure")
	}

	// Directory rename moves subtree cleanly.
	dirA := filepath.Join(root, "dirA")
	if err := os.MkdirAll(filepath.Join(dirA, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirA, "nested", "x.txt"), []byte("dirdata"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirB := filepath.Join(root, "moved", "dirB")
	if code, out := runRenameScript(t, dirA, dirB, "1"); code != 0 {
		t.Fatalf("dir rename exit = %d (%s), want 0", code, out)
	}
	if got, err := os.ReadFile(filepath.Join(dirB, "nested", "x.txt")); err != nil || string(got) != "dirdata" {
		t.Fatalf("moved dir child = %q, %v", got, err)
	}
}
