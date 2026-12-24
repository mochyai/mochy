package sse_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/run/sse"
	"github.com/mochyai/mochy/internal/runevent"
)

func TestStreamDeadlineEmitsReset(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		target   string
		wantName string
	}{
		{"profile3", "/branches/b1/events?profile=3", "mochy." + sse.StreamResetName},
		{"profile2", "/branches/b1/events", sse.StreamResetName},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			se := f.startRun(t, "o1", "t1", "b1", "r-reset", "k-reset", agentdomain.ModeAgent, "", "")
			f.emit(t, se, runevent.NewTextMessageStart("m1"))
			f.cut(t, se)

			ctx, cancel := context.WithCancelCause(context.Background())
			req := httptest.NewRequest("GET", tc.target, nil).WithContext(
				identity.WithPrincipal(ctx, kernel.Principal{Owner: "o1"}),
			)
			nw := newNotifyWriter()
			recCh := make(chan any, 1)
			go func() {
				defer func() { recCh <- recover() }()
				f.handler.ServeHTTP(nw, req)
			}()
			nw.waitFor(t, `"TEXT_MESSAGE_START"`)
			cancel(identity.ErrStreamDeadline)

			if recovered := <-recCh; recovered != nil {
				t.Fatalf("unexpected panic on stream deadline: %v", recovered)
			}
			frames := parseSSE(t, strings.NewReader(nw.body()))
			last := frames[len(frames)-1]
			if last.typ() != "CUSTOM" || last.name() != tc.wantName {
				t.Fatalf("last frame = %+v, want CUSTOM %q", last, tc.wantName)
			}
			if last.id != "" {
				t.Fatalf("stream_reset carried SSE id %q, want empty", last.id)
			}
		})
	}
}

func TestClientCancelDoesNotEmitReset(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	se := f.startRun(t, "o1", "t1", "b1", "r-cancel", "k-cancel", agentdomain.ModeAgent, "", "")
	f.emit(t, se, runevent.NewTextMessageStart("m1"))
	f.cut(t, se)

	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest("GET", "/branches/b1/events?profile=3", nil).WithContext(
		identity.WithPrincipal(ctx, kernel.Principal{Owner: "o1"}),
	)
	nw := newNotifyWriter()
	recCh := make(chan any, 1)
	go func() {
		defer func() { recCh <- recover() }()
		f.handler.ServeHTTP(nw, req)
	}()
	nw.waitFor(t, `"TEXT_MESSAGE_START"`)
	cancel()

	if recovered := <-recCh; recovered != nil {
		t.Fatalf("unexpected panic on client cancel: %v", recovered)
	}
	for _, fr := range parseSSE(t, strings.NewReader(nw.body())) {
		if fr.typ() == "CUSTOM" && strings.HasSuffix(fr.name(), sse.StreamResetName) {
			t.Fatalf("client cancel emitted stream_reset: %+v", fr)
		}
	}
}
