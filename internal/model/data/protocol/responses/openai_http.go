package responses

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"

	"github.com/mochyai/mochy/internal/model/data/protocol/codec"
)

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
	if m, ok := codec.ErrorMessage(body); ok {
		return &codec.HTTPFailure{Text: head + ", message: " + m, Cause: err}
	}
	return &codec.HTTPFailure{Text: head + ", body: " + string(body), Cause: err}
}

// streamOptions are the openai-family rows' options for a streamed call:
// the SDK sends stream set, asks for an event stream, and hands back the
// raw response for the row to frame.
func streamOptions(raw **http.Response) []option.RequestOption {
	return []option.RequestOption{option.WithJSONSet("stream", true),
		option.WithHeader("Accept", "text/event-stream"), option.WithResponseBodyInto(raw)}
}
