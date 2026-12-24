package app

import (
	"context"
	"errors"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/runevent"
)

func TestCallErrorFailureKind(t *testing.T) {
	t.Parallel()
	cases := []struct {
		class domain.FailureClass
		want  runevent.FailureKind
	}{
		{domain.FailAuth, runevent.FailureAuth},
		{domain.FailRateLimited, runevent.FailureRateLimited},
		{domain.FailQuota, runevent.FailureQuota},
		{domain.FailUnavailable, runevent.FailureUnavailable},
		{domain.FailBadRequest, runevent.FailureBadRequest},
		{domain.FailContextOverflow, runevent.FailureContextOverflow},
		{domain.FailContentFiltered, runevent.FailureContentFiltered},
		{domain.FailInterrupted, runevent.FailureInterrupted},
		{"other", runevent.FailureInternal},
	}
	for _, c := range cases {
		e := &CallError{Class: c.class, Err: errFake}
		if got := e.FailureKind(); got != c.want {
			t.Errorf("%s: kind = %s, want %s", c.class, got, c.want)
		}
		if e.Retryable() {
			t.Errorf("%s: retryable after failover", c.class)
		}
	}
}

// The agent sees the error ADK hands back after failover gave up.
func TestCallErrorFromAgent(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		script map[string][]reply
		stream bool
		want   CallError
		isErr  error
	}{
		{name: "fails after one streamed chunk",
			script: map[string][]reply{"a": midStream(11), "b": midStream(11)},
			stream: true, want: CallError{Class: domain.FailInterrupted, Status: 200, MidStream: true}, isErr: errFake},
		{name: "rejected before output",
			script: map[string][]reply{"a": failing(11, 400, `{"error":"bad"}`), "b": failing(11, 400, `{"error":"bad"}`)},
			stream: true, want: CallError{Class: domain.FailBadRequest, Status: 400}},
		{name: "every candidate unavailable",
			script: map[string][]reply{"a": failing(11, 503, ""), "b": failing(11, 503, "")},
			want:   CallError{Class: domain.FailUnavailable, Status: 503}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newBindEnv(t, "a", "b")
			e.sender.script = c.script
			b, err := e.router.Bind(context.Background(), e.spec)
			if err != nil {
				t.Fatal(err)
			}
			n := 0
			_, err = agentRun(t, b, c.stream, &n)
			var ce *CallError
			if !errors.As(err, &ce) {
				t.Fatalf("err = %v, want a *CallError", err)
			}
			if ce.Class != c.want.Class || ce.Status != c.want.Status || ce.MidStream != c.want.MidStream {
				t.Fatalf("got {%s %d mid=%v}, want {%s %d mid=%v}",
					ce.Class, ce.Status, ce.MidStream, c.want.Class, c.want.Status, c.want.MidStream)
			}
			if ce.FailureKind() != c.want.FailureKind() {
				t.Fatalf("kind = %s, want %s", ce.FailureKind(), c.want.FailureKind())
			}
			if c.isErr != nil && !errors.Is(err, c.isErr) {
				t.Fatalf("errors.Is(%v, %v) = false", err, c.isErr)
			}
		})
	}
}

func TestCanceledCallIsNotCallError(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a", "b")
	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	e.sender.onSend = cancel
	e.sender.script = map[string][]reply{"a": {{sendErr: context.Canceled}}}
	_, err = b.Model.Generate(ctx, []*schema.Message{schema.UserMessage("hi")})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	var ce *CallError
	if errors.As(err, &ce) {
		t.Fatalf("a stop surfaced as model failure %v", ce)
	}
	if got := e.usage.events; len(got) != 2 || got[1] != "finish:a:canceled" {
		t.Fatalf("usage = %v, want the attempt finished as canceled", got)
	}
}
