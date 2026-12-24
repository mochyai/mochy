//go:build darwin || linux

package app_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/tools/app"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// Ports of TestReadFile_BOMStripping and TestReadFile_CRLFNormalization:
// BOM, CRLF and CR are gone before numbering, rows are "{n}\t{line}".
func TestReadNormalizesText(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, content, want string }{
		{"bom", "\xEF\xBB\xBFhello\nworld\n", "1\thello\n2\tworld"},
		{"crlf", "one\r\ntwo\r\n", "1\tone\n2\ttwo"},
		{"cr", "one\rtwo", "1\tone\n2\ttwo"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSession(t)
			s.put(t, "f.txt", tc.content)
			if got := text(s.call(t, app.ToolReadFile, args("file_path", "f.txt"))); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// A CRLF file read as LF can be edited across lines and stays CRLF.
func TestReadCRLFThenEditAcrossLines(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	s.put(t, "f.txt", "aaa\r\nbbb\r\nccc\r\n")
	s.call(t, app.ToolReadFile, args("file_path", "f.txt"))
	wantText(t, s.call(t, app.ToolEditFile, args("file_path", "f.txt", "old_string", "aaa\nbbb", "new_string", "x\ny")), false, "updated")
	if got := s.content(t, "f.txt"); got != "x\r\ny\r\nccc\r\n" {
		t.Fatalf("got %q", got)
	}
}

// Ports of TestReadFile_BinaryDetection and TestReadFile_ClaudeCodeWording:
// binary and UTF-16 files point to a shell, with the extension when there
// is one.
func TestReadBinaryWording(t *testing.T) {
	t.Parallel()
	const tail = " file. Use a skill for this file type if one is available, or a shell command or script that can read the format."
	for _, tc := range []struct{ name, file, content, want string }{
		{"nul", "a.dat", "x\x00y", errText("This tool cannot read binary files. The file appears to be a binary .dat" + tail)},
		{"no extension", "noext", "x\x00y", errText("This tool cannot read binary files. The file appears to be a binary" + tail)},
		{"utf-16", "u.txt", "\xFF\xFEa\x00", errText("This tool cannot read binary files. The file appears to be a binary .txt" + tail)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSession(t)
			s.put(t, tc.file, tc.content)
			o := s.call(t, app.ToolReadFile, args("file_path", tc.file))
			if !o.IsError || text(o) != tc.want || o.File != nil {
				t.Fatalf("got %q (IsError %v, File %v)", text(o), o.IsError, o.File)
			}
		})
	}
}

// Any Read (unranged or ranged) whose output exceeds 120 KiB truncates cleanly
// on whole lines with the unified continuation banner, marks Truncated=true,
// and blocks Write; a range that fits returns uncut.
func TestReadSizeLimits(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	row := strings.Repeat("y", 199)
	s.put(t, "f", strings.Repeat(row+"\n", 2000)) // 400KB; rendered "{n}\t{line}\n" fits 602 lines from 1
	for _, tc := range []struct {
		name       string
		args       map[string]any
		wantBanner string
	}{
		{"whole", args("file_path", "f"), "\n[Truncated: PARTIAL view — f (showing lines 1-602). Do NOT answer from this page alone if the answer may be further in the file. Call Read with offset=603 to continue.]"},
		{"offset only", args("file_path", "f", "offset", 2), "\n[Truncated: PARTIAL view — f (showing lines 2-603). Do NOT answer from this page alone if the answer may be further in the file. Call Read with offset=604 to continue.]"},
		{"range over cap", args("file_path", "f", "limit", 1000), "\n[Truncated: PARTIAL view — f (showing lines 1-602). Do NOT answer from this page alone if the answer may be further in the file. Call Read with offset=603 to continue.]"},
		{"offset range over cap", args("file_path", "f", "offset", 500, "limit", 700), "\n[Truncated: PARTIAL view — f (showing lines 500-1100). Do NOT answer from this page alone if the answer may be further in the file. Call Read with offset=1101 to continue.]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := s.call(t, app.ToolReadFile, tc.args)
			if o.IsError || !strings.HasSuffix(text(o), tc.wantBanner) || o.File == nil || !o.File.Truncated {
				t.Fatalf("got tail=%q (IsError %v, File %+v)", text(o)[max(0, len(text(o))-220):], o.IsError, o.File)
			}
		})
	}
	wantText(t, s.call(t, app.ToolWriteFile, args("file_path", "f", "content", "z\n")), true, "was cut short")

	o := s.call(t, app.ToolReadFile, args("file_path", "f", "limit", 500))
	if o.IsError || strings.Count(text(o), "\n") != 499 || strings.Contains(text(o), "Truncated") || o.File == nil || o.File.Truncated {
		t.Fatalf("a fitting range is returned uncut without a banner: rows=%d file=%+v", strings.Count(text(o), "\n")+1, o.File)
	}
}

// A Read cut at 120KB appends the unified continuation banner, does not back
// Write, and following offset=N+1 pages through to the end.
func TestReadPagesFollowHints(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	row := strings.Repeat("y", 199)
	s.put(t, "g", strings.Repeat("s\n", 200)+strings.Repeat(row+"\n", 1000)) // about 200KB
	o := s.call(t, app.ToolReadFile, args("file_path", "g"))
	const banner = "\n[Truncated: PARTIAL view — g (showing lines 1-797). Do NOT answer from this page alone if the answer may be further in the file. Call Read with offset=798 to continue.]"
	if o.IsError || !strings.HasSuffix(text(o), banner) || o.File == nil || !o.File.Truncated || o.Spill != nil {
		t.Fatalf("got %q... (File %+v)", text(o)[max(0, len(text(o))-220):], o.File)
	}
	wantText(t, s.call(t, app.ToolWriteFile, args("file_path", "g", "content", "t\n")), true, "was cut short")
	next := s.call(t, app.ToolReadFile, args("file_path", "g", "offset", 798))
	if next.IsError || !strings.HasPrefix(text(next), "798\t"+row) || !strings.HasSuffix(text(next), "1200\t"+row) ||
		strings.Contains(text(next), "Truncated") || next.File == nil || next.File.Truncated {
		t.Fatalf("next page: head=%.80q file=%+v", text(next), next.File)
	}
}

// A single line over 120KB cannot be read by any range.
func TestReadLineOverCap(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	s.put(t, "h", strings.Repeat("w", 130_000)+"\n")
	for _, a := range []map[string]any{args("file_path", "h"), args("file_path", "h", "limit", 1)} {
		wantText(t, s.call(t, app.ToolReadFile, a), true, "no limit will fit it: search for specific content instead")
	}
}

// Wording for an empty file, an offset past the end, a missing file (with a
// similar name), a directory, a line over 120KB, and scanning past 16MB.
func TestReadOldWording(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	s.put(t, "empty.txt", "")
	s.put(t, "four.txt", "a\nb\nc\nd\n")
	s.put(t, "src/main.go", "package main\n")
	s.put(t, "huge.log", strings.Repeat("z", 16<<20+1))
	cwd := s.path(t, ".")
	for _, tc := range []struct {
		name    string
		args    map[string]any
		isError bool
		want    string
	}{
		{"empty", args("file_path", "empty.txt"), false, "Warning: the file exists but the contents are empty."},
		{"past end", args("file_path", "four.txt", "offset", 9), false,
			"Warning: the file exists but is shorter than the provided offset (9). The file has 4 lines."},
		{"offset 0 is 1", args("file_path", "four.txt", "offset", 0, "limit", 2), false, "1\ta\n2\tb"},
		{"missing", args("file_path", "nope.txt"), true, errText("File does not exist. Note: your current working directory is " + cwd + ".")},
		{"similar", args("file_path", "src/main.ts"), true,
			errText("File does not exist. Note: your current working directory is " + cwd + ". Did you mean src/main.go?")},
		{"directory", args("file_path", "src"), true, errText("src is a directory, not a file. Use exec_command with ls to list directory contents")},
		{"huge single line", args("file_path", "huge.log", "limit", 1), true, errText(domain.ErrLineTooLarge.Error())},
		{"scan cap", args("file_path", "huge.log", "offset", 2, "limit", 1), true, errText(domain.ScanLimitError(domain.MaxFileBytes, 2).Error())},
		{"negative offset", args("file_path", "four.txt", "offset", -1), true, errText("offset must not be negative")},
		{"zero limit", args("file_path", "four.txt", "limit", 0), true, errText("limit must be at least 1")},
		{"no path", args(), true, errText("file_path is required")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := s.call(t, app.ToolReadFile, tc.args)
			if o.IsError != tc.isError || text(o) != tc.want {
				t.Fatalf("got %q (IsError %v), want %q", text(o), o.IsError, tc.want)
			}
		})
	}
}

type statOverrideWorld struct {
	execenv.World
	info  execenv.Info
	reads *atomic.Int32
}

func (w statOverrideWorld) FS() execenv.FS {
	return statOverrideFS{FS: w.World.FS(), info: w.info, reads: w.reads}
}

type statOverrideFS struct {
	execenv.FS
	info  execenv.Info
	reads *atomic.Int32
}

func (f statOverrideFS) Stat(context.Context, execenv.Target) (execenv.Info, error) {
	return f.info, nil
}

func (f statOverrideFS) Read(context.Context, execenv.Target, int64, int64) ([]byte, execenv.Version, error) {
	f.reads.Add(1)
	return nil, "", errors.New("unexpected fs.Read call")
}

// A World image whose Stat reports >16 MiB fails immediately at Stat with
// FileTooLargeError without invoking fs.Read.
func TestReadWorldImageOver16MiBRefusesAtStatWithoutRead(t *testing.T) {
	t.Parallel()
	const size513MiB int64 = 513 << 20
	s := newSession(t)
	var reads atomic.Int32
	s.world = statOverrideWorld{
		World: s.world,
		info:  execenv.Info{Name: "huge.png", Size: size513MiB, Mode: 0o644, Version: "v1"},
		reads: &reads,
	}
	for _, a := range []map[string]any{
		args("file_path", "huge.png"),
		args("file_path", "huge.png", "offset", 1, "limit", 10),
	} {
		o := s.call(t, app.ToolReadFile, a)
		wantExact(t, o, true, errText(domain.FileTooLargeError(size513MiB).Error()))
		if o.File != nil {
			t.Fatalf("FileTooLargeError returned FileState: %+v", o.File)
		}
	}
	if reads.Load() != 0 {
		t.Fatalf("fs.Read called %d times, want 0", reads.Load())
	}
}

type syntheticWorld struct {
	execenv.World
	fs *syntheticWorldFS
}

func (w syntheticWorld) FS() execenv.FS { return w.fs }

type syntheticWorldFS struct {
	execenv.FS
	size    int64
	version execenv.Version
	rowLen  int64
	reads   atomic.Int32
	bytes   atomic.Int64
}

func (f *syntheticWorldFS) Stat(context.Context, execenv.Target) (execenv.Info, error) {
	return execenv.Info{Name: "big.csv", Size: f.size, Mode: 0o644, Version: f.version}, nil
}

func (f *syntheticWorldFS) Read(_ context.Context, _ execenv.Target, off, want int64) ([]byte, execenv.Version, error) {
	f.reads.Add(1)
	if off >= f.size {
		return nil, f.version, nil
	}
	n := min(want, f.size-off)
	out := make([]byte, 0, n)
	for pos := off; pos < off+n; {
		rowNum := pos/f.rowLen + 1
		rowOff := pos % f.rowLen
		row := fmt.Sprintf("id_%07d,val_a,val_b,val_c,val_d,0123456789\n", rowNum)
		take := min(int64(len(row))-rowOff, off+n-pos)
		out = append(out, row[rowOff:rowOff+take]...)
		pos += take
	}
	f.bytes.Add(int64(len(out)))
	return out, f.version, nil
}

// World Read streams 50 MB text files via execenv.NewReader with bounded I/O,
// returns state=nil above MaxFileBytes so Edit/Write are not authorized, and
// enforces the unified 16 MiB scan cap on deep offsets.
func TestReadWorld50MBStreamAndWitnessDecoupling(t *testing.T) {
	t.Parallel()
	const fiftyMB int64 = 50 << 20
	const rowLen int64 = 46 // len("id_0000001,val_a,val_b,val_c,val_d,0123456789\n")
	s := newSession(t)
	sfs := &syntheticWorldFS{FS: s.world.FS(), size: fiftyMB, version: "m:50mb:1", rowLen: rowLen}
	s.world = syntheticWorld{World: s.world, fs: sfs}

	// Ranged head Read reads only one initial 128 KiB chunk and returns state=nil.
	o1 := s.call(t, app.ToolReadFile, args("file_path", "big.csv", "offset", 1, "limit", 100))
	if o1.IsError {
		t.Fatalf("ranged 50MB World Read failed: %s", text(o1))
	}
	if !strings.HasPrefix(text(o1), "1\tid_0000001,") || !strings.HasSuffix(text(o1), "100\tid_0000100,val_a,val_b,val_c,val_d,0123456789") {
		t.Fatalf("unexpected 100-line output: %q", text(o1)[:min(120, len(text(o1)))])
	}
	if o1.File != nil {
		t.Fatalf(">16MiB World Read must return FileState=nil, got %+v", o1.File)
	}
	if sfs.reads.Load() != 1 || sfs.bytes.Load() > 128<<10 {
		t.Fatalf("ranged head Read did %d reads / %d bytes, want 1 read / <= 128KiB", sfs.reads.Load(), sfs.bytes.Load())
	}

	// Unranged Read also streams cleanly, truncating at 120 KiB with state=nil.
	sfs.reads.Store(0)
	sfs.bytes.Store(0)
	o2 := s.call(t, app.ToolReadFile, args("file_path", "big.csv"))
	if o2.IsError || o2.File != nil {
		t.Fatalf("unranged 50MB World Read: err=%v file=%+v", o2.IsError, o2.File)
	}
	const wantBanner = "\n[Truncated: PARTIAL view — big.csv (showing lines 1-2431). Do NOT answer from this page alone if the answer may be further in the file. Call Read with offset=2432 to continue.]"
	if !strings.HasSuffix(text(o2), wantBanner) {
		t.Fatalf("unexpected banner tail: %q", text(o2)[max(0, len(text(o2))-220):])
	}
	if sfs.reads.Load() != 1 || sfs.bytes.Load() > 128<<10 {
		t.Fatalf("unranged head Read did %d reads / %d bytes, want 1 read / <= 128KiB", sfs.reads.Load(), sfs.bytes.Load())
	}

	// Because state=nil was returned for >16 MiB, Write is not authorized.
	wantText(t, s.call(t, app.ToolWriteFile, args("file_path", "big.csv", "content", "oops\n")), true, notRead)

	// Deep offset past 16 MiB hits the unified ScanLimitError.
	const deepLine = int(domain.MaxFileBytes/rowLen) + 100
	oDeep := s.call(t, app.ToolReadFile, args("file_path", "big.csv", "offset", deepLine, "limit", 10))
	wantExact(t, oDeep, true, errText(domain.ScanLimitError(domain.MaxFileBytes, deepLine).Error()))
}

type versionSkewWorldFS struct {
	*syntheticWorldFS
	statSize    int64
	statVersion execenv.Version
}

func (f *versionSkewWorldFS) Stat(context.Context, execenv.Target) (execenv.Info, error) {
	return execenv.Info{Name: "mutating.csv", Size: f.statSize, Mode: 0o644, Version: f.statVersion}, nil
}

// If a World file changes between Stat (2 MiB, v1) and NewReader (20 MiB, v2),
// readWorldFile must not trust info.Size from Stat and readOpened must
// conservatively withhold FileState (no write witness issued).
func TestReadWorldVersionMismatchWithholdsWitness(t *testing.T) {
	t.Parallel()
	const rowLen int64 = 46
	s := newSession(t)
	base := &syntheticWorldFS{FS: s.world.FS(), size: 20 << 20, version: "v2", rowLen: rowLen}
	skew := &versionSkewWorldFS{
		syntheticWorldFS: base,
		statSize:         2 << 20,
		statVersion:      "v1",
	}
	s.world = readCountingWorld{World: s.world, fs: skew}

	o := s.call(t, app.ToolReadFile, args("file_path", "mutating.csv", "offset", 1, "limit", 1))
	wantExact(t, o, false, "1\tid_0000001,val_a,val_b,val_c,val_d,0123456789")
	if o.File != nil {
		t.Fatalf("version-mismatched Read must return FileState=nil, got %+v", o.File)
	}
	wantText(t, s.call(t, app.ToolWriteFile, args("file_path", "mutating.csv", "content", "overwrite\n")), true, notRead)
}

// Repeat Read on a <= 16 MiB World file returns RepeatReadText from Stat
// without invoking fs.Read at all.
func TestReadWorldRepeatReadSkipsBodyRead(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	s.put(t, "small.txt", "alpha\nbeta\n")
	var reads atomic.Int32
	baseFS := s.world.FS()
	s.world = readCountingWorld{World: s.world, fs: readCountingFS{FS: baseFS, reads: &reads}}

	o1 := s.call(t, app.ToolReadFile, args("file_path", "small.txt", "offset", 1, "limit", 1))
	wantExact(t, o1, false, "1\talpha")
	firstReads := reads.Load()
	if firstReads == 0 {
		t.Fatal("first Read did not invoke fs.Read")
	}
	o2 := s.call(t, app.ToolReadFile, args("file_path", "small.txt", "offset", 1, "limit", 1))
	wantExact(t, o2, false, domain.RepeatReadText)
	if reads.Load() != firstReads {
		t.Fatalf("repeat Read invoked fs.Read %d extra times, want 0", reads.Load()-firstReads)
	}
}

type readCountingWorld struct {
	execenv.World
	fs execenv.FS
}

func (w readCountingWorld) FS() execenv.FS { return w.fs }

type readCountingFS struct {
	execenv.FS
	reads *atomic.Int32
}

func (f readCountingFS) Read(ctx context.Context, t execenv.Target, off, max int64) ([]byte, execenv.Version, error) {
	f.reads.Add(1)
	return f.FS.Read(ctx, t, off, max)
}
