package protocol

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/openai/openai-go/v3"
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
			var c usageCounts
			if got := c.count(tt.raw); got != tt.want || c.bad != tt.bad {
				t.Fatalf("count(%q) = %d, bad %v; want %d, %v", tt.raw, got, c.bad, tt.want, tt.bad)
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
		if got := errorShape([]byte(data)); got != want {
			t.Errorf("errorShape(%s) = %v, want %v", data, got, want)
		}
	}
}

func failedResponse(code int, status, body string) *http.Response {
	return &http.Response{StatusCode: code, Status: status, Body: io.NopCloser(strings.NewReader(body))}
}

// An HTTP failure the SDK read whole shows the upstream's message when its
// error object has one, the body itself otherwise; any other failure is
// the SDK's error as it is, and the SDK's error stays the cause.
func TestOpenAIFailureText(t *testing.T) {
	t.Parallel()
	sdkErr := &openai.Error{StatusCode: 400}
	typeErr := &json.UnmarshalTypeError{Value: "string"}
	for _, tt := range []struct {
		name string
		body string
		err  error
		want string
	}{
		{"message", `{"error":{"message":"bad","type":"invalid_request_error"}}`, sdkErr,
			"error, status code: 400, status: 400 Bad Request, message: bad"},
		{"message list", `{"error":{"message":["a","b"]}}`, sdkErr,
			"error, status code: 400, status: 400 Bad Request, message: a, b"},
		{"null message", `{"error":{"message":null}}`, sdkErr,
			`error, status code: 400, status: 400 Bad Request, body: {"error":{"message":null}}`},
		{"empty object", `{"error":{}}`, sdkErr,
			`error, status code: 400, status: 400 Bad Request, body: {"error":{}}`},
		{"string error", `{"error":"rate limited"}`, typeErr,
			`error, status code: 400, status: 400 Bad Request, body: {"error":"rate limited"}`},
		{"plain text", "maintenance", sdkErr,
			"error, status code: 400, status: 400 Bad Request, body: maintenance"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := openAIFailure(failedResponse(400, "400 Bad Request", tt.body), tt.err)
			if err.Error() != tt.want || !errors.Is(err, tt.err) {
				t.Fatalf("got %q (cause %v), want %q", err, errors.Unwrap(err), tt.want)
			}
		})
	}
	broken := errors.New("upstream body interrupted")
	if err := openAIFailure(failedResponse(502, "502 Bad Gateway", ""), broken); err != broken {
		t.Fatalf("a broken read became %v", err)
	}
	if err := openAIFailure(nil, sdkErr); err != sdkErr {
		t.Fatalf("no response became %v", err)
	}
	if err := openAIFailure(failedResponse(200, "200 OK", "{}"), sdkErr); err != sdkErr {
		t.Fatalf("a 200 became %v", err)
	}
}

// A non-streamed reply is read by its content, not its content type, and
// only its first JSON value counts; invalid UTF-8 is replaced, and said so.
func TestJSONReply(t *testing.T) {
	t.Parallel()
	read := func(typ, body string) (map[string]any, bool, error) {
		raw := failedResponse(200, "200 OK", body)
		raw.Header = http.Header{"Content-Type": {typ}}
		var v map[string]any
		_, replaced, err := jsonReply("test", raw, &v)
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
	if _, _, err := jsonReply("test", raw, &v); err != nil || v["a"] != 1.0 {
		t.Fatalf("broken after the value: %v, %v", v, err)
	}
	raw = failedResponse(200, "200 OK", "{\"a\":1} \xff")
	if _, replaced, err := jsonReply("test", raw, &v); err != nil || replaced {
		t.Fatalf("invalid UTF-8 after the value: replaced %v, %v", replaced, err)
	}
	raw = &http.Response{StatusCode: 200, Header: http.Header{}, Body: &brokenAfter{strings.NewReader(`{"a":`)}}
	if _, _, err := jsonReply("test", raw, &v); err == nil || !strings.Contains(err.Error(), "connection reset") {
		t.Fatalf("broken inside the value: %v", err)
	}
}

// Keys are matched by their exact name, and a message list must be all
// strings.
func TestErrorKeysExact(t *testing.T) {
	t.Parallel()
	if errorShape([]byte(`{"Error":"extension","choices":[]}`)) {
		t.Fatal("an Error key in another case is an error")
	}
	sdkErr := &openai.Error{StatusCode: 400}
	for _, body := range []string{`{"Error":{"Message":"bad"}}`, `{"error":{"message":["bad",null]}}`} {
		err := openAIFailure(failedResponse(400, "400 Bad Request", body), sdkErr)
		if want := "error, status code: 400, status: 400 Bad Request, body: " + body; err.Error() != want {
			t.Fatalf("%s: %q", body, err)
		}
	}
}
