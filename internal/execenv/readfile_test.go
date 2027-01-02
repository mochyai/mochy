package execenv_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"math"
	"slices"
	"testing"
	"testing/iotest"

	"github.com/mochyai/mochy/internal/execenv"
)

type readCall struct {
	off int64
	max int64
}

// recordingFS is a minimal execenv.FS test double that records every Read
// call and delegates to onRead when set, or serves data/version with an
// optional per-call byte cap.
type recordingFS struct {
	data      []byte
	version   execenv.Version
	chunkCap  int64
	onRead    func(call int, off, max int64) ([]byte, execenv.Version, error)
	onStat    func() (execenv.Info, error)
	calls     []readCall
	statCalls int
}

func (f *recordingFS) Resolve(context.Context, string) (execenv.Target, error) {
	return execenv.Target{}, execenv.ErrUnsupported
}

func (f *recordingFS) Stat(ctx context.Context, _ execenv.Target) (execenv.Info, error) {
	if err := ctx.Err(); err != nil {
		return execenv.Info{}, err
	}
	f.statCalls++
	if f.onStat != nil {
		return f.onStat()
	}
	return execenv.Info{Size: int64(len(f.data)), Mode: 0o644, Version: f.version}, nil
}

func (f *recordingFS) Write(context.Context, execenv.Target, []byte, execenv.Guard) (execenv.Version, error) {
	return "", execenv.ErrUnsupported
}

func (f *recordingFS) Remove(context.Context, execenv.Target, execenv.Guard) error {
	return execenv.ErrUnsupported
}

func (f *recordingFS) ReadDir(context.Context, execenv.Target) ([]execenv.Info, error) {
	return nil, execenv.ErrUnsupported
}

func (f *recordingFS) Walk(context.Context, execenv.Target, execenv.WalkSpec) (execenv.WalkResult, error) {
	return execenv.WalkResult{}, execenv.ErrUnsupported
}

func (f *recordingFS) Extensions(context.Context) (execenv.FSExtensions, error) {
	return execenv.FSExtensions{}, nil
}

func (f *recordingFS) Read(ctx context.Context, _ execenv.Target, off, max int64) ([]byte, execenv.Version, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	idx := len(f.calls)
	f.calls = append(f.calls, readCall{off: off, max: max})
	if f.onRead != nil {
		return f.onRead(idx, off, max)
	}
	if off >= int64(len(f.data)) {
		return nil, f.version, nil
	}
	end := min(off+max, int64(len(f.data)))
	if f.chunkCap > 0 && end-off > f.chunkCap {
		end = off + f.chunkCap
	}
	out := make([]byte, end-off)
	copy(out, f.data[off:end])
	return out, f.version, nil
}

func patternBytes(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte((i*31 + 17) & 0xff)
	}
	return b
}

func TestNewReaderEmptyFile(t *testing.T) {
	fsys := &recordingFS{data: nil, version: "v-empty"}
	tg := execenv.Target{Path: "/empty", DisplayPath: "empty"}

	r, v, err := execenv.NewReader(t.Context(), fsys, tg)
	if err != nil {
		t.Fatalf("NewReader empty: %v", err)
	}
	if v != "v-empty" {
		t.Fatalf("version = %q, want %q", v, "v-empty")
	}
	if len(fsys.calls) != 1 || fsys.calls[0] != (readCall{off: 0, max: 128 << 10}) {
		t.Fatalf("initial calls = %+v, want single 128 KiB read at 0", fsys.calls)
	}

	buf := make([]byte, 16)
	n, err := r.Read(buf)
	if n != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("Read empty = (%d, %v), want (0, io.EOF)", n, err)
	}
	// Post-EOF reads must stay at io.EOF without touching fsys again.
	n, err = r.Read(buf)
	if n != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("second Read empty = (%d, %v), want (0, io.EOF)", n, err)
	}
	if len(fsys.calls) != 1 {
		t.Fatalf("FS.Read count = %d, want 1", len(fsys.calls))
	}

	// Verify stdlib io.Reader compliance on empty files.
	r2, _, err := execenv.NewReader(t.Context(), &recordingFS{version: "v-empty"}, tg)
	if err != nil {
		t.Fatalf("NewReader empty (iotest): %v", err)
	}
	if err := iotest.TestReader(r2, nil); err != nil {
		t.Fatalf("iotest.TestReader empty: %v", err)
	}
}

func TestNewReaderHeadOnly(t *testing.T) {
	payload := patternBytes(5 << 20)
	fsys := &recordingFS{data: payload, version: "v-big"}
	tg := execenv.Target{Path: "/big.log", DisplayPath: "big.log"}

	r, v, err := execenv.NewReader(t.Context(), fsys, tg)
	if err != nil {
		t.Fatalf("NewReader: %v", err)
	}
	if v != "v-big" {
		t.Fatalf("version = %q, want %q", v, "v-big")
	}

	head := make([]byte, 4<<10)
	if _, err := io.ReadFull(r, head); err != nil {
		t.Fatalf("ReadFull 4 KiB: %v", err)
	}
	if !bytes.Equal(head, payload[:4<<10]) {
		t.Fatal("head bytes mismatch")
	}
	if len(fsys.calls) != 1 || fsys.calls[0] != (readCall{off: 0, max: 128 << 10}) {
		t.Fatalf("FS.Read calls = %+v, want single 128 KiB read at 0", fsys.calls)
	}
}

func TestNewReaderExponentialChunks(t *testing.T) {
	payload := patternBytes(20 << 20)
	fsys := &recordingFS{data: payload, version: "v-20m"}
	tg := execenv.Target{Path: "/20m.bin", DisplayPath: "20m.bin"}

	r, v, err := execenv.NewReader(t.Context(), fsys, tg)
	if err != nil {
		t.Fatalf("NewReader: %v", err)
	}
	if v != "v-20m" {
		t.Fatalf("version = %q, want %q", v, "v-20m")
	}

	got, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("ReadAll len=%d, content mismatch (want %d bytes)", len(got), len(payload))
	}

	wantCalls := []readCall{
		{off: 0, max: 128 << 10},
		{off: 128 << 10, max: 256 << 10},
		{off: 384 << 10, max: 512 << 10},
		{off: 896 << 10, max: 1 << 20},
		{off: 1920 << 10, max: 2 << 20},
		{off: 3968 << 10, max: 4 << 20},
		{off: 8064 << 10, max: 8 << 20},
		{off: 16256 << 10, max: 8 << 20},
		{off: 20 << 20, max: 8 << 20},
	}
	if !slices.Equal(fsys.calls, wantCalls) {
		t.Fatalf("FS.Read calls =\n%v\nwant\n%v", fsys.calls, wantCalls)
	}
}

func TestNewReaderShortChunkProvider(t *testing.T) {
	payload := patternBytes(300<<10 + 137)
	fsys := &recordingFS{data: payload, version: "v-short", chunkCap: 64 << 10}
	tg := execenv.Target{Path: "/short.bin", DisplayPath: "short.bin"}

	r, v, err := execenv.NewReader(t.Context(), fsys, tg)
	if err != nil {
		t.Fatalf("NewReader: %v", err)
	}
	if v != "v-short" {
		t.Fatalf("version = %q, want %q", v, "v-short")
	}
	if err := iotest.TestReader(r, payload); err != nil {
		t.Fatalf("iotest.TestReader: %v", err)
	}
	// 300 KiB + 137 bytes at 64 KiB/chunk = 5 data chunks + 1 EOF probe.
	if len(fsys.calls) != 6 {
		t.Fatalf("FS.Read calls = %d (%+v), want 6", len(fsys.calls), fsys.calls)
	}
}

func TestNewReaderVersionConflict(t *testing.T) {
	t.Run("changed on data refill", func(t *testing.T) {
		fsys := &recordingFS{
			onRead: func(call int, _, _ int64) ([]byte, execenv.Version, error) {
				if call == 0 {
					return bytes.Repeat([]byte("a"), 128<<10), "v1", nil
				}
				return bytes.Repeat([]byte("b"), 64<<10), "v2", nil
			},
		}
		tg := execenv.Target{Path: "/mut.txt", DisplayPath: "mut.txt"}
		r, v, err := execenv.NewReader(t.Context(), fsys, tg)
		if err != nil || v != "v1" {
			t.Fatalf("NewReader = (%q, %v), want (v1, nil)", v, err)
		}
		if _, err := io.ReadAll(r); !errors.Is(err, execenv.ErrVersionConflict) {
			t.Fatalf("ReadAll err = %v, want ErrVersionConflict", err)
		}
		// Error must be sticky and not issue further FS.Read calls.
		callsBefore := len(fsys.calls)
		if _, err := r.Read(make([]byte, 8)); !errors.Is(err, execenv.ErrVersionConflict) {
			t.Fatalf("post-conflict Read = %v, want ErrVersionConflict", err)
		}
		if len(fsys.calls) != callsBefore {
			t.Fatalf("FS.Read called after conflict: %d -> %d", callsBefore, len(fsys.calls))
		}
	})

	t.Run("changed on EOF refill", func(t *testing.T) {
		fsys := &recordingFS{
			onRead: func(call int, _, _ int64) ([]byte, execenv.Version, error) {
				if call == 0 {
					return []byte("hello"), "v1", nil
				}
				// File truncated mid-read: 0 bytes returned, but version moved.
				return nil, "v2", nil
			},
		}
		tg := execenv.Target{Path: "/trunc.txt", DisplayPath: "trunc.txt"}
		r, _, err := execenv.NewReader(t.Context(), fsys, tg)
		if err != nil {
			t.Fatalf("NewReader: %v", err)
		}
		if _, err := io.ReadAll(r); !errors.Is(err, execenv.ErrVersionConflict) {
			t.Fatalf("ReadAll err = %v, want ErrVersionConflict", err)
		}
	})
}

func TestNewReaderErrors(t *testing.T) {
	tg := execenv.Target{Path: "/missing", DisplayPath: "missing"}

	t.Run("not exist", func(t *testing.T) {
		fsys := &recordingFS{
			onRead: func(int, int64, int64) ([]byte, execenv.Version, error) {
				return nil, "", fs.ErrNotExist
			},
		}
		r, v, err := execenv.NewReader(t.Context(), fsys, tg)
		if !errors.Is(err, fs.ErrNotExist) || r != nil || v != "" {
			t.Fatalf("NewReader = (%v, %q, %v), want (nil, \"\", fs.ErrNotExist)", r, v, err)
		}
	})

	t.Run("initial read returns data and error", func(t *testing.T) {
		boom := errors.New("boom")
		fsys := &recordingFS{
			onRead: func(int, int64, int64) ([]byte, execenv.Version, error) {
				return []byte("partial"), "v1", boom
			},
		}
		r, v, err := execenv.NewReader(t.Context(), fsys, tg)
		if !errors.Is(err, boom) || r != nil || v != "" {
			t.Fatalf("NewReader = (%v, %q, %v), want (nil, \"\", boom)", r, v, err)
		}
	})

	t.Run("refill returns data and error", func(t *testing.T) {
		boom := errors.New("refill boom")
		fsys := &recordingFS{
			onRead: func(call int, _, _ int64) ([]byte, execenv.Version, error) {
				if call == 0 {
					return []byte("head"), "v1", nil
				}
				return []byte("corrupt"), "v1", boom
			},
		}
		r, _, err := execenv.NewReader(t.Context(), fsys, tg)
		if err != nil {
			t.Fatalf("NewReader: %v", err)
		}
		head := make([]byte, 4)
		if _, err := io.ReadFull(r, head); err != nil || string(head) != "head" {
			t.Fatalf("ReadFull head = (%q, %v)", head, err)
		}
		n, err := r.Read(make([]byte, 16))
		if n != 0 || !errors.Is(err, boom) {
			t.Fatalf("refill Read = (%d, %v), want (0, boom)", n, err)
		}
	})

	t.Run("context canceled before refill", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		fsys := &recordingFS{data: patternBytes(256 << 10), version: "v1"}
		r, _, err := execenv.NewReader(ctx, fsys, tg)
		if err != nil {
			t.Fatalf("NewReader: %v", err)
		}
		if _, err := io.CopyN(io.Discard, r, 128<<10); err != nil {
			t.Fatalf("CopyN first chunk: %v", err)
		}
		cancel()
		n, err := r.Read(make([]byte, 16))
		if n != 0 || !errors.Is(err, context.Canceled) {
			t.Fatalf("Read after cancel = (%d, %v), want (0, context.Canceled)", n, err)
		}
		if len(fsys.calls) != 1 {
			t.Fatalf("FS.Read calls after cancel = %d, want 1", len(fsys.calls))
		}
	})
}

func TestNewReaderZeroLengthSliceDoesNotRefill(t *testing.T) {
	fsys := &recordingFS{data: patternBytes(256 << 10), version: "v1"}
	tg := execenv.Target{Path: "/z.bin", DisplayPath: "z.bin"}

	r, _, err := execenv.NewReader(t.Context(), fsys, tg)
	if err != nil {
		t.Fatalf("NewReader: %v", err)
	}
	if _, err := io.CopyN(io.Discard, r, 128<<10); err != nil {
		t.Fatalf("drain first chunk: %v", err)
	}
	n, err := r.Read(nil)
	if n != 0 || err != nil {
		t.Fatalf("Read(nil) = (%d, %v), want (0, nil)", n, err)
	}
	if len(fsys.calls) != 1 {
		t.Fatalf("FS.Read calls after Read(nil) = %d, want 1", len(fsys.calls))
	}
}

func TestReadFileBoundaries(t *testing.T) {
	tg := execenv.Target{Path: "/f.bin", DisplayPath: "f.bin"}

	t.Run("empty file", func(t *testing.T) {
		fsys := &recordingFS{data: nil, version: "v-empty"}
		got, v, err := execenv.ReadFile(t.Context(), fsys, tg, 1024)
		if err != nil || len(got) != 0 || v != "v-empty" {
			t.Fatalf("ReadFile empty = (%d bytes, %q, %v), want (0, v-empty, nil)", len(got), v, err)
		}
		if len(fsys.calls) != 1 {
			t.Fatalf("FS.Read calls = %d, want 1", len(fsys.calls))
		}
	})

	t.Run("exact limit", func(t *testing.T) {
		payload := patternBytes(1024)
		fsys := &recordingFS{data: payload, version: "v1"}
		got, v, err := execenv.ReadFile(t.Context(), fsys, tg, 1024)
		if err != nil || v != "v1" || !bytes.Equal(got, payload) {
			t.Fatalf("ReadFile len==max: len=%d v=%q err=%v", len(got), v, err)
		}
	})

	t.Run("over limit returns max+1 in single read", func(t *testing.T) {
		payload := patternBytes(2048)
		fsys := &recordingFS{data: payload, version: "v1"}
		got, v, err := execenv.ReadFile(t.Context(), fsys, tg, 1024)
		if err != nil || v != "v1" || len(got) != 1025 || !bytes.Equal(got, payload[:1025]) {
			t.Fatalf("ReadFile len>max: len=%d v=%q err=%v, want 1025 bytes", len(got), v, err)
		}
		if len(fsys.calls) != 1 || fsys.calls[0] != (readCall{off: 0, max: 1025}) {
			t.Fatalf("FS.Read calls = %+v, want single read of 1025", fsys.calls)
		}
	})

	t.Run("over limit across short chunks stops at max+1", func(t *testing.T) {
		payload := patternBytes(500)
		fsys := &recordingFS{data: payload, version: "v1", chunkCap: 64}
		got, v, err := execenv.ReadFile(t.Context(), fsys, tg, 150)
		if err != nil || v != "v1" || len(got) != 151 || !bytes.Equal(got, payload[:151]) {
			t.Fatalf("ReadFile short chunks: len=%d v=%q err=%v, want 151", len(got), v, err)
		}
	})

	t.Run("negative limit makes no reads", func(t *testing.T) {
		fsys := &recordingFS{data: patternBytes(16), version: "v1"}
		got, v, err := execenv.ReadFile(t.Context(), fsys, tg, -1)
		if err != nil || got != nil || v != "" || len(fsys.calls) != 0 {
			t.Fatalf("ReadFile max=-1 = (%v, %q, %v, calls=%d)", got, v, err, len(fsys.calls))
		}
	})

	t.Run("max int64 does not overflow", func(t *testing.T) {
		payload := []byte("ok")
		fsys := &recordingFS{data: payload, version: "v1"}
		got, v, err := execenv.ReadFile(t.Context(), fsys, tg, math.MaxInt64)
		if err != nil || v != "v1" || !bytes.Equal(got, payload) {
			t.Fatalf("ReadFile MaxInt64 = (%q, %q, %v)", got, v, err)
		}
		if fsys.calls[0].max != math.MaxInt64 {
			t.Fatalf("first max = %d, want MaxInt64", fsys.calls[0].max)
		}
	})

	t.Run("whole file requests single large chunk then EOF", func(t *testing.T) {
		payload := patternBytes(5 << 20)
		fsys := &recordingFS{data: payload, version: "v-5m"}
		got, v, err := execenv.ReadFile(t.Context(), fsys, tg, 16<<20)
		if err != nil || v != "v-5m" || !bytes.Equal(got, payload) {
			t.Fatalf("ReadFile 5 MiB: len=%d v=%q err=%v", len(got), v, err)
		}
		want := []readCall{
			{off: 0, max: 16<<20 + 1},
			{off: 5 << 20, max: 11<<20 + 1},
		}
		if !slices.Equal(fsys.calls, want) {
			t.Fatalf("FS.Read calls = %+v, want %+v", fsys.calls, want)
		}
	})

	t.Run("version conflict mid-read", func(t *testing.T) {
		fsys := &recordingFS{
			onRead: func(call int, _, _ int64) ([]byte, execenv.Version, error) {
				if call == 0 {
					return []byte("part1"), "v1", nil
				}
				return []byte("part2"), "v2", nil
			},
		}
		if _, _, err := execenv.ReadFile(t.Context(), fsys, tg, 1024); !errors.Is(err, execenv.ErrVersionConflict) {
			t.Fatalf("ReadFile conflict = %v, want ErrVersionConflict", err)
		}
	})

	t.Run("not exist propagated", func(t *testing.T) {
		fsys := &recordingFS{
			onRead: func(int, int64, int64) ([]byte, execenv.Version, error) {
				return nil, "", fs.ErrNotExist
			},
		}
		if _, _, err := execenv.ReadFile(t.Context(), fsys, tg, 1024); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("ReadFile missing = %v, want fs.ErrNotExist", err)
		}
	})
}

func TestNewRangeReader(t *testing.T) {
	tg := execenv.Target{Path: "/range.bin", DisplayPath: "range.bin"}

	t.Run("negative offset rejected", func(t *testing.T) {
		fsys := &recordingFS{data: patternBytes(64), version: "v1"}
		if _, _, err := execenv.NewRangeReader(t.Context(), fsys, tg, -1, 10); err == nil {
			t.Fatal("want error for negative offset")
		}
		if len(fsys.calls) != 0 || fsys.statCalls != 0 {
			t.Fatalf("unexpected calls on negative offset: reads=%d stats=%d", len(fsys.calls), fsys.statCalls)
		}
	})

	t.Run("zero length reads no bytes and returns version", func(t *testing.T) {
		fsys := &recordingFS{data: patternBytes(1024), version: "v-zero"}
		r, v, err := execenv.NewRangeReader(t.Context(), fsys, tg, 512, 0)
		if err != nil || v != "v-zero" {
			t.Fatalf("NewRangeReader(512, 0) = (%v, %q, %v)", r, v, err)
		}
		if len(fsys.calls) != 0 || fsys.statCalls != 1 {
			t.Fatalf("calls = (reads=%d stats=%d), want (0, 1)", len(fsys.calls), fsys.statCalls)
		}
		got, err := io.ReadAll(r)
		if err != nil || len(got) != 0 {
			t.Fatalf("ReadAll = (%d bytes, %v), want empty", len(got), err)
		}
	})

	t.Run("small bounded range uses exact length in single read", func(t *testing.T) {
		payload := patternBytes(1 << 20)
		fsys := &recordingFS{data: payload, version: "v-small"}
		r, v, err := execenv.NewRangeReader(t.Context(), fsys, tg, 4096, 515)
		if err != nil || v != "v-small" {
			t.Fatalf("NewRangeReader = (%q, %v)", v, err)
		}
		got, err := io.ReadAll(r)
		if err != nil || !bytes.Equal(got, payload[4096:4096+515]) {
			t.Fatalf("ReadAll len=%d err=%v, want 515 matching bytes", len(got), err)
		}
		wantCalls := []readCall{{off: 4096, max: 515}}
		if !slices.Equal(fsys.calls, wantCalls) {
			t.Fatalf("calls = %+v, want %+v", fsys.calls, wantCalls)
		}
	})

	t.Run("multi-chunk bounded range stops without extra EOF probe", func(t *testing.T) {
		payload := patternBytes(2 << 20)
		fsys := &recordingFS{data: payload, version: "v-multi", chunkCap: 64 << 10}
		r, v, err := execenv.NewRangeReader(t.Context(), fsys, tg, 100<<10, 200<<10)
		if err != nil || v != "v-multi" {
			t.Fatalf("NewRangeReader = (%q, %v)", v, err)
		}
		if err := iotest.TestReader(r, payload[100<<10:300<<10]); err != nil {
			t.Fatalf("iotest.TestReader: %v", err)
		}
		wantCalls := []readCall{
			{off: 100 << 10, max: 128 << 10},
			{off: 164 << 10, max: 136 << 10},
			{off: 228 << 10, max: 72 << 10},
			{off: 292 << 10, max: 8 << 10},
		}
		if !slices.Equal(fsys.calls, wantCalls) {
			t.Fatalf("calls = %+v, want %+v", fsys.calls, wantCalls)
		}
	})

	t.Run("version conflict across bounded refill", func(t *testing.T) {
		fsys := &recordingFS{
			onRead: func(call int, off, max int64) ([]byte, execenv.Version, error) {
				if call == 0 {
					return bytes.Repeat([]byte("a"), 128<<10), "v1", nil
				}
				return bytes.Repeat([]byte("b"), int(max)), "v2", nil
			},
		}
		r, _, err := execenv.NewRangeReader(t.Context(), fsys, tg, 1024, 256<<10)
		if err != nil {
			t.Fatalf("NewRangeReader: %v", err)
		}
		if _, err := io.ReadAll(r); !errors.Is(err, execenv.ErrVersionConflict) {
			t.Fatalf("ReadAll err = %v, want ErrVersionConflict", err)
		}
	})

	t.Run("unbounded from nonzero offset reads to EOF", func(t *testing.T) {
		payload := patternBytes(300 << 10)
		fsys := &recordingFS{data: payload, version: "v-tail"}
		r, _, err := execenv.NewRangeReader(t.Context(), fsys, tg, 100<<10, -1)
		if err != nil {
			t.Fatalf("NewRangeReader: %v", err)
		}
		got, err := io.ReadAll(r)
		if err != nil || !bytes.Equal(got, payload[100<<10:]) {
			t.Fatalf("ReadAll len=%d err=%v, want %d bytes", len(got), err, 200<<10)
		}
		if fsys.calls[0] != (readCall{off: 100 << 10, max: 128 << 10}) {
			t.Fatalf("first call = %+v, want off=100KiB max=128KiB", fsys.calls[0])
		}
	})
}
