package main

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/mochyai/mochy/internal/host/wire"
)

func TestRejectsMultipleDeployments(t *testing.T) {
	entry := func([]byte, func(string) string) (wire.Extension, error) {
		t.Fatal("configured one of two conflicting extensions")
		return wire.Extension{}, nil
	}
	if _, err := parseConfigWith(nil, os.Getenv, io.Discard, entry, entry); err == nil {
		t.Fatal("accepted two deployment entries")
	}
}

func TestExtensionReadsLayeredEnvironment(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "deploy.yaml")
	const file = "env:\n  FIRST: fallback\n  SECOND: file\n"
	if err := os.WriteFile(path, []byte(file), 0600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"FIRST": "process"}
	called := false
	_, err := parseConfigWith([]string{"--state-dir", dir, "-conf", path}, func(k string) string { return env[k] }, io.Discard, func(raw []byte, getenv func(string) string) (wire.Extension, error) {
		called = true
		if string(raw) != file || getenv("FIRST") != "process" || getenv("SECOND") != "file" {
			t.Fatal("extension did not receive the deployment file and effective environment")
		}
		return wire.Extension{}, nil
	})
	if err != nil || !called {
		t.Fatal(called, err)
	}
}
