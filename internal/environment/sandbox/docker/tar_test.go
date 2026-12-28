package docker

// Tests for streaming tar reads out of a container: regular files only,
// inside the root, bounded entry scans, exact slice capture and full-file
// version hashing.

import (
	"archive/tar"
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/environment/sandbox/posix"
	"github.com/mochyai/mochy/internal/execenv"
)

type tarItem struct {
	hdr  tar.Header
	data string
}

func buildTar(t *testing.T, entries ...tarItem) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range entries {
		h := e.hdr
		if h.Typeflag == tar.TypeReg {
			h.Size, h.Mode = int64(len(e.data)), 0o644
		}
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(e.data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf
}

func reg(name, data string) tarItem {
	return tarItem{hdr: tar.Header{Name: name, Typeflag: tar.TypeReg}, data: data}
}

func TestReadTarFile_PathTraversal(t *testing.T) {
	items := []tarItem{
		reg("../etc/passwd", "evil"),
		reg("a/../../x", "evil"),
		reg("safe.txt", "good"),
		reg("/abs.txt", "abs"),
	}
	data, v, found, err := readTarFile(buildTar(t, items...), "safe.txt", 0, 1<<20, true, -1)
	if err != nil || !found || string(data) != "good" || v != posix.VersionOf([]byte("good")) {
		t.Fatalf("safe.txt: data=%q v=%q found=%v err=%v", data, v, found, err)
	}
	data, v, found, err = readTarFile(buildTar(t, items...), "abs.txt", 0, 1<<20, true, -1)
	if err != nil || !found || string(data) != "abs" || v != posix.VersionOf([]byte("abs")) {
		t.Fatalf("abs.txt: data=%q v=%q found=%v err=%v", data, v, found, err)
	}
	// An archive with only unsafe paths yields no regular file, both with a
	// specific wantName and with wantName == "" (which exercises isSafePath
	// directly rather than name matching).
	unsafeOnly := buildTar(t, reg("../etc/passwd", "evil"), reg("a/../../x", "evil")).Bytes()
	_, _, found, err = readTarFile(bytes.NewReader(unsafeOnly), "passwd", 0, 1<<20, true, -1)
	if err != nil || found {
		t.Fatalf("unsafe-only tar wantName=passwd: found=%v err=%v, want false, nil", found, err)
	}
	for _, needHash := range []bool{true, false} {
		_, _, found, err = readTarFile(bytes.NewReader(unsafeOnly), "", 0, 1<<20, needHash, -1)
		if err != nil || found {
			t.Fatalf("unsafe-only tar wantName=\"\" needHash=%v: found=%v err=%v, want false, nil", needHash, found, err)
		}
	}
	// With wantName == "" and early-stop (needHash == false), leading unsafe
	// entries must be skipped so the first safe entry is returned.
	data, _, found, err = readTarFile(buildTar(t, items...), "", 0, 1<<20, false, -1)
	if err != nil || !found || string(data) != "good" {
		t.Fatalf("leading unsafe tar wantName=\"\" noHash: data=%q found=%v err=%v, want good", data, found, err)
	}
}

func TestReadTarFile_SkipsSymlinks(t *testing.T) {
	buf := buildTar(t,
		tarItem{hdr: tar.Header{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}},
		tarItem{hdr: tar.Header{Name: "hard", Typeflag: tar.TypeLink, Linkname: "real.txt"}},
		tarItem{hdr: tar.Header{Name: "dir/", Typeflag: tar.TypeDir, Mode: 0o755}},
		reg("real.txt", "ok"))
	data, v, found, err := readTarFile(buf, "real.txt", 0, 1<<20, true, -1)
	if err != nil || !found || string(data) != "ok" || v != posix.VersionOf([]byte("ok")) {
		t.Fatalf("real.txt: data=%q v=%q found=%v err=%v", data, v, found, err)
	}
	// Non-regular entries only (symlink, hardlink, directory): never matched.
	nonReg := buildTar(t,
		tarItem{hdr: tar.Header{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}},
		tarItem{hdr: tar.Header{Name: "hard", Typeflag: tar.TypeLink, Linkname: "real.txt"}},
		tarItem{hdr: tar.Header{Name: "dir/", Typeflag: tar.TypeDir, Mode: 0o755}}).Bytes()
	for _, want := range []string{"link", "hard", ""} {
		if _, _, found, err := readTarFile(bytes.NewReader(nonReg), want, 0, 1<<20, true, -1); err != nil || found {
			t.Fatalf("non-regular tar want=%q: found=%v err=%v, want false, nil", want, found, err)
		}
	}
}

func TestReadTarFile_ExactMatchAndDuplicates(t *testing.T) {
	// Unmatched wantName returns found=false without falling back to another entry.
	other := buildTar(t, reg("other.txt", "wrong"), reg("dir/child.txt", "child"))
	if data, v, found, err := readTarFile(other, "target.txt", 0, 1<<20, true, -1); err != nil || found || len(data) != 0 || v != "" {
		t.Fatalf("unmatched wantName: data=%q v=%q found=%v err=%v, want empty false nil", data, v, found, err)
	}

	// Duplicate matching entries overwrite with the latest entry.
	dups := buildTar(t, reg("dup.txt", "first"), reg("other.txt", "skip"), reg("dup.txt", "second"))
	data, v, found, err := readTarFile(dups, "dup.txt", 0, 1<<20, true, -1)
	if err != nil || !found || string(data) != "second" || v != posix.VersionOf([]byte("second")) {
		t.Fatalf("duplicate wantName: data=%q v=%q found=%v err=%v", data, v, found, err)
	}

	// Empty wantName takes the last safe regular file.
	last := buildTar(t, reg("first.txt", "one"), reg("second.txt", "two"), reg("../escape.txt", "bad"))
	data, v, found, err = readTarFile(last, "", 0, 1<<20, true, -1)
	if err != nil || !found || string(data) != "two" || v != posix.VersionOf([]byte("two")) {
		t.Fatalf("empty wantName: data=%q v=%q found=%v err=%v", data, v, found, err)
	}
}

func TestReadTarFile_TooManyEntries(t *testing.T) {
	entries := make([]tarItem, 0, maxTarEntries+1)
	for i := range maxTarEntries {
		entries = append(entries, reg(fmt.Sprintf("f%d", i), ""))
	}
	if _, _, found, err := readTarFile(buildTar(t, entries...), "f0", 0, 1<<20, true, -1); err != nil || !found {
		t.Fatalf("at the limit matching f0: found=%v err=%v", found, err)
	}
	if _, _, found, err := readTarFile(buildTar(t, entries...), "missing", 0, 1<<20, true, -1); err != nil || found {
		t.Fatalf("at the limit missing: found=%v err=%v, want false nil", found, err)
	}
	entries = append(entries, reg("one-more", ""))
	// Even when the matching entry is first, exceeding maxTarEntries later fails.
	if _, _, _, err := readTarFile(buildTar(t, entries...), "f0", 0, 1<<20, true, -1); err == nil || !strings.Contains(err.Error(), "more than") {
		t.Fatalf("over limit after match: err = %v, want the entry limit", err)
	}
	if _, _, _, err := readTarFile(buildTar(t, entries...), "missing", 0, 1<<20, true, -1); err == nil || !strings.Contains(err.Error(), "more than") {
		t.Fatalf("over limit missing: err = %v, want the entry limit", err)
	}
}

func TestReadTarFile_EmptyAndCorrupt(t *testing.T) {
	if _, _, found, err := readTarFile(buildTar(t), "a.txt", 0, 1<<20, true, -1); err != nil || found {
		t.Fatalf("empty tar: found=%v err=%v", found, err)
	}
	if _, _, _, err := readTarFile(strings.NewReader("not a tar"), "a.txt", 0, 1<<20, true, -1); err == nil {
		t.Fatal("a broken archive succeeded")
	}
	// Truncated entry data must fail rather than return a partial hash.
	var trunc bytes.Buffer
	tw := tar.NewWriter(&trunc)
	if err := tw.WriteHeader(&tar.Header{Name: "cut.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: 100}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte("short")); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := readTarFile(&trunc, "cut.txt", 0, 100, true, -1); err == nil {
		t.Fatal("truncated tar entry succeeded")
	}
	// Trailing corrupt tar header after a matching entry must fail.
	var trailing bytes.Buffer
	tw2 := tar.NewWriter(&trailing)
	if err := tw2.WriteHeader(&tar.Header{Name: "good.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: 4}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw2.Write([]byte("good")); err != nil {
		t.Fatal(err)
	}
	if err := tw2.Flush(); err != nil {
		t.Fatal(err)
	}
	trailing.Write(bytes.Repeat([]byte("X"), 512))
	if _, _, _, err := readTarFile(&trailing, "good.txt", 0, 100, true, -1); err == nil {
		t.Fatal("tar with trailing corrupt header after match succeeded")
	}
}

func TestReadTarFile_SliceAndVersion(t *testing.T) {
	body := "0123456789abcdefghijklmnopqrstuvwxyz"
	wantVer := posix.VersionOf([]byte(body))
	cases := []struct {
		name string
		off  int64
		max  int64
		want string
	}{
		{"stat mode", 0, 0, ""},
		{"full from 0", 0, 100, body},
		{"prefix", 0, 10, body[:10]},
		{"middle", 10, 8, body[10:18]},
		{"tail capped", 30, 100, body[30:]},
		{"exact end", int64(len(body)), 10, ""},
		{"past end", int64(len(body)) + 50, 10, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data, v, found, err := readTarFile(buildTar(t, reg("f.txt", body)), "f.txt", tc.off, tc.max, true, -1)
			if err != nil || !found {
				t.Fatalf("readTarFile: found=%v err=%v", found, err)
			}
			if string(data) != tc.want {
				t.Fatalf("data = %q, want %q", data, tc.want)
			}
			if v != wantVer {
				t.Fatalf("version = %q, want %q", v, wantVer)
			}
		})
	}
}

type byteCountReader struct {
	r io.Reader
	n int64
}

func (c *byteCountReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

func TestReadTarFile_EarlyStopNoHash(t *testing.T) {
	body := "0123456789abcdefghijklmnopqrstuvwxyz"
	for _, tc := range []struct {
		name string
		off  int64
		max  int64
		want string
	}{
		{"zero max", 0, 0, ""},
		{"full from 0", 0, 100, body},
		{"prefix", 0, 10, body[:10]},
		{"middle", 10, 8, body[10:18]},
		{"tail capped", 30, 100, body[30:]},
		{"exact end", int64(len(body)), 10, ""},
		{"past end", int64(len(body)) + 50, 10, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, v, found, err := readTarFile(buildTar(t, reg("f.txt", body)), "f.txt", tc.off, tc.max, false, int64(len(body)))
			if err != nil || !found {
				t.Fatalf("readTarFile(noHash): found=%v err=%v", found, err)
			}
			if string(data) != tc.want || v != "" {
				t.Fatalf("data=%q v=%q, want %q empty", data, v, tc.want)
			}
		})
	}

	// Mismatched expectedSize fails with ErrVersionConflict even when off >= hdr.Size.
	if _, _, _, err := readTarFile(buildTar(t, reg("f.txt", body)), "f.txt", int64(len(body))+10, 16, false, int64(len(body))+100); !errors.Is(err, execenv.ErrVersionConflict) {
		t.Fatalf("expectedSize mismatch err = %v, want ErrVersionConflict", err)
	}

	// Skips unsafe paths and non-regular entries before finding wantName.
	items := []tarItem{
		reg("../escape.txt", "bad"),
		{hdr: tar.Header{Name: "target.txt", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}},
		{hdr: tar.Header{Name: "target.txt", Typeflag: tar.TypeLink, Linkname: "real.txt"}},
		{hdr: tar.Header{Name: "dir/", Typeflag: tar.TypeDir, Mode: 0o755}},
		reg("other.txt", "wrong"),
		reg("target.txt", "good-payload"),
	}
	data, v, found, err := readTarFile(buildTar(t, items...), "target.txt", 5, 7, false, int64(len("good-payload")))
	if err != nil || !found || string(data) != "payload" || v != "" {
		t.Fatalf("skip non-reg/unsafe: data=%q v=%q found=%v err=%v", data, v, found, err)
	}

	// Enforces maxTarEntries when scanning ahead of the target.
	tooMany := make([]tarItem, 0, maxTarEntries+1)
	for i := range maxTarEntries {
		tooMany = append(tooMany, reg(fmt.Sprintf("f%d", i), ""))
	}
	tooMany = append(tooMany, reg("target.txt", "late"))
	if _, _, _, err := readTarFile(buildTar(t, tooMany...), "target.txt", 0, 10, false, 4); err == nil || !strings.Contains(err.Error(), "more than") {
		t.Fatalf("over limit before match: err = %v, want entry limit", err)
	}

	// Truncated entry within requested slice still fails.
	var trunc bytes.Buffer
	tw := tar.NewWriter(&trunc)
	if err := tw.WriteHeader(&tar.Header{Name: "cut.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: 100}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte("short")); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := readTarFile(bytes.NewReader(trunc.Bytes()), "cut.txt", 0, 10, false, 100); err == nil {
		t.Fatal("truncated capture succeeded")
	}
	if _, _, _, err := readTarFile(bytes.NewReader(trunc.Bytes()), "cut.txt", 10, 5, false, 100); err == nil {
		t.Fatal("truncated skip succeeded")
	}

	// Early-stop on a 513 MiB synthetic tar: reading 128 KiB from offset 0
	// reads well under 256 KiB from the underlying stream.
	const bigSize int64 = 513 << 20
	var pattern [32 << 10]byte
	for i := range pattern {
		pattern[i] = byte(i*13 + 7)
	}
	wantHead := bytes.Repeat(pattern[:], 4) // 128 KiB
	src := newStreamTar(t, "big.bin", pattern[:], bigSize)
	defer src.Close()
	cr := &byteCountReader{r: src}
	got, v, found, err := readTarFile(cr, "big.bin", 0, 128<<10, false, bigSize)
	if err != nil || !found || v != "" {
		t.Fatalf("513 MiB early-stop: found=%v v=%q err=%v", found, v, err)
	}
	if !bytes.Equal(got, wantHead) {
		t.Fatalf("513 MiB head mismatch: got %d bytes", len(got))
	}
	if cr.n >= 256<<10 {
		t.Fatalf("early-stop read %d bytes from 513 MiB stream, want < %d", cr.n, 256<<10)
	}
}

func TestIsSafePath(t *testing.T) {
	for p, safe := range map[string]bool{"a.txt": true, "a/b": true, "..": false, "../a": false, "..a": true} {
		if got := isSafePath(normalizePath(p)); got != safe {
			t.Errorf("isSafePath(%q) = %v, want %v", p, got, safe)
		}
	}
}

// Streaming walk writers: NUL-separated sizes/mtimes and sums matched by path,
// names with spaces or newlines kept, bad records skipped, trailing partial
// record dropped on truncation, regex filtering discards huge unmatched output
// without tripping MaxBytes, and MaxMatches stops with errStopStream.
func TestWalkStreamWriters(t *testing.T) {
	sum := strings.Repeat("ab", 32)
	statRaw := []byte("3 1700000001 ./a.txt\x00" +
		"5 1700000002 ./d/b c\n.md\x00" +
		"6 1700000004 ./ lead.txt\x00" +
		"nope\x00" +
		"7 1700000003 ./unhashed\x00" +
		"9 1700000005 ./partial_no_nul")
	w := posix.NewWalkCollector(nil, 0, 0)
	// Feed in small chunks to exercise cross-chunk NUL reassembly.
	for i := 0; i < len(statRaw); i += 7 {
		if _, err := w.Write(statRaw[i:min(i+7, len(statRaw))]); err != nil {
			t.Fatalf("WalkCollector.Write: %v", err)
		}
	}
	res := w.Finish(false)
	if res.Truncated || len(res.Entries) != 4 {
		t.Fatalf("entries = %+v truncated=%v", res.Entries, res.Truncated)
	}
	hashRaw := []byte(sum + "  ./a.txt\x00" + // sha256sum -z double-space format
		`\` + sum + " ./d/b c\n.md\x00" + // escaped backslash prefix from GNU sha256sum
		sum + "  ./ lead.txt\x00" + // leading space in filename preserved
		"short\x00")
	hw := posix.NewHashCollector(res.Entries)
	for i := 0; i < len(hashRaw); i += 11 {
		if _, err := hw.Write(hashRaw[i:min(i+11, len(hashRaw))]); err != nil {
			t.Fatalf("HashCollector.Write: %v", err)
		}
	}
	got := res.Entries
	byRel := map[string]execenv.WalkEntry{}
	for _, e := range got {
		byRel[e.Rel] = e
	}
	if byRel["a.txt"].Size != 3 || byRel["a.txt"].ModTime.Unix() != 1700000001 || len(byRel["a.txt"].SHA256) != 32 ||
		byRel["d/b c\n.md"].Size != 5 || len(byRel["d/b c\n.md"].SHA256) != 32 ||
		byRel[" lead.txt"].Size != 6 || len(byRel[" lead.txt"].SHA256) != 32 ||
		byRel["unhashed"].Size != 7 || byRel["unhashed"].SHA256 != nil {
		t.Fatalf("stream walk = %+v", got)
	}

	// Filtering happens before MaxBytes: 1 MiB of unmatched noise + 1 match under
	// a tiny MaxBytes succeeds without truncating.
	matchers, err := execenv.CompileWalkRegex([]string{`\.go$`})
	if err != nil {
		t.Fatal(err)
	}
	fw := posix.NewWalkCollector(matchers, 0, 1024)
	noise := []byte("1 1700000000 ./node_modules/pkg/very_long_unmatched_file_name_0123456789.js\x00")
	for range 20_000 {
		if _, err := fw.Write(noise); err != nil {
			t.Fatalf("unmatched noise failed: %v", err)
		}
	}
	if _, err := fw.Write([]byte("42 1700000009 ./cmd/main.go\x00")); err != nil {
		t.Fatalf("matched entry failed: %v", err)
	}
	fres := fw.Finish(false)
	if fres.Truncated || len(fres.Entries) != 1 || fres.Entries[0].Rel != "cmd/main.go" {
		t.Fatalf("filtered stream = %+v truncated=%v", fres.Entries, fres.Truncated)
	}

	// MaxMatches stops with posix.ErrStopStream once exceeded.
	cw := posix.NewWalkCollector(nil, 1, 0)
	_, err = cw.Write([]byte("1 1 ./a.txt\x002 1 ./b.txt\x00"))
	cres := cw.Finish(false)
	if !errors.Is(err, posix.ErrStopStream) || !cres.Truncated || len(cres.Entries) != 1 || cres.Entries[0].Rel != "a.txt" {
		t.Fatalf("capped stream = %+v truncated=%v err=%v", cres.Entries, cres.Truncated, err)
	}
}
