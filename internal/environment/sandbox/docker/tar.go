package docker

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"path"
	"strings"

	"github.com/mochyai/mochy/internal/execenv"
)

// maxTarEntries bounds the entries scanned in a single archive.
const maxTarEntries = 10000

// maxInitialCapture caps initial buffer preallocation so a truncated tar header
// claiming a large size cannot force a large allocation before EOF.
const maxInitialCapture = 64 << 10

// readTarFile streams a tar archive, locating the regular file named wantName
// (or a safe regular file when wantName is empty) and capturing bytes in
// [off, off+max) (none when max <= 0). Symlinks, directories and entries whose
// path leaves the root are skipped, and more than maxTarEntries entries fail.
//
// When expectedSize >= 0, a matching entry whose tar header size differs from
// expectedSize fails with execenv.ErrVersionConflict instead of returning torn
// bytes or a false EOF.
//
// When needHash is true, it hashes the full entry for its Version and scans
// through the rest of the archive so trailing corrupt headers, entry-count
// overflows and duplicate overwrites are observed. When needHash is false, it
// returns as soon as the first matching entry's requested slice is captured,
// leaving Version empty so the caller can close the archive without draining
// the remainder.
func readTarFile(r io.Reader, wantName string, off, max int64, needHash bool, expectedSize int64) ([]byte, execenv.Version, bool, error) {
	if off < 0 {
		return nil, "", false, fmt.Errorf("negative offset %d", off)
	}
	if wantName != "" {
		wantName = normalizePath(wantName)
	}
	tr := tar.NewReader(r)
	var (
		data  []byte
		ver   execenv.Version
		found bool
	)
	for entries := 0; ; entries++ {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return data, ver, found, nil
		}
		if err != nil {
			return nil, "", false, fmt.Errorf("read tar header: %w", err)
		}
		if entries >= maxTarEntries {
			return nil, "", false, fmt.Errorf("tar contains more than %d entries", maxTarEntries)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		name := normalizePath(hdr.Name)
		if !isSafePath(name) {
			continue
		}
		if wantName != "" && name != wantName {
			continue
		}
		if expectedSize >= 0 && hdr.Size != expectedSize {
			return nil, "", false, fmt.Errorf("%w: tar size %d != stat size %d", execenv.ErrVersionConflict, hdr.Size, expectedSize)
		}
		b, v, err := readTarEntry(tr, hdr.Name, hdr.Size, off, max, needHash)
		if err != nil {
			return nil, "", false, err
		}
		if !needHash {
			return b, "", true, nil
		}
		data, ver, found = b, v, true
	}
}

// readTarEntry captures bytes in [off, off+want) from the current tar entry.
// When needHash is true, it hashes the entire entry for its Version; otherwise
// it returns immediately after capturing the requested slice without hashing or
// draining the rest of the entry. When want <= 0 or off >= size, no content
// bytes are buffered.
func readTarEntry(tr io.Reader, name string, size, off, want int64, needHash bool) ([]byte, execenv.Version, error) {
	if !needHash && (want <= 0 || off >= size) {
		return nil, "", nil
	}
	buf := make([]byte, 32<<10)
	var (
		h       hash.Hash
		skipDst io.Writer = io.Discard
	)
	if needHash {
		h = sha256.New()
		skipDst = h
	}
	if want <= 0 || off >= size {
		if _, err := io.CopyBuffer(h, tr, buf); err != nil {
			return nil, "", fmt.Errorf("read file %q: %w", name, err)
		}
		return nil, sumVersion(h), nil
	}
	if off > 0 {
		if err := copyNBuffer(skipDst, tr, off, buf); err != nil {
			return nil, "", fmt.Errorf("read file %q: %w", name, err)
		}
	}
	capture := min(want, size-off)
	var out bytes.Buffer
	out.Grow(int(min(capture, maxInitialCapture)))
	captureDst := io.Writer(&out)
	if needHash {
		captureDst = io.MultiWriter(h, &out)
	}
	if err := copyNBuffer(captureDst, tr, capture, buf); err != nil {
		return nil, "", fmt.Errorf("read file %q: %w", name, err)
	}
	if needHash {
		if _, err := io.CopyBuffer(h, tr, buf); err != nil {
			return nil, "", fmt.Errorf("read file %q: %w", name, err)
		}
		return out.Bytes(), sumVersion(h), nil
	}
	return out.Bytes(), "", nil
}

func copyNBuffer(dst io.Writer, src io.Reader, n int64, buf []byte) error {
	written, err := io.CopyBuffer(dst, io.LimitReader(src, n), buf)
	if err != nil {
		return err
	}
	if written < n {
		return io.ErrUnexpectedEOF
	}
	return nil
}

func sumVersion(h hash.Hash) execenv.Version {
	var sum [sha256.Size]byte
	return execenv.Version(hex.EncodeToString(h.Sum(sum[:0])[:16]))
}

// normalizePath cleans a path and strips the leading "/".
func normalizePath(p string) string {
	return strings.TrimPrefix(path.Clean(p), "/")
}

// isSafePath is false for a cleaned path that leaves the root.
func isSafePath(p string) bool {
	return p != ".." && !strings.HasPrefix(p, "../")
}
