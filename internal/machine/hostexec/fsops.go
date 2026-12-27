//go:build darwin || linux || windows

package hostexec

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// maxLargeRead bounds an opt-in large fs.read reply. Raw bytes are
// base64-encoded inside FSReadRes.Data (~1.33 MiB JSON, split by endCall
// into 8 chunks of chunkBytes = 192 KiB) and base64-encoded again in
// proto.Chunk.Data on WS JSON (~1.78 MiB on the wire, ~256 KiB per frame,
// under proto.MinMessageBytes). At 1 MiB a single call finishes within the
// 30s DefaultCallTimeout down to ~60 KiB/s uplinks, avoids heavy FIFO
// head-of-line blocking on the single WS outbox, and keeps peak daemon
// memory low while cutting RPC count by 8x vs the 128 KiB default.
const maxLargeRead = 1 << 20

// contentHashMax is the size ceiling for SHA-256 content versions. Files up
// to 256 KiB are hashed in full so same-size overwrites with restored mtime
// always change version on every OS; larger files use an O(1) stat metadata
// version ("m:...") so stat, guarded writes, and sought reads never scan the
// whole file. The "m:" prefix keeps the two version spaces disjoint.
const contentHashMax = 256 << 10

// resolveIn joins a relative p to root. An absolute p is used as given and
// the OS follows symlinks: the root is only a default, not a boundary
// (910e189 cmd/mochy/ops.go:454-465 abs()). On Windows a path rooted
// without a drive (/tmp/x) is on the root's drive, and a bare drive (D:)
// is that drive's root; elsewhere a path has no volume.
func resolveIn(root, p string) string {
	vol := filepath.VolumeName(p)
	switch {
	case filepath.IsAbs(p):
		return filepath.Clean(p)
	case vol != "" && vol == p:
		return p + string(filepath.Separator)
	case vol == "" && strings.HasPrefix(filepath.ToSlash(p), "/"):
		return filepath.Clean(filepath.VolumeName(root) + p)
	}
	return filepath.Join(root, p)
}

// target resolves a request path in its world on every op.
func (e *Executor) target(ref World, p string) (root, full string, err error) {
	w, err := e.lookup(ref)
	if err != nil {
		return "", "", err
	}
	return w.Root, resolveIn(w.Root, p), nil
}

// resolve answers a relative path as the root-relative slash path it names,
// and a path that carries its own location (absolute, a bare drive, or
// rooted without a drive) as the absolute slash path it resolves to, as the
// old client's abs did (910e189 cmd/mochy/ops.go:454-465). The root is the
// default for a relative path only.
func (e *Executor) resolve(r PathReq) (ResolveRes, error) {
	root, full, err := e.target(r.World, r.Path)
	if err != nil {
		return ResolveRes{}, err
	}
	realPath := evalSymlinksBestEffort(full)
	if !independent(r.Path) {
		if rel, err := filepath.Rel(root, full); err == nil && filepath.IsLocal(rel) {
			return ResolveRes{Path: filepath.ToSlash(rel), RealPath: realPath}, nil
		}
	}
	return ResolveRes{Path: filepath.ToSlash(full), RealPath: realPath}, nil
}

// evalSymlinksBestEffort resolves symlinks for p; when p does not exist yet it
// resolves the deepest existing ancestor and re-attaches the remaining tail so
// callers checking virtual filesystem boundaries see the canonical target.
func evalSymlinksBestEffort(p string) string {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.ToSlash(real)
	}
	cur := filepath.Clean(p)
	var tail []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				real = filepath.Join(real, tail[i])
			}
			return filepath.ToSlash(real)
		}
	}
}

// independent reports whether p names its own location rather than one
// relative to the root, so resolveIn uses it as given.
func independent(p string) bool {
	vol := filepath.VolumeName(p)
	return filepath.IsAbs(p) || vol != "" && vol == p || vol == "" && strings.HasPrefix(filepath.ToSlash(p), "/")
}

// fsErr maps a missing file to CodeNotExist; other errors fail the call.
func fsErr(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return refuse(CodeNotExist, "%v", err)
	}
	return err
}

func versionOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:16])
}

// hashRead streams f once: it returns the version of the whole file and the
// at most n bytes from off, so a chunked read never holds the whole file.
// It stops promptly when ctx ends.
func hashRead(ctx context.Context, f io.Reader, off, n int64) (string, []byte, error) {
	h := sha256.New()
	var part bytes.Buffer
	pos := int64(0)
	buf := make([]byte, 64<<10)
	for {
		if err := ctx.Err(); err != nil {
			return "", nil, err
		}
		k, err := f.Read(buf)
		b := buf[:k]
		h.Write(b)
		if lo, hi := max(off-pos, 0), min(off+n-pos, int64(k)); lo < hi {
			part.Write(b[lo:hi])
		}
		pos += int64(k)
		if errors.Is(err, io.EOF) {
			sum := h.Sum(nil)
			return hex.EncodeToString(sum[:16]), part.Bytes(), nil
		}
		if err != nil {
			return "", nil, err
		}
	}
}

// readBounded reads up to n bytes from r in small chunks, stopping promptly
// when ctx ends.
func readBounded(ctx context.Context, r io.Reader, n int64) ([]byte, error) {
	const step = 64 << 10
	buf := make([]byte, n)
	var got int64
	for got < n {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		k, err := r.Read(buf[got:min(got+step, n)])
		got += int64(k)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	return buf[:got], nil
}

// readLarge serves a single bounded slice of a regular file over
// contentHashMax by seeking directly to off and checking stat metadata before
// and after the read. If the file changes while the slice is read, it refuses
// with CodeConflict rather than returning torn bytes.
func readLarge(ctx context.Context, f *os.File, fi fs.FileInfo, off, limit int64) (FSReadRes, error) {
	v1 := metaVersion(fi)
	if off >= fi.Size() {
		return FSReadRes{Version: v1}, nil
	}
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return FSReadRes{}, err
	}
	data, err := readBounded(ctx, f, min(limit, fi.Size()-off))
	if err != nil {
		return FSReadRes{}, err
	}
	fi2, err := f.Stat()
	if err != nil {
		return FSReadRes{}, err
	}
	v2 := metaVersion(fi2)
	if v2 != v1 {
		return FSReadRes{}, refuse(CodeConflict, "version changed")
	}
	return FSReadRes{Data: data, Version: v2}, nil
}

// current returns the version of the regular file at path, or exists=false
// when the path does not exist. It opens non-blocking via openRegular so a
// FIFO never hangs stat or a guarded write under e.fmu.
func current(ctx context.Context, path, name string) (string, bool, error) {
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	f, fi, err := openRegular(path, name)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	if fi.Size() > contentHashMax {
		return metaVersion(fi), true, nil
	}
	v, _, err := hashRead(ctx, f, 0, 0)
	return v, err == nil, err
}

func infoOf(fi fs.FileInfo) Info {
	return Info{Name: fi.Name(), Size: fi.Size(), Mode: uint32(fi.Mode()), ModUnix: fi.ModTime().UnixNano(), IsDir: fi.IsDir()}
}

func (e *Executor) stat(ctx context.Context, r PathReq) (Info, error) {
	if err := ctx.Err(); err != nil {
		return Info{}, err
	}
	_, full, err := e.target(r.World, r.Path)
	if err != nil {
		return Info{}, err
	}
	defer e.managedRoot.RLockIfOverlapping(full)()
	fi, err := os.Stat(full)
	if err != nil {
		return Info{}, fsErr(err)
	}
	info := infoOf(fi)
	if fi.Mode().IsRegular() {
		if fi.Size() > contentHashMax {
			info.Version = metaVersion(fi)
		} else {
			v, _, err := current(ctx, full, r.Path)
			if err != nil {
				return Info{}, fsErr(err)
			}
			info.Version = v
		}
	}
	return info, nil
}

// openRegularFile opens a regular file non-blocking and verifies the opened
// descriptor so a path swapped after a stat cannot slip past and a FIFO never
// blocks (910e189 cmd/mochy/ops.go:308-326). Callers pass O_RDONLY for reads
// or O_WRONLY|O_CREATE for in-place writes (without O_TRUNC so non-regular
// files are never truncated before verification) and map fs.ErrNotExist as
// appropriate.
func openRegularFile(path, name string, flag int, perm fs.FileMode) (*os.File, fs.FileInfo, error) {
	f, err := os.OpenFile(path, flag|syscall.O_NONBLOCK, perm)
	if err != nil {
		if errors.Is(err, syscall.EISDIR) {
			return nil, nil, refuse(CodeInvalid, "%s is a directory", name)
		}
		if errors.Is(err, syscall.ENXIO) {
			return nil, nil, refuse(CodeInvalid, "%s is not a regular file", name)
		}
		return nil, nil, err
	}
	fi, err := f.Stat()
	switch {
	case err != nil:
	case fi.IsDir():
		err = refuse(CodeInvalid, "%s is a directory", name)
	case !fi.Mode().IsRegular():
		err = refuse(CodeInvalid, "%s is not a regular file", name)
	}
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, fi, nil
}

func openRegular(path, name string) (*os.File, fs.FileInfo, error) {
	return openRegularFile(path, name, os.O_RDONLY, 0)
}

func readLimit(r FSReadReq) (int64, error) {
	if r.Off < 0 || r.Max <= 0 || r.MaxChunk < 0 {
		return 0, refuse(CodeInvalid, "read off %d max %d max_chunk %d", r.Off, r.Max, r.MaxChunk)
	}
	chunkCap := int64(maxRead)
	if r.MaxChunk > 0 {
		chunkCap = min(max(r.MaxChunk, int64(maxRead)), maxLargeRead)
	}
	return min(r.Max, chunkCap), nil
}

// readFile returns at most maxRead bytes from r.Off by default, or up to
// r.MaxChunk clamped to [maxRead, maxLargeRead] when r.MaxChunk is set;
// callers read on from the next offset until a read returns nothing.
func (e *Executor) readFile(ctx context.Context, r FSReadReq) (FSReadRes, error) {
	if err := ctx.Err(); err != nil {
		return FSReadRes{}, err
	}
	limit, err := readLimit(r)
	if err != nil {
		return FSReadRes{}, err
	}
	_, full, err := e.target(r.World, r.Path)
	if err != nil {
		return FSReadRes{}, err
	}
	defer e.managedRoot.RLockIfOverlapping(full)()
	f, fi, err := openRegular(full, r.Path)
	if err != nil {
		return FSReadRes{}, fsErr(err)
	}
	defer f.Close()
	if fi.Size() <= contentHashMax {
		v, b, err := hashRead(ctx, f, r.Off, limit)
		if err != nil {
			return FSReadRes{}, err
		}
		return FSReadRes{Data: b, Version: v}, nil
	}
	return readLarge(ctx, f, fi, r.Off, limit)
}

func checkGuard(ctx context.Context, path, name string, g Guard) error {
	if g.Kind == GuardAny {
		return nil
	}
	cur, exists, err := current(ctx, path, name)
	if err != nil {
		return err
	}
	switch g.Kind {
	case GuardAbsent:
		if exists {
			return refuse(CodeConflict, "file exists")
		}
	case GuardVersion:
		if !exists || cur != g.Version {
			return refuse(CodeConflict, "version changed")
		}
	default:
		return refuse(CodeInvalid, "guard %q", g.Kind)
	}
	return nil
}

// writeRegular truncates f, writes data, derives the post-write version from
// f itself (never re-statting by path), and closes f.
func writeRegular(f *os.File, data []byte) (string, error) {
	if err := f.Truncate(0); err != nil {
		f.Close()
		return "", err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return "", err
	}
	var ver string
	if int64(len(data)) <= contentHashMax {
		ver = versionOf(data)
	} else {
		fi, err := f.Stat()
		if err != nil {
			f.Close()
			return "", err
		}
		ver = metaVersion(fi)
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	return ver, nil
}

// writeFile checks the guard and writes the file in place under the write
// lock, as 910e189 writePart (cmd/mochy/ops.go:418-436): the OS follows a
// symlink, a hard link keeps sharing the inode, and an existing file keeps
// its mode and owner. A new file is created 0644 with its parents.
func (e *Executor) writeFile(ctx context.Context, r FSWriteReq) (FSWriteRes, error) {
	if err := ctx.Err(); err != nil {
		return FSWriteRes{}, err
	}
	_, full, err := e.target(r.World, r.Path)
	if err != nil {
		return FSWriteRes{}, err
	}
	if e.managedRoot != nil {
		if ver, handled, merr := e.writeManaged(ctx, full, r); handled {
			return FSWriteRes{Version: ver}, merr
		}
	}
	e.fmu.Lock()
	defer e.fmu.Unlock()
	if err := checkGuard(ctx, full, r.Path, r.Guard); err != nil {
		return FSWriteRes{}, err
	}
	if err := ctx.Err(); err != nil {
		return FSWriteRes{}, err
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return FSWriteRes{}, err
	}
	f, _, err := openRegularFile(full, r.Path, os.O_WRONLY|os.O_CREATE, 0o644)
	if err != nil {
		return FSWriteRes{}, err
	}
	ver, err := writeRegular(f, r.Data)
	if err != nil {
		return FSWriteRes{}, err
	}
	return FSWriteRes{Version: ver}, nil
}

// removeFile deletes a file under its guard, or an empty directory under
// GuardAny.
func (e *Executor) removeFile(ctx context.Context, r FSRemoveReq) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	_, full, err := e.target(r.World, r.Path)
	if err != nil {
		return err
	}
	if e.managedRoot != nil {
		if handled, merr := e.removeManaged(ctx, full, r); handled {
			return merr
		}
	}
	e.fmu.Lock()
	defer e.fmu.Unlock()
	fi, err := os.Lstat(full)
	if err == nil && fi.IsDir() {
		if r.Guard.Kind != GuardAny {
			return refuse(CodeConflict, "a directory has no version")
		}
	} else if err := checkGuard(ctx, full, r.Path, r.Guard); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return fsErr(os.Remove(full))
}

// renameFile moves or renames src to dst under both source and destination
// guards. Missing parent directories of dst are created after guards pass.
// When os.Rename reports EXDEV for a regular file, it copies through a synced
// temporary file in dst's directory, publishes atomically, and removes src.
func (e *Executor) renameFile(ctx context.Context, r FSRenameReq) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	_, srcFull, err := e.target(r.World, r.Src)
	if err != nil {
		return err
	}
	_, dstFull, err := e.target(r.World, r.Dst)
	if err != nil {
		return err
	}
	if e.managedRoot != nil {
		_, _, srcOverlaps := e.managedRoot.MatchesHostPath(srcFull)
		_, _, dstOverlaps := e.managedRoot.MatchesHostPath(dstFull)
		if srcOverlaps || dstOverlaps {
			return refuse(CodeDenied, "renaming managed directory path is not permitted")
		}
	}
	e.fmu.Lock()
	defer e.fmu.Unlock()

	srcInfo, err := os.Lstat(srcFull)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) && r.SrcGuard.Kind == GuardVersion {
			return refuse(CodeConflict, "version changed")
		}
		return fsErr(err)
	}
	if srcInfo.IsDir() {
		if r.SrcGuard.Kind != GuardAny {
			return refuse(CodeConflict, "a directory has no version")
		}
	} else if err := checkGuard(ctx, srcFull, r.Src, r.SrcGuard); err != nil {
		return err
	}

	if filepath.Clean(srcFull) == filepath.Clean(dstFull) {
		if srcInfo.IsDir() {
			if r.DstGuard.Kind != GuardAny {
				return refuse(CodeConflict, "a directory has no version")
			}
			return nil
		}
		return checkGuard(ctx, dstFull, r.Dst, r.DstGuard)
	}
	if srcInfo.IsDir() {
		if rel, rerr := filepath.Rel(srcFull, dstFull); rerr == nil && rel != "." && filepath.IsLocal(rel) {
			return refuse(CodeInvalid, "cannot rename directory %s into itself", r.Src)
		}
	}

	dstInfo, err := os.Lstat(dstFull)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if r.DstGuard.Kind == GuardVersion {
			return refuse(CodeConflict, "version changed")
		}
	case err != nil:
		return err
	case dstInfo.IsDir():
		if r.DstGuard.Kind != GuardAny {
			return refuse(CodeConflict, "a directory has no version")
		}
		if !srcInfo.IsDir() {
			return refuse(CodeInvalid, "%s is a directory", r.Dst)
		}
	default:
		if srcInfo.IsDir() {
			if r.DstGuard.Kind != GuardAny {
				return refuse(CodeConflict, "destination exists")
			}
			return refuse(CodeInvalid, "%s is not a directory", r.Dst)
		}
		if err := checkGuard(ctx, dstFull, r.Dst, r.DstGuard); err != nil {
			return err
		}
	}

	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dstFull), 0o755); err != nil {
		return err
	}
	if r.DstGuard.Kind == GuardAbsent && srcInfo.Mode().IsRegular() {
		linkErr := os.Link(srcFull, dstFull)
		switch {
		case linkErr == nil:
			return fsErr(os.Remove(srcFull))
		case errors.Is(linkErr, fs.ErrExist):
			return refuse(CodeConflict, "file exists")
		case errors.Is(linkErr, syscall.EXDEV):
			return renameCrossDevice(ctx, srcFull, r.Src, dstFull, r.SrcGuard, true)
		}
	}
	err = os.Rename(srcFull, dstFull)
	if err != nil && errors.Is(err, syscall.EXDEV) && srcInfo.Mode().IsRegular() {
		return renameCrossDevice(ctx, srcFull, r.Src, dstFull, r.SrcGuard, r.DstGuard.Kind == GuardAbsent)
	}
	return fsErr(err)
}

func renameCrossDevice(ctx context.Context, srcFull, srcName, dstFull string, srcGuard Guard, noClobber bool) error {
	// Atomically claim srcFull into an exclusive sibling temp file on the source
	// filesystem first so concurrent saves at srcFull create a separate inode
	// and can never be unlinked after the copy finishes.
	srcTmp, err := os.CreateTemp(filepath.Dir(srcFull), ".mochy-rename-src-*")
	if err != nil {
		return err
	}
	srcTmpName := srcTmp.Name()
	if err := srcTmp.Close(); err != nil {
		_ = os.Remove(srcTmpName) // best-effort cleanup of unused source temp placeholder
		return err
	}
	if err := os.Rename(srcFull, srcTmpName); err != nil {
		_ = os.Remove(srcTmpName) // best-effort cleanup of unused source temp placeholder
		return fsErr(err)
	}

	// Restore srcTmpName back to srcFull without clobbering any newer file saved
	// at srcFull while this cross-device move was in flight.
	restoreSrc := func() {
		if err := os.Link(srcTmpName, srcFull); err == nil {
			_ = os.Remove(srcTmpName) // best-effort cleanup after non-clobbering hard-link restore
			return
		}
		if _, serr := os.Lstat(srcFull); errors.Is(serr, fs.ErrNotExist) {
			_ = os.Rename(srcTmpName, srcFull) // fallback when hard links unsupported and src is absent
		}
	}

	if err := checkGuard(ctx, srcTmpName, srcName, srcGuard); err != nil {
		restoreSrc()
		return err
	}
	srcFile, srcFI, err := openRegular(srcTmpName, srcName)
	if err != nil {
		restoreSrc()
		return fsErr(err)
	}
	perm := srcFI.Mode().Perm()

	tmp, err := os.CreateTemp(filepath.Dir(dstFull), ".mochy-rename-*")
	if err != nil {
		_ = srcFile.Close() // best-effort close before restoring source
		restoreSrc()
		return err
	}
	tmpName := tmp.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpName) // best-effort cleanup of failed cross-device temp file
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()     // best-effort close on chmod failure
		_ = srcFile.Close() // best-effort close before restoring source
		restoreSrc()
		return err
	}
	buf := make([]byte, 64<<10)
	for {
		if err := ctx.Err(); err != nil {
			_ = tmp.Close()     // best-effort close on cancel
			_ = srcFile.Close() // best-effort close before restoring source
			restoreSrc()
			return err
		}
		n, rerr := srcFile.Read(buf)
		if n > 0 {
			if _, werr := tmp.Write(buf[:n]); werr != nil {
				_ = tmp.Close()     // best-effort close on write failure
				_ = srcFile.Close() // best-effort close before restoring source
				restoreSrc()
				return werr
			}
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			_ = tmp.Close()     // best-effort close on read failure
			_ = srcFile.Close() // best-effort close before restoring source
			restoreSrc()
			return rerr
		}
	}
	_ = srcFile.Close() // best-effort close after EOF read
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close() // best-effort close on sync failure
		restoreSrc()
		return err
	}
	if err := tmp.Close(); err != nil {
		restoreSrc()
		return err
	}
	if noClobber {
		if err := os.Link(tmpName, dstFull); err != nil {
			restoreSrc()
			if errors.Is(err, fs.ErrExist) {
				return refuse(CodeConflict, "file exists")
			}
			return err
		}
		_ = os.Remove(tmpName) // temp file published via hard link
		cleanupTmp = false
	} else {
		if err := os.Rename(tmpName, dstFull); err != nil {
			restoreSrc()
			return err
		}
		cleanupTmp = false
	}
	// Destination is durably published; unlink ONLY the exclusive source temp
	// file so any newer file created at srcFull is preserved.
	if err := os.Remove(srcTmpName); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fsErr(err)
	}
	return nil
}

func (e *Executor) readDir(r PathReq) (ReadDirRes, error) {
	_, full, err := e.target(r.World, r.Path)
	if err != nil {
		return ReadDirRes{}, err
	}
	defer e.managedRoot.RLockIfOverlapping(full)()
	ents, err := os.ReadDir(full)
	if err != nil {
		return ReadDirRes{}, fsErr(err)
	}
	out := ReadDirRes{Entries: make([]Info, 0, len(ents))}
	for _, d := range ents {
		fi, err := d.Info()
		if err != nil {
			return ReadDirRes{}, fsErr(err)
		}
		out.Entries = append(out.Entries, infoOf(fi))
	}
	return out, nil
}
