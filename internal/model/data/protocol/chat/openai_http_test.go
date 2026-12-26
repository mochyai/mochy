package chat

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/openai/openai-go/v3"
)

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

// Keys are matched by their exact name, and a message list must be all
// strings.
func TestOpenAIFailureErrorKeysExact(t *testing.T) {
	t.Parallel()
	sdkErr := &openai.Error{StatusCode: 400}
	for _, body := range []string{`{"Error":{"Message":"bad"}}`, `{"error":{"message":["bad",null]}}`} {
		err := openAIFailure(failedResponse(400, "400 Bad Request", body), sdkErr)
		if want := "error, status code: 400, status: 400 Bad Request, body: " + body; err.Error() != want {
			t.Fatalf("%s: %q", body, err)
		}
	}
}
