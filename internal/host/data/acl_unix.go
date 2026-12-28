//go:build unix

package data

import (
	"fmt"
	"os"
)

// secureDir ensures path has no group or world permission bits (0700),
// tightening existing directories and failing if the permissions cannot be
// enforced.
func secureDir(path string) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	if fi.Mode().Perm()&0o077 == 0 {
		return nil
	}
	if err := os.Chmod(path, 0o700); err != nil {
		return fmt.Errorf("tighten dir permissions: %w", err)
	}
	fi, err = os.Stat(path)
	if err != nil {
		return err
	}
	if perm := fi.Mode().Perm(); perm&0o077 != 0 {
		return fmt.Errorf("directory permissions %04o remain broader than 0700", perm)
	}
	return nil
}
