package protocol

import (
	"io"
	"strings"
	"testing"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

// countingBody is an event stream that counts the events read from it.
type countingBody struct {
	r      io.Reader
	closed bool
}

func (b *countingBody) Read(p []byte) (int, error) { return b.r.Read(p) }
func (b *countingBody) Close() error               { b.closed = true; return nil }

// Once the reader has left, the pump sends nothing more and reads no
// further.
func TestPumpStopsWhenTheReaderLeaves(t *testing.T) {
	t.Parallel()
	body := &countingBody{r: strings.NewReader(strings.Repeat("data: x\n\n", 100))}
	sr, sw := schema.Pipe[*einomodel.CallbackOutput](8)
	sr.Close()
	handled := 0
	pumpEvents(body, sw, &einomodel.Config{}, "test", func(emit func(*schema.Message)) eventRow {
		return eventRow{handle: func([]byte) (bool, error) {
			handled++
			emit(&schema.Message{Role: schema.Assistant, Content: "x"})
			return false, nil
		}}
	})
	if handled != 1 || !body.closed {
		t.Fatalf("handled %d events after the reader left, body closed %t", handled, body.closed)
	}
}
