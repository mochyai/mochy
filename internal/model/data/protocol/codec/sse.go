package codec

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
)

// maxSSEEvent bounds one event's data. An upstream may send a whole reply
// (inline images included) as one event; 64 MiB stays above any reply the
// rows accept while keeping a hostile stream from growing memory without end.
const maxSSEEvent = 64 << 20

// errBodyLimit bounds what is read of a 200 response that is not an event
// stream, enough to carry the upstream's error code into the failure text.
const errBodyLimit = 64 << 10

var errSSEEventTooLarge = errors.New("protocol: stream event exceeds the size limit")

// sseReader frames a server-sent event stream for the rows that read raw
// bodies (the SDK decoders drop an event cut off by EOF and stop on any
// top-level "error" key). It dispatches on a blank line and, unlike the
// spec, also at EOF, so an upstream that omits the final blank line still
// delivers its last event. It reads no meaning into the data: the rows'
// own state machines decide what ends a reply and what is an error.
type sseReader struct {
	r       *bufio.Reader
	data    []byte
	hasData bool
	max     int
	err     error
	// begun: the stream's first line has been read.
	begun bool
}

func newSSEReader(body io.Reader) *sseReader {
	return &sseReader{r: bufio.NewReaderSize(body, 64<<10), max: maxSSEEvent}
}

// Next returns the next event's data, io.EOF after the last event, or the
// read error. The rows read an event's type from its data.
func (s *sseReader) Next() ([]byte, error) {
	if s.err != nil {
		return nil, s.err
	}
	for {
		line, err := s.line()
		// Only the body's own end is the stream's end: a read error that
		// wraps io.EOF is a broken connection, and the event it cut off is
		// not delivered.
		if err != nil && err != io.EOF {
			s.err = err
			return nil, err
		}
		eof := err == io.EOF
		if len(line) == 0 && !eof {
			if ev, ok := s.dispatch(); ok {
				return ev, nil
			}
			continue
		}
		if len(line) > 0 {
			if ferr := s.field(line); ferr != nil {
				s.err = ferr
				return nil, ferr
			}
		}
		if eof {
			s.err = io.EOF
			if ev, ok := s.dispatch(); ok {
				return ev, nil
			}
			return nil, io.EOF
		}
	}
}

// line reads one line without its LF or CRLF ending, the stream's first
// without a leading UTF-8 byte order mark, as the event stream format
// strips one there. It returns io.EOF with the final unterminated line, if
// any.
func (s *sseReader) line() ([]byte, error) {
	var buf []byte
	for {
		chunk, err := s.r.ReadSlice('\n')
		// The field name and line ending ride on top of the data limit;
		// field() checks the data itself exactly.
		if len(buf)+len(chunk) > s.max+64 {
			return nil, errSSEEventTooLarge
		}
		buf = append(buf, chunk...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		buf = bytes.TrimSuffix(buf, []byte("\n"))
		buf = bytes.TrimSuffix(buf, []byte("\r"))
		if !s.begun {
			s.begun = true
			buf = bytes.TrimPrefix(buf, []byte("\uFEFF"))
		}
		return buf, err
	}
}

// field applies one non-empty line: only data matters to the rows, so
// comments and every other field (event, id, retry) are skipped.
func (s *sseReader) field(line []byte) error {
	if line[0] == ':' {
		return nil
	}
	name, value, _ := bytes.Cut(line, []byte(":"))
	value = bytes.TrimPrefix(value, []byte(" "))
	if string(name) != "data" {
		return nil
	}
	sep := 0
	if s.hasData {
		sep = 1
	}
	if len(s.data)+sep+len(value) > s.max {
		return errSSEEventTooLarge
	}
	if s.hasData {
		s.data = append(s.data, '\n')
	}
	s.data, s.hasData = append(s.data, value...), true
	return nil
}

// dispatch hands out the pending event's data, if it has a data field,
// and resets.
func (s *sseReader) dispatch() ([]byte, bool) {
	data, ok := s.data, s.hasData
	s.data, s.hasData = nil, false
	return data, ok
}

// eventStream checks that a 2xx response carries an event stream. Any other
// body is read, bounded, into the error, so the upstream's error code
// reaches the failure classification.
func eventStream(resp *http.Response) error {
	mt, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err == nil && mt == "text/event-stream" {
		return nil
	}
	body, rerr := io.ReadAll(io.LimitReader(resp.Body, errBodyLimit))
	if rerr != nil {
		return fmt.Errorf("protocol: read non-stream reply: %w", rerr)
	}
	return fmt.Errorf("protocol: upstream answered %q instead of an event stream: %s",
		resp.Header.Get("Content-Type"), bytes.TrimSpace(body))
}
