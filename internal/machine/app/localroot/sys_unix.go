//go:build darwin || linux

package localroot

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"syscall"
)

func openAndLockExclusive(lockPath string) (*os.File, error) {
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, fmt.Errorf("%w: %s", ErrLockedElsewhere, lockPath)
		}
		return nil, err
	}
	return f, nil
}

func unlockAndCloseFile(f *os.File) error {
	uerr := syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	cerr := f.Close()
	return errors.Join(uerr, cerr)
}

// OpenFileNoFollow opens rel inside rt without following a final symlink.
func OpenFileNoFollow(rt *os.Root, rel string, flag int, perm os.FileMode) (*os.File, error) {
	return rt.OpenFile(rel, flag|syscall.O_NOFOLLOW, perm)
}

func openNoFollowInRoot(rt *os.Root, rel string) (*os.File, error) {
	return OpenFileNoFollow(rt, rel, os.O_RDONLY, 0)
}

func fsyncDirByRoot(rt *os.Root, parentRel string) error {
	d, err := rt.Open(parentRel)
	if err != nil {
		return err
	}
	serr := d.Sync()
	cerr := d.Close()
	return errors.Join(serr, cerr)
}

func syncHostDir(dirPath string) error {
	d, err := os.Open(dirPath)
	if err != nil {
		return err
	}
	serr := d.Sync()
	cerr := d.Close()
	return errors.Join(serr, cerr)
}

func deleteResetVictimOS(_ string, rt *os.Root, rel, expectedFileID, expectedToken string) (bool, error) {
	f, err := rt.OpenFile(rel, victimOpenFlags(), 0)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ELOOP) {
			return false, nil
		}
		return false, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return false, err
	}
	if !fi.Mode().IsRegular() {
		return false, nil
	}
	_, curFileID := fileIDsFromStat(fi)
	if curFileID != expectedFileID {
		return false, nil
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return false, err
	}
	if hex.EncodeToString(h.Sum(nil)) != expectedToken {
		return false, nil
	}
	// Re-verify the full 4-tuple (dev, ino, ctime_ns, size) right before unlink.
	lfi, err := rt.Lstat(rel)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if !lfi.Mode().IsRegular() {
		return false, nil
	}
	_, finalID := fileIDsFromStat(lfi)
	if finalID != expectedFileID {
		return false, nil
	}
	if err := rt.Remove(rel); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	pruneEmptyParents(rt, rel)
	return true, nil
}
