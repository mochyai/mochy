package codec

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/model/app"
)

// Every row reads a count from its raw JSON by one rule: missing and null
// are zero, an integer literal in range counts as written, another number
// is read as a float64 that must be whole, finite and below 2^63, a whole
// count below zero is zero, and anything else fails the reply. A negative
// that is not whole (-1.5) or not finite (-1e999999) is a bad count, the
// latter read as fast as any other.
func TestUsageCountsReadRawJSON(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		raw  string
		want int
		bad  bool
	}{
		{"", 0, false},
		{"null", 0, false},
		{"7", 7, false},
		{"-5", 0, false},
		{"1e2", 100, false},
		{"1.0", 1, false},
		{"3000000000", 3000000000, false},
		{"9223372036854775807", 9223372036854775807, false},
		{"9223372036854775808", 0, true},
		{"-9223372036854775809", 0, false},
		{"9223372036854775808.0", 0, true},
		{"9223372036854775807.0", 0, true},
		{"9007199254740993.0", 9007199254740992, false},
		{"1.0000000000000001", 1, false},
		{"1e400", 0, true},
		{"-1e999999", 0, true},
		{"1e-400", 0, false},
		{"-1e20", 0, false},
		{"1.5", 0, true},
		{"-1.5", 0, true},
		{`"5"`, 0, true},
		{"{}", 0, true},
	} {
		t.Run(tt.raw, func(t *testing.T) {
			var c UsageCounts
			if got := c.Count(tt.raw); got != tt.want || c.bad != tt.bad {
				t.Fatalf("Count(%q) = %d, bad %v; want %d, %v", tt.raw, got, c.bad, tt.want, tt.bad)
			}
		})
	}
}

// An error in place of an event is a top-level error object or a
// non-empty string; a null or empty error is none.
func TestErrorShape(t *testing.T) {
	t.Parallel()
	for data, want := range map[string]bool{
		`{"error":{"message":"x"}}`:     true,
		`{"error":{}}`:                  true,
		`{"error":"rate limited"}`:      true,
		`{"error":null,"choices":[{}]}`: false,
		`{"choices":[],"error":null}`:   false,
		`{"error":""}`:                  false,
		`{"error":false}`:               false,
		`{"error":3}`:                   false,
		`{"choices":[]}`:                false,
		`not json`:                      false,
	} {
		if got := ErrorShape([]byte(data)); got != want {
			t.Errorf("ErrorShape(%s) = %v, want %v", data, got, want)
		}
	}
}

func failedResponse(code int, status, body string) *http.Response {
	return &http.Response{StatusCode: code, Status: status, Body: io.NopCloser(strings.NewReader(body))}
}

// A non-streamed reply is read by its content, not its content type, and
// only its first JSON value counts; invalid UTF-8 is replaced, and said so.
func TestJSONReply(t *testing.T) {
	t.Parallel()
	read := func(typ, body string) (map[string]any, bool, error) {
		raw := failedResponse(200, "200 OK", body)
		raw.Header = http.Header{"Content-Type": {typ}}
		var v map[string]any
		_, replaced, err := JSONReply("test", raw, &v)
		return v, replaced, err
	}
	if v, _, err := read("text/plain", `{"a":1}`); err != nil || v["a"] != 1.0 {
		t.Fatalf("JSON under another type: %v, %v", v, err)
	}
	if v, _, err := read("application/json", `{"a":1} trailing`); err != nil || v["a"] != 1.0 {
		t.Fatalf("trailing bytes: %v, %v", v, err)
	}
	if _, replaced, err := read("application/json", "{\"a\":\"\xff\"}"); err != nil || !replaced {
		t.Fatalf("invalid UTF-8: replaced %v, %v", replaced, err)
	}
	if _, _, err := read("text/html", "<html>maintenance</html>"); err == nil ||
		!strings.Contains(err.Error(), "maintenance") || !strings.Contains(err.Error(), "text/html") {
		t.Fatalf("non-JSON: %v", err)
	}
}

// brokenAfter is a body that yields its data, then fails the read.
type brokenAfter struct{ r *strings.Reader }

func (b *brokenAfter) Read(p []byte) (int, error) {
	if b.r.Len() == 0 {
		return 0, errors.New("connection reset")
	}
	return b.r.Read(p)
}

func (b *brokenAfter) Close() error { return nil }

// A reply is its first JSON value: a broken connection or invalid bytes
// after it change nothing.
func TestJSONReplyFirstValueOnly(t *testing.T) {
	t.Parallel()
	raw := &http.Response{StatusCode: 200, Header: http.Header{}, Body: &brokenAfter{strings.NewReader(`{"a":1}` + "\n")}}
	var v map[string]any
	if _, _, err := JSONReply("test", raw, &v); err != nil || v["a"] != 1.0 {
		t.Fatalf("broken after the value: %v, %v", v, err)
	}
	raw = failedResponse(200, "200 OK", "{\"a\":1} \xff")
	if _, replaced, err := JSONReply("test", raw, &v); err != nil || replaced {
		t.Fatalf("invalid UTF-8 after the value: replaced %v, %v", replaced, err)
	}
	raw = &http.Response{StatusCode: 200, Header: http.Header{}, Body: &brokenAfter{strings.NewReader(`{"a":`)}}
	if _, _, err := JSONReply("test", raw, &v); err == nil || !strings.Contains(err.Error(), "connection reset") {
		t.Fatalf("broken inside the value: %v", err)
	}
}

// Keys are matched by their exact name.
func TestErrorShapeKeysExact(t *testing.T) {
	t.Parallel()
	if ErrorShape([]byte(`{"Error":"extension","choices":[]}`)) {
		t.Fatal("an Error key in another case is an error")
	}
}

func TestJSONReplyBounded(t *testing.T) {
	t.Parallel()
	// Stream > 64 MiB into JSONReply to verify bounded cap triggers ProtocolError without unbounded OOM.
	var buf bytes.Buffer
	buf.WriteString(`{"data":"`)
	chunk := bytes.Repeat([]byte("x"), 1<<20)
	for range 65 {
		buf.Write(chunk)
	}
	buf.WriteString(`"}`)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(&buf),
	}
	var out map[string]any
	_, _, err := JSONReply("chat", resp, &out)
	var pe *app.ProtocolError
	if !errors.As(err, &pe) || !strings.Contains(pe.Message, "64 MiB") {
		t.Fatalf("JSONReply over 64 MiB err = %v, want 64 MiB ProtocolError", err)
	}
}
