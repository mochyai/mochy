package app

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/cloudwego/eino/schema"
)

// A stream stopped while its upstream still delivers chunks shows none of
// them: the stop ends it as cancelled (difftest s5-stop, cancel by run).
func TestStreamStoppedDropsLateChunks(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a")
	e.sender.script["a"] = []reply{{status: 200, body: []string{"never ", "sent"}}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.sender.onSend = cancel
	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	sr, err := b.Model.Stream(ctx, []*schema.Message{schema.UserMessage("hi")})
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Stream err = %v, want context.Canceled", err)
		}
		return
	}
	defer sr.Close()
	for {
		m, err := sr.Recv()
		if errors.Is(err, io.EOF) {
			t.Fatal("stream ended without the stop")
		}
		if err != nil {
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("Recv err = %v, want context.Canceled", err)
			}
			return
		}
		if m.Content != "" {
			t.Fatalf("chunk %q shown after the stop", m.Content)
		}
	}
}
