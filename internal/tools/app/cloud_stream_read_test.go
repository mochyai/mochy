//go:build darwin || linux

package app_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/mochyai/mochy/internal/execenv"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app"
	"github.com/mochyai/mochy/internal/tools/domain"
)

type streamEntry struct {
	view  filesdomain.EntryView
	open  func() io.Reader
	bytes *atomic.Int64
	opens *atomic.Int32
	close *atomic.Int32
}

type streamCloudSpace struct {
	*memSpace
	mu      sync.Mutex
	streams map[string]*streamEntry
}

func newStreamCloudSpace() *streamCloudSpace {
	return &streamCloudSpace{memSpace: newMemSpace(), streams: map[string]*streamEntry{}}
}

func (s *streamCloudSpace) seedStream(p string, size int64, open func() io.Reader) *streamEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	fp, err := filesdomain.ParsePath(p)
	if err != nil {
		panic(err)
	}
	e := &streamEntry{
		view:  filesdomain.EntryView{Owner: owner, Path: fp, Token: s.nextToken(), Size: size, MediaType: "text/plain"},
		open:  open,
		bytes: &atomic.Int64{},
		opens: &atomic.Int32{},
		close: &atomic.Int32{},
	}
	s.streams[p] = e
	return e
}

func (s *streamCloudSpace) Stat(ctx context.Context, o kernel.OwnerID, p filesdomain.Path) (filesdomain.EntryView, error) {
	s.mu.Lock()
	e, ok := s.streams[p.String()]
	s.mu.Unlock()
	if ok {
		return e.view, nil
	}
	return s.memSpace.Stat(ctx, o, p)
}

func (s *streamCloudSpace) Read(ctx context.Context, o kernel.OwnerID, p filesdomain.Path, off, length int64) (filesdomain.EntryView, io.ReadCloser, error) {
	s.mu.Lock()
	e, ok := s.streams[p.String()]
	s.mu.Unlock()
	if !ok {
		return s.memSpace.Read(ctx, o, p, off, length)
	}
	e.opens.Add(1)
	return e.view, &trackedReadCloser{r: e.open(), read: e.bytes, closed: e.close}, nil
}

type trackedReadCloser struct {
	r      io.Reader
	read   *atomic.Int64
	closed *atomic.Int32
}

func (t *trackedReadCloser) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	t.read.Add(int64(n))
	return n, err
}

func (t *trackedReadCloser) Close() error {
	t.closed.Add(1)
	return nil
}

type syntheticCSVReader struct {
	targetBytes int64
	emitted     int64
	row         int
	buf         []byte
}

func (s *syntheticCSVReader) Read(p []byte) (int, error) {
	if len(s.buf) == 0 {
		if s.emitted >= s.targetBytes {
			return 0, io.EOF
		}
		s.row++
		s.buf = []byte(fmt.Sprintf("id_%07d,val_a,val_b,val_c,val_d,0123456789\n", s.row))
	}
	n := copy(p, s.buf)
	s.buf = s.buf[n:]
	s.emitted += int64(n)
	return n, nil
}

type repeatByteReader struct {
	pattern []byte
	total   int64
	pos     int64
}

func (r *repeatByteReader) Read(p []byte) (int, error) {
	if r.pos >= r.total {
		return 0, io.EOF
	}
	rem := r.total - r.pos
	if int64(len(p)) > rem {
		p = p[:rem]
	}
	n := 0
	for n < len(p) {
		off := int((r.pos + int64(n)) % int64(len(r.pattern)))
		n += copy(p[n:], r.pattern[off:])
	}
	r.pos += int64(n)
	return n, nil
}

func newStreamCloudSession(t *testing.T, sp *streamCloudSpace) (*env, *[]tool.FileResult) {
	t.Helper()
	e := newEnv(t, generalTools(app.GeneralDeps{CloudSpace: sp}))
	var results []tool.FileResult
	return e, &results
}

func execStreamCloud(t *testing.T, e *env, results *[]tool.FileResult, withWorld bool, name string, a map[string]any) toolrt.Outcome {
	t.Helper()
	inv := e.inv(name, jsonArgs(a))
	if !withWorld {
		inv.World = nil
	}
	inv.Files = tool.Collect(*results)
	o := e.exec(t, inv)
	*results = append(*results, tool.FileResult{CallID: string(inv.Exec), State: o.File, Notices: o.Notices})
	return o
}

func TestCloudRead50MBCSVStreamBoundedIOAndWitnessDecoupling(t *testing.T) {
	t.Parallel()
	const fiftyMB = 50 << 20
	sp := newStreamCloudSpace()
	bigEntry := sp.seedStream("data/big.csv", fiftyMB, func() io.Reader {
		return &syntheticCSVReader{targetBytes: fiftyMB}
	})
	const medSize = 200 << 10
	medEntry := sp.seedStream("data/med.csv", medSize, func() io.Reader {
		return &syntheticCSVReader{targetBytes: medSize}
	})
	e, results := newStreamCloudSession(t, sp)
	pBig := resourceuri.FormatSpace("data/big.csv")

	// Ranged Read of 50MB CSV reads tiny bytes and returns state=nil (>16 MiB decoupled from Edit/Write).
	o := execStreamCloud(t, e, results, false, app.ToolReadFile, args("file_path", pBig, "offset", 1, "limit", 100))
	if o.IsError {
		t.Fatalf("ranged Read of 50MB CSV failed: %s", text(o))
	}
	var want strings.Builder
	for i := 1; i <= 100; i++ {
		if i > 1 {
			want.WriteByte('\n')
		}
		fmt.Fprintf(&want, "%d\tid_%07d,val_a,val_b,val_c,val_d,0123456789", i, i)
	}
	if text(o) != want.String() {
		t.Fatalf("unexpected 100-line output: first 120 bytes = %q", text(o)[:min(120, len(text(o)))])
	}
	if o.File != nil {
		t.Fatalf(">16MiB cloud Read must return FileState=nil, got %+v", o.File)
	}
	if got := bigEntry.bytes.Load(); got >= 64<<10 {
		t.Fatalf("read %d bytes from 50MB stream, want < 64KiB", got)
	}
	if bigEntry.close.Load() != 1 {
		t.Fatalf("stream closed %d times, want 1", bigEntry.close.Load())
	}

	// Unranged Read of 50MB CSV succeeds cleanly with 120 KiB truncation banner and state=nil.
	bigEntry.bytes.Store(0)
	oUnranged := execStreamCloud(t, e, results, false, app.ToolReadFile, args("file_path", pBig))
	if oUnranged.IsError || oUnranged.File != nil {
		t.Fatalf("unranged 50MB CSV: err=%v file=%+v", oUnranged.IsError, oUnranged.File)
	}
	wantBanner := "\n[Truncated: PARTIAL view — " + pBig + " (showing lines 1-2431). Do NOT answer from this page alone if the answer may be further in the file. Call Read with offset=2432 to continue.]"
	if !strings.HasSuffix(text(oUnranged), wantBanner) {
		t.Fatalf("unexpected banner tail: %q", text(oUnranged)[max(0, len(text(oUnranged))-220):])
	}
	if got := bigEntry.bytes.Load(); got > 256<<10 {
		t.Fatalf("unranged 50MB stream read %d bytes, want <= 256KiB", got)
	}

	// Write on the >16 MiB file is NOT authorized after Read (state was nil).
	wantText(t, execStreamCloud(t, e, results, false, app.ToolWriteFile, args("file_path", pBig, "content", "overwrite\n")), true, notRead)

	// <= 16 MiB file returns FileState and deduplicates repeat Read with 0 body bytes read.
	pMed := resourceuri.FormatSpace("data/med.csv")
	m1 := execStreamCloud(t, e, results, false, app.ToolReadFile, args("file_path", pMed, "offset", 1, "limit", 100))
	if m1.IsError || m1.File == nil || m1.File.ReadOffset != 1 || m1.File.ReadLimit != 100 || m1.File.Truncated {
		t.Fatalf("unexpected <=16MiB FileState: err=%v file=%+v", m1.IsError, m1.File)
	}
	firstReadBytes := medEntry.bytes.Load()
	rep := execStreamCloud(t, e, results, false, app.ToolReadFile, args("file_path", pMed, "offset", 1, "limit", 100))
	wantExact(t, rep, false, domain.RepeatReadText)
	if medEntry.bytes.Load() != firstReadBytes {
		t.Fatalf("repeat Read consumed %d extra bytes, want 0", medEntry.bytes.Load()-firstReadBytes)
	}
}

func TestCloudRead50MBSingleLineScanCapAndLineCap(t *testing.T) {
	t.Parallel()
	const fiftyMB = 50 << 20
	sp := newStreamCloudSpace()
	entry := sp.seedStream("logs/oneline.log", fiftyMB, func() io.Reader {
		return &repeatByteReader{pattern: []byte("0123456789abcdef"), total: fiftyMB}
	})
	e, results := newStreamCloudSession(t, sp)
	p := resourceuri.FormatSpace("logs/oneline.log")

	// Single line at offset aborts at ~120KiB with ErrLineTooLarge for both ranged and unranged Read.
	for _, a := range []map[string]any{
		args("file_path", p, "offset", 1, "limit", 1),
		args("file_path", p),
	} {
		entry.bytes.Store(0)
		o1 := execStreamCloud(t, e, results, false, app.ToolReadFile, a)
		wantExact(t, o1, true, errText(domain.ErrLineTooLarge.Error()))
		if o1.File != nil {
			t.Fatalf("error Read returned FileState: %+v", o1.File)
		}
		if got := entry.bytes.Load(); got > 256<<10 {
			t.Fatalf("single line at offset read %d bytes, want <= 256KiB", got)
		}
	}

	// Single line before offset hits the unified 16MiB ScanLimitError regardless of World presence.
	wantScan := errText(domain.ScanLimitError(domain.MaxFileBytes, 2).Error())
	for _, withWorld := range []bool{false, true} {
		entry.bytes.Store(0)
		o := execStreamCloud(t, e, results, withWorld, app.ToolReadFile, args("file_path", p, "offset", 2, "limit", 1))
		wantExact(t, o, true, wantScan)
		if got := entry.bytes.Load(); got > domain.MaxFileBytes+1024 {
			t.Fatalf("withWorld=%v scan-cap read %d bytes, want <= %d", withWorld, got, domain.MaxFileBytes+1024)
		}
	}
	invFSOnly := e.inv(app.ToolReadFile, jsonArgs(args("file_path", p, "offset", 2, "limit", 1)))
	invFSOnly.World = partialWorld{caps: execenv.Capabilities{FS: true}, fs: e.world.FS()}
	invFSOnly.Files = tool.Collect(*results)
	wantExact(t, e.exec(t, invFSOnly), true, wantScan)
}

func TestCloudReadUnknownSizeAndBinaryPrecedence(t *testing.T) {
	t.Parallel()
	const fiftyMB = 50 << 20
	sp := newStreamCloudSpace()
	unknownSizeEntry := sp.seedStream("unknown.txt", 0, func() io.Reader {
		return &repeatByteReader{pattern: []byte("plain text line\n"), total: fiftyMB}
	})
	binEntry := sp.seedStream("mid.bin", 1<<20, func() io.Reader {
		return io.MultiReader(
			strings.NewReader("header\x00binary"),
			&repeatByteReader{pattern: []byte("abcdefgh"), total: (1 << 20) - 13},
		)
	})
	e, results := newStreamCloudSession(t, sp)

	// Unknown metadata size (Size == 0) 50 MB stream still streams bounded to 120 KiB with state=nil.
	pUnk := resourceuri.FormatSpace("unknown.txt")
	oUnk := execStreamCloud(t, e, results, false, app.ToolReadFile, args("file_path", pUnk))
	if oUnk.IsError || oUnk.File != nil || !strings.Contains(text(oUnk), "[Truncated: PARTIAL view — "+pUnk+" (showing lines 1-") {
		t.Fatalf("unknown-size unranged Read: err=%v file=%+v tail=%q", oUnk.IsError, oUnk.File, text(oUnk)[max(0, len(text(oUnk))-220):])
	}
	if got := unknownSizeEntry.bytes.Load(); got > 256<<10 {
		t.Fatalf("unknown-size unranged read %d bytes, want <= 256KiB", got)
	}

	// Binary file returns ReadBinaryError after sniffing <= 512 B.
	oBin := execStreamCloud(t, e, results, false, app.ToolReadFile, args("file_path", resourceuri.FormatSpace("mid.bin")))
	wantExact(t, oBin, true, errText(domain.ReadBinaryError(resourceuri.FormatSpace("mid.bin")).Error()))
	if got := binEntry.bytes.Load(); got > 512 {
		t.Fatalf("binary file read %d bytes, want <= 512", got)
	}
}

func TestCloudReadExact16MiBAndUnifiedTruncationBanner(t *testing.T) {
	t.Parallel()
	sp := newStreamCloudSpace()
	const lineLen = 16
	const totalLines = domain.MaxFileBytes / lineLen
	sp.seedStream("exact16m.txt", domain.MaxFileBytes, func() io.Reader {
		return &repeatByteReader{pattern: []byte("0123456789abcde\n"), total: domain.MaxFileBytes}
	})
	row := strings.Repeat("y", 199)
	sp.seed("partial.txt", strings.Repeat("s\n", 200)+strings.Repeat(row+"\n", 1000)) // ~200KB

	e, results := newStreamCloudSession(t, sp)

	// Reading the last line of an exact 16 MiB file succeeds and returns FileState.
	oLast := execStreamCloud(t, e, results, false, app.ToolReadFile,
		args("file_path", resourceuri.FormatSpace("exact16m.txt"), "offset", totalLines, "limit", 1))
	wantExact(t, oLast, false, fmt.Sprintf("%d\t0123456789abcde", totalLines))
	if oLast.File == nil || oLast.File.Truncated {
		t.Fatalf("exact 16MiB FileState = %+v, want non-nil uncut", oLast.File)
	}

	// Unranged 200 KiB file returns unified truncation banner and Truncated=true.
	p := resourceuri.FormatSpace("partial.txt")
	oPart := execStreamCloud(t, e, results, false, app.ToolReadFile, args("file_path", p))
	wantBanner := "\n[Truncated: PARTIAL view — " + p + " (showing lines 1-797). Do NOT answer from this page alone if the answer may be further in the file. Call Read with offset=798 to continue.]"
	if oPart.IsError || !strings.HasSuffix(text(oPart), wantBanner) || oPart.File == nil || !oPart.File.Truncated {
		t.Fatalf("truncation banner mismatch: tail=%q File=%+v", text(oPart)[max(0, len(text(oPart))-220):], oPart.File)
	}
}

func TestCloudReadImageEnforcesMaxFileBytes(t *testing.T) {
	t.Parallel()
	sp := newStreamCloudSpace()
	bigPNG := encodePNG(t, noise(400, 300))
	if len(bigPNG) <= 256<<10 {
		t.Fatalf("fixture PNG is %d bytes, want > 256KiB", len(bigPNG))
	}
	sp.seed("shot.png", bigPNG)
	hugePNG := sp.seedStream("huge.png", domain.MaxFileBytes+1, func() io.Reader {
		return io.MultiReader(strings.NewReader(bigPNG[:64]), &repeatByteReader{pattern: []byte("01234567"), total: domain.MaxFileBytes + 1 - 64})
	})
	hugeNoExt := sp.seedStream("hugeimg", domain.MaxFileBytes+1, func() io.Reader {
		return io.MultiReader(strings.NewReader(bigPNG[:64]), &repeatByteReader{pattern: []byte("01234567"), total: domain.MaxFileBytes + 1 - 64})
	})
	sp.seedStream("unknownhuge.png", 0, func() io.Reader {
		return io.MultiReader(strings.NewReader(bigPNG[:64]), &repeatByteReader{pattern: []byte("01234567"), total: domain.MaxFileBytes + 1024})
	})

	files := &imageFiles{stored: map[string][]byte{}, mimes: map[string]string{}}
	e := newEnv(t, generalTools(app.GeneralDeps{CloudSpace: sp, Images: files}))
	var results []tool.FileResult

	// >256KiB PNG reads as an image, not ReadBinaryError.
	o := execStreamCloud(t, e, &results, false, app.ToolReadFile, args("file_path", resourceuri.FormatSpace("shot.png")))
	if o.IsError || len(o.Result.Parts) != 2 {
		t.Fatalf("cloud image Read failed: %q (parts=%d)", text(o), len(o.Result.Parts))
	}

	// >16MiB .png returns FileTooLargeError with 0 body bytes read.
	oHuge := execStreamCloud(t, e, &results, false, app.ToolReadFile, args("file_path", resourceuri.FormatSpace("huge.png")))
	wantExact(t, oHuge, true, errText(domain.FileTooLargeError(domain.MaxFileBytes+1).Error()))
	if got := hugePNG.bytes.Load(); got != 0 {
		t.Fatalf("huge .png read %d bytes, want 0", got)
	}

	// >16MiB extensionless PNG returns FileTooLargeError after sniffing <= 512 B.
	oHugeNoExt := execStreamCloud(t, e, &results, false, app.ToolReadFile, args("file_path", resourceuri.FormatSpace("hugeimg")))
	wantExact(t, oHugeNoExt, true, errText(domain.FileTooLargeError(domain.MaxFileBytes+1).Error()))
	if got := hugeNoExt.bytes.Load(); got > 512 {
		t.Fatalf("huge extensionless PNG read %d bytes, want <= 512", got)
	}

	// Unknown-size (Size == 0) >16MiB PNG omits fabricated size in error text.
	oUnknownHuge := execStreamCloud(t, e, &results, false, app.ToolReadFile, args("file_path", resourceuri.FormatSpace("unknownhuge.png")))
	wantExact(t, oUnknownHuge, true, errText("Image file exceeds maximum allowed size (16.0MB). Resize or compress the image before reading it."))
}

// truncatedReader yields data, then returns io.ErrUnexpectedEOF instead of io.EOF.
type truncatedReader struct {
	r io.Reader
}

func (tr *truncatedReader) Read(p []byte) (int, error) {
	n, err := tr.r.Read(p)
	if errors.Is(err, io.EOF) {
		return n, io.ErrUnexpectedEOF
	}
	return n, err
}

// simultaneousNewlineErrReader returns 512 bytes without a newline on the first
// Read (satisfying bufio.Reader.Peek(512)), then returns a newline together with
// io.ErrUnexpectedEOF in the same second Read call.
type simultaneousNewlineErrReader struct {
	step int
}

func (r *simultaneousNewlineErrReader) Read(p []byte) (int, error) {
	r.step++
	switch r.step {
	case 1:
		n := copy(p, strings.Repeat("a", 512))
		return n, nil
	case 2:
		n := copy(p, "end-of-line\n")
		return n, io.ErrUnexpectedEOF
	default:
		return 0, io.ErrUnexpectedEOF
	}
}

func TestCloudReadUnexpectedEOFFailsWithoutFileState(t *testing.T) {
	t.Parallel()
	sp := newStreamCloudSpace()
	payload100 := strings.Repeat("line12345\n", 10) // 100 bytes
	sp.seedStream("abort/small.txt", 200, func() io.Reader {
		return &truncatedReader{r: strings.NewReader(payload100)}
	})
	sp.seedStream("abort/large.txt", 50<<20, func() io.Reader {
		return &truncatedReader{r: strings.NewReader(payload100)}
	})
	// First 512 bytes succeed, then body aborts during streaming ranged read.
	payload600 := strings.Repeat("a", 512) + strings.Repeat("b", 88)
	sp.seedStream("abort/midstream.txt", 50<<20, func() io.Reader {
		return &truncatedReader{r: strings.NewReader(payload600)}
	})
	// Second Read delivers '\n' (satisfying limit=1) and io.ErrUnexpectedEOF in the same call.
	sp.seedStream("abort/samecall.txt", 50<<20, func() io.Reader {
		return &simultaneousNewlineErrReader{}
	})

	e, results := newStreamCloudSession(t, sp)

	cases := []struct {
		name string
		args map[string]any
	}{
		{"unranged small 100B+ErrUnexpectedEOF", args("file_path", resourceuri.FormatSpace("abort/small.txt"))},
		{"ranged small 100B+ErrUnexpectedEOF", args("file_path", resourceuri.FormatSpace("abort/small.txt"), "offset", 1, "limit", 5)},
		{"unranged large 100B+ErrUnexpectedEOF", args("file_path", resourceuri.FormatSpace("abort/large.txt"))},
		{"ranged large 100B+ErrUnexpectedEOF", args("file_path", resourceuri.FormatSpace("abort/large.txt"), "offset", 1, "limit", 5)},
		{"ranged midstream 600B+ErrUnexpectedEOF", args("file_path", resourceuri.FormatSpace("abort/midstream.txt"), "offset", 1, "limit", 5)},
		{"same-call newline and ErrUnexpectedEOF with limit=1", args("file_path", resourceuri.FormatSpace("abort/samecall.txt"), "offset", 1, "limit", 1)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			o := execStreamCloud(t, e, results, false, app.ToolReadFile, tc.args)
			if !o.IsError {
				t.Fatalf("expected error on truncated stream, got %q", text(o))
			}
			if !strings.Contains(text(o), io.ErrUnexpectedEOF.Error()) {
				t.Fatalf("expected io.ErrUnexpectedEOF in error, got %q", text(o))
			}
			if o.File != nil {
				t.Fatalf("failed Read returned non-nil FileState: %+v", o.File)
			}
			// A repeat of the same Read must fail again rather than returning RepeatReadText.
			rep := execStreamCloud(t, e, results, false, app.ToolReadFile, tc.args)
			if !rep.IsError || strings.Contains(text(rep), domain.RepeatReadText) {
				t.Fatalf("repeat after failed Read returned %q (IsError=%v), want error", text(rep), rep.IsError)
			}
		})
	}
}

func TestCloudRangedReadSmallFilePopulatesSawForEditDiff(t *testing.T) {
	t.Parallel()
	sp := newStreamCloudSpace()
	sp.seed("notes/small.txt", "first\nsecond\nthird\n")
	e, results := newStreamCloudSession(t, sp)
	p := resourceuri.FormatSpace("notes/small.txt")

	// Ranged Read on a <= DiffInputLimit cloud file must populate f.saw.
	rd := execStreamCloud(t, e, results, false, app.ToolReadFile, args("file_path", p, "offset", 1, "limit", 1))
	wantExact(t, rd, false, "1\tfirst")
	if rd.File == nil || rd.File.ReadOffset != 1 || rd.File.ReadLimit != 1 {
		t.Fatalf("unexpected FileState: %+v", rd.File)
	}

	// External modification changes line 2.
	sp.seed("notes/small.txt", "first\nCHANGED\nthird\n")

	// Edit on line 1 must report the external change diff notice (not silently omit it).
	ed := execStreamCloud(t, e, results, false, app.ToolEditFile, args(
		"file_path", p,
		"old_string", "first",
		"new_string", "FIRST",
	))
	if ed.IsError {
		t.Fatalf("Edit failed: %s", text(ed))
	}
	for _, want := range []string{
		"has been updated successfully",
		"changed on disk",
		"-second",
		"+CHANGED",
	} {
		if !strings.Contains(text(ed), want) {
			t.Fatalf("Edit output missing %q:\n%s", want, text(ed))
		}
	}
	if got, _ := sp.contentOf("notes/small.txt"); got != "FIRST\nCHANGED\nthird\n" {
		t.Fatalf("final content = %q", got)
	}
}

func TestCloudReadBinarySniff512Boundary(t *testing.T) {
	t.Parallel()
	sp := newStreamCloudSpace()
	// NUL at byte 511 -> binary error even for ranged read.
	b511 := strings.Repeat("a", 511) + "\x00tail\n"
	sp.seedStream("bin/at511.dat", int64(len(b511)), func() io.Reader { return strings.NewReader(b511) })
	// NUL at byte 512 on a >256KiB stream -> not binary, streams as text.
	const bigSize = 256<<10 + 1024
	sp.seedStream("bin/at512.dat", bigSize, func() io.Reader {
		head := strings.Repeat("a", 512) + "\x00tail\n"
		return io.MultiReader(strings.NewReader(head), &repeatByteReader{pattern: []byte("ok\n"), total: bigSize - int64(len(head))})
	})

	e, results := newStreamCloudSession(t, sp)

	p511 := resourceuri.FormatSpace("bin/at511.dat")
	o511 := execStreamCloud(t, e, results, false, app.ToolReadFile, args("file_path", p511, "offset", 1, "limit", 5))
	wantExact(t, o511, true, errText(domain.ReadBinaryError(p511).Error()))

	p512 := resourceuri.FormatSpace("bin/at512.dat")
	o512 := execStreamCloud(t, e, results, false, app.ToolReadFile, args("file_path", p512, "offset", 1, "limit", 1))
	wantExact(t, o512, false, "1\t"+strings.Repeat("a", 512)+"\x00tail")
}
