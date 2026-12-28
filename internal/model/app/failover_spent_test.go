package app

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/mochyai/mochy/internal/llm"
)

var errOutsideModel = errors.New("failure outside the model call")

// failSecondCall fails the model's second call before it reaches the
// candidate, as a wrapper does when its own work fails.
type failSecondCall struct {
	calls int
}

func (h *failSecondCall) wrap(m llm.BaseChatModel) llm.BaseChatModel {
	return &failingSecond{inner: m, h: h}
}

type failingSecond struct {
	inner llm.BaseChatModel
	h     *failSecondCall
}

func (f *failingSecond) fail() bool {
	f.h.calls++
	return f.h.calls == 2
}

func (f *failingSecond) Generate(ctx context.Context, in []*llm.Message, opts ...llm.ModelOption) (*llm.Message, error) {
	if f.fail() {
		return nil, errOutsideModel
	}
	return f.inner.Generate(ctx, in, opts...)
}

func (f *failingSecond) Stream(ctx context.Context, in []*llm.Message, opts ...llm.ModelOption) (*llm.StreamReader[*llm.Message], error) {
	if f.fail() {
		return nil, errOutsideModel
	}
	return f.inner.Stream(ctx, in, opts...)
}

// A failover decision belongs to the failure that produced it. Once the
// retry it ordered has been taken, an error that did not come from a call
// of the model carries no decision and ends the call instead of ordering
// another retry.
func TestFailoverDecisionIsTakenOnce(t *testing.T) {
	t.Parallel()
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%v", stream), func(t *testing.T) {
			e := newBindEnv(t, "a")
			e.sender.script = map[string][]reply{"a": failing(1, 503, "down")}
			b, err := e.router.Bind(context.Background(), e.spec)
			if err != nil {
				t.Fatal(err)
			}
			n := 0
			h := &failSecondCall{}
			_, err = agentRunWith(t, b, stream, &n, []*llm.Message{llm.UserMessage("hi")}, h.wrap)
			if !errors.Is(err, errOutsideModel) || n != 1 {
				t.Fatalf("err = %v after %d failover models; want the outside failure after the one retry", err, n)
			}
		})
	}
}
