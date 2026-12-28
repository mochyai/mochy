package domain

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
)

// chunkedReader delivers at most maxChunk bytes per Read call and counts total
// bytes delivered.
type chunkedReader struct {
	r        io.Reader
	maxChunk int
	read     int64
}

func (c *chunkedReader) Read(p []byte) (int, error) {
	if c.maxChunk > 0 && len(p) > c.maxChunk {
		p = p[:c.maxChunk]
	}
	n, err := c.r.Read(p)
	c.read += int64(n)
	return n, err
}

// repeatStream synthesizes total bytes by repeating pattern without allocating
// total bytes in memory.
type repeatStream struct {
	pattern []byte
	total   int64
	pos     int64
}

func (s *repeatStream) Read(p []byte) (int, error) {
	if s.pos >= s.total {
		return 0, io.EOF
	}
	rem := s.total - s.pos
	if int64(len(p)) > rem {
		p = p[:rem]
	}
	n := 0
	for n < len(p) {
		off := int((s.pos + int64(n)) % int64(len(s.pattern)))
		n += copy(p[n:], s.pattern[off:])
	}
	s.pos += int64(n)
	return n, nil
}

// csvStream synthesizes numbered CSV rows up to at least targetBytes without
// allocating the full file in memory.
type csvStream struct {
	targetBytes int64
	emitted     int64
	row         int
	buf         []byte
}

func (s *csvStream) Read(p []byte) (int, error) {
	if len(s.buf) == 0 {
		if s.emitted >= s.targetBytes {
			return 0, io.EOF
		}
		s.row++
		s.buf = []byte(fmt.Sprintf("row-%07d,alpha,beta,gamma,delta,0123456789\n", s.row))
	}
	n := copy(p, s.buf)
	s.buf = s.buf[n:]
	s.emitted += int64(n)
	return n, nil
}

// errAfterReader yields data, then returns err instead of io.EOF.
type errAfterReader struct {
	r   io.Reader
	err error
}

func (e *errAfterReader) Read(p []byte) (int, error) {
	n, err := e.r.Read(p)
	if errors.Is(err, io.EOF) {
		return n, e.err
	}
	return n, err
}

// scriptedRead returns scripted (data, err) pairs in order, allowing tests to
// deliver bytes and a non-EOF error in the same Read call.
type scriptedRead struct {
	steps []readStep
	idx   int
}

type readStep struct {
	data string
	err  error
}

func (s *scriptedRead) Read(p []byte) (int, error) {
	if s.idx >= len(s.steps) {
		return 0, io.EOF
	}
	st := s.steps[s.idx]
	s.idx++
	n := copy(p, st.data)
	return n, st.err
}

// refReadPage is the in-memory reference oracle for ReadPage on inputs within
// MaxFileBytes.
func refReadPage(raw []byte, display string, offset, limit int) (Page, error) {
	if limit < 0 {
		return Page{}, ErrLimitTooSmall
	}
	if offset < 1 {
		offset = 1
	}
	lines := splitLines(NormalizeText(string(raw)))
	switch {
	case len(lines) == 0:
		return Page{Text: ReadEmptyText, Empty: true, StartLine: offset, NumLines: 0, TotalLines: 0}, nil
	case offset > len(lines):
		return Page{Text: ReadPastEndText(offset, len(lines)), PastEnd: true, StartLine: offset, NumLines: 0, TotalLines: len(lines)}, nil
	}
	want := len(lines) - (offset - 1)
	if limit > 0 {
		want = min(limit, want)
	}
	selected := lines[offset-1 : offset-1+want]
	n, size := 0, 0
	for i, line := range selected {
		if size += linePrefixBytes(offset+i) + len(line) + 1; size > MaxReadContent {
			break
		}
		n++
	}
	if n == 0 {
		return Page{}, ErrLineTooLarge
	}
	var b strings.Builder
	for i, line := range selected[:n] {
		if i > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "%d\t%s", offset+i, line)
	}
	cut := n < len(selected)
	if cut {
		end := offset + n - 1
		fmt.Fprintf(&b, "\n[Truncated: PARTIAL view — %s (showing lines %d-%d). Do NOT answer from this page alone if the answer may be further in the file. Call Read with offset=%d to continue.]",
			display, offset, end, end+1)
	}
	totalLines := 0
	if !cut {
		endsNL := len(raw) > 0 && (raw[len(raw)-1] == '\n' || raw[len(raw)-1] == '\r')
		stoppedAtLimit := limit > 0 && n == limit && (offset-1+n < len(lines) || endsNL)
		if !stoppedAtLimit {
			totalLines = len(lines)
		}
	}
	return Page{Text: b.String(), Cut: cut, StartLine: offset, NumLines: n, TotalLines: totalLines}, nil
}

func TestReadPage50MBCSVHeadAndUnrangedReadTinyBytes(t *testing.T) {
	const fiftyMB = 50 << 20

	t.Run("ranged 100 lines", func(t *testing.T) {
		cr := &chunkedReader{r: &csvStream{targetBytes: fiftyMB}}
		pg, err := ReadPage(cr, "big.csv", 1, 100)
		if err != nil {
			t.Fatalf("ReadPage failed: %v", err)
		}
		if pg.Empty || pg.PastEnd || pg.Cut {
			t.Fatalf("unexpected Page flags: %+v", pg)
		}
		var want strings.Builder
		for i := 1; i <= 100; i++ {
			if i > 1 {
				want.WriteByte('\n')
			}
			fmt.Fprintf(&want, "%d\trow-%07d,alpha,beta,gamma,delta,0123456789", i, i)
		}
		if pg.Text != want.String() {
			t.Fatalf("output mismatch:\ngot prefix:  %q\nwant prefix: %q", pg.Text[:min(120, len(pg.Text))], want.String()[:120])
		}
		if cr.read >= 64<<10 {
			t.Fatalf("read %d bytes from 50MB stream for 100 lines, want < 64KiB", cr.read)
		}
	})

	t.Run("unranged truncates at 120KiB", func(t *testing.T) {
		cr := &chunkedReader{r: &csvStream{targetBytes: fiftyMB}}
		pg, err := ReadPage(cr, "big.csv", 1, 0)
		if err != nil {
			t.Fatalf("ReadPage unranged failed: %v", err)
		}
		if !pg.Cut || pg.Empty || pg.PastEnd {
			t.Fatalf("expected Cut=true, got flags %+v", pg)
		}
		// Rendered rows include "{n}\t" + 45B + "\n": 2431 lines fit in 122880 B.
		wantBanner := "\n[Truncated: PARTIAL view — big.csv (showing lines 1-2431). Do NOT answer from this page alone if the answer may be further in the file. Call Read with offset=2432 to continue.]"
		if !strings.HasSuffix(pg.Text, wantBanner) {
			t.Fatalf("unexpected banner tail: %q", pg.Text[max(0, len(pg.Text)-220):])
		}
		if cr.read > 256<<10 {
			t.Fatalf("unranged 50MB stream read %d bytes, want <= 256KiB", cr.read)
		}
	})
}

func TestReadPageRangedAndUnrangedTruncationAt120KiB(t *testing.T) {
	row := strings.Repeat("y", 199) // 200 bytes per line with newline, plus "{n}\t" prefix
	raw := strings.Repeat(row+"\n", 1000)

	// Counting rendered "{n}\t{line}\n": 602 lines fit from offset 1 or 100.
	for _, tc := range []struct {
		name       string
		offset     int
		limit      int
		wantCut    bool
		wantBanner string
	}{
		{"unranged from 1", 1, 0, true, "\n[Truncated: PARTIAL view — f.txt (showing lines 1-602). Do NOT answer from this page alone if the answer may be further in the file. Call Read with offset=603 to continue.]"},
		{"ranged over 120KiB from 1", 1, 800, true, "\n[Truncated: PARTIAL view — f.txt (showing lines 1-602). Do NOT answer from this page alone if the answer may be further in the file. Call Read with offset=603 to continue.]"},
		{"ranged over 120KiB from 100", 100, 800, true, "\n[Truncated: PARTIAL view — f.txt (showing lines 100-701). Do NOT answer from this page alone if the answer may be further in the file. Call Read with offset=702 to continue.]"},
		{"ranged exact fit", 100, 602, false, ""},
		{"ranged under 120KiB", 100, 50, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pg, err := ReadPage(strings.NewReader(raw), "f.txt", tc.offset, tc.limit)
			if err != nil {
				t.Fatalf("ReadPage failed: %v", err)
			}
			if pg.Cut != tc.wantCut {
				t.Fatalf("Cut=%v, want %v", pg.Cut, tc.wantCut)
			}
			if tc.wantCut && !strings.HasSuffix(pg.Text, tc.wantBanner) {
				t.Fatalf("tail=%q, want suffix %q", pg.Text[max(0, len(pg.Text)-220):], tc.wantBanner)
			}
			if !tc.wantCut && strings.Contains(pg.Text, "[Truncated:") {
				t.Fatalf("unexpected truncation banner in non-cut page")
			}
		})
	}
}

func TestReadPage50MBSingleLineScanCapAndLineCap(t *testing.T) {
	const fiftyMB = 50 << 20

	t.Run("single line before offset hits 16MiB scan cap", func(t *testing.T) {
		cr := &chunkedReader{r: &repeatStream{pattern: []byte("abcdefgh"), total: fiftyMB}}
		_, err := ReadPage(cr, "huge.log", 2, 1)
		if err == nil {
			t.Fatal("expected ScanLimitError, got nil")
		}
		if err.Error() != ScanLimitError(MaxFileBytes, 2).Error() {
			t.Fatalf("got %q, want %q", err.Error(), ScanLimitError(MaxFileBytes, 2).Error())
		}
		if cr.read != MaxFileBytes+1 {
			t.Fatalf("scanned %d bytes, want %d (MaxFileBytes+1)", cr.read, MaxFileBytes+1)
		}
	})

	t.Run("single line at offset aborts at 120KiB with ErrLineTooLarge", func(t *testing.T) {
		for _, limit := range []int{0, 1} {
			cr := &chunkedReader{r: &repeatStream{pattern: []byte("abcdefgh"), total: fiftyMB}}
			_, err := ReadPage(cr, "huge.log", 1, limit)
			if !errors.Is(err, ErrLineTooLarge) {
				t.Fatalf("limit=%d: got err %v, want ErrLineTooLarge", limit, err)
			}
			if cr.read > 256<<10 {
				t.Fatalf("limit=%d: read %d bytes before ErrLineTooLarge, want <= 256KiB", limit, cr.read)
			}
		}
	})
}

func TestReadPageManyEmptyLinesRespectRenderedBudget(t *testing.T) {
	const lines = 200_000
	src := &repeatStream{pattern: []byte{'\n'}, total: lines}
	pg, err := ReadPage(src, "empty.txt", 1, lines)
	if err != nil {
		t.Fatalf("ReadPage failed: %v", err)
	}
	if !pg.Cut {
		t.Fatal("expected Cut=true for 200,000 empty lines")
	}
	const maxAllowed = MaxReadContent + 512 // 120 KiB rendered lines + truncation banner
	if len(pg.Text) > maxAllowed {
		t.Fatalf("rendered output length %d exceeds budget %d", len(pg.Text), maxAllowed)
	}
	const wantBanner = "\n[Truncated: PARTIAL view — empty.txt (showing lines 1-19140). Do NOT answer from this page alone if the answer may be further in the file. Call Read with offset=19141 to continue.]"
	if !strings.HasSuffix(pg.Text, wantBanner) {
		t.Fatalf("unexpected banner tail: %q", pg.Text[max(0, len(pg.Text)-220):])
	}
}

func TestReadPageEdgeCasesMatchOracle(t *testing.T) {
	// Line 1 has prefix "1\t" (2 bytes) + "\n" (1 byte) = 3 bytes overhead.
	exactLine := strings.Repeat("x", MaxReadContent-3)
	overLine := strings.Repeat("x", MaxReadContent-2)

	cases := []struct {
		name   string
		raw    string
		offset int
		limit  int
	}{
		{"empty unranged", "", 1, 0},
		{"empty ranged", "", 1, 10},
		{"empty past offset", "", 5, 10},
		{"bom only", "\xEF\xBB\xBF", 1, 0},
		{"bom text", "\xEF\xBB\xBFhello\nworld\n", 1, 0},
		{"bom crlf", "\xEF\xBB\xBF\r\n", 1, 1},
		{"partial bom", "\xEF\xBB", 1, 0},
		{"single lf", "\n", 1, 0},
		{"single lf past end", "\n", 2, 0},
		{"double lf", "\n\n", 1, 0},
		{"trailing lf", "a\n", 1, 0},
		{"double trailing lf", "a\n\n", 1, 0},
		{"no trailing lf", "a\nb", 1, 0},
		{"crlf trailing", "a\r\nb\r\n", 1, 0},
		{"cr trailing", "a\r", 1, 0},
		{"cr double", "a\r\r", 1, 0},
		{"crlf then cr", "a\r\n\r", 1, 0},
		{"mixed endings ranged", "one\r\ntwo\rthree\nfour", 2, 2},
		{"past end", "a\nb\nc\n", 5, 0},
		{"exact 120KB line fits unranged", exactLine + "\n", 1, 0},
		{"exact 120KB line crlf fits unranged", exactLine + "\r\n", 1, 0},
		{"exact 120KB line + empty line truncates", exactLine + "\n\n", 1, 0},
		{"exact 120KB line + empty line ranged truncates", exactLine + "\n\n", 1, 2},
		{"exact 120KB line + next char truncates", exactLine + "\na", 1, 2},
		{"exact 120KB line with limit 1 succeeds uncut", exactLine + "\na", 1, 1},
		{"120KB line alone errors", overLine + "\n", 1, 0},
		{"120KB line alone ranged errors", overLine + "\n", 1, 1},
		{"short line then 130KB line truncates cleanly", "short\n" + strings.Repeat("z", MaxReadContent+1000) + "\n", 1, 0},
		{"long line before offset skipped", strings.Repeat("z", MaxReadContent+1000) + "\nok\n", 2, 0},
	}

	chunkSizes := []int{1, 2, 3, 7, 511, 512, 513, 32 << 10}
	for _, tc := range cases {
		wantPg, wantErr := refReadPage([]byte(tc.raw), "f.txt", tc.offset, tc.limit)
		for _, cs := range chunkSizes {
			cr := &chunkedReader{r: strings.NewReader(tc.raw), maxChunk: cs}
			gotPg, gotErr := ReadPage(cr, "f.txt", tc.offset, tc.limit)
			if !errors.Is(gotErr, wantErr) || (gotErr == nil) != (wantErr == nil) {
				t.Fatalf("%s (chunk=%d): err=%v, want %v", tc.name, cs, gotErr, wantErr)
			}
			if gotPg != wantPg {
				t.Fatalf("%s (chunk=%d):\n got %+v\nwant %+v", tc.name, cs, gotPg, wantPg)
			}
		}
	}
}

func TestReadPageCRLFAndBareCRAtChunkBoundary(t *testing.T) {
	// \r at byte 2 (end of 3-byte BOM read) and \n at byte 3.
	p0 := "aa\r\nsecond\rthird\r"
	want0, _ := refReadPage([]byte(p0), "f.txt", 1, 0)
	if got0, err := ReadPage(strings.NewReader(p0), "f.txt", 1, 0); err != nil || got0 != want0 {
		t.Fatalf("BOM boundary CRLF: got (%+v, %v), want (%+v, nil)", got0, err, want0)
	}

	// \r at byte 511 (app sniff boundary) and \n at byte 512.
	p1 := strings.Repeat("a", 511) + "\r\nsecond\rthird\r"
	want1, _ := refReadPage([]byte(p1), "f.txt", 1, 0)
	if got1, err := ReadPage(&chunkedReader{r: strings.NewReader(p1), maxChunk: 512}, "f.txt", 1, 0); err != nil || got1 != want1 {
		t.Fatalf("512B boundary CRLF: got (%+v, %v), want (%+v, nil)", got1, err, want1)
	}

	// \r at byte 3+32KiB-1 (exact end of first 32KiB read buffer) and \n at next byte.
	prefixLen := len(utf8BOM) + streamReadBuf - 1
	p2 := strings.Repeat("b", prefixLen) + "\r\nafter-crlf\r" + strings.Repeat("c", streamReadBuf-1) + "\rafter-cr\r"
	want2, _ := refReadPage([]byte(p2), "f.txt", 2, 5)
	if got2, err := ReadPage(strings.NewReader(p2), "f.txt", 2, 5); err != nil || got2 != want2 {
		t.Fatalf("32KiB boundary CRLF/CR: got (%+v, %v), want (%+v, nil)", got2, err, want2)
	}
}

func TestReadPageBareCRLinearTime(t *testing.T) {
	const oneMiB = 1 << 20
	src := io.MultiReader(
		&repeatStream{pattern: []byte{'\r'}, total: oneMiB},
		strings.NewReader("final\n"),
	)
	pg, err := ReadPage(src, "cr.txt", oneMiB+1, 1)
	if err != nil {
		t.Fatalf("1 MiB bare-CR stream failed: %v", err)
	}
	want := fmt.Sprintf("%d\tfinal", oneMiB+1)
	if pg.Text != want || pg.Empty || pg.PastEnd || pg.Cut {
		t.Fatalf("got %+v, want %q", pg, want)
	}
}

func TestReadPageUnexpectedEOFFails(t *testing.T) {
	cases := []struct {
		name   string
		r      io.Reader
		offset int
		limit  int
	}{
		{
			name:   "aborted during BOM prefix",
			r:      &errAfterReader{r: strings.NewReader("ab"), err: io.ErrUnexpectedEOF},
			offset: 1,
			limit:  0,
		},
		{
			name:   "aborted during body stream",
			r:      &errAfterReader{r: strings.NewReader(strings.Repeat("x", 100)), err: io.ErrUnexpectedEOF},
			offset: 1,
			limit:  5,
		},
		{
			name: "simultaneous newline and ErrUnexpectedEOF in same Read call with limit=1",
			r: &scriptedRead{steps: []readStep{
				{data: "abc", err: nil},
				{data: "def\n", err: io.ErrUnexpectedEOF},
			}},
			offset: 1,
			limit:  1,
		},
		{
			name: "simultaneous newline and ErrUnexpectedEOF during BOM read with limit=1",
			r: &scriptedRead{steps: []readStep{
				{data: "a\n", err: io.ErrUnexpectedEOF},
			}},
			offset: 1,
			limit:  1,
		},
		{
			name:   "aborted during exact-cap peek",
			r:      &errAfterReader{r: &repeatStream{pattern: []byte("0123456789abcde\n"), total: MaxFileBytes}, err: io.ErrUnexpectedEOF},
			offset: MaxFileBytes/16 + 1,
			limit:  1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ReadPage(tc.r, "f.txt", tc.offset, tc.limit)
			if !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Fatalf("got err %v, want io.ErrUnexpectedEOF", err)
			}
		})
	}
}

func TestReadPageExactMaxFileBytesBoundary(t *testing.T) {
	const lineLen = 16
	const totalLines = MaxFileBytes / lineLen
	line := []byte("0123456789abcde\n")
	if len(line) != lineLen || totalLines*lineLen != MaxFileBytes {
		t.Fatal("test math invariant broken")
	}

	// Reading the very last line of an exact 16 MiB file succeeds (not scan cap).
	pg, err := ReadPage(&repeatStream{pattern: line, total: MaxFileBytes}, "exact.txt", totalLines, 5)
	if err != nil {
		t.Fatalf("exact 16MiB last line failed: %v", err)
	}
	want := fmt.Sprintf("%d\t0123456789abcde", totalLines)
	if pg.Text != want || pg.PastEnd || pg.Empty || pg.Cut {
		t.Fatalf("got %+v, want %q", pg, want)
	}

	// Reading past the last line of an exact 16 MiB file returns PastEnd (not scan cap).
	pg2, err := ReadPage(&repeatStream{pattern: line, total: MaxFileBytes}, "exact.txt", totalLines+1, 0)
	if err != nil {
		t.Fatalf("exact 16MiB past end failed: %v", err)
	}
	if !pg2.PastEnd || pg2.Text != ReadPastEndText(totalLines+1, totalLines) {
		t.Fatalf("got %+v, want PastEnd(%d, %d)", pg2, totalLines+1, totalLines)
	}

	// Adding 1 byte over 16 MiB without completing the requested range triggers ScanLimitError.
	_, err = ReadPage(&repeatStream{pattern: line, total: MaxFileBytes + 1}, "exact.txt", totalLines+1, 1)
	if err == nil || err.Error() != ScanLimitError(MaxFileBytes, totalLines+1).Error() {
		t.Fatalf("got err %v, want %v", err, ScanLimitError(MaxFileBytes, totalLines+1))
	}
}

func FuzzReadPage(f *testing.F) {
	f.Add([]byte(""), 1, 0, 1)
	f.Add([]byte("\xEF\xBB\xBF"), 1, 0, 1)
	f.Add([]byte("\xEF\xBB\xBFa\r\nb\rc\n\n"), 1, 0, 1)
	f.Add([]byte("\xEF\xBB\xBFa\r\nb\rc\n\n"), 1, 10, 1)
	f.Add([]byte("\r\n\r\n"), 2, 2, 1)
	f.Add([]byte("a\r\nb"), 1, 1, 2)
	f.Add([]byte("hello\nworld"), 3, 0, 7)
	f.Add([]byte(strings.Repeat("x\r\n", 300)), 50, 20, 7)
	f.Add([]byte(strings.Repeat(strings.Repeat("a", 500)+"\n", 300)), 1, 0, 511)
	f.Add([]byte(strings.Repeat(strings.Repeat("a", 500)+"\n", 300)), 10, 280, 512)

	f.Fuzz(func(t *testing.T, data []byte, offset, limit, chunkSeed int) {
		if len(data) > MaxFileBytes {
			return
		}
		if offset < 1 {
			offset = 1
		}
		if offset > 10000 {
			offset = offset%10000 + 1
		}
		if limit < 0 {
			limit = 0
		}
		if limit > 10000 {
			limit = limit % 10000
		}
		chunkSizes := []int{1, 2, 3, 7, 511, 512, 32 << 10}
		idx := chunkSeed % len(chunkSizes)
		if idx < 0 {
			idx = -idx
		}
		chunkSize := chunkSizes[idx]

		cr := &chunkedReader{r: bytes.NewReader(data), maxChunk: chunkSize}
		gotPg, gotErr := ReadPage(cr, "fuzz.txt", offset, limit)
		wantPg, wantErr := refReadPage(data, "fuzz.txt", offset, limit)
		if !errors.Is(gotErr, wantErr) || (gotErr == nil) != (wantErr == nil) {
			t.Fatalf("offset=%d limit=%d chunk=%d len=%d: got err %v, want %v", offset, limit, chunkSize, len(data), gotErr, wantErr)
		}
		if gotPg != wantPg {
			t.Fatalf("offset=%d limit=%d chunk=%d len=%d:\n got %+v\nwant %+v", offset, limit, chunkSize, len(data), gotPg, wantPg)
		}
	})
}
