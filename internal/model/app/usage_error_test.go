package app

import (
	"context"
	"errors"
	"testing"

	"github.com/cloudwego/eino/schema"
)

// A non-streamed reply cancelled after it billed settles what it billed,
// once, as cancelled.
func TestGenerateCancelledAfterBillingSettlesItsUsage(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.chats.beforeErr = cancel
	e.chats.generateErr = &UsageError{Usage: schema.TokenUsage{PromptTokens: 9, CompletionTokens: 4, TotalTokens: 13},
		Err: context.Canceled}
	b, err := e.router.Bind(ctx, e.spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Model.Generate(ctx, []*schema.Message{schema.UserMessage("hi")}); err == nil {
		t.Fatal("the cancelled reply passed")
	}
	if len(e.usage.canceledUsage) != 1 {
		t.Fatalf("cancelled finishes %v: %v", e.usage.canceledUsage, e.usage.events)
	}
	if u := e.usage.canceledUsage[0]; u.Input != 9 || u.Output != 4 {
		t.Fatalf("settled %+v, want input 9 output 4", u)
	}
	if !e.usage.paired() {
		t.Fatalf("usage %v", e.usage.events)
	}
}

// A non-streamed reply that failed after billing settles what it billed,
// once, with the failure.
func TestGenerateFailureSettlesItsBilledUsage(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a")
	e.chats.generateErr = &UsageError{Usage: schema.TokenUsage{PromptTokens: 9, CompletionTokens: 4, TotalTokens: 13},
		Err: errors.New("protocol: response failed: invalid_prompt: refused")}
	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Model.Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")}); err == nil {
		t.Fatal("the failed reply passed")
	}
	if len(e.usage.failedUsage) == 0 {
		t.Fatalf("no failed finish: %v", e.usage.events)
	}
	if u := e.usage.failedUsage[0]; u.Input != 9 || u.Output != 4 {
		t.Fatalf("settled %+v, want input 9 output 4", u)
	}
	if !e.usage.paired() {
		t.Fatalf("usage %v", e.usage.events)
	}
}

// A whole reply that billed and was then cancelled, before the call
// returned, settles what it billed, once, as cancelled.
func TestGenerateReplyCancelledBeforeReturnSettlesItsUsage(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.chats.frames = []*schema.TokenUsage{{PromptTokens: 9, CompletionTokens: 4, TotalTokens: 13}}
	e.chats.afterReply = cancel
	b, err := e.router.Bind(ctx, e.spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Model.Generate(ctx, []*schema.Message{schema.UserMessage("hi")}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want the cancel", err)
	}
	if len(e.usage.canceledUsage) != 1 {
		t.Fatalf("cancelled finishes %v: %v", e.usage.canceledUsage, e.usage.events)
	}
	if u := e.usage.canceledUsage[0]; u.Input != 9 || u.Output != 4 {
		t.Fatalf("settled %+v, want input 9 output 4", u)
	}
	if !e.usage.paired() {
		t.Fatalf("usage %v", e.usage.events)
	}
}

// A stream that fails before it opens, after its row billed (one that
// streams by generating first), settles what it billed, once.
func TestStreamBilledBeforeOpenSettlesItsUsage(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a")
	e.chats.streamOpenErr = &UsageError{Usage: schema.TokenUsage{PromptTokens: 9, CompletionTokens: 4, TotalTokens: 13},
		Err: errors.New("protocol: reply blocked: SAFETY")}
	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Model.Stream(context.Background(), []*schema.Message{schema.UserMessage("hi")}); err == nil {
		t.Fatal("the failed stream passed")
	}
	if len(e.usage.failedUsage) != 1 {
		t.Fatalf("failed finishes %v: %v", e.usage.failedUsage, e.usage.events)
	}
	if u := e.usage.failedUsage[0]; u.Input != 9 || u.Output != 4 {
		t.Fatalf("settled %+v, want input 9 output 4", u)
	}
	if !e.usage.paired() {
		t.Fatalf("usage %v", e.usage.events)
	}
}

// detailedError is an error value of a type Go cannot compare, as an SDK's
// error with a list of details is.
type detailedError struct{ details []string }

func (e detailedError) Error() string { return "upstream refused: " + e.details[0] }

// A client's error of a type that cannot be compared fails the call like
// any other.
func TestGenerateFailsWithAnIncomparableError(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a")
	e.chats.generateErr = detailedError{details: []string{"bad request"}}
	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Model.Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")}); err == nil {
		t.Fatal("the failed reply passed")
	}
	if !e.usage.paired() {
		t.Fatalf("usage %v", e.usage.events)
	}
}
