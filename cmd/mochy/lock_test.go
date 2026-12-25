package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"testing"
)

func lockConfig() (*os.File, error) {
	return lockConfigWithYield(context.Background(), false)
}

func TestLockConfig_SingleInstance(t *testing.T) {
	t.Setenv("MOCHY_HOME", t.TempDir()+"/nested") // created on demand
	first, err := lockConfig()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lockConfig(); !errors.Is(err, errLocked) {
		t.Fatalf("second lock = %v, want errLocked", err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := lockConfig()
	if err != nil {
		t.Fatalf("lock must be free once the holder is gone: %v", err)
	}
	again.Close()
}

// The lock belongs to the process: another process sees it held, and a
// separate config dir is independent.
func TestLockConfig_AcrossProcesses(t *testing.T) {
	if os.Getenv("EINO_LOCK_CHILD") == "1" {
		if _, err := lockConfig(); errors.Is(err, errLocked) {
			os.Exit(3)
		} else if err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	dir := t.TempDir()
	t.Setenv("MOCHY_HOME", dir)
	held, err := lockConfig()
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()

	child := func(home string) int {
		cmd := exec.Command(os.Args[0], "-test.run=^TestLockConfig_AcrossProcesses$")
		cmd.Env = append(os.Environ(), "EINO_LOCK_CHILD=1", "MOCHY_HOME="+home)
		err := cmd.Run()
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode()
		}
		if err != nil {
			t.Fatal(err)
		}
		return 0
	}
	if code := child(dir); code != 3 {
		t.Fatalf("child with the same config dir exited %d, want 3 (locked)", code)
	}
	if code := child(t.TempDir()); code != 0 {
		t.Fatalf("child with another config dir exited %d, want 0", code)
	}
}
