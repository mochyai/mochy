package codec

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/mochyai/mochy/internal/model/app"
)

// MaxJSONReplyBytes bounds a non-streamed JSON reply body so an oversized
// upstream payload cannot cause unbounded memory allocation.
const MaxJSONReplyBytes = 64 << 20

// ReplyExcerpt keeps a bounded, valid UTF-8 prefix of a cleaned reply.
func ReplyExcerpt(clean []byte) []byte {
	n := min(len(clean), 512)
	for n < len(clean) && n > 0 && !utf8.RuneStart(clean[n]) {
		n--
	}
	return clean[:n]
}

// JSONReply reads a non-streamed reply into v: its first JSON value, as the
// clients before took a reply, so what follows it (bytes or a broken
// connection) does not matter, and its content type is not checked. The
// value is read here rather than by the SDK so invalid UTF-8 inside
// strings becomes U+FFFD, as encoding/json makes it, before the SDK's
// decoder keeps it as is; replaced reports that, for a row whose replayed
// data must stay as the upstream signed it. body is the value's bytes as
// decoded, for a failure that quotes the reply.
func JSONReply(row string, raw *http.Response, v any) (body []byte, replaced bool, err error) {
	defer raw.Body.Close()
	reader := io.Reader(raw.Body)
	if _, alreadyBounded := raw.Body.(*boundedReadCloser); !alreadyBounded {
		reader = &boundedReadCloser{rc: raw.Body, limit: MaxJSONReplyBytes, remain: MaxJSONReplyBytes}
	}
	head := &headWriter{max: 512}
	var value json.RawMessage
	if err := json.NewDecoder(io.TeeReader(reader, head)).Decode(&value); err != nil {
		var pe *app.ProtocolError
		if errors.As(err, &pe) {
			return nil, false, pe
		}
		var syntax *json.SyntaxError
		if !errors.As(err, &syntax) && err != io.EOF && err != io.ErrUnexpectedEOF {
			return nil, false, fmt.Errorf("protocol: read %s reply: %w", row, err)
		}
		return nil, false, fmt.Errorf("protocol: upstream answered %q instead of a JSON reply: %s",
			raw.Header.Get("Content-Type"), bytes.TrimSpace(bytes.ToValidUTF8(head.b, []byte("\uFFFD"))))
	}
	clean := bytes.ToValidUTF8(value, []byte("\uFFFD"))
	if v != nil {
		if err := json.Unmarshal(clean, v); err != nil {
			return nil, false, fmt.Errorf("protocol: %s reply (%q) does not decode: %w: %s", row,
				raw.Header.Get("Content-Type"), err, ReplyExcerpt(clean))
		}
	}
	return clean, !bytes.Equal(clean, value), nil
}

// headWriter keeps the first max bytes written to it.
type headWriter struct {
	b   []byte
	max int
}

func (w *headWriter) Write(p []byte) (int, error) {
	if room := w.max - len(w.b); room > 0 {
		w.b = append(w.b, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

// TopField is data's top-level field key, by its exact name (encoding/json
// would match it in any case), or nil.
func TopField(data []byte, key string) json.RawMessage {
	var v map[string]json.RawMessage
	if json.Unmarshal(data, &v) != nil {
		return nil
	}
	return v[key]
}

// ErrorShape reports data whose top-level error is an object or a
// non-empty string, as relays send an error in place of an event: a null
// or empty error, or none, is no error.
func ErrorShape(data []byte) bool {
	e := bytes.TrimSpace(TopField(data, "error"))
	if len(e) == 0 {
		return false
	}
	if e[0] == '{' {
		return true
	}
	var s string
	return e[0] == '"' && json.Unmarshal(e, &s) == nil && s != ""
}

// HTTPFailure is an HTTP failure of an upstream call: its Text is what the
// failure shows, its Cause the underlying SDK error.
type HTTPFailure struct {
	Text  string
	Cause error
}

func (e *HTTPFailure) Error() string { return e.Text }
func (e *HTTPFailure) Unwrap() error { return e.Cause }

// ErrorMessage is the message of body's error object, when it is a string
// or a list of strings, every key matched by its exact name.
func ErrorMessage(body []byte) (string, bool) {
	m := bytes.TrimSpace(TopField(TopField(body, "error"), "message"))
	switch {
	case len(m) == 0:
		return "", false
	case m[0] == '"':
		var s string
		return s, json.Unmarshal(m, &s) == nil
	case m[0] != '[':
		return "", false
	}
	var items []json.RawMessage
	if json.Unmarshal(m, &items) != nil || len(items) == 0 {
		return "", false
	}
	list := make([]string, len(items))
	for i, it := range items {
		if it = bytes.TrimSpace(it); len(it) == 0 || it[0] != '"' || json.Unmarshal(it, &list[i]) != nil {
			return "", false
		}
	}
	return strings.Join(list, ", "), true
}
