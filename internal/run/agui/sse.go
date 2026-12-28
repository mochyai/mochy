package agui

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"iter"
	"strings"
)

// AppendFrame appends e to dst as one event of the HTTP-SSE binding: an
// id line when id is set, one data line holding the event's JSON, LF line
// endings. A consumer of the binding ignores the id; one that resumes
// sends it back as Last-Event-ID.
func AppendFrame(dst []byte, id string, e Event) ([]byte, error) {
	if strings.ContainsAny(id, "\r\n\x00") {
		return dst, errors.New("agui: SSE id holds a line break or NUL")
	}
	data, err := json.Marshal(e)
	if err != nil {
		return dst, err
	}
	if id != "" {
		dst = append(dst, "id: "...)
		dst = append(dst, id...)
		dst = append(dst, '\n')
	}
	dst = append(dst, "data: "...)
	dst = append(dst, data...)
	return append(dst, "\n\n"...), nil
}

// Frame is one SSE event as read: its id line and its data lines joined
// with LF.
type Frame struct {
	ID   string
	Data []byte
}

// ReadFrames reads SSE events from r, with LF or CRLF line endings.
// Comments and fields other than id and data are skipped, an event with no
// data line dispatches nothing, and an event cut off by the end of the
// stream is discarded.
func ReadFrames(r io.Reader) iter.Seq2[Frame, error] {
	return func(yield func(Frame, error) bool) {
		br := bufio.NewReader(r)
		var f Frame
		var hasData bool
		for {
			line, err := br.ReadBytes('\n')
			if err != nil {
				if err != io.EOF {
					yield(Frame{}, err)
				}
				return
			}
			line = bytes.TrimSuffix(bytes.TrimSuffix(line, []byte("\n")), []byte("\r"))
			if len(line) == 0 {
				if hasData && !yield(f, nil) {
					return
				}
				f, hasData = Frame{}, false
				continue
			}
			field, value, _ := bytes.Cut(line, []byte(":"))
			value = bytes.TrimPrefix(value, []byte(" "))
			switch string(field) {
			case "data":
				if hasData {
					f.Data = append(f.Data, '\n')
				}
				f.Data, hasData = append(f.Data, value...), true
			case "id":
				if !bytes.Contains(value, []byte{0}) {
					f.ID = string(value)
				}
			}
		}
	}
}
