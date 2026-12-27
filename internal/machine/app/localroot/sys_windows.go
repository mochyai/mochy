//go:build windows

package localroot

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

func openAndLockExclusive(lockPath string) (*os.File, error) {
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	var ol windows.Overlapped
	if err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &ol); err != nil {
		f.Close()
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			return nil, fmt.Errorf("%w: %s", ErrLockedElsewhere, lockPath)
		}
		return nil, err
	}
	return f, nil
}

func unlockAndCloseFile(f *os.File) error {
	var ol windows.Overlapped
	uerr := windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &ol)
	cerr := f.Close()
	return errors.Join(uerr, cerr)
}

// OpenFileNoFollow opens rel inside rt without following a final symlink.
func OpenFileNoFollow(rt *os.Root, rel string, flag int, perm os.FileMode) (*os.File, error) {
	return rt.OpenFile(rel, flag, perm)
}

func openNoFollowInRoot(rt *os.Root, rel string) (*os.File, error) {
	return OpenFileNoFollow(rt, rel, os.O_RDONLY, 0)
}

// fsyncDirByRoot performs a best-effort FlushFileBuffers on a Windows directory
// handle opened with FILE_FLAG_BACKUP_SEMANTICS. NTFS metadata-journaled
// volumes may return ERROR_ACCESS_DENIED on directory flush without privileges.
func fsyncDirByRoot(rt *os.Root, parentRel string) error {
	d, err := rt.Open(parentRel)
	if err != nil {
		return err
	}
	defer d.Close()
	if fserr := windows.FlushFileBuffers(windows.Handle(d.Fd())); fserr != nil {
		if errors.Is(fserr, windows.ERROR_ACCESS_DENIED) {
			return nil
		}
		return fserr
	}
	return nil
}

func syncHostDir(dirPath string) error {
	p16, err := windows.UTF16PtrFromString(dirPath)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(
		p16,
		windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return nil
		}
		return err
	}
	defer windows.CloseHandle(h)
	if fserr := windows.FlushFileBuffers(h); fserr != nil {
		if errors.Is(fserr, windows.ERROR_ACCESS_DENIED) {
			return nil
		}
		return fserr
	}
	return nil
}

func fileIDsOfFile(f *os.File, fi fs.FileInfo) (nodeID, fileID string) {
	if f != nil {
		if n, id, err := fileIDsFromHandle(windows.Handle(f.Fd())); err == nil {
			return n, id
		}
	}
	return fileIDsFromStat(fi)
}

func fileIDsFromStat(fi fs.FileInfo) (nodeID, fileID string) {
	f, ok := fi.Sys().(*windows.Win32FileAttributeData)
	if !ok || f == nil {
		return "", ""
	}
	return "", fmt.Sprintf("%d:%d:%d:%d:%d", f.CreationTime.HighDateTime, f.CreationTime.LowDateTime, f.LastWriteTime.HighDateTime, f.LastWriteTime.LowDateTime, fi.Size())
}

func fileIDsFromHandle(h windows.Handle) (nodeID, fileID string, err error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return "", "", err
	}
	size := (int64(info.FileSizeHigh) << 32) | int64(info.FileSizeLow)
	nodeID = fmt.Sprintf("%d:%d:%d", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow)
	fileID = fmt.Sprintf("%s:%d:%d:%d:%d:%d",
		nodeID,
		info.CreationTime.HighDateTime, info.CreationTime.LowDateTime,
		info.LastWriteTime.HighDateTime, info.LastWriteTime.LowDateTime,
		size)
	return nodeID, fileID, nil
}

// deleteResetVictimOS opens the victim with FILE_SHARE_READ only so no
// concurrent writer or deleter can race, verifies FileID + SHA-256 on the
// handle, and deletes the exact open handle via FileDispositionInfo.
func deleteResetVictimOS(rootDir string, rt *os.Root, rel, expectedFileID, expectedToken string) (bool, error) {
	cur := rootDir
	for _, seg := range strings.Split(rel, "/") {
		cur = filepath.Join(cur, seg)
		info, err := os.Lstat(cur)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return false, nil
			}
			return false, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return false, nil
		}
	}
	p16, err := windows.UTF16PtrFromString(cur)
	if err != nil {
		return false, err
	}
	h, err := windows.CreateFile(
		p16,
		windows.GENERIC_READ|windows.DELETE,
		windows.FILE_SHARE_READ,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return false, nil
		}
		return false, err
	}
	f := os.NewFile(uintptr(h), cur)
	defer f.Close()

	_, curFileID, err := fileIDsFromHandle(h)
	if err != nil {
		return false, err
	}
	if curFileID != expectedFileID {
		return false, nil
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, f); err != nil {
		return false, err
	}
	if hex.EncodeToString(hash.Sum(nil)) != expectedToken {
		return false, nil
	}
	type fileDispositionInfo struct{ DeleteFile byte }
	disp := fileDispositionInfo{DeleteFile: 1}
	if err := windows.SetFileInformationByHandle(h, windows.FileDispositionInfo, (*byte)(unsafe.Pointer(&disp)), uint32(unsafe.Sizeof(disp))); err != nil {
		return false, err
	}
	f.Close()
	pruneEmptyParents(rt, rel)
	return true, nil
}
