package wire

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	hostdomain "github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/host/netguard"
	"github.com/mochyai/mochy/internal/inject"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
	"github.com/mochyai/mochy/internal/tools/web"
)

// The stack registers the background tools the shell's receipt names, and
// its todo reminder asks the run's tools before reading history: a run the
// store does not hold fails the reminder instead of being reminded.
func TestStackToolsAndReminderGate(t *testing.T) {
	t.Parallel()
	matrix.One(t, Migrations(), func(t *testing.T, db store.DB) {
		ctx := t.Context()
		s, err := buildStack(ctx, db, testKeys(t), testPlan(t, hostdomain.BinaryServer, hostdomain.FormSingle, ""), catalogWith(nil), Options{}, "", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		names := map[string]bool{}
		for _, e := range s.Tools.ListTools() {
			names[e.Name] = true
		}
		for _, n := range []string{toolsdomain.ToolExecCommand, toolsdomain.ToolWriteStdin, toolsdomain.ToolTaskStop, toolsdomain.ToolUpdatePlan} {
			if !names[n] {
				t.Errorf("tool %q not registered", n)
			}
		}
		c := s.contributors()
		if len(c) != 1 {
			t.Fatalf("contributors = %d, want the todo reminder", len(c))
		}
		// The gate is the run's own tools, which the loop passes down; it
		// reads no run.
		nodes, err := c[0].Contribute(ctx, inject.Req{FirstOfRun: true, Run: "r-unknown", Owner: "o", Branch: "b"})
		if err != nil || len(nodes) != 0 {
			t.Fatalf("reminder for a run without update_plan = %d nodes, %v; want none", len(nodes), err)
		}
	})
}

// stubBackend answers every search with nothing and every fetch with a
// marker page.
type stubBackend struct{}

func (stubBackend) Search(context.Context, web.SearchQuery) ([]web.SearchHit, error) { return nil, nil }
func (stubBackend) Fetch(_ context.Context, r web.FetchRequest) (web.FetchResponse, error) {
	return web.FetchResponse{FinalURL: r.URL, Status: 200, ContentType: "text/markdown", Body: []byte("hosted page")}, nil
}

// A search backend the binary chose is reported as web_search; without one
// it is not. WebSearch is registered either way (checkTools). A hosted
// fetcher serves WebFetch; without one the direct fetcher does.
func TestWebBackendWired(t *testing.T) {
	t.Parallel()
	matrix.One(t, Migrations(), func(t *testing.T, db store.DB) {
		plan := testPlan(t, hostdomain.BinaryServer, hostdomain.FormSingle, "")
		for _, b := range []*stubBackend{nil, {}} {
			opt := Options{}
			if b != nil {
				opt.Web = toolsapp.Deployment{SearchName: "stub", Search: b, FetchName: "stub", Fetch: b}
			}
			rt, err := New(catalog(nil), nil, &keyStore{}, opt).Assemble(t.Context(), plan, db, booting)
			if err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			rt.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/capabilities", nil))
			if want := fmt.Sprintf(`"web_search":%v`, b != nil); !strings.Contains(w.Body.String(), want) {
				t.Errorf("capabilities %s, want %s", w.Body.String(), want)
			}
			s, err := buildStack(t.Context(), db, testKeys(t), plan, catalogWith(nil), opt, "", nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			registered := slices.ContainsFunc(s.Tools.ListTools(), func(e toolsapp.ToolEntry) bool { return e.Name == toolsapp.ToolWebSearch })
			if !registered {
				t.Errorf("backend %v: WebSearch not registered", b)
			}
			// The direct fetcher cannot resolve example.invalid; the
			// hosted one answers for it.
			pos := tool.Pos{Path: "t", Round: 1}
			o, err := s.Tools.Execute(t.Context(), toolrt.Invocation{Scope: toolrt.Scope{Owner: "o1", Run: "r1", RunExec: "x1",
				Branch: "b1", Exec: kernel.DeriveExecID("x1", pos), Pos: pos, Selection: tool.Selection{Groups: []string{toolsapp.GroupWeb}}},
				Name: toolsapp.ToolWebFetch, Args: `{"url":"https://example.invalid/"}`})
			if err != nil {
				t.Fatal(err)
			}
			hosted := !o.IsError && len(o.Result.Parts) == 1 && o.Result.Parts[0].Text == "hosted page"
			if hosted != (b != nil) {
				t.Errorf("backend %v: fetch %+v", b, o.Result)
			}
		}
	})
}

type connectRecorder struct {
	addr    string
	mu      sync.Mutex
	targets []string
}

func startConnectRecorder(t *testing.T) *connectRecorder {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	r := &connectRecorder{addr: ln.Addr().String()}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				req, err := http.ReadRequest(bufio.NewReader(c))
				if err != nil {
					return
				}
				r.mu.Lock()
				r.targets = append(r.targets, req.RequestURI)
				r.mu.Unlock()
				_, _ = io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\n\r\n")
			}(c)
		}
	}()
	return r
}

func (r *connectRecorder) drain() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := slices.Clone(r.targets)
	r.targets = nil
	return out
}

// Default WebFetch wiring honours HTTP(S)_PROXY while keeping netguard's
// local target IP check before connecting to the proxy.
func TestWebFetchUsesEnvProxyAndBlocksPrivateTargets(t *testing.T) {
	matrix.One(t, Migrations(), func(t *testing.T, db store.DB) {
		px := startConnectRecorder(t)
		plan := testPlan(t, hostdomain.BinaryServer, hostdomain.FormSingle, "")

		execFetch := func(s *stack, target string) toolrt.Outcome {
			t.Helper()
			pos := tool.Pos{Path: "t", Round: 1}
			o, err := s.Tools.Execute(t.Context(), toolrt.Invocation{
				Scope: toolrt.Scope{
					Owner:     "o1",
					Run:       "r1",
					RunExec:   "x1",
					Branch:    "b1",
					Exec:      kernel.DeriveExecID("x1", pos),
					Pos:       pos,
					Selection: tool.Selection{Groups: []string{toolsapp.GroupWeb}},
				},
				Name: toolsapp.ToolWebFetch,
				Args: fmt.Sprintf(`{"url":%q}`, target),
			})
			if err != nil {
				t.Fatal(err)
			}
			return o
		}

		t.Setenv("HTTPS_PROXY", "http://"+px.addr)
		t.Setenv("HTTP_PROXY", "")
		s, err := buildStack(t.Context(), db, testKeys(t), plan, catalogWith(nil), Options{}, "", nil, nil)
		if err != nil {
			t.Fatal(err)
		}

		// Public TEST-NET-3 IP dials through the configured HTTPS_PROXY.
		_ = execFetch(s, "http://203.0.113.7/doc")
		if got := px.drain(); !slices.Equal(got, []string{"203.0.113.7:443"}) {
			t.Fatalf("proxy targets for public IP = %v, want [203.0.113.7:443]", got)
		}

		// Shared CGNAT (100.64.0.0/10) and cloud metadata IPs pass URL syntax
		// validation and are blocked by netguard before touching the proxy.
		for _, blocked := range []string{"https://100.64.0.1/internal", "https://100.100.100.200/latest/meta-data"} {
			if o := execFetch(s, blocked); !o.IsError {
				t.Fatalf("fetch %s succeeded: %+v", blocked, o.Result)
			}
			if got := px.drain(); len(got) != 0 {
				t.Fatalf("proxy contacted for blocked target %s: %v", blocked, got)
			}
		}

		// Scheme-less HTTP_PROXY host:port defaults to http, and AllowPrivate
		// opens 100.64.0.1 while keeping metadata blocked.
		t.Setenv("HTTPS_PROXY", "")
		t.Setenv("HTTP_PROXY", px.addr)
		sPriv, err := buildStack(t.Context(), db, testKeys(t), plan, catalogWith(nil), Options{WebAllowPrivate: true}, "", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		_ = execFetch(sPriv, "https://100.64.0.1/internal")
		if got := px.drain(); !slices.Equal(got, []string{"100.64.0.1:443"}) {
			t.Fatalf("proxy targets with HTTP_PROXY + AllowPrivate = %v, want [100.64.0.1:443]", got)
		}
		if o := execFetch(sPriv, "https://100.100.100.200/latest/meta-data"); !o.IsError {
			t.Fatalf("metadata fetch succeeded under AllowPrivate: %+v", o.Result)
		}
		if got := px.drain(); len(got) != 0 {
			t.Fatalf("proxy contacted for metadata target: %v", got)
		}
	})
}

func TestEnvDialerNoProxy(t *testing.T) {
	px := startConnectRecorder(t)
	for _, key := range []string{"HTTPS_PROXY", "HTTP_PROXY", "https_proxy", "http_proxy", "NO_PROXY", "no_proxy"} {
		t.Setenv(key, "")
	}
	t.Setenv("HTTPS_PROXY", "http://"+px.addr)
	for _, bypass := range []string{"203.0.113.7", "203.0.113.0/24", "*"} {
		t.Run(bypass, func(t *testing.T) {
			t.Setenv("NO_PROXY", bypass)
			ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
			defer cancel()
			conn, _ := envDialer(netguard.Policy{})(ctx, "tcp", "203.0.113.7:443")
			if conn != nil {
				conn.Close()
			}
			if got := px.drain(); len(got) != 0 {
				t.Fatalf("NO_PROXY=%s sent target to proxy: %v", bypass, got)
			}
		})
	}
	t.Setenv("NO_PROXY", "100.100.100.200")
	if conn, err := envDialer(netguard.Policy{AllowPrivate: true})(t.Context(), "tcp", "100.100.100.200:80"); err == nil {
		conn.Close()
		t.Fatal("NO_PROXY bypassed the metadata address guard")
	}
}
