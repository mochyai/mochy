package protocol

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/cloudwego/eino/callbacks"
	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"

	"github.com/mochyai/mochy/internal/model/app"
)

// maxJSONReplyBytes bounds a non-streamed JSON reply body so an oversized
// upstream payload cannot cause unbounded memory allocation.
const maxJSONReplyBytes = 64 << 20

// replyExcerpt keeps a bounded, valid UTF-8 prefix of a cleaned reply.
func replyExcerpt(clean []byte) []byte {
	n := min(len(clean), 512)
	for n < len(clean) && n > 0 && !utf8.RuneStart(clean[n]) {
		n--
	}
	return clean[:n]
}

// jsonReply reads a non-streamed reply into v: its first JSON value, as the
// clients before took a reply, so what follows it (bytes or a broken
// connection) does not matter, and its content type is not checked. The
// value is read here rather than by the SDK so invalid UTF-8 inside
// strings becomes U+FFFD, as encoding/json makes it, before the SDK's
// decoder keeps it as is; replaced reports that, for a row whose replayed
// data must stay as the upstream signed it. body is the value's bytes as
// decoded, for a failure that quotes the reply.
func jsonReply(row string, raw *http.Response, v any) (body []byte, replaced bool, err error) {
	defer raw.Body.Close()
	reader := io.Reader(raw.Body)
	if _, alreadyBounded := raw.Body.(*boundedReadCloser); !alreadyBounded {
		reader = &boundedReadCloser{rc: raw.Body, limit: maxJSONReplyBytes, remain: maxJSONReplyBytes}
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
			raw.Header.Get("Content-Type"), bytes.TrimSpace(bytes.ToValidUTF8(head.b, []byte("�"))))
	}
	clean := bytes.ToValidUTF8(value, []byte("�"))
	if v != nil {
		if err := json.Unmarshal(clean, v); err != nil {
			return nil, false, fmt.Errorf("protocol: %s reply (%q) does not decode: %w: %s", row,
				raw.Header.Get("Content-Type"), err, replyExcerpt(clean))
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

// topField is data's top-level field key, by its exact name (encoding/json
// would match it in any case), or nil.
func topField(data []byte, key string) json.RawMessage {
	var v map[string]json.RawMessage
	if json.Unmarshal(data, &v) != nil {
		return nil
	}
	return v[key]
}

// errorShape reports data whose top-level error is an object or a
// non-empty string, as relays send an error in place of an event: a null
// or empty error, or none, is no error.
func errorShape(data []byte) bool {
	e := bytes.TrimSpace(topField(data, "error"))
	if len(e) == 0 {
		return false
	}
	if e[0] == '{' {
		return true
	}
	var s string
	return e[0] == '"' && json.Unmarshal(e, &s) == nil && s != ""
}

// httpFailure is an HTTP failure of an openai-family row: its text is
// what the failure shows, its cause the SDK's error.
type httpFailure struct {
	text  string
	cause error
}

func (e *httpFailure) Error() string { return e.text }
func (e *httpFailure) Unwrap() error { return e.cause }

// openAIFailure is the error of an openai-family call that failed with err.
// The SDK's own text names only the status, so an HTTP failure whose body
// the SDK read whole (raw holds it again then) shows the upstream's
// message instead: "error, status code: N, status: S, message: M" for an
// error object with a message, the body itself otherwise. Any other
// failure, a broken read or a cancel among them, is err as it is.
func openAIFailure(raw *http.Response, err error) error {
	var apiErr *openai.Error
	var typeErr *json.UnmarshalTypeError
	if raw == nil || raw.StatusCode < 400 || !errors.As(err, &apiErr) && !errors.As(err, &typeErr) {
		return err
	}
	body, rerr := io.ReadAll(raw.Body)
	if rerr != nil {
		return err
	}
	head := fmt.Sprintf("error, status code: %d, status: %s", raw.StatusCode, raw.Status)
	if m, ok := errorMessage(body); ok {
		return &httpFailure{text: head + ", message: " + m, cause: err}
	}
	return &httpFailure{text: head + ", body: " + string(body), cause: err}
}

// errorMessage is the message of body's error object, when it is a string
// or a list of strings, every key matched by its exact name.
func errorMessage(body []byte) (string, bool) {
	m := bytes.TrimSpace(topField(topField(body, "error"), "message"))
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

// openAIDefaultBase is the official API, for an openai-family channel that
// names none.
const openAIDefaultBase = "https://api.openai.com/v1"

// streamOptions are the openai-family rows' options for a streamed call:
// the SDK sends stream set, asks for an event stream, and hands back the
// raw response for the row to frame.
func streamOptions(raw **http.Response) []option.RequestOption {
	return []option.RequestOption{option.WithJSONSet("stream", true),
		option.WithHeader("Accept", "text/event-stream"), option.WithResponseBodyInto(raw)}
}

// openStream hands a row's streamed reply to its pump: the body must be an
// event stream, then the pump reads it in its own goroutine, and the call
// ends when the stream does.
func openStream(ctx context.Context, raw *http.Response, conf *einomodel.Config, row string,
	start func(emit func(*schema.Message)) eventRow) (*schema.StreamReader[*schema.Message], error) {
	if err := eventStream(raw); err != nil {
		raw.Body.Close()
		return nil, err
	}
	sr, sw := schema.Pipe[*einomodel.CallbackOutput](8)
	go pumpEvents(raw.Body, sw, conf, row, start)
	_, sr = callbacks.OnEndWithStreamOutput(ctx, sr)
	return schema.StreamReaderWithConvert(sr, func(o *einomodel.CallbackOutput) (*schema.Message, error) {
		return o.Message, nil
	}), nil
}
