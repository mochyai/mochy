//go:build darwin || linux || windows

package localroot

import (
	"context"
	"errors"
	"path"
)

// DeleteResetVictim verifies fence (with AllowActiveSweep set), removes
// relPath only if its physical FileID and full-file SHA-256 token both match
// the snapshot recorded at reset time, and always flushes the deepest existing
// ancestor directory inside os.Root (even when the target already returns
// fs.ErrNotExist, covering crash-retry after unlink but before parent fsync).
func (h ExclusiveHandle) DeleteResetVictim(ctx context.Context, fence FenceCheck, relPath, expectedFileID, expectedToken string) (deleted bool, err error) {
	rel, err := ScopedPath(relPath)
	if err != nil {
		if errors.Is(err, ErrInvalidPath) {
			return false, err
		}
		return false, nil
	}
	fence.AllowActiveSweep = true
	if err := h.r.checkFenceLocked(ctx, fence); err != nil {
		return false, err
	}
	rt, ok, _, err := h.r.ensureOpenLocked(false, true)
	if err != nil || !ok {
		return false, err
	}
	deleted, err = deleteResetVictimOS(h.r.dir, rt, rel, expectedFileID, expectedToken)
	if err != nil {
		return deleted, err
	}
	if serr := fsyncDeepestExistingDir(rt, path.Dir(rel)); serr != nil {
		return deleted, serr
	}
	return deleted, nil
}
