package protocol_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/llm"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

const realKey = "sk-real-upstream-key-1234"

// upstream is a Sender that sends over plain HTTP to fakeoai, putting the
// real key where Auth says, as a server-side Sender does.
type upstream struct {
	hc   *http.Client
	mu   sync.Mutex
	sent []egress.Request
}

func (u *upstream) Ready(context.Context, egress.Target) egress.Readiness {
	return egress.Readiness{OK: true}
}

func (u *upstream) Send(ctx context.Context, _ egress.Target, r egress.Request) (*egress.Response, error) {
	u.mu.Lock()
	u.sent = append(u.sent, r)
	u.mu.Unlock()
	hr, err := http.NewRequestWithContext(ctx, r.Method, r.URL, bytes.NewReader(r.Body))
	if err != nil {
		return nil, &egress.Error{Kind: egress.KindBlocked, Err: err}
	}
	hr.Header = r.Header.Clone()
	if r.Auth.Header != "" {
		hr.Header.Set(r.Auth.Header, r.Auth.Prefix+r.Auth.Value.Reveal())
	}
	resp, err := u.hc.Do(hr)
	if err != nil {
		return nil, &egress.Error{Kind: egress.KindUnreachable, MaybeSent: true, Err: err}
	}
	return &egress.Response{Status: resp.StatusCode, Header: resp.Header, Body: func(yield func([]byte, error) bool) {
		defer resp.Body.Close()
		buf := make([]byte, 512)
		for {
			n, err := resp.Body.Read(buf)
			if n > 0 && !yield(bytes.Clone(buf[:n]), nil) {
				return
			}
			if err == io.EOF {
				return
			}
			if err != nil {
				yield(nil, &egress.Error{Kind: egress.KindInterrupted, MaybeSent: true, Err: err})
				return
			}
		}
	}}, nil
}

// sdkSeen records what the SDK client put on the wire before egress took
// over.
type sdkSeen struct {
	next http.RoundTripper
	auth []string
}

func (s *sdkSeen) RoundTrip(r *http.Request) (*http.Response, error) {
	s.auth = append(s.auth, r.Header.Get("Authorization"))
	return s.next.RoundTrip(r)
}

// attempt is one client wired like model/app wires it: one binding per call.
type attempt struct {
	client llm.ToolCallingChatModel
	obs    *egress.Observation
	sdk    *sdkSeen
}

func newAttempt(t *testing.T, srv *fakeoai.Server, up *upstream, cfg app.ModelConfig) *attempt {
	t.Helper()
	return newFormatAttempt(t, srv, up, domain.FormatOpenAI, cfg)
}

// newFormatAttempt is newAttempt for a channel of format f.
func newFormatAttempt(t *testing.T, srv *fakeoai.Server, up *upstream, f domain.Format, cfg app.ModelConfig) *attempt {
	t.Helper()
	if cfg.BaseURL == "" {
		cfg.BaseURL = srv.URL()
	}
	return newRawAttempt(t, up, f, cfg)
}

// newRawAttempt is one attempt of format f sending through up to
// cfg.BaseURL; the upstream is any server up's client reaches.
func newRawAttempt(t *testing.T, up *upstream, f domain.Format, cfg app.ModelConfig) *attempt {
	t.Helper()
	m := protocol.Models{}
	slot, h := m.Slot(f, egress.LocationServer)
	obs := new(egress.Observation)
	rt := egress.RoundTripper(up, egress.Target{Location: egress.LocationServer}, egress.RequestTemplate{
		ID: kernel.RequestID("req-1"), Slot: slot, Header: h,
		Auth: egress.Auth{Header: slot.Header, Prefix: slot.Prefix, Value: kernel.NewSecret(realKey)},
	}, obs)
	sdk := &sdkSeen{next: rt}
	if cfg.Upstream == "" {
		cfg.Upstream = "gpt-test"
	}
	c, err := m.New(context.Background(), f, cfg, sdk)
	if err != nil {
		t.Fatal(err)
	}
	return &attempt{client: c, obs: obs, sdk: sdk}
}

func newUpstream(srv *fakeoai.Server) *upstream { return &upstream{hc: srv.Client()} }

// native is a fake upstream of a native protocol (Anthropic, Gemini): it
// records each request and answers the next scripted reply, the last one
// again once the script runs out.
type native struct {
	t       *testing.T
	srv     *httptest.Server
	mu      sync.Mutex
	reqs    []wireReq
	replies []wireReply
}

type wireReq struct {
	Path   string // with the query
	Header http.Header
	Body   map[string]any
	Raw    []byte
}

// wireReply: Body is sent as is with Type as its content type; a zero
// Status is 200.
type wireReply struct {
	Status int
	Type   string
	Body   string
}

func newNative(t *testing.T, replies ...wireReply) *native {
	t.Helper()
	w := &native{t: t, replies: replies}
	w.srv = httptest.NewServer(http.HandlerFunc(w.serve))
	t.Cleanup(w.srv.Close)
	return w
}

func (w *native) serve(rw http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	w.mu.Lock()
	w.reqs = append(w.reqs, wireReq{Path: r.URL.RequestURI(), Header: r.Header.Clone(), Body: body, Raw: raw})
	rep := wireReply{Status: 500, Type: "text/plain", Body: "no reply scripted"}
	if n := len(w.reqs) - 1; n < len(w.replies) {
		rep = w.replies[n]
	} else if len(w.replies) > 0 {
		rep = w.replies[len(w.replies)-1]
	}
	w.mu.Unlock()
	if rep.Status == 0 {
		rep.Status = 200
	}
	rw.Header().Set("Content-Type", rep.Type)
	rw.WriteHeader(rep.Status)
	_, _ = io.WriteString(rw, rep.Body)
}

func (w *native) requests() []wireReq {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]wireReq(nil), w.reqs...)
}

func (w *native) upstream() *upstream { return &upstream{hc: w.srv.Client()} }

// attempt is one attempt of format f against w, cfg.BaseURL defaulting to
// w's root.
func (w *native) attempt(f domain.Format, cfg app.ModelConfig) *attempt {
	w.t.Helper()
	if cfg.BaseURL == "" {
		cfg.BaseURL = w.srv.URL
	}
	return newRawAttempt(w.t, w.upstream(), f, cfg)
}
