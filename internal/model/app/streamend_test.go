package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"testing"

	"github.com/mochyai/mochy/internal/model/domain"
)

// A stream ends only at io.EOF itself. A failure whose cause is an EOF (a
// connection the upstream dropped) fails the call, before any chunk or
// after one, and is not an empty reply.
func TestWrappedEOFIsAFailure(t *testing.T) {
	t.Parallel()
	dropped := fmt.Errorf("send request: egress: unreachable: %w", io.EOF)
	for _, tt := range []struct {
		name string
		body []string
	}{{"before any chunk", nil}, {"after a chunk", []string{"partial"}}} {
		t.Run(tt.name, func(t *testing.T) {
			e := newBindEnv(t, "a")
			e.chats.streamErr = dropped
			e.sender.script["a"] = []reply{{status: 200, body: tt.body}}
			b, err := e.router.Bind(context.Background(), e.spec)
			if err != nil {
				t.Fatal(err)
			}
			switches := 0
			_, err = agentRun(t, b, true, &switches)
			var ce *CallError
			if !errors.As(err, &ce) || ce.Class != domain.FailInterrupted {
				t.Fatalf("err %v, want an interrupted call", err)
			}
			if !e.usage.paired() || e.usage.events[len(e.usage.events)-1] != "finish:a:failed" {
				t.Fatalf("usage %v", e.usage.events)
			}
		})
	}
}
