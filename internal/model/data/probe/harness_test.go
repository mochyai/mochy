package probe

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

// testdata files are upstream answers as recorded (DeepSeek, AiHubMix, the
// refusals) or cut from recordings (OpenRouter, the AiHubMix catalog), as
// the old probe tests had them. Answers no key was at hand for are written
// inline from the vendor's documented shape and say so.
func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// reply is an upstream's answer to one path.
type reply struct {
	status int
	body   string
}

// hit is one request an upstream got.
type hit struct {
	path   string // with its query
	header http.Header
}

// upstream answers each path (with its query) from replies, 404 otherwise,
// and records what it got.
type upstream struct {
	*httptest.Server
	mu   sync.Mutex
	hits []hit
}

func newUpstream(t *testing.T, replies map[string]reply) *upstream {
	t.Helper()
	u := &upstream{}
	u.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u.mu.Lock()
		u.hits = append(u.hits, hit{path: r.URL.RequestURI(), header: r.Header.Clone()})
		u.mu.Unlock()
		rep, ok := replies[r.URL.RequestURI()]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(rep.status)
		_, _ = w.Write([]byte(rep.body))
	}))
	t.Cleanup(u.Close)
	return u
}

func (u *upstream) got(path string) (http.Header, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, h := range u.hits {
		if h.path == path {
			return h.header, true
		}
	}
	return nil, false
}

func (u *upstream) count() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return len(u.hits)
}

// sender is an egress.Sender over plain HTTP that puts the key where Auth
// says, as the server-side sender does, and follows no redirect. fail, when
// set, fails every Send before anything leaves.
type sender struct {
	mu      sync.Mutex
	targets []egress.Target
	fail    error
}

func (s *sender) Ready(context.Context, egress.Target) egress.Readiness {
	return egress.Readiness{OK: true}
}

func (s *sender) Send(ctx context.Context, t egress.Target, r egress.Request) (*egress.Response, error) {
	s.mu.Lock()
	s.targets = append(s.targets, t)
	fail := s.fail
	s.mu.Unlock()
	if fail != nil {
		return nil, fail
	}
	if err := egressValid(r); err != nil {
		return nil, err
	}
	hr, err := http.NewRequestWithContext(ctx, r.Method, r.URL, bytes.NewReader(r.Body))
	if err != nil {
		return nil, &egress.Error{Kind: egress.KindBlocked, Err: err}
	}
	hr.Header = r.Header.Clone()
	if r.Auth.Header != "" {
		hr.Header.Set(r.Auth.Header, r.Auth.Prefix+r.Auth.Value.Reveal())
	}
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(hr)
	if err != nil {
		return nil, &egress.Error{Kind: egress.KindUnreachable, Err: err}
	}
	return &egress.Response{Status: resp.StatusCode, Header: resp.Header, Body: func(yield func([]byte, error) bool) {
		defer resp.Body.Close()
		buf := make([]byte, 32<<10)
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

// egressValid is the request rule every egress provider applies: a header
// may not carry the credential's own slot.
func egressValid(r egress.Request) error {
	if r.Auth.Header != "" && len(r.Header.Values(r.Auth.Header)) > 0 {
		return &egress.Error{Kind: egress.KindBlocked, Reason: egress.ReasonForbiddenHeader}
	}
	return nil
}

// newReader is a Reader through s on a logical clock.
func newReader(s *sender) *Reader {
	return NewReader(s, logicalclock.New(time.Unix(1000, 0)))
}

// channel is the known channel id (or none for "") at the test server:
// its formats and endpoints, its addresses moved to the server.
func channel(t *testing.T, u *upstream, id, key string) app.ProbeChannel {
	t.Helper()
	base := u.URL + "/v1"
	fs := []domain.Format{domain.FormatOpenAI}
	eps := domain.Endpoints{}
	var preset domain.Preset
	if id != "" {
		var ok bool
		for _, p := range domain.Presets() {
			if p.ID == id {
				preset, ok = p, true
			}
		}
		if !ok {
			t.Fatalf("no known channel %s", id)
		}
		var err error
		if fs, err = preset.ChannelFormats(); err != nil {
			t.Fatal(err)
		}
		for f, e := range preset.ChannelEndpoints() {
			e.URL = strings.Replace(e.URL, "https://aihubmix.com", u.URL, 1)
			eps[f] = e
		}
		preset.BaseURL = base
	}
	return app.ProbeChannel{Channel: testChannel(t, base, fs, eps), Key: kernel.NewSecret(key), Preset: preset,
		HasPreset: id != "", Target: egress.Target{Location: egress.LocationServer, Owner: "o"}}
}

func testChannel(t *testing.T, base string, fs []domain.Format, eps domain.Endpoints) *domain.Channel {
	t.Helper()
	c, err := domain.NewChannel("ch_test", domain.OwnerScope("o"), "n", base, domain.FormatOpenAI,
		domain.Location{Kind: egress.LocationServer}, domain.NoCredential(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SetFormats(fs); err != nil {
		t.Fatal(err)
	}
	if err := c.SetEndpoints(eps); err != nil {
		t.Fatal(err)
	}
	return c
}

// withFormats is c listing fs instead.
func withFormats(t *testing.T, c app.ProbeChannel, fs ...domain.Format) app.ProbeChannel {
	t.Helper()
	c.Channel = testChannel(t, c.Channel.BaseURL(), fs, domain.Endpoints{})
	return c
}

func ids(models []domain.ChannelModel) string {
	out := make([]string, len(models))
	for i, m := range models {
		out[i] = m.ID
	}
	return strings.Join(out, ",")
}

func fp(v float64) *float64 { return &v }
