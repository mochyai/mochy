// Package atomicfile writes files via a synced sibling temporary file and
// atomic rename, retrying transient Windows sharing violations on replace.
package atomicfile

import (
	"os"
	"path/filepath"
	"time"
)

const (
	renameAttempts = 20
	renameBackoff  = 5 * time.Millisecond
)

// Write publishes data to path with mode perm by writing and syncing a sibling
// temporary file before renaming it into place.
func Write(path string, data []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil { // on disk before the rename publishes it
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return retryRename(
		func() error { return os.Rename(tmp.Name(), path) },
		isTransientRenameErr,
		func() { time.Sleep(renameBackoff) },
	)
}

func retryRename(rename func() error, shouldRetry func(error) bool, wait func()) error {
	var err error
	for attempt := range renameAttempts {
		err = rename()
		if err == nil || !shouldRetry(err) {
			return err
		}
		if attempt < renameAttempts-1 {
			wait()
		}
	}
	return err
}
