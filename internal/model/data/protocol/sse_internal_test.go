package protocol

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"
)

func readAll(t *testing.T, s *sseReader) ([]string, error) {
	t.Helper()
	var out []string
	for {
		data, err := s.Next()
		if err != nil {
			return out, err
		}
		out = append(out, string(data))
	}
}

func TestSSEReaderFramesEvents(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   string
		want []string
	}{
		{"events with types", "event: a\ndata: {\"x\":1}\n\nevent: b\ndata: 2\n\n", []string{`{"x":1}`, "2"}},
		{"multi-line data joins with LF", "data: one\ndata: two\n\n", []string{"one\ntwo"}},
		{"CRLF endings", "event: a\r\ndata: x\r\n\r\n", []string{"x"}},
		{"comments and other fields skipped", ": ping\nid: 7\nretry: 5\ndata: x\n\n", []string{"x"}},
		{"blank lines without data dispatch nothing", "\n\nevent: a\n\n\ndata: x\n\n", []string{"x"}},
		{"last event cut off by EOF is delivered", "data: a\n\ndata: b", []string{"a", "b"}},
		{"top-level error key is plain data", "data: {\"error\":null,\"type\":\"x\"}\n\n", []string{`{"error":null,"type":"x"}`}},
		{"empty data field still dispatches", "data:\n\n", []string{""}},
		{"empty stream", "", nil},
		{"a byte order mark before the first line is dropped", "\uFEFFdata: a\n\ndata: b\n\n", []string{"a", "b"}},
		{"a byte order mark only, before the first event's blank line", "\uFEFF\ndata: a\n\n", []string{"a"}},
		{"only one byte order mark is dropped", "\uFEFF\uFEFFdata: a\n\ndata: b\n\n", []string{"b"}},
		{"a byte order mark later is part of the line", "data: a\n\n\uFEFFdata: b\n\n", []string{"a"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := readAll(t, newSSEReader(strings.NewReader(c.in)))
			if !errors.Is(err, io.EOF) {
				t.Fatalf("err = %v, want io.EOF", err)
			}
			if len(got) != len(c.want) {
				t.Fatalf("events = %q, want %q", got, c.want)
			}
			for i := range got {
				if got[i] != c.want[i] {
					t.Fatalf("event %d = %q, want %q", i, got[i], c.want[i])
				}
			}
		})
	}
}

func TestSSEReaderBoundsEventSize(t *testing.T) {
	t.Parallel()
	big := strings.Repeat("x", 100)
	for _, in := range []string{"data: " + big + "\n\n", "data: " + big[:60] + "\ndata: " + big[:60] + "\n\n"} {
		s := newSSEReader(strings.NewReader(in))
		s.max = 80
		if _, err := s.Next(); !errors.Is(err, errSSEEventTooLarge) {
			t.Fatalf("err = %v, want errSSEEventTooLarge", err)
		}
	}
	for _, max := range []int{100, 200} {
		s := newSSEReader(strings.NewReader("data: " + big + "\n\n"))
		s.max = max
		if data, err := s.Next(); err != nil || len(data) != 100 {
			t.Fatalf("limit %d: event %d bytes, err %v", max, len(data), err)
		}
	}
}

func TestSSEReaderLongLinesAcrossBuffer(t *testing.T) {
	t.Parallel()
	data := strings.Repeat("y", 200<<10)
	got, err := readAll(t, newSSEReader(strings.NewReader("data: "+data+"\n\n")))
	if !errors.Is(err, io.EOF) || len(got) != 1 || got[0] != data {
		t.Fatalf("long line: %d events, err %v", len(got), err)
	}
}

func TestSSEReaderReportsReadErrors(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	r := io.MultiReader(strings.NewReader("data: a\n\n"), iotest.ErrReader(boom))
	got, err := readAll(t, newSSEReader(r))
	if !errors.Is(err, boom) || len(got) != 1 {
		t.Fatalf("events %d, err %v; want 1 event then boom", len(got), err)
	}
	s := newSSEReader(iotest.ErrReader(boom))
	_, err1 := s.Next()
	_, err2 := s.Next()
	if !errors.Is(err1, boom) || !errors.Is(err2, boom) {
		t.Fatalf("errors not sticky: %v, %v", err1, err2)
	}
}

func TestEventStreamChecksTheMediaType(t *testing.T) {
	t.Parallel()
	reply := func(ct, body string) *http.Response {
		return &http.Response{Header: http.Header{"Content-Type": {ct}}, Body: io.NopCloser(strings.NewReader(body))}
	}
	if err := eventStream(reply("text/event-stream; charset=utf-8", "")); err != nil {
		t.Fatalf("event stream refused: %v", err)
	}
	err := eventStream(reply("application/json", `{"error":{"code":"context_length_exceeded"}}`))
	if err == nil || !strings.Contains(err.Error(), "context_length_exceeded") {
		t.Fatalf("non-stream body: err = %v, want the upstream code", err)
	}
	long := reply("text/html", strings.Repeat("z", errBodyLimit*2))
	if err := eventStream(long); err == nil || len(err.Error()) > errBodyLimit+200 {
		t.Fatalf("non-stream body not bounded: %d bytes", len(err.Error()))
	}
}

// errReader yields body, then fails with err.
type errReader struct {
	body string
	err  error
}

func (r *errReader) Read(p []byte) (int, error) {
	if r.body == "" {
		return 0, r.err
	}
	n := copy(p, r.body)
	r.body = r.body[n:]
	return n, nil
}

// Only the body's own end ends the stream: a read error that wraps io.EOF
// is a broken connection, reported as such, and the event it cut off is
// not delivered as if it were whole.
func TestSSEReaderWrappedEOFIsAReadError(t *testing.T) {
	t.Parallel()
	broken := fmt.Errorf("connection failed: %w", io.EOF)
	got, err := readAll(t, newSSEReader(&errReader{body: "data: a\n\ndata: b", err: broken}))
	if err != broken {
		t.Fatalf("err = %v, want the read error itself", err)
	}
	if len(got) != 1 || got[0] != "a" {
		t.Fatalf("events = %q, want only the whole event", got)
	}
}
