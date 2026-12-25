// Package data keeps the host's own files in the state directory: the
// desktop instance lock and control socket, the install id and the root
// key. Every write links a synced 0600 temp file into place without
// overwriting an existing file.
package data

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mochyai/mochy/internal/host/app"
	"github.com/mochyai/mochy/internal/kernel"
)

// RootKeyEnv overrides the stored root key when set.
const RootKeyEnv = "MOCHY_ROOT_KEY"

const (
	installFile = "install-id"
	rootKeyFile = "root-key"
)

// Dir is a state directory. Only the process holding the directory lock
// writes it.
type Dir struct {
	path   string
	getenv func(string) string
}

var (
	_ app.InstallIDSource = (*Dir)(nil)
	_ app.RootKeyStore    = (*Dir)(nil)
)

// Open creates path when absent and verifies/enforces private permissions on
// both new and existing directories (0700 on Unix, protected current-user ACL
// on Windows).
func Open(path string) (*Dir, error) {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return nil, fmt.Errorf("statedir: %w", err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("statedir: %w", err)
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("statedir: %s is not a directory", path)
	}
	if err := secureDir(path); err != nil {
		return nil, fmt.Errorf("statedir: %w", err)
	}
	return &Dir{path: path, getenv: os.Getenv}, nil
}

// InstallID generates the id on first call and returns it ever after.
func (d *Dir) InstallID() (string, error) {
	b, err := d.read(installFile)
	if err == nil {
		return strings.TrimSpace(string(b)), nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	id := kernel.RandomHex(16)
	err = d.writeExclusive(installFile, []byte(id))
	if errors.Is(err, os.ErrExist) {
		b, err := d.read(installFile)
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(b)), nil
	}
	if err != nil {
		return "", err
	}
	return id, nil
}

// Load returns MOCHY_ROOT_KEY when set, else the stored key, else
// app.ErrNoRootKey.
func (d *Dir) Load() (kernel.Secret, error) {
	if v := d.getenv(RootKeyEnv); v != "" {
		return kernel.NewSecret(v), nil
	}
	b, err := d.read(rootKeyFile)
	if errors.Is(err, os.ErrNotExist) {
		return kernel.Secret{}, app.ErrNoRootKey
	}
	if err != nil {
		return kernel.Secret{}, err
	}
	return kernel.NewSecret(strings.TrimSpace(string(b))), nil
}

// Create stores k; app.ErrExists when a key is stored, leaving it as is.
func (d *Dir) Create(k kernel.Secret) error {
	err := d.writeExclusive(rootKeyFile, []byte(k.Reveal()))
	if errors.Is(err, os.ErrExist) {
		return app.ErrExists
	}
	return err
}

func (d *Dir) read(name string) ([]byte, error) {
	return os.ReadFile(filepath.Join(d.path, name))
}

// writeExclusive links a synced 0600 temp file to name, failing with
// os.ErrExist instead of overwriting when name already exists.
func (d *Dir) writeExclusive(name string, b []byte) error {
	f, err := os.CreateTemp(d.path, "."+name+".*")
	if err != nil {
		return fmt.Errorf("statedir: %w", err)
	}
	defer os.Remove(f.Name())
	err = f.Chmod(0o600)
	if err == nil {
		_, err = f.Write(b)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Link(f.Name(), filepath.Join(d.path, name))
	}
	if err != nil {
		return fmt.Errorf("statedir: write %s: %w", name, err)
	}
	return nil
}
