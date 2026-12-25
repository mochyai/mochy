package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/capture/domain"
	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/kernel"
)

// Sender records the model calls that pass through it, one recording per
// Send, byte for byte. Whose call it is comes from the request alone: the
// target's owner and the attempt's lineage, so an attempt taken over by
// another process is recorded like any other. The recording names the run
// as the client does (its admit key, the run id otherwise), which is how a
// client turn and the server calls of its run are joined. A request without an owner
// or a run (a channel probe) passes through untouched, and so does a call
// of an owner known to have opted out or one over the budget.
type Sender struct {
	Next egress.Sender
	Rec  *Recorder
}

var _ egress.Sender = Sender{}

func (s Sender) Ready(ctx context.Context, t egress.Target) egress.Readiness {
	return s.Next.Ready(ctx, t)
}

func (s Sender) Send(ctx context.Context, t egress.Target, r egress.Request) (*egress.Response, error) {
	c := s.Rec.newCall(ctx, t, r.Attempt, r.BaseURL)
	if c == nil {
		return s.Next.Send(ctx, t, r)
	}
	c.add(domain.KindLLMRequest, nil, map[string]any{"method": r.Method, "url": egress.RedactURL(r.URL),
		"content_type": r.Header.Get("Content-Type")})
	if r.Body != nil {
		c.add(domain.KindLLMRequestBody, r.Body, nil)
		c.add(domain.KindLLMRequestBodyEnd, nil, map[string]any{"reason": "", "boundary": "send"})
	}
	resp, err := s.Next.Send(ctx, t, r)
	if err != nil {
		c.seal(domain.KindLLMError, nil, errorMeta(err))
		return resp, err
	}
	c.add(domain.KindLLMResponse, nil, map[string]any{"status": resp.Status, "content_type": resp.Header.Get("Content-Type"),
		"headers": domain.SafeHeaders(resp.Header)})
	if resp.Body == nil {
		c.seal(domain.KindLLMResponseBodyEnd, nil, map[string]any{"reason": ""})
		return resp, nil
	}
	resp.Body = c.body(resp.Body)
	return resp, nil
}

// errorMeta is the llm_error of a failed call. A cancellation is the
// caller's choice, not an error of the call.
func errorMeta(err error) map[string]any {
	return map[string]any{"error": domain.RedactText(err.Error()), "canceled": errors.Is(err, context.Canceled)}
}

// body records the response as the caller reads it; its end seals the
// call: EOF, a read error, or the caller breaking off (reason "").
func (c *call) body(next iter.Seq2[[]byte, error]) iter.Seq2[[]byte, error] {
	return func(yield func([]byte, error) bool) {
		reason := ""
		defer func() { c.seal(domain.KindLLMResponseBodyEnd, nil, map[string]any{"reason": reason}) }()
		for chunk, err := range next {
			if err != nil {
				reason = err.Error()
				yield(nil, err)
				return
			}
			c.add(domain.KindLLMResponseBody, chunk, nil)
			if !yield(chunk, nil) {
				return
			}
		}
		reason = io.EOF.Error()
	}
}

// newCall starts recording one Send, or returns nil when it passes through
// unrecorded. The call seals when ctx ends, if nothing sealed it before.
// base is the channel's base URL, redacted by whoever built the request.
func (r *Recorder) newCall(ctx context.Context, t egress.Target, a egress.Attempt, base string) *call {
	if t.Owner == "" || a.Run == "" || !r.admitCall(ctx, t.Owner) {
		return nil
	}
	id, run := kernel.NewUUID(), string(a.Run)
	if a.Admit != "" {
		run = a.Admit
	}
	c := &call{rec: r, callID: id, recordingID: "server:" + id, start: r.clock.Now(),
		id: domain.Identity{UserID: string(t.Owner), ThreadID: string(a.Tree), SessionID: string(a.Branch), RunID: run},
		// A run's calls share one connection, as one recording scope did.
		connection: run}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stop = context.AfterFunc(ctx, func() { c.seal(domain.KindLLMError, nil, errorMeta(ctx.Err())) })
	config := map[string]any{"model": a.CatalogModelID, "format": a.Format}
	if base != "" {
		config["base_url"] = base
	}
	c.addLocked(domain.KindProviderConfig, nil, config)
	return c
}

// call holds the events of one model call until it seals. It seals once,
// at the response body's end, a Send error or the end of the request
// context, whichever comes first; later events are dropped.
type call struct {
	rec                             *Recorder
	id                              domain.Identity
	connection, callID, recordingID string
	start                           time.Time

	mu        sync.Mutex
	sealed    bool
	truncated bool
	seq       int64
	reserved  int64
	events    []domain.Event
	stop      func() bool
}

func (c *call) add(kind string, body []byte, meta any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.addLocked(kind, body, meta)
}

// addLocked appends one event. A body over the budget truncates the call:
// it records a truncation marker and no further body.
func (c *call) addLocked(kind string, body []byte, meta any) {
	if c.sealed {
		return
	}
	if len(body) > 0 {
		if c.truncated {
			return
		}
		if !c.rec.reserve(int64(len(body))) {
			c.truncated = true
			c.rec.noteTruncated(c)
			c.addLocked(domain.KindRecordingError, nil, map[string]string{"recording_error": domain.IncompleteTruncated})
			return
		}
		c.reserved += int64(len(body))
	}
	now := c.rec.clock.Now()
	e := domain.Event{
		Identity: c.id, ID: kernel.NewUUID(), RecordingID: c.recordingID, Source: domain.SourceServer, Kind: kind,
		ConnectionID: c.connection, CallID: c.callID, At: now.UTC(), ReceivedAt: now.UTC(),
		OffsetMS: float64(now.Sub(c.start)) / float64(time.Millisecond),
		Body:     bytes.Clone(body), // callers reuse their read buffers
	}
	if meta != nil {
		raw, err := json.Marshal(meta)
		if err != nil {
			// meta holds strings, numbers, bools and headers only.
			panic(fmt.Sprintf("capture: event meta does not encode: %v", err))
		}
		e.Meta = raw
	}
	c.seq++
	e.Sequence = c.seq
	c.events = append(c.events, e)
}

// seal appends the call's last event and hands the call to the writer.
func (c *call) seal(kind string, body []byte, meta any) {
	c.mu.Lock()
	if c.sealed {
		c.mu.Unlock()
		return
	}
	c.addLocked(kind, body, meta)
	c.sealed = true
	stop := c.stop
	c.mu.Unlock()
	if stop != nil {
		stop()
	}
	c.rec.write(c)
}
