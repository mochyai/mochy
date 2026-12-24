package wiretest

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/host/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

var nativeKeySeq atomic.Int64

type nativeAPI struct {
	*client
	srv *httptest.Server
}

func startNative(t *testing.T, db store.DB, opt wire.Options) *nativeAPI {
	t.Helper()
	rt := assembleWith(t, db, opt)
	if err := rt.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(rt.Handler())
	t.Cleanup(srv.Close)
	return &nativeAPI{client: &client{t: t, h: rt.Handler(), credential: token}, srv: srv}
}

func startNativeClient(t *testing.T, db store.DB, up *fakeoai.Server, opt wire.Options) *nativeAPI {
	t.Helper()
	s := startNative(t, db, opt)
	s.client = clientAs(t, s.h, up, token)
	return s
}

type nativeAdmission struct {
	Run    string `json:"run"`
	Exec   string `json:"exec"`
	Tree   string `json:"tree"`
	Branch string `json:"branch"`
}

type nativeEvent struct {
	Type      string          `json:"type"`
	Name      string          `json:"name"`
	Delta     string          `json:"delta"`
	Code      string          `json:"code"`
	MessageID string          `json:"messageId"`
	Value     json.RawMessage `json:"value"`
	Raw       string          `json:"-"`
}

func (e nativeEvent) discard() (string, bool) {
	if e.Type != "CUSTOM" || e.Name != "round_discard" {
		return "", false
	}
	var v struct {
		MessageID string `json:"message_id"`
	}
	if err := json.Unmarshal(e.Value, &v); err != nil {
		return "", true
	}
	return v.MessageID, true
}

func (e nativeEvent) terminal() bool { return e.Type == "RUN_FINISHED" || e.Type == "RUN_ERROR" }

type nativeStream struct {
	t      *testing.T
	cancel context.CancelFunc
	events chan nativeEvent
	err    error
}

func (s *nativeAPI) openStream(adm nativeAdmission) *nativeStream {
	s.t.Helper()
	return s.openStreamCtx(s.t.Context(), adm)
}

func (s *nativeAPI) openStreamBy(adm nativeAdmission, deadline time.Time) *nativeStream {
	s.t.Helper()
	ctx, cancel := context.WithDeadline(s.t.Context(), deadline)
	st := s.openStreamCtx(ctx, adm)
	s.t.Cleanup(cancel)
	return st
}

func (s *nativeAPI) openStreamCtx(parent context.Context, adm nativeAdmission) *nativeStream {
	s.t.Helper()
	ctx, cancel := context.WithCancel(parent)
	q := url.Values{"run": {adm.Run}, "profile": {"3"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		s.srv.URL+"/api/branches/"+url.PathEscape(adm.Branch)+"/events?"+q.Encode(), nil)
	if err != nil {
		cancel()
		s.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+s.credential)
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		cancel()
		s.t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		b, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		cancel()
		s.t.Fatalf("open stream = %d %s (readErr=%v)", resp.StatusCode, b, readErr)
	}
	st := &nativeStream{t: s.t, cancel: cancel, events: make(chan nativeEvent, 256)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer resp.Body.Close()
		defer close(st.events)
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 64<<10), 4<<20)
		var data []string
		for sc.Scan() {
			line := sc.Text()
			switch {
			case line == "":
				if len(data) == 0 {
					continue
				}
				raw := strings.Join(data, "\n")
				e := nativeEvent{Raw: raw}
				if err := json.Unmarshal([]byte(raw), &e); err != nil {
					st.err = fmt.Errorf("event %q: %w", raw, err)
					return
				}
				e.Name = strings.TrimPrefix(e.Name, "mochy.")
				data = nil
				if e.Type == "CUSTOM" && e.Name == "replay_end" {
					continue
				}
				select {
				case st.events <- e:
				case <-ctx.Done():
					st.err = ctx.Err()
					return
				}
			case strings.HasPrefix(line, "data:"):
				data = append(data, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
			}
		}
		st.err = sc.Err()
	}()
	s.t.Cleanup(func() {
		st.cancel()
		<-done
	})
	return st
}

func (st *nativeStream) next() (nativeEvent, bool) {
	st.t.Helper()
	e, ok := <-st.events
	if !ok {
		if st.err != nil {
			st.t.Fatalf("read stream: %v", st.err)
		}
		return nativeEvent{}, false
	}
	return e, true
}

func (st *nativeStream) until(pred func(nativeEvent) bool) []nativeEvent {
	st.t.Helper()
	var out []nativeEvent
	for {
		e, ok := st.next()
		if !ok {
			st.t.Fatalf("stream ended before predicate matched: %s", nativeEventTypes(out))
		}
		out = append(out, e)
		if pred(e) {
			return out
		}
	}
}

func (st *nativeStream) toEnd() []nativeEvent {
	st.t.Helper()
	return st.until(nativeEvent.terminal)
}

func (st *nativeStream) toEndBy(deadline time.Time) []nativeEvent {
	st.t.Helper()
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	var out []nativeEvent
	for {
		select {
		case e, ok := <-st.events:
			if !ok {
				if st.err != nil {
					st.t.Fatalf("read stream before terminal event: %v (got %s)", st.err, nativeEventTypes(out))
				}
				st.t.Fatalf("stream ended before terminal event: %s", nativeEventTypes(out))
			}
			out = append(out, e)
			if e.terminal() {
				return out
			}
		case <-timer.C:
			st.cancel()
			st.t.Fatalf("no terminal event by deadline; got %s", nativeEventTypes(out))
		}
	}
}

func nativeEventTypes(es []nativeEvent) string {
	out := make([]string, len(es))
	for i, e := range es {
		if e.Name != "" {
			out[i] = e.Type + ":" + e.Name
		} else {
			out[i] = e.Type
		}
	}
	return strings.Join(out, " ")
}

func nativeText(es []nativeEvent) string {
	var kept []nativeEvent
	for _, e := range es {
		if m, ok := e.discard(); ok {
			kept = slices.DeleteFunc(kept, func(k nativeEvent) bool { return m != "" && k.MessageID == m })
			continue
		}
		kept = append(kept, e)
	}
	var b strings.Builder
	for _, e := range kept {
		if e.Type == "TEXT_MESSAGE_CONTENT" {
			b.WriteString(e.Delta)
		}
	}
	return b.String()
}

func nativeDiscards(es []nativeEvent) []string {
	var out []string
	for _, e := range es {
		if m, ok := e.discard(); ok {
			out = append(out, m)
		}
	}
	return out
}

func nativeModelNotices(t *testing.T, es []nativeEvent) []string {
	t.Helper()
	var out []string
	for _, e := range es {
		if e.Type != "CUSTOM" {
			continue
		}
		var v struct {
			Attempt  int    `json:"attempt"`
			Channel  string `json:"channel"`
			From     string `json:"from_provider_name"`
			To       string `json:"to_provider_name"`
			Reason   string `json:"reason"`
			StopKind string `json:"kind"`
		}
		if err := json.Unmarshal(e.Value, &v); err != nil {
			t.Fatalf("%s value %s: %v", e.Name, e.Value, err)
		}
		switch e.Name {
		case "run_retry":
			out = append(out, fmt.Sprintf("retry:%s:%d", v.Channel, v.Attempt))
		case "provider_fallback":
			out = append(out, fmt.Sprintf("fallback:%s>%s:%s", v.From, v.To, v.Reason))
		case "run_stopped":
			out = append(out, fmt.Sprintf("stopped:%s:%s", v.Channel, v.StopKind))
		}
	}
	return out
}

func nativeMessage(preset, text string) map[string]any {
	return map[string]any{
		"key":     fmt.Sprintf("wiretest-key-%d", nativeKeySeq.Add(1)),
		"message": map[string]any{"content": text},
		"agent":   map[string]any{"preset_id": preset},
	}
}

func (s *nativeAPI) newTree(preset, text string) nativeAdmission {
	s.t.Helper()
	var a nativeAdmission
	s.call(http.MethodPost, "/api/trees", nativeMessage(preset, text), http.StatusAccepted, &a)
	return a
}

func (s *nativeAPI) sendMessage(branch, preset, text string) nativeAdmission {
	s.t.Helper()
	var a nativeAdmission
	s.call(http.MethodPost, "/api/branches/"+branch+"/messages", nativeMessage(preset, text), http.StatusAccepted, &a)
	return a
}

type nativeEntry struct {
	Kind string `json:"kind"`
	Body struct {
		Role       string `json:"role"`
		Incomplete bool   `json:"incomplete"`
		Superseded bool   `json:"superseded"`
		Parts      []struct {
			Text string `json:"text"`
		} `json:"parts"`
	} `json:"body"`
	Raw json.RawMessage `json:"-"`
}

func (e nativeEntry) text() string {
	var b strings.Builder
	for _, p := range e.Body.Parts {
		b.WriteString(p.Text)
	}
	return b.String()
}

func nativeTexts(es []nativeEntry) string {
	out := make([]string, len(es))
	for i, e := range es {
		out[i] = e.text()
	}
	return strings.Join(out, "|")
}

func (s *nativeAPI) nativeHistory(branch string) []nativeEntry {
	s.t.Helper()
	var out struct {
		Entries []json.RawMessage `json:"entries"`
	}
	s.call(http.MethodGet, "/api/branches/"+branch+"/history", nil, http.StatusOK, &out)
	es := make([]nativeEntry, 0, len(out.Entries))
	for _, raw := range out.Entries {
		var e nativeEntry
		if err := json.Unmarshal(raw, &e); err != nil {
			s.t.Fatalf("history entry %s: %v", raw, err)
		}
		if e.Kind == "node" && e.Body.Role == "injection" || e.Kind == "context_epoch" || e.Kind == "context_delta" {
			continue
		}
		e.Raw = raw
		es = append(es, e)
	}
	return es
}

func (s *nativeAPI) latestRunStatus(branch string) string {
	s.t.Helper()
	var out struct {
		Trees map[string]struct {
			Branches []struct {
				Branch    string `json:"branch_id"`
				LatestRun *struct {
					Status string `json:"status"`
				} `json:"latest_run"`
			} `json:"branches"`
		} `json:"trees"`
	}
	s.call(http.MethodGet, "/api/activity/list", nil, http.StatusOK, &out)
	for _, tr := range out.Trees {
		for _, b := range tr.Branches {
			if b.Branch == branch {
				if b.LatestRun == nil {
					return ""
				}
				return b.LatestRun.Status
			}
		}
	}
	s.t.Fatalf("branch %s not in activity list", branch)
	return ""
}

func (s *nativeAPI) configureTwoChannels(first, second *fakeoai.Server) string {
	s.t.Helper()
	var m struct {
		ID      string `json:"id"`
		Version int    `json:"version"`
	}
	s.call(http.MethodPost, "/api/catalog", map[string]any{
		"name": "Fake",
		"capabilities": map[string]any{
			"in": []string{"text"}, "out": []string{"text"}, "context_window": 128000, "max_output": 8192,
		},
	}, http.StatusCreated, &m)
	for _, ch := range []struct {
		name string
		up   *fakeoai.Server
	}{{"first", first}, {"second", second}} {
		var created struct {
			ID string `json:"id"`
		}
		s.call(http.MethodPost, "/api/channels", map[string]any{
			"name": ch.name, "base_url": ch.up.URL(), "format": "openai",
			"location": map[string]any{"kind": "server"}, "key": map[string]any{"plain": "sk-" + ch.name},
		}, http.StatusCreated, &created)
		s.call(http.MethodPost, "/api/catalog/"+m.ID+"/bind", map[string]any{
			"version": m.Version, "channel": created.ID, "upstream": "fake-model",
		}, http.StatusOK, &m)
	}
	var a struct {
		ID string `json:"id"`
	}
	s.call(http.MethodPost, "/api/agents", map[string]any{
		"id": "two-chan",
		"spec": map[string]any{
			"name": "two-chan", "instructions": "test", "model": m.ID,
			"mode": "chat", "tool_groups": []string{}, "skills": []string{},
		},
	}, http.StatusCreated, &a)
	return a.ID
}

// TestUpstreamKeeps503 verifies through the full assembled stack on both
// SQLite and PostgreSQL that when every channel answers 503 forever, the cold
// primary fails fast silently (3 calls) before falling back to the last-resort
// channel which retries 10 times (11 attempts) visibly, the run ends with one
// RUN_ERROR and no half message, history keeps the user's message and failure,
// the activity list reports failed, and the branch accepts the next message.
func TestUpstreamKeeps503(t *testing.T) {
	t.Parallel()
	const (
		coldAttempts = 3
		wantRetries  = 10
		lastAttempts = wantRetries + 1
	)
	matrix.Run(t, wire.Migrations(), func(t *testing.T, db store.DB) {
		first := fakeoai.New(t, fakeoai.Times(coldAttempts, fakeoai.Fail(503, "overloaded"))...)
		second := fakeoai.New(t, fakeoai.Times(lastAttempts, fakeoai.Fail(503, "overloaded"))...)
		s := startNative(t, db, wire.Options{RetryBackoff: func(int) time.Duration { return 0 }})
		preset := s.configureTwoChannels(first, second)

		adm := s.newTree(preset, "hello")
		st := s.openStream(adm)
		es := st.toEnd()

		var want []string
		want = append(want, "fallback:first>second:retries_exhausted")
		for i := 1; i <= wantRetries; i++ {
			want = append(want, fmt.Sprintf("retry:second:%d", i))
		}
		want = append(want, "stopped:second:all_channels_failed")
		if got := nativeModelNotices(t, es); !slices.Equal(got, want) {
			t.Fatalf("notices\n got %v\nwant %v", got, want)
		}
		errs := 0
		for _, e := range es {
			if e.Type == "RUN_ERROR" {
				errs++
			}
			if e.Type == "RUN_FINISHED" || strings.HasPrefix(e.Type, "TEXT_MESSAGE") {
				t.Fatalf("a failed run shows %s: %s", e.Type, nativeEventTypes(es))
			}
		}
		if end := es[len(es)-1]; errs != 1 || end.Type != "RUN_ERROR" || end.Code == "" {
			t.Fatalf("RUN_ERROR x%d, ends with %s", errs, end.Raw)
		}
		if e, ok := st.next(); ok {
			t.Fatalf("stream continued after RUN_ERROR with %s", e.Raw)
		}
		if a, b := len(first.ChatRequests()), len(second.ChatRequests()); a != coldAttempts || b != lastAttempts {
			t.Fatalf("calls: first %d, second %d, want %d and %d", a, b, coldAttempts, lastAttempts)
		}

		h := s.nativeHistory(adm.Branch)
		if len(h) != 2 || h[0].Kind != "node" || h[0].Body.Role != "user" || h[0].text() != "hello" || h[1].Kind != "failure" {
			t.Fatalf("history = %s, want user message and one failure", nativeTexts(h))
		}
		var failure struct {
			Body struct {
				Kind string `json:"kind"`
				Stop struct {
					Kind    string `json:"kind"`
					Channel string `json:"channel"`
				} `json:"stop"`
			} `json:"body"`
		}
		if err := json.Unmarshal(h[1].Raw, &failure); err != nil {
			t.Fatal(err)
		}
		if f := failure.Body; f.Kind != "unavailable" || f.Stop.Kind != "all_channels_failed" || f.Stop.Channel != "second" {
			t.Fatalf("failure %s", h[1].Raw)
		}
		if got := s.latestRunStatus(adm.Branch); got != "failed" {
			t.Fatalf("activity status = %q, want failed", got)
		}

		first.Enqueue(fakeoai.Text("back"))
		again := s.sendMessage(adm.Branch, preset, "again")
		if got := nativeText(s.openStream(again).toEnd()); got != "back" {
			t.Fatalf("next message got %q, want back", got)
		}
	})
}

// TestBadUpstreamStreamsRetryAndDiscard verifies broken wire streams
// (malformed chunk, mid-stream cut) and multi-byte chunk reassembly through
// the full HTTP stack with zero retry backoff, explicitly asserting the
// round_discard withdrawal frame before the retried reply.
func TestBadUpstreamStreamsRetryAndDiscard(t *testing.T) {
	t.Parallel()
	const mixed = "héllo wörld 日本語"
	retried := []struct {
		name        string
		bad         fakeoai.Reply
		wantDiscard bool
	}{
		{"a chunk that is not JSON before text", fakeoai.Reply{Content: []string{"par", "tial"}, Inject: fakeoai.MalformedChunk, InjectBefore: 1}, false},
		{"a connection cut before text", fakeoai.Reply{Content: []string{"par", "tial", "ly"}, CutAfter: 1}, false},
		{"a chunk that is not JSON after partial text", fakeoai.Reply{Content: []string{"par", "tial"}, Inject: fakeoai.MalformedChunk, InjectBefore: 2}, true},
		{"a connection cut after partial text", fakeoai.Reply{Content: []string{"par", "tial", "ly"}, CutAfter: 2}, true},
	}
	for _, tc := range retried {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			matrix.One(t, wire.Migrations(), func(t *testing.T, db store.DB) {
				up := fakeoai.New(t, tc.bad, fakeoai.Text("good"))
				s := startNativeClient(t, db, up, wire.Options{RetryBackoff: func(int) time.Duration { return 0 }})

				adm := s.newTree(s.agent, "hello")
				es := s.openStream(adm).toEnd()
				if got := nativeModelNotices(t, es); !slices.Equal(got, []string{"retry:test:1"}) {
					t.Fatalf("notices %v, want [retry:test:1]", got)
				}
				var starts []string
				for _, e := range es {
					if e.Type == "TEXT_MESSAGE_START" {
						starts = append(starts, e.MessageID)
					}
				}
				discards := nativeDiscards(es)
				if tc.wantDiscard {
					if len(starts) != 2 || starts[0] == starts[1] || !slices.Equal(discards, []string{starts[0]}) {
						t.Fatalf("round_discard = %v, starts = %v, events = %s", discards, starts, nativeEventTypes(es))
					}
				} else {
					if len(discards) != 0 || len(starts) != 1 {
						t.Fatalf("unexpected discard %v or starts %v: %s", discards, starts, nativeEventTypes(es))
					}
				}
				if end := es[len(es)-1]; end.Type != "RUN_FINISHED" || nativeText(es) != "good" {
					t.Fatalf("ended with %s, text %q: %s", end.Raw, nativeText(es), nativeEventTypes(es))
				}
				if n := len(up.ChatRequests()); n != 2 {
					t.Fatalf("upstream calls = %d, want 2", n)
				}
				h := s.nativeHistory(adm.Branch)
				if tc.wantDiscard {
					// Partial text shown before a mid-stream cut is preserved as a
					// superseded incomplete node ahead of the final reply.
					if got := nativeTexts(h); got != "hello|par|good" {
						t.Fatalf("history = %q, want hello|par|good", got)
					}
					if !h[1].Body.Superseded || !h[1].Body.Incomplete || h[2].Body.Superseded || h[2].Body.Incomplete {
						t.Fatalf("history flags: par=(superseded=%v incomplete=%v), good=(superseded=%v incomplete=%v)",
							h[1].Body.Superseded, h[1].Body.Incomplete, h[2].Body.Superseded, h[2].Body.Incomplete)
					}
				} else {
					if got := nativeTexts(h); got != "hello|good" {
						t.Fatalf("history = %q, want hello|good", got)
					}
					if h[1].Body.Superseded || h[1].Body.Incomplete {
						t.Fatalf("final reply flags: superseded=%v incomplete=%v", h[1].Body.Superseded, h[1].Body.Incomplete)
					}
				}
			})
		})
	}

	t.Run("multi-byte text over several chunks", func(t *testing.T) {
		t.Parallel()
		matrix.Run(t, wire.Migrations(), func(t *testing.T, db store.DB) {
			up := fakeoai.New(t, fakeoai.Reply{Content: strings.SplitAfter(mixed, " ")})
			s := startNativeClient(t, db, up, wire.Options{})

			adm := s.newTree(s.agent, "hello")
			es := s.openStream(adm).toEnd()
			if end := es[len(es)-1]; end.Type != "RUN_FINISHED" || nativeText(es) != mixed {
				t.Fatalf("ended with %s, text %q", end.Raw, nativeText(es))
			}
			if len(nativeModelNotices(t, es)) != 0 || len(up.ChatRequests()) != 1 {
				t.Fatalf("notices %v, calls %d", nativeModelNotices(t, es), len(up.ChatRequests()))
			}
			if got := nativeTexts(s.nativeHistory(adm.Branch)); got != "hello|"+mixed {
				t.Fatalf("history = %q", got)
			}
		})
	})
}
