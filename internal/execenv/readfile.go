package execenv

import (
	"context"
	"fmt"
	"io"
	"math"
)

const (
	firstReaderChunk int64 = 128 << 10 // 128 KiB
	maxReaderChunk   int64 = 8 << 20   // 8 MiB
)

// ReadFile reads the whole file at t through as many Reads as the provider
// needs, returning at most max+1 bytes so a caller can tell a file over max
// from one at max. Every Read must report the same Version; a change between
// them returns ErrVersionConflict.
func ReadFile(ctx context.Context, fsys FS, t Target, max int64) ([]byte, Version, error) {
	var out []byte
	var v Version
	for off := int64(0); off <= max; {
		want := max - off
		if want < math.MaxInt64 {
			want++
		}
		b, bv, err := fsys.Read(ctx, t, off, want)
		if err != nil {
			return nil, "", err
		}
		if off > 0 && bv != v {
			return nil, "", fmt.Errorf("%w: %s changed while it was read", ErrVersionConflict, t.DisplayPath)
		}
		v = bv
		if len(b) == 0 {
			break
		}
		out = append(out, b...)
		off += int64(len(b))
	}
	return out, v, nil
}

// NewReader opens a streaming io.Reader over fsys.Read starting at offset 0.
// It fetches the first 128 KiB immediately so callers get the file's Version
// and open errors (such as fs.ErrNotExist) upfront; subsequent refills double
// the requested chunk size up to 8 MiB, keeping head reads small while
// bounding chunk count on deeper scans. Every refill checks that Version
// matches the initial read and returns ErrVersionConflict if it moved.
func NewReader(ctx context.Context, fsys FS, t Target) (io.Reader, Version, error) {
	return NewRangeReader(ctx, fsys, t, 0, -1)
}

// NewRangeReader opens a streaming io.Reader over fsys.Read starting directly
// at offset and returning at most length bytes (length < 0 reads through EOF).
// When length == 0, it verifies the target via fsys.Stat and returns an empty
// reader with the file's Version without transferring file bytes. When
// length > 0, the initial read is bounded by min(128 KiB, length) and refills
// stop once length bytes have been read. Every refill verifies Version matches
// the initial read and returns ErrVersionConflict if it moved.
func NewRangeReader(ctx context.Context, fsys FS, t Target, offset, length int64) (io.Reader, Version, error) {
	if offset < 0 {
		return nil, "", fmt.Errorf("execenv: negative offset %d", offset)
	}
	if length == 0 {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		info, err := fsys.Stat(ctx, t)
		if err != nil {
			return nil, "", err
		}
		return &chunkReader{err: io.EOF}, info.Version, nil
	}
	bounded := length > 0
	want := firstReaderChunk
	if bounded && length < want {
		want = length
	}
	b, v, err := fsys.Read(ctx, t, offset, want)
	if err != nil {
		return nil, "", err
	}
	if bounded && int64(len(b)) > length {
		b = b[:length]
	}
	var remaining int64
	if bounded {
		remaining = length - int64(len(b))
	}
	r := &chunkReader{
		ctx:       ctx,
		fsys:      fsys,
		t:         t,
		v:         v,
		buf:       b,
		off:       offset + int64(len(b)),
		chunk:     firstReaderChunk,
		bounded:   bounded,
		remaining: remaining,
	}
	if len(b) == 0 {
		r.err = io.EOF
	}
	return r, v, nil
}

type chunkReader struct {
	ctx       context.Context
	fsys      FS
	t         Target
	v         Version
	buf       []byte
	off       int64
	chunk     int64
	bounded   bool
	remaining int64
	err       error
}

func (r *chunkReader) Read(p []byte) (int, error) {
	if r.err != nil {
		return 0, r.err
	}
	if len(p) == 0 {
		return 0, nil
	}
	if len(r.buf) == 0 {
		if r.bounded && r.remaining <= 0 {
			r.err = io.EOF
			return 0, io.EOF
		}
		if err := r.ctx.Err(); err != nil {
			r.err = err
			return 0, err
		}
		if r.chunk < maxReaderChunk {
			r.chunk = min(r.chunk*2, maxReaderChunk)
		}
		want := r.chunk
		if r.bounded && want > r.remaining {
			want = r.remaining
		}
		b, bv, err := r.fsys.Read(r.ctx, r.t, r.off, want)
		if err != nil {
			r.err = err
			return 0, err
		}
		if bv != r.v {
			r.err = fmt.Errorf("%w: %s changed while it was read", ErrVersionConflict, r.t.DisplayPath)
			return 0, r.err
		}
		if len(b) == 0 {
			r.err = io.EOF
			return 0, io.EOF
		}
		if r.bounded && int64(len(b)) > r.remaining {
			b = b[:r.remaining]
		}
		r.buf = b
		r.off += int64(len(b))
		if r.bounded {
			r.remaining -= int64(len(b))
		}
	}
	n := copy(p, r.buf)
	r.buf = r.buf[n:]
	if len(r.buf) == 0 {
		// Release the previous chunk's backing array before the next refill.
		r.buf = nil
	}
	return n, nil
}
