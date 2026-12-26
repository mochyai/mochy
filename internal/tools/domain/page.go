package domain

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
)

const streamReadBuf = 32 << 10

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// Texts of a Read without a numbered page.
const ReadEmptyText = "Warning: the file exists but the contents are empty."

// ReadPastEndText answers an offset past the last line.
func ReadPastEndText(offset, lines int) string {
	return fmt.Sprintf("Warning: the file exists but is shorter than the provided offset (%d). The file has %d lines.", offset, lines)
}

// ErrLineTooLarge is a single line at offset whose length alone exceeds MaxReadContent.
//
//lint:ignore ST1005 model-facing guidance text, worded as the model reads it
var ErrLineTooLarge = fmt.Errorf("The line exceeds %s, more than a read can return — no limit will fit it: search for specific content instead.",
	FormatBytes(MaxReadContent))

// Page is a rendered Read of normalized text. Empty and PastEnd mark the
// two texts that record no page; Cut marks a Read whose requested range
// stopped early at MaxReadContent with a continuation banner. TotalLines is
// populated only when ReadPage reached EOF.
type Page struct {
	Text       string
	Empty      bool
	PastEnd    bool
	Cut        bool
	StartLine  int
	NumLines   int
	TotalLines int
}

// ReadPage streams lines from r starting at 1-based offset in cat -n format
// ("{n}\t{line}"), up to limit lines (0 for no line limit) and up to
// MaxReadContent rendered bytes (counting "{n}\t{line}\n" per line).
//
// display is the file path shown in the truncation banner. ReadPage uses a
// fixed 32 KiB read buffer, strips an optional UTF-8 BOM, normalizes CRLF and
// bare CR in a single pass, skips lines before offset without buffering, and
// scans at most MaxFileBytes raw bytes. Binary sniffing is the caller's
// responsibility.
func ReadPage(r io.Reader, display string, offset, limit int) (Page, error) {
	if limit < 0 {
		return Page{}, ErrLimitTooSmall
	}
	if offset < 1 {
		offset = 1
	}

	var bom [3]byte
	bn, eof, err := readPrefix(r, bom[:])
	if err != nil {
		return Page{}, err
	}
	rawRead := int64(bn)

	p := streamPager{display: display, offset: offset, limit: limit, lineNum: 1}
	if bn > 0 {
		head := bom[:bn]
		if bytes.Equal(head, utf8BOM) {
			head = nil
		}
		if len(head) > 0 {
			done, perr := p.processChunk(head)
			if perr != nil {
				return Page{}, perr
			}
			if done {
				return p.finish(false), nil
			}
		}
	}

	buf := make([]byte, streamReadBuf)
	for !eof {
		rem := MaxFileBytes - rawRead
		if rem <= 0 {
			// Peek one byte to tell an exact-MaxFileBytes file (EOF) from a larger one.
			var peek [1]byte
			pn, peof, perr := readPrefix(r, peek[:])
			if perr != nil {
				return Page{}, perr
			}
			if pn > 0 {
				if p.collected > 0 && !(p.pendingCR && peek[0] == '\n') {
					need := p.selectedBytes + linePrefixBytes(p.lineNum) + len(p.curLine) + 1
					if peek[0] != '\n' && peek[0] != '\r' {
						need++
					}
					if need > MaxReadContent {
						p.cut = true
						return p.finish(false), nil
					}
				}
				return Page{}, ScanLimitError(MaxFileBytes, offset)
			}
			if peof {
				eof = true
				break
			}
		}
		toRead := buf
		if int64(len(toRead)) > rem {
			toRead = buf[:rem]
		}
		rn, rerr := r.Read(toRead)
		if rerr != nil && !errors.Is(rerr, io.EOF) {
			return Page{}, rerr
		}
		if rn > 0 {
			rawRead += int64(rn)
			done, perr := p.processChunk(toRead[:rn])
			if perr != nil {
				return Page{}, perr
			}
			if done {
				return p.finish(false), nil
			}
		}
		if errors.Is(rerr, io.EOF) {
			eof = true
			break
		}
	}

	if p.hasLineBytes {
		if p.lineNum >= p.offset {
			p.emitLine()
		}
		p.lineNum++
		p.hasLineBytes = false
	}
	totalLines := p.lineNum - 1
	switch {
	case totalLines == 0:
		return Page{Text: ReadEmptyText, Empty: true, StartLine: offset, NumLines: 0, TotalLines: 0}, nil
	case p.offset > totalLines:
		return Page{Text: ReadPastEndText(p.offset, totalLines), PastEnd: true, StartLine: offset, NumLines: 0, TotalLines: totalLines}, nil
	}
	return p.finish(true), nil
}

// readPrefix fills buf from r until len(buf) bytes have been read, EOF is
// reached, or r returns a non-EOF error. Unlike io.ReadFull, it never maps a
// short read before EOF to io.ErrUnexpectedEOF and never swallows a real
// io.ErrUnexpectedEOF from an aborted stream.
func readPrefix(r io.Reader, buf []byte) (n int, eof bool, err error) {
	for n < len(buf) {
		m, rerr := r.Read(buf[n:])
		n += m
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				return n, true, nil
			}
			return n, false, rerr
		}
	}
	return n, false, nil
}

type streamPager struct {
	display       string
	offset        int
	limit         int
	lineNum       int
	collected     int
	selectedBytes int
	hasLineBytes  bool
	pendingCR     bool
	cut           bool
	curLine       []byte
	out           strings.Builder
}

func (p *streamPager) finish(reachedEOF bool) Page {
	if p.cut {
		end := p.offset + p.collected - 1
		fmt.Fprintf(&p.out, "\n[Truncated: PARTIAL view — %s (showing lines %d-%d). Do NOT answer from this page alone if the answer may be further in the file. Call Read with offset=%d to continue.]",
			p.display, p.offset, end, end+1)
	}
	totalLines := 0
	if reachedEOF {
		totalLines = p.lineNum - 1
	}
	return Page{
		Text:       p.out.String(),
		Cut:        p.cut,
		StartLine:  p.offset,
		NumLines:   p.collected,
		TotalLines: totalLines,
	}
}

func (p *streamPager) processChunk(chunk []byte) (done bool, err error) {
	nextLF := bytes.IndexByte(chunk, '\n')
	for len(chunk) > 0 {
		if p.pendingCR {
			p.pendingCR = false
			if chunk[0] == '\n' {
				chunk = chunk[1:]
				nextLF = bytes.IndexByte(chunk, '\n')
				continue
			}
		}
		head := chunk
		if nextLF >= 0 {
			head = chunk[:nextLF]
		}
		idx := bytes.IndexByte(head, '\r')
		if idx < 0 {
			idx = nextLF
		}
		seg := chunk
		if idx >= 0 {
			seg = chunk[:idx]
		}
		if len(seg) > 0 {
			p.hasLineBytes = true
			if p.lineNum >= p.offset {
				if p.selectedBytes+linePrefixBytes(p.lineNum)+len(p.curLine)+len(seg)+1 > MaxReadContent {
					if p.collected == 0 {
						return false, ErrLineTooLarge
					}
					p.cut = true
					return true, nil
				}
				p.curLine = append(p.curLine, seg...)
			}
		}
		if idx < 0 {
			return false, nil
		}
		if chunk[idx] == '\r' {
			p.pendingCR = true
		}
		chunk = chunk[idx+1:]
		switch {
		case nextLF == idx:
			nextLF = bytes.IndexByte(chunk, '\n')
		case nextLF > idx:
			nextLF -= idx + 1
		}
		if p.lineNum >= p.offset {
			if p.selectedBytes+linePrefixBytes(p.lineNum)+len(p.curLine)+1 > MaxReadContent {
				if p.collected == 0 {
					return false, ErrLineTooLarge
				}
				p.cut = true
				return true, nil
			}
			p.emitLine()
			if p.limit > 0 && p.collected == p.limit {
				return true, nil
			}
		}
		p.lineNum++
		p.hasLineBytes = false
	}
	return false, nil
}

func (p *streamPager) emitLine() {
	if p.collected > 0 {
		p.out.WriteByte('\n')
	}
	fmt.Fprintf(&p.out, "%d\t", p.lineNum)
	p.out.Write(p.curLine)
	p.selectedBytes += linePrefixBytes(p.lineNum) + len(p.curLine) + 1
	p.curLine = p.curLine[:0]
	p.collected++
}

// linePrefixBytes returns the byte length of the "{lineNum}\t" prefix.
func linePrefixBytes(lineNum int) int {
	n := 2
	for v := lineNum; v >= 10; v /= 10 {
		n++
	}
	return n
}
