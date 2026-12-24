package app

import (
	"context"
	"errors"
	"testing"
)

// textFitOutput marks the fake upstream's window rejection; the body also
// classifies as context overflow, as Anthropic's does.
const textFitOutput = "exceed context limit"

const fitRejection = `{"type":"error","error":{"type":"invalid_request_error","message":"input length and max_tokens exceed context limit: 188240 + 128000 > 200000"}}`

// Old TestClaudeShrinksOutputToWindow at the call: a client's
// OutputTooLong is sent once more on the same channel asking for the
// budget it named, silently: no retry announced, no switch, both requests
// in usage.
func TestOutputTooLongRetriesWithItsBudget(t *testing.T) {
	t.Parallel()
	for _, stream := range []bool{false, true} {
		e := newBindEnv(t, "a", "b")
		e.chats.fit = 10760
		e.sender.script["a"] = []reply{{status: 400, body: []string{fitRejection}}}
		var log noticeLog
		e.spec.Notices = &log
		b, err := e.router.Bind(context.Background(), e.spec)
		if err != nil {
			t.Fatal(err)
		}
		switches := 0
		if _, err := agentRun(t, b, stream, &switches); err != nil {
			t.Fatalf("stream=%v: %v", stream, err)
		}
		retries, _ := log.snapshot()
		if got := e.sender.channels(); len(got) != 2 || got[0] != "a" || got[1] != "a" || switches != 0 {
			t.Fatalf("stream=%v: sent %v, switches %d", stream, got, switches)
		}
		if n := len(e.chats.configs); n != 2 || e.chats.configs[0].MaxOutput != 0 || e.chats.configs[1].MaxOutput != 10760 {
			t.Fatalf("stream=%v: configs %+v", stream, e.chats.configs)
		}
		if len(retries) != 0 {
			t.Fatalf("stream=%v: retries %+v", stream, retries)
		}
		if !e.usage.paired() || e.usage.events[1] != "finish:a:failed" {
			t.Fatalf("stream=%v: usage %v", stream, e.usage.events)
		}
	}
}

// The budget is asked for once per request: rejected again, the request
// fails as the context overflow it classifies as, which ends the call for
// the run to compact: no retry, no switch.
func TestOutputTooLongTwiceIsOverflow(t *testing.T) {
	t.Parallel()
	for _, stream := range []bool{false, true} {
		e := newBindEnv(t, "a", "b")
		e.chats.fit = 10760
		rejected := reply{status: 400, body: []string{fitRejection}}
		e.sender.script["a"] = []reply{rejected, rejected}
		var log noticeLog
		e.spec.Notices = &log
		b, err := e.router.Bind(context.Background(), e.spec)
		if err != nil {
			t.Fatal(err)
		}
		switches := 0
		_, err = agentRun(t, b, stream, &switches)
		var ce *CallError
		if !errors.As(err, &ce) || ce.Class != "context_overflow" {
			t.Fatalf("stream=%v: err %v", stream, err)
		}
		retries, _ := log.snapshot()
		if got := e.sender.channels(); len(got) != 2 || len(retries) != 0 || switches != 0 {
			t.Fatalf("stream=%v: sent %v, retries %+v, switches %d", stream, got, retries, switches)
		}
		if !e.usage.paired() {
			t.Fatalf("stream=%v: usage %v", stream, e.usage.events)
		}
	}
}
