package wsterm_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/environment/wsterm"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/store"
)

const (
	me    kernel.OwnerID = "alice"
	other kernel.OwnerID = "bob"
	proto                = "terminal.v1"
)

type fakeProvider struct {
	execenv.Provisioner
	mu      sync.Mutex
	worlds  map[string]execenv.Description
	terms   []*fakeTerm
	noSh    map[string]bool
	prefill map[string][][]byte
}

func (p *fakeProvider) Describe(_ context.Context, ref execenv.Ref) (execenv.Description, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if d, ok := p.worlds[ref.Handle]; ok {
		return d, nil
	}
	return execenv.Description{}, execenv.ErrNotFound
}

func (p *fakeProvider) Owned(_ context.Context, o kernel.OwnerID) ([]execenv.Description, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []execenv.Description
	for _, d := range p.worlds {
		if d.Owner == o {
			out = append(out, d)
		}
	}
	return out, nil
}

func (p *fakeProvider) AttachTerminal(_ context.Context, ref execenv.Ref, spec execenv.TermSpec) (execenv.Terminal, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.noSh[ref.Handle] {
		return nil, execenv.ErrNoShell
	}
	chunks := p.prefill[ref.Handle]
	tm := &fakeTerm{
		out:    make(chan []byte, max(8, len(chunks))),
		closed: make(chan struct{}),
		rows:   spec.Rows,
		cols:   spec.Cols,
	}
	if len(chunks) > 0 {
		for _, c := range chunks {
			tm.out <- c
		}
		tm.once.Do(func() { close(tm.out) })
	}
	p.terms = append(p.terms, tm)
	return tm, nil
}

func (p *fakeProvider) lastTerm() *fakeTerm {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.terms[len(p.terms)-1]
}

func (p *fakeProvider) driver() execenv.Driver {
	return execenv.Driver{Provisioner: p, Inventory: p}
}

type fakeTerm struct {
	mu     sync.Mutex
	out    chan []byte
	once   sync.Once
	closed chan struct{}
	rows   uint16
	cols   uint16
}

func (t *fakeTerm) Read(b []byte) (int, error) {
	select {
	case d, ok := <-t.out:
		if !ok {
			return 0, io.EOF
		}
		return copy(b, d), nil
	case <-t.closed:
		return 0, io.EOF
	}
}

func (t *fakeTerm) Write(b []byte) (int, error) {
	if string(b) == "exit\r" {
		t.once.Do(func() { close(t.out) })
		return len(b), nil
	}
	t.out <- append([]byte("echo:"), b...)
	return len(b), nil
}

func (t *fakeTerm) Close() error {
	select {
	case <-t.closed:
	default:
		close(t.closed)
	}
	return nil
}

func (t *fakeTerm) Resize(_ context.Context, rows, cols uint16) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.rows, t.cols = rows, cols
	return nil
}

func (t *fakeTerm) size() (rows, cols uint16) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.rows, t.cols
}

func (t *fakeTerm) Waiter() execenv.TerminalWaiter    { return t }
func (t *fakeTerm) Wait(context.Context) (int, error) { return 3, nil }

type fakeMachines struct {
	list []machinedomain.StatusView
}

func (m fakeMachines) ListMachines(_ context.Context, p kernel.Principal) ([]machinedomain.StatusView, error) {
	var out []machinedomain.StatusView
	for _, s := range m.list {
		if s.Owner == p.Owner {
			out = append(out, s)
		}
	}
	return out, nil
}

func (m fakeMachines) GetStatus(_ context.Context, o kernel.OwnerID, id kernel.MachineID) (machinedomain.StatusView, error) {
	for _, s := range m.list {
		if s.ID == id && s.Owner == o {
			return s, nil
		}
	}
	return machinedomain.StatusView{}, machinedomain.ErrNotOwner
}

func newTestHandler(t *testing.T, auth bool) (*fakeProvider, http.Handler) {
	t.Helper()
	return handlerWithGate(t, auth, nil)
}

func handlerWithGate(t *testing.T, auth bool, gate app.SandboxGate) (*fakeProvider, http.Handler) {
	t.Helper()
	const prov = "docker"
	fp := &fakeProvider{
		worlds: map[string]execenv.Description{
			"c1":      {Ref: execenv.Ref{Provider: prov, Handle: "c1"}, Owner: me, State: "running"},
			"c2":      {Ref: execenv.Ref{Provider: prov, Handle: "c2"}, Owner: me, State: "exited"},
			"c3":      {Ref: execenv.Ref{Provider: prov, Handle: "c3"}, Owner: other, State: "running"},
			"noshell": {Ref: execenv.Ref{Provider: prov, Handle: "noshell"}, Owner: me, State: "running"},
		},
		noSh: map[string]bool{"noshell": true},
	}
	ms := fakeMachines{list: []machinedomain.StatusView{
		{ID: "m1", Owner: me, Presence: machinedomain.PresenceOnline},
	}}
	sb := app.NewSandboxes(app.SandboxPlan{Provider: prov, Auth: true, Gate: gate}, app.Worlds{prov: fp.driver()}, app.Repos{})
	envs := app.NewUserEnvironments(sb, ms)
	base := http.NewServeMux()
	wsterm.Register(base, wsterm.Config{
		Environments:    envs,
		TerminalOrigins: []string{"https://app.example/"},
		Clock:           wallclock.Clock{},
		Log:             slog.New(slog.DiscardHandler),
	})
	if !auth {
		return fp, base
	}
	return fp, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base.ServeHTTP(w, r.WithContext(identity.WithPrincipal(r.Context(), kernel.Principal{Owner: me})))
	})
}

func (p *fakeProvider) Ensure(_ context.Context, key execenv.WorldKey, _ execenv.Spec) (execenv.Ref, error) {
	return execenv.Ref{Provider: app.MachineProvider, Handle: string(key)}, nil
}

func TestTerminalAccessFollowsOpenedEnvironment(t *testing.T) {
	allowed := true
	checks := 0
	plan := app.SandboxPlan{Provider: "cloud", Auth: true, Gate: func(_ context.Context, _ store.Snapshot, owner kernel.OwnerID) (bool, error) {
		checks++
		return owner == me && allowed, nil
	}}
	fp := &fakeProvider{worlds: map[string]execenv.Description{
		"c1": {Ref: execenv.Ref{Provider: plan.Provider, Handle: "c1"}, Owner: me, State: "running"},
	}}
	sb := app.NewSandboxes(plan, app.Worlds{plan.Provider: fp.driver()}, app.Repos{})
	ms := fakeMachines{list: []machinedomain.StatusView{{ID: "m1", Owner: me, Presence: machinedomain.PresenceOnline}}}
	envs := app.NewUserEnvironments(sb, ms).WithMachines(fp)
	open := func(id string) *app.TerminalSession {
		t.Helper()
		term, release, err := envs.OpenTerminal(t.Context(), kernel.Principal{Owner: me}, id, 24, 80)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			defer release()
			if err := term.Close(); err != nil {
				t.Error(err)
			}
		})
		return term
	}
	cloud := open("c1")
	if err := cloud.CheckAccess(t.Context()); err != nil {
		t.Fatal(err)
	}
	allowed = false
	if err := cloud.CheckAccess(t.Context()); !errors.Is(err, app.ErrSandboxLocked) {
		t.Fatal(err)
	}
	before := checks
	if err := open("m1").CheckAccess(t.Context()); err != nil || checks != before {
		t.Fatal(err, checks-before)
	}
}

func TestTerminalLockedBeforeUpgrade(t *testing.T) {
	_, h := handlerWithGate(t, true, func(context.Context, store.Snapshot, kernel.OwnerID) (bool, error) {
		return false, nil
	})
	srv := httptest.NewServer(h)
	defer srv.Close()
	d := websocket.Dialer{Subprotocols: []string{proto}}
	_, res, err := d.DialContext(t.Context(), "ws"+strings.TrimPrefix(srv.URL, "http")+"/environments/c1/terminal?cols=80&rows=24", http.Header{"Origin": {srv.URL}})
	if err == nil || res == nil || res.StatusCode != http.StatusForbidden {
		t.Fatalf("handshake: %v, %v", res, err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil || !strings.Contains(string(body), `"error":"sandbox_locked"`) || !strings.Contains(string(body), `"message":"当前账号暂不可用云端沙箱"`) {
		t.Fatal(string(body), err)
	}
}

func TestTerminalPreUpgradeAndProtocolRoundTrip(t *testing.T) {
	fp, h := newTestHandler(t, true)
	srv := httptest.NewServer(h)
	defer srv.Close()

	// Non-WebSocket request returns 400 websocket_required.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/environments/c1/terminal?cols=80&rows=24", nil))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"error":"websocket_required"`) {
		t.Fatalf("non-ws = %d %s", rec.Code, rec.Body)
	}

	wsBase := "ws" + strings.TrimPrefix(srv.URL, "http") + "/environments/"
	dial := func(path, origin string, protocols ...string) (*websocket.Conn, *http.Response, error) {
		d := websocket.Dialer{Subprotocols: protocols}
		hdr := http.Header{}
		if origin != "" {
			hdr.Set("Origin", origin)
		}
		return d.Dial(wsBase+path, hdr)
	}

	for _, tc := range []struct {
		name, path, origin string
		protocols          []string
		status             int
	}{
		{"missing protocol", "c1/terminal?cols=80&rows=24", srv.URL, nil, http.StatusBadRequest},
		{"disallowed origin", "c1/terminal?cols=80&rows=24", "https://evil.example", []string{proto}, http.StatusForbidden},
		{"non-http scheme", "c1/terminal?cols=80&rows=24", "ftp://" + strings.TrimPrefix(srv.URL, "http://"), []string{proto}, http.StatusForbidden},
		{"missing origin", "c1/terminal?cols=80&rows=24", "", []string{proto}, http.StatusForbidden},
		{"bad size", "c1/terminal?cols=1&rows=24", srv.URL, []string{proto}, http.StatusBadRequest},
		{"stopped container", "c2/terminal?cols=80&rows=24", srv.URL, []string{proto}, http.StatusConflict},
		{"foreign container", "c3/terminal?cols=80&rows=24", srv.URL, []string{proto}, http.StatusForbidden},
		{"unknown container", "nope/terminal?cols=80&rows=24", srv.URL, []string{proto}, http.StatusNotFound},
		{"machine unsupported", "m1/terminal?cols=80&rows=24", srv.URL, []string{proto}, http.StatusNotImplemented},
		{"no shell", "noshell/terminal?cols=80&rows=24", srv.URL, []string{proto}, http.StatusUnprocessableEntity},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, resp, err := dial(tc.path, tc.origin, tc.protocols...); err == nil || resp == nil || resp.StatusCode != tc.status {
				t.Fatalf("%s: resp=%v err=%v, want %d", tc.name, resp, err, tc.status)
			}
		})
	}

	conn, _, err := dial("c1/terminal?cols=80&rows=24", "https://app.example", proto)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	read := func() (int, string) {
		t.Helper()
		if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		k, b, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		return k, string(b)
	}
	if k, m := read(); k != websocket.TextMessage || m != `{"type":"ready"}` {
		t.Fatalf("first = %d %s", k, m)
	}
	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"resize","cols":100,"rows":30}`)); err != nil {
		t.Fatal(err)
	}
	if err := conn.WriteMessage(websocket.BinaryMessage, []byte("ls")); err != nil {
		t.Fatal(err)
	}
	if k, m := read(); k != websocket.BinaryMessage || m != "echo:ls" {
		t.Fatalf("echo = %d %s", k, m)
	}
	if rows, cols := fp.lastTerm().size(); rows != 30 || cols != 100 {
		t.Fatalf("resized to (%d,%d), want (30,100)", rows, cols)
	}
	if err := conn.WriteMessage(websocket.BinaryMessage, []byte("exit\r")); err != nil {
		t.Fatal(err)
	}
	if k, m := read(); k != websocket.TextMessage || m != `{"type":"exit","exitCode":3}` {
		t.Fatalf("exit = %d %s", k, m)
	}
	var ce *websocket.CloseError
	if _, _, err := conn.ReadMessage(); !errors.As(err, &ce) || ce.Code != websocket.CloseNormalClosure {
		t.Fatalf("close = %v, want 1000", err)
	}
}

func TestTerminalInvalidControlMessage(t *testing.T) {
	_, h := newTestHandler(t, true)
	srv := httptest.NewServer(h)
	defer srv.Close()
	d := websocket.Dialer{Subprotocols: []string{proto}}
	conn, _, err := d.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/environments/c1/terminal?cols=80&rows=24",
		http.Header{"Origin": {srv.URL}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, _, err := conn.ReadMessage(); err != nil {
		t.Fatal(err)
	}
	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"resize","cols":9999,"rows":1}`)); err != nil {
		t.Fatal(err)
	}
	if _, m, err := conn.ReadMessage(); err != nil || !strings.Contains(string(m), `"code":"invalid_terminal_message"`) {
		t.Fatalf("message = %s %v", m, err)
	}
	var ce *websocket.CloseError
	if _, _, err := conn.ReadMessage(); !errors.As(err, &ce) || ce.Code != websocket.CloseTryAgainLater || ce.Text != "invalid_terminal_message" {
		t.Fatalf("close = %v", err)
	}
}

func TestTerminalContextCancelAndLimitRelease(t *testing.T) {
	fp, h := newTestHandler(t, true)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var useCancel atomic.Bool
	useCancel.Store(true)
	done := make(chan struct{}, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() { done <- struct{}{} }()
		if useCancel.Load() {
			r = r.WithContext(ctx)
		}
		h.ServeHTTP(w, r)
	}))
	defer srv.Close()
	d := websocket.Dialer{Subprotocols: []string{proto}}
	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/environments/c1/terminal?cols=80&rows=24"
	hdr := http.Header{"Origin": {srv.URL}}

	// Open 2 sessions on c1 (world limit = 2); a 3rd is rejected with 429.
	c1, _, err := d.Dial(url, hdr)
	if err != nil {
		t.Fatal(err)
	}
	defer c1.Close()
	if _, msg, err := c1.ReadMessage(); err != nil || string(msg) != `{"type":"ready"}` {
		t.Fatalf("c1 ready = %s %v", msg, err)
	}
	t1 := fp.lastTerm()

	c2, _, err := d.Dial(url, hdr)
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	if _, msg, err := c2.ReadMessage(); err != nil || string(msg) != `{"type":"ready"}` {
		t.Fatalf("c2 ready = %s %v", msg, err)
	}
	if _, resp, err := d.Dial(url, hdr); err == nil || resp == nil || resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("3rd terminal = %v %v, want 429", resp, err)
	}
	<-done // rejected 3rd request finished

	// Context cancellation closes PTYs, drops connections, and releases the limit slots.
	cancel()
	select {
	case <-t1.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("terminal stayed open after context cancel")
	}
	if err := c1.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c1.ReadMessage(); err == nil {
		t.Fatal("client WebSocket stayed readable after server closed it")
	}
	for range 2 {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("cancelled terminal handler did not finish")
		}
	}

	// Slots released: a fresh connection succeeds and receives ready.
	useCancel.Store(false)
	c3, _, err := d.Dial(url, hdr)
	if err != nil {
		t.Fatalf("dial after slot release: %v", err)
	}
	defer c3.Close()
	if _, msg, err := c3.ReadMessage(); err != nil || string(msg) != `{"type":"ready"}` {
		t.Fatalf("c3 ready = %s %v", msg, err)
	}
}

func TestTerminalAuthAndNilEnvironments(t *testing.T) {
	_, unauth := newTestHandler(t, false)
	srv := httptest.NewServer(unauth)
	defer srv.Close()
	d := websocket.Dialer{Subprotocols: []string{proto}}
	if _, resp, err := d.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/environments/c1/terminal?cols=80&rows=24",
		http.Header{"Origin": {srv.URL}}); err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth = %v %v, want 401", resp, err)
	}

	empty := http.NewServeMux()
	wsterm.Register(empty, wsterm.Config{})
	w := httptest.NewRecorder()
	empty.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/environments/c1/terminal?cols=80&rows=24", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("nil envs = %d, want 404", w.Code)
	}
}

func TestTerminalOriginValidation(t *testing.T) {
	newMux := func(origins []string) http.Handler {
		const prov = "docker"
		fp := &fakeProvider{worlds: map[string]execenv.Description{
			"c1": {Ref: execenv.Ref{Provider: prov, Handle: "c1"}, Owner: me, State: "running"},
		}}
		sb := app.NewSandboxes(app.SandboxPlan{Provider: prov, Auth: true}, app.Worlds{prov: fp.driver()}, app.Repos{})
		envs := app.NewUserEnvironments(sb, fakeMachines{})
		mux := http.NewServeMux()
		wsterm.Register(mux, wsterm.Config{
			Environments:    envs,
			TerminalOrigins: origins,
			Clock:           wallclock.Clock{},
			Log:             slog.New(slog.DiscardHandler),
		})
		return mux
	}

	wsUpgradeReq := func(host, origin, secFetchSite string, tlsOn bool) *http.Request {
		scheme := "http"
		if tlsOn {
			scheme = "https"
		}
		r := httptest.NewRequest(http.MethodGet, scheme+"://"+host+"/environments/c1/terminal?cols=1&rows=24", nil)
		r.Host = host
		r.Header.Set("Connection", "Upgrade")
		r.Header.Set("Upgrade", "websocket")
		r.Header.Set("Sec-WebSocket-Version", "13")
		r.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
		r.Header.Set("Sec-WebSocket-Protocol", proto)
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if secFetchSite != "" {
			r.Header.Set("Sec-Fetch-Site", secFetchSite)
		}
		return r
	}

	// cols=1 triggers 400 invalid_terminal_size right after originAllowed passes,
	// while a rejected origin returns 403 forbidden_origin.
	cases := []struct {
		name         string
		origins      []string
		host         string
		origin       string
		secFetchSite string
		tlsOn        bool
		wantAllow    bool
	}{
		{"http origin on direct http host", nil, "term.example", "http://term.example", "", false, true},
		{"https origin on direct https host", nil, "term.example", "https://term.example", "", true, true},
		{"https origin behind plain-http proxy allowed by Sec-Fetch-Site same-origin", nil, "Term.Example", "HTTPS://term.example", "same-origin", false, true},
		{"https origin behind plain-http proxy allowed by configured origin without Sec-Fetch-Site", []string{"https://App.Example/"}, "term.example", "HTTPS://app.example", "", false, true},
		{"https origin behind plain-http proxy rejected without Sec-Fetch-Site or configured origin", nil, "term.example", "https://term.example", "", false, false},
		{"http origin on direct https host rejected without Sec-Fetch-Site", nil, "term.example", "http://term.example", "", true, false},
		{"http origin on direct https host rejected even with Sec-Fetch-Site same-origin", nil, "term.example", "http://term.example", "same-origin", true, false},
		{"Sec-Fetch-Site cross-site falls back to configured public origin", []string{"https://app.example"}, "term.example", "https://app.example", "cross-site", false, true},
		{"Sec-Fetch-Site same-site falls back to configured public origin", []string{"https://app.example"}, "api.example", "https://app.example", "same-site", false, true},
		{"Sec-Fetch-Site cross-site rejected when origin is not configured", []string{"https://app.example"}, "term.example", "https://evil.example", "cross-site", false, false},
		{"Sec-Fetch-Site same-site rejected even when host matches without configured origin", nil, "term.example", "http://term.example", "same-site", false, false},
		{"Sec-Fetch-Site none rejected without configured origin", nil, "term.example", "http://term.example", "none", false, false},
		{"non-http scheme rejected even on same host", nil, "term.example", "ftp://term.example", "", false, false},
		{"ws scheme rejected even on same host", nil, "term.example", "ws://term.example", "", false, false},
		{"origin with path rejected", nil, "term.example", "http://term.example/path", "", false, false},
		{"origin with query rejected", nil, "term.example", "http://term.example?x=1", "", false, false},
		{"origin with userinfo rejected", nil, "term.example", "http://user@term.example", "", false, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newMux(tc.origins)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, wsUpgradeReq(tc.host, tc.origin, tc.secFetchSite, tc.tlsOn))
			if tc.wantAllow {
				if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"invalid_terminal_size"`) {
					t.Fatalf("got %d %s, want 400 invalid_terminal_size (origin allowed)", rec.Code, rec.Body)
				}
				return
			}
			if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"forbidden_origin"`) {
				t.Fatalf("got %d %s, want 403 forbidden_origin", rec.Code, rec.Body)
			}
		})
	}
}

func TestTerminalDrainsFinalOutputBeforeExit(t *testing.T) {
	fp, h := newTestHandler(t, true)
	want := []string{"line-1\n", "line-2\n", "line-3\n", "final-line\n"}
	chunks := make([][]byte, len(want))
	for i, s := range want {
		chunks[i] = []byte(s)
	}
	fp.mu.Lock()
	fp.prefill = map[string][][]byte{"c1": chunks}
	fp.mu.Unlock()

	done := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() { done <- struct{}{} }()
		h.ServeHTTP(w, r)
	}))
	defer srv.Close()
	d := websocket.Dialer{Subprotocols: []string{proto}}
	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/environments/c1/terminal?cols=80&rows=24"
	hdr := http.Header{"Origin": {srv.URL}}

	// Repeat enough times so a bare select between output and events would
	// reliably pick exit before draining buffered output.
	for iter := range 50 {
		conn, _, err := d.Dial(url, hdr)
		if err != nil {
			t.Fatalf("iter %d dial: %v", iter, err)
		}
		if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
			conn.Close()
			t.Fatal(err)
		}
		k, msg, err := conn.ReadMessage()
		if err != nil || k != websocket.TextMessage || string(msg) != `{"type":"ready"}` {
			conn.Close()
			t.Fatalf("iter %d ready = %d %q %v", iter, k, msg, err)
		}
		var got strings.Builder
		var sawExit bool
		for {
			k, msg, err := conn.ReadMessage()
			if err != nil {
				var ce *websocket.CloseError
				if errors.As(err, &ce) && ce.Code == websocket.CloseNormalClosure {
					break
				}
				conn.Close()
				t.Fatalf("iter %d read: %v", iter, err)
			}
			if k == websocket.BinaryMessage {
				if sawExit {
					conn.Close()
					t.Fatalf("iter %d binary frame %q after exit", iter, msg)
				}
				got.Write(msg)
				continue
			}
			if string(msg) != `{"type":"exit","exitCode":3}` {
				conn.Close()
				t.Fatalf("iter %d text = %q, want exit", iter, msg)
			}
			sawExit = true
		}
		conn.Close()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("iter %d handler did not finish", iter)
		}
		if !sawExit || got.String() != strings.Join(want, "") {
			t.Fatalf("iter %d sawExit=%v output=%q, want %q", iter, sawExit, got.String(), strings.Join(want, ""))
		}
	}
}

func TestTerminalBurstyOutputFlowsWithoutBackpressureKill(t *testing.T) {
	fp, h := newTestHandler(t, true)
	// Prefill 96 frames of 32 KiB each (3 MiB total, 3x the 1 MiB output channel
	// buffer) so a non-blocking channel send would instantly kill the session.
	const numFrames = 96
	chunk := []byte(strings.Repeat("A", 32<<10))
	chunks := make([][]byte, numFrames)
	for i := range numFrames {
		chunks[i] = chunk
	}
	fp.mu.Lock()
	fp.prefill = map[string][][]byte{"c1": chunks}
	fp.mu.Unlock()

	srv := httptest.NewServer(h)
	defer srv.Close()
	d := websocket.Dialer{Subprotocols: []string{proto}}
	conn, _, err := d.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/environments/c1/terminal?cols=80&rows=24",
		http.Header{"Origin": {srv.URL}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if k, msg, err := conn.ReadMessage(); err != nil || k != websocket.TextMessage || string(msg) != `{"type":"ready"}` {
		t.Fatalf("ready = %d %q %v", k, msg, err)
	}
	var totalBytes int
	var sawExit bool
	for {
		k, msg, err := conn.ReadMessage()
		if err != nil {
			var ce *websocket.CloseError
			if errors.As(err, &ce) && ce.Code == websocket.CloseNormalClosure {
				break
			}
			t.Fatalf("read after %d bytes: %v", totalBytes, err)
		}
		if k == websocket.BinaryMessage {
			totalBytes += len(msg)
			continue
		}
		if string(msg) != `{"type":"exit","exitCode":3}` {
			t.Fatalf("unexpected text frame after %d bytes: %s", totalBytes, msg)
		}
		sawExit = true
	}
	if !sawExit || totalBytes != numFrames*len(chunk) {
		t.Fatalf("sawExit=%v totalBytes=%d, want true and %d", sawExit, totalBytes, numFrames*len(chunk))
	}
}
