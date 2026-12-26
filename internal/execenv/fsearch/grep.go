package fsearch

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const (
	// binaryProbe is how much of a file is checked for a NUL byte, rg's
	// sign of a binary file, which is then skipped.
	binaryProbe = 8 << 10
)

// Streaming multiline window sizes (overridden in tests to exercise
// chunk-boundary overlap without allocating multi-megabyte inputs).
var (
	multilineChunkBytes   = 4 << 20
	multilineOverlapBytes = 1 << 20
	multilineMaxLineBytes = 16 << 20
)

// Grep runs q natively with Go's RE2 regexp, printing as rg does. Output
// beyond maxBytes is dropped at a line boundary. A missing root, a bad
// pattern, glob or type is an error, never an empty result.
func Grep(ctx context.Context, q Query, maxBytes int) (Result, error) {
	re, err := compilePattern(q)
	if err != nil {
		return Result{}, err
	}
	q.Root = filepath.Clean(q.Root)
	info, err := statRoot(q)
	if err != nil {
		return Result{}, err
	}
	out := &output{q: q, max: maxBytes}
	if !info.IsDir() {
		// An explicit file is searched whatever globs or ignore files say;
		// like rg, its lines carry no path unless listing or counting.
		out.prefix = q.Mode != ModeContent
		err = searchFile(ctx, q.Root, re, out)
		return out.result(), ignoreStop(err)
	}
	w := &walker{ctx: ctx, root: q.Root, useIgnore: true}
	if len(q.Globs) > 0 {
		if w.overrides, err = parseRules(q.globBase(), q.Globs, true); err != nil {
			return Result{}, err
		}
	}
	if q.Type != "" {
		if w.types, err = typeRules(q.Root, q.Type); err != nil {
			return Result{}, err
		}
	}
	out.prefix = true
	err = w.walk(func(path string, _ fs.DirEntry) error {
		return searchFile(ctx, path, re, out)
	})
	return out.result(), ignoreStop(err)
}

func ignoreStop(err error) error {
	if errors.Is(err, errStop) {
		return nil
	}
	return err
}

// pcreOnly spots syntax RE2 rejects but rg's PCRE2 engine (--engine auto) accepts.
var pcreOnly = regexp.MustCompile(`\(\?<?[=!]|\\[1-9]|\(\?>|\\[KzG]`)

func compilePattern(q Query) (*regexp.Regexp, error) {
	flags := ""
	if q.IgnoreCase {
		flags += "i"
	}
	if q.Multiline {
		flags += "ms"
	}
	expr := q.Pattern
	if flags != "" {
		expr = "(?" + flags + ")" + expr
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		if pcreOnly.MatchString(q.Pattern) {
			return nil, fmt.Errorf("rg is not installed in this environment, so look-around and backreferences are unavailable: %w", err)
		}
		return nil, fmt.Errorf("invalid regex: %w", err)
	}
	return re, nil
}

// output renders matches in rg's format until max bytes.
type output struct {
	q       Query
	max     int
	buf     bytes.Buffer
	cut     bool
	prefix  bool // lines carry the file path
	printed bool // a line was printed, for "--" separators
}

func (o *output) result() Result {
	return Result{Output: o.buf.String(), Truncated: o.cut}
}

// line appends one output line, stopping the search once it does not fit.
func (o *output) line(s string) error {
	if o.buf.Len()+len(s)+1 > o.max {
		o.cut = true
		return errStop
	}
	o.buf.WriteString(s)
	o.buf.WriteByte('\n')
	return nil
}

// searchFile reports path's matches. Unreadable and binary files are
// skipped, as rg does.
func searchFile(ctx context.Context, path string, re *regexp.Regexp, o *output) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 64<<10)
	head, _ := r.Peek(binaryProbe) // EOF/short-read still returns available prefix bytes
	if bytes.IndexByte(head, 0) >= 0 {
		return nil
	}
	fe := &fileEmitter{o: o, path: o.q.display(path)}
	if o.q.Multiline {
		return fe.multilineStream(ctx, re, r)
	}
	n := 0
	for {
		text, err := r.ReadString('\n')
		if text == "" && err != nil {
			break
		}
		n++
		text = strings.TrimSuffix(strings.TrimSuffix(text, "\n"), "\r")
		if e := fe.add(n, text, re.MatchString(text)); e != nil {
			return e
		}
		if fe.done {
			break
		}
		if n%4096 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
	}
	return fe.finish()
}

// fileEmitter turns one file's lines into output with context.
type fileEmitter struct {
	o       *output
	path    string
	count   int
	done    bool // files mode found its match
	before  []ctxLine
	after   int // context lines still to print after a match
	lastOut int // last line number printed in this file, 0 = none
}

type ctxLine struct {
	n    int
	text string
}

func (fe *fileEmitter) add(n int, text string, matched bool) error {
	switch fe.o.q.Mode {
	case ModeFiles:
		if matched {
			fe.done = true
			return fe.o.line(fe.path)
		}
		return nil
	case ModeCount:
		if matched {
			fe.count++
		}
		return nil
	}
	if matched {
		for _, c := range fe.before {
			if err := fe.emit(c.n, c.text, '-'); err != nil {
				return err
			}
		}
		fe.before = fe.before[:0]
		fe.after = fe.o.q.After
		return fe.emit(n, text, ':')
	}
	if fe.after > 0 {
		fe.after--
		return fe.emit(n, text, '-')
	}
	if b := fe.o.q.Before; b > 0 {
		if len(fe.before) == b {
			fe.before = append(fe.before[:0], fe.before[1:]...)
		}
		fe.before = append(fe.before, ctxLine{n, text})
	}
	return nil
}

// emit prints one line, preceded by "--" where context leaves a gap.
func (fe *fileEmitter) emit(n int, text string, sep byte) error {
	o := fe.o
	if o.printed && (o.q.Before > 0 || o.q.After > 0) && (fe.lastOut == 0 || n > fe.lastOut+1) {
		if err := o.line("--"); err != nil {
			return err
		}
	}
	var b strings.Builder
	if o.prefix {
		b.WriteString(fe.path)
		b.WriteByte(sep)
	}
	if o.q.LineNumbers {
		b.WriteString(strconv.Itoa(n))
		b.WriteByte(sep)
	}
	b.WriteString(text)
	o.printed, fe.lastOut = true, n
	return o.line(b.String())
}

func (fe *fileEmitter) finish() error {
	if fe.o.q.Mode == ModeCount && fe.count > 0 {
		return fe.o.line(fe.path + ":" + strconv.Itoa(fe.count))
	}
	return nil
}

// multilineStream scans arbitrarily large files in bounded overlapping chunks
// aligned to line boundaries so multiline patterns match across chunk edges
// without loading the entire file into memory.
func (fe *fileEmitter) multilineStream(ctx context.Context, re *regexp.Regexp, src io.Reader) error {
	chunkSize := multilineChunkBytes
	overlap := min(multilineOverlapBytes, chunkSize/2)
	maxLine := max(multilineMaxLineBytes, chunkSize)
	r := ctxReader{ctx: ctx, r: src}
	var (
		buf          []byte
		carryMatched []bool
		baseLine     = 1
		tmp          = make([]byte, 64<<10)
		eof          bool
	)
	for {
		for !eof && len(buf) < chunkSize {
			n, err := r.Read(tmp)
			if n > 0 {
				buf = append(buf, tmp[:n]...)
			}
			if errors.Is(err, io.EOF) {
				eof = true
				break
			}
			if err != nil {
				if cerr := ctx.Err(); cerr != nil {
					return cerr
				}
				// Unreadable mid-file behaves like rg: stop this file cleanly.
				eof = true
				break
			}
		}
		if len(buf) == 0 {
			break
		}
		// When more bytes remain, restrict matching to the newline-terminated
		// prefix so an incomplete trailing line never falsely satisfies `$` or
		// breaks a multiline match straddling the chunk boundary.
		scanEnd := len(buf)
		if !eof {
			lastNL := bytes.LastIndexByte(buf, '\n')
			if lastNL < 0 {
				if len(buf) < maxLine {
					chunkSize = min(len(buf)+multilineChunkBytes, maxLine)
					continue
				}
				scanEnd = len(buf)
			} else {
				scanEnd = lastNL + 1
			}
		}
		chunkSize = multilineChunkBytes
		scanBuf := buf[:scanEnd]
		starts := lineStarts(scanBuf)
		matched := make([]bool, len(starts))
		copy(matched, carryMatched)
		markMultilineMatches(re, scanBuf, starts, matched)

		commitLines := len(starts)
		if !eof {
			commitLines = chooseCommitLines(scanEnd, starts, overlap)
		}
		for i := range commitLines {
			end := scanEnd
			if i+1 < len(starts) {
				end = starts[i+1]
			}
			text := strings.TrimSuffix(strings.TrimSuffix(string(scanBuf[starts[i]:end]), "\n"), "\r")
			if err := fe.add(baseLine+i, text, matched[i]); err != nil {
				return err
			}
			if fe.done {
				return fe.finish()
			}
		}
		if eof {
			break
		}
		keepOff := scanEnd
		if commitLines < len(starts) {
			keepOff = starts[commitLines]
		}
		rem := len(buf) - keepOff
		copy(buf, buf[keepOff:])
		buf = buf[:rem]
		if commitLines < len(starts) {
			carryMatched = append(carryMatched[:0], matched[commitLines:]...)
		} else {
			carryMatched = carryMatched[:0]
		}
		baseLine += commitLines
	}
	return fe.finish()
}

func lineStarts(data []byte) []int {
	starts := []int{0}
	for i, c := range data {
		if c == '\n' && i+1 < len(data) {
			starts = append(starts, i+1)
		}
	}
	return starts
}

func markMultilineMatches(re *regexp.Regexp, data []byte, starts []int, matched []bool) {
	if len(data) == 0 {
		return
	}
	lineOf := func(off int) int { return sort.SearchInts(starts, off+1) - 1 }
	for _, m := range re.FindAllIndex(data, -1) {
		if m[0] == len(data) && data[len(data)-1] == '\n' {
			continue // an empty match after the final newline is no line
		}
		end := max(m[1]-1, m[0])
		for l := lineOf(m[0]); l <= lineOf(end); l++ {
			matched[l] = true
		}
	}
}

// chooseCommitLines picks the number of leading lines to finalize while keeping
// at least overlap bytes at the tail (and always keeping the possibly partial
// final line when len(starts) > 1).
func chooseCommitLines(bufLen int, starts []int, overlap int) int {
	if len(starts) <= 1 {
		return len(starts)
	}
	target := bufLen - overlap
	if target <= 0 {
		return 1
	}
	keepFrom := sort.SearchInts(starts, target+1) - 1
	if keepFrom < 1 {
		keepFrom = 1
	}
	if keepFrom >= len(starts) {
		keepFrom = len(starts) - 1
	}
	return keepFrom
}
