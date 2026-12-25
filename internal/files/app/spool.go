package app

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"fmt"
	"io"
	"os"

	"github.com/mochyai/mochy/internal/files/domain"
)

// spoolMemCap bounds in-memory buffering for streaming uploads; payloads larger
// than this spill to an automatically cleaned-up temporary file so concurrent
// 100-200 MiB uploads never exhaust process RAM.
const spoolMemCap = 4 << 20

const uploadSniffBytes = 512

// measuredStream holds content metadata gathered in a single bounded pass over
// a streaming upload, together with a rewindable body reader.
type measuredStream struct {
	Size  int64
	Hash  domain.ContentHash
	MD5   domain.MD5Sum
	Sniff []byte

	body io.ReadSeeker
	tmp  *os.File
}

func (m *measuredStream) Reader() (io.ReadSeeker, error) {
	if _, err := m.body.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	return m.body, nil
}

func (m *measuredStream) Close() error {
	if m.tmp == nil {
		return nil
	}
	name := m.tmp.Name()
	err := m.tmp.Close()
	if rerr := os.Remove(name); err == nil && !os.IsNotExist(rerr) {
		err = rerr
	}
	m.tmp = nil
	return err
}

// measureReadSeeker scans r in one bounded pass (without buffering the payload
// in memory), computes size, SHA-256, MD5, and the initial 512-byte sniff
// prefix, and rewinds r to offset 0.
func measureReadSeeker(r io.ReadSeeker, limit int64) (*measuredStream, error) {
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	sha := sha256.New()
	md := md5.New()
	var sniff bytes.Buffer
	sniffW := &prefixWriter{buf: &sniff, limit: uploadSniffBytes}
	n, err := io.Copy(io.MultiWriter(sha, md, sniffW), io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if n > limit {
		return nil, fmt.Errorf("%w: more than %d bytes", domain.ErrTooLarge, limit)
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	var h domain.ContentHash
	copy(h[:], sha.Sum(nil))
	var m domain.MD5Sum
	copy(m[:], md.Sum(nil))
	return &measuredStream{
		Size:  n,
		Hash:  h,
		MD5:   m,
		Sniff: sniff.Bytes(),
		body:  r,
	}, nil
}

// measureUpload unifies streaming (body != nil) and in-memory (data) upload
// payloads into a single measuredStream with size, SHA-256, MD5, sniff prefix,
// and a rewindable reader.
func measureUpload(body io.ReadSeeker, data []byte, limit int64) (*measuredStream, error) {
	if body != nil {
		return measureReadSeeker(body, limit)
	}
	sniff := data
	if len(sniff) > uploadSniffBytes {
		sniff = sniff[:uploadSniffBytes]
	}
	return &measuredStream{
		Size:  int64(len(data)),
		Hash:  domain.HashOf(data),
		MD5:   domain.MD5Of(data),
		Sniff: sniff,
		body:  bytes.NewReader(data),
	}, nil
}

// putMeasured streams m's rewindable payload into blobs for o.
func putMeasured(ctx context.Context, blobs Blobs, o domain.Object, m *measuredStream) (*domain.Observed, error) {
	rd, err := m.Reader()
	if err != nil {
		return nil, err
	}
	return put(ctx, blobs, o, io.LimitReader(rd, m.Size))
}

// spoolBounded reads r up to limit bytes in one pass while computing SHA-256,
// MD5, and the initial 512-byte sniff prefix. Payloads up to spoolMemCap stay
// in memory; larger payloads spill to a temp file removed on Close.
func spoolBounded(r io.Reader, limit int64) (*measuredStream, error) {
	sha := sha256.New()
	md := md5.New()
	var sniff bytes.Buffer
	sniffW := &prefixWriter{buf: &sniff, limit: uploadSniffBytes}

	memCap := min(limit, int64(spoolMemCap))
	var mem bytes.Buffer
	limited := io.LimitReader(r, limit+1)
	n, err := io.Copy(io.MultiWriter(&mem, sha, md, sniffW), io.LimitReader(limited, memCap+1))
	if err != nil {
		return nil, err
	}
	if n > limit {
		return nil, fmt.Errorf("%w: more than %d bytes", domain.ErrTooLarge, limit)
	}
	if n <= memCap {
		var h domain.ContentHash
		copy(h[:], sha.Sum(nil))
		var m domain.MD5Sum
		copy(m[:], md.Sum(nil))
		return &measuredStream{
			Size:  n,
			Hash:  h,
			MD5:   m,
			Sniff: sniff.Bytes(),
			body:  bytes.NewReader(mem.Bytes()),
		}, nil
	}

	tmp, err := os.CreateTemp("", "mochy-upload-*")
	if err != nil {
		return nil, err
	}
	cleanup := func() {
		name := tmp.Name()
		_ = tmp.Close()
		_ = os.Remove(name) // best-effort temp file cleanup on error
	}
	if _, err := tmp.Write(mem.Bytes()); err != nil {
		cleanup()
		return nil, err
	}
	mem.Reset()
	more, err := io.Copy(io.MultiWriter(tmp, sha, md, sniffW), limited)
	if err != nil {
		cleanup()
		return nil, err
	}
	total := n + more
	if total > limit {
		cleanup()
		return nil, fmt.Errorf("%w: more than %d bytes", domain.ErrTooLarge, limit)
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		cleanup()
		return nil, err
	}
	var h domain.ContentHash
	copy(h[:], sha.Sum(nil))
	var m domain.MD5Sum
	copy(m[:], md.Sum(nil))
	return &measuredStream{
		Size:  total,
		Hash:  h,
		MD5:   m,
		Sniff: sniff.Bytes(),
		body:  tmp,
		tmp:   tmp,
	}, nil
}

type prefixWriter struct {
	buf   *bytes.Buffer
	limit int
}

func (w *prefixWriter) Write(p []byte) (int, error) {
	rem := w.limit - w.buf.Len()
	if rem > 0 {
		if len(p) > rem {
			w.buf.Write(p[:rem])
		} else {
			w.buf.Write(p)
		}
	}
	return len(p), nil
}
