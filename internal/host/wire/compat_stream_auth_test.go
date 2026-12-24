//go:build darwin || linux

package wire

import (
	"bufio"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/execenv/fake"
	"github.com/mochyai/mochy/internal/host/app"
	hostdomain "github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/host/httpapi"
	"github.com/mochyai/mochy/internal/identity"
	identityapp "github.com/mochyai/mochy/internal/identity/app"
	identitydata "github.com/mochyai/mochy/internal/identity/data"
	identitydomain "github.com/mochyai/mochy/internal/identity/domain"
	"github.com/mochyai/mochy/internal/identity/httpmw"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/logicalclock"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

type sessionBearer struct {
	sessionID string
	expires   time.Time
}

func (sessionBearer) ID() string           { return "oidc" }
func (sessionBearer) Routes() http.Handler { return nil }
func (s sessionBearer) Authenticate(_ context.Context, r *http.Request) (identity.External, error) {
	if r.Header.Get("Authorization") == "Bearer "+testToken {
		return identity.External{Issuer: "single", Subject: "user", SessionID: s.sessionID, Expires: s.expires}, nil
	}
	return identity.External{}, identity.ErrRejected
}

// Every compat streaming route under /api/ cancels its request context when
// the authenticated session is revoked or reaches its expiry deadline.
func TestCompatStreamsCloseOnSessionRevocationAndExpiry(t *testing.T) {
	t.Parallel()
	routes := []struct {
		method, path string
	}{
		{http.MethodPost, "/api/v1/chat"},
		{http.MethodGet, "/api/v1/sessions/s1/events"},
		{http.MethodGet, "/api/v1/sessions/activity/events"},
		{http.MethodGet, "/api/v1/preferences/events"},
		{http.MethodGet, "/api/v1/containers/c1/terminal"},
	}

	matrix.Run(t, Migrations(), func(t *testing.T, db store.DB) {
		base := time.Date(2026, 11, 11, 10, 0, 0, 0, time.UTC)
		for _, mode := range []string{"revoke", "expire"} {
			t.Run(mode, func(t *testing.T) {
				for _, rt := range routes {
					t.Run(rt.method+" "+rt.path, func(t *testing.T) {
						clk := logicalclock.New(base)
						sessions := identitydata.NewSessions(db)
						sessHash := sha256.Sum256([]byte("sess-1-" + mode + "-" + rt.method + "-" + rt.path))
						sessID := identityapp.SessionID(sessHash)
						if err := sessions.Create(t.Context(), sessHash, identitydomain.Session{
							Ref:     identitydomain.SubjectRef{Issuer: "single", Subject: "user"},
							Created: base,
							Renewed: base,
						}); err != nil {
							t.Fatal(err)
						}
						idp := sessionBearer{sessionID: sessID, expires: base.Add(10 * time.Minute)}
						ids := identityapp.NewService(identityapp.Config{
							Accounts: identitydata.NewAccounts(db),
							Sessions: sessions,
							Feed:     db.Hints(),
							Clock:    clk,
						})
						wctx, wcancel := context.WithCancel(t.Context())
						defer wcancel()
						go ids.WatchRevocations(wctx)

						started, ended := make(chan struct{}), make(chan struct{})
						api := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
							close(started)
							<-r.Context().Done()
						})
						h := httpapi.New(httpapi.Config{
							Ready:    func() app.Readiness { return app.Readiness{Ready: true} },
							Caps:     func() hostdomain.Capabilities { return hostdomain.Capabilities{} },
							Identity: idp,
							Rest:     httpmw.Middleware(idp, ids),
							Stream:   httpmw.StreamMiddleware(idp, ids),
							API:      api,
						})

						reqCtx, reqCancel := context.WithCancel(t.Context())
						defer func() { reqCancel(); <-ended }()
						req := httptest.NewRequest(rt.method, rt.path, nil).WithContext(reqCtx)
						req.Header.Set("Authorization", "Bearer "+testToken)
						go func() {
							defer close(ended)
							h.ServeHTTP(httptest.NewRecorder(), req)
						}()
						select {
						case <-started:
						case <-time.After(5 * time.Second):
							t.Fatal("stream handler never started")
						}

						if mode == "revoke" {
							publishRevocation(t, db, "sess-other")
							select {
							case <-ended:
								t.Fatal("unrelated session revocation closed the stream")
							case <-time.After(40 * time.Millisecond):
							}
							publishRevocation(t, db, sessID)
						} else {
							// Advancing before the watcher arms its timer can move
							// the clock between its Now and NewTimer calls;
							// WatchRevocations also arms its 15m sweep timer on clk,
							// so wait for the earlier session expiry deadline.
							testkit.Eventually(t, "the session expiry timer to arm", testkit.Patience, func() bool {
								deadline, armed := clk.NextDeadline()
								return armed && deadline.Equal(idp.expires)
							})
							clk.AdvanceTo(idp.expires)
						}
						select {
						case <-ended:
						case <-time.After(5 * time.Second):
							t.Fatalf("compat stream %s %s stayed open after %s", rt.method, rt.path, mode)
						}
					})
				}
			})
		}
	})
}

// Assembled end-to-end check: live compat SSE streams and a hijacked container
// terminal WebSocket disconnect promptly when their session is revoked.
func TestAssembledCompatSSEAndTerminalCloseOnRevocation(t *testing.T) {
	t.Parallel()
	matrix.Run(t, Migrations(), func(t *testing.T, db store.DB) {
		gate := fakeoai.NewGate()
		t.Cleanup(gate.Release)
		up := fakeoai.New(t,
			fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{ID: "c1", Name: "exec_command", Arguments: `{"cmd":"echo ok"}`}}},
			fakeoai.Reply{Content: []string{"one", " two"}, Hold: gate, HoldBefore: 2},
		)

		b := fake.NewBackend(t.TempDir())
		sessHash := sha256.Sum256([]byte("sess-live"))
		sessID := identityapp.SessionID(sessHash)
		now := time.Now()
		if err := identitydata.NewSessions(db).Create(t.Context(), sessHash, identitydomain.Session{
			Ref:     identitydomain.SubjectRef{Issuer: "single", Subject: "user"},
			Created: now,
			Renewed: now,
		}); err != nil {
			t.Fatal(err)
		}
		idp := sessionBearer{sessionID: sessID, expires: now.Add(time.Hour)}
		cat := app.ProviderCatalog{
			Blob: testBlobKinds,
			Identity: map[hostdomain.IdentityKind]func(hostdomain.RawConfig, identity.BuiltinDeps) (app.IdentityProvider, error){
				hostdomain.IdentityLocal: func(hostdomain.RawConfig, identity.BuiltinDeps) (app.IdentityProvider, error) {
					return app.IdentityProvider{Provider: idp}, nil
				},
			},
			Exec: map[hostdomain.SandboxProviderID]func(hostdomain.DeploymentPlan) (execenv.Provisioner, error){
				hostdomain.SandboxDocker: func(hostdomain.DeploymentPlan) (execenv.Provisioner, error) {
					return &inventoryDocker{asDocker: asDocker{b.New()}, worlds: map[execenv.Ref]execenv.Description{}}, nil
				},
			},
		}
		plan := testPlan(t, hostdomain.BinaryServer, hostdomain.FormSingle, "compat-root")
		plan.Sandbox = hostdomain.SandboxDocker

		p := &compatProc{t: t, proc: &readiness{}}
		rt, err := New(cat, nil, &keyStore{}, Options{Deploy: upDeploy(up)}).Assemble(t.Context(), plan, db, p.proc.get)
		if err != nil {
			t.Fatal(err)
		}
		p.rt = rt.(*Runtime)
		p.srv = httptest.NewServer(p.rt.Handler())
		t.Cleanup(func() { stop(t, p.rt) })
		t.Cleanup(p.srv.Close)
		p.start()

		body := agentChat("run-rev", "", "hi")
		body["forwardedProps"].(map[string]any)["agent_config"].(map[string]any)["tools"] = []any{"runner"}
		chatStream := p.open(p.request(http.MethodPost, "/api/v1/chat", body))
		select {
		case <-gate.Reached():
		case <-time.After(10 * time.Second):
			t.Fatal("upstream never reached")
		}
		first := chatStream.until("TEXT_MESSAGE_CONTENT")
		session, _ := first[0].ev["sessionId"].(string)

		reconnect := openRawSSE(t, p.srv.URL+"/api/v1/sessions/"+session+"/events?offset=0")
		activity := openRawSSE(t, p.srv.URL+"/api/v1/sessions/activity/events")
		prefs := openRawSSE(t, p.srv.URL+"/api/v1/preferences/events")

		var containers []struct {
			ID string `json:"id"`
		}
		p.call(http.MethodGet, "/api/v1/containers", nil, http.StatusOK, &containers)
		if len(containers) == 0 {
			t.Fatal("expected a running sandbox container")
		}
		termDone := openRawTerminalWS(t, p.srv.URL, containers[0].ID)

		publishRevocation(t, db, sessID)

		for name, ch := range map[string]<-chan struct{}{
			"reconnect": reconnect,
			"activity":  activity,
			"prefs":     prefs,
			"terminal":  termDone,
		} {
			select {
			case <-ch:
			case <-time.After(5 * time.Second):
				t.Fatalf("%s stayed open after session revocation", name)
			}
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = chatStream.rest()
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("chat stream stayed open after session revocation")
		}
	})
}

func publishRevocation(t *testing.T, db store.DB, sessionID string) {
	t.Helper()
	err := db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
		return db.Hints().Publish(tx, identity.RevokedHint, []byte(sessionID))
	})
	if err != nil {
		t.Fatal(err)
	}
}

func openRawSSE(t *testing.T, url string) <-chan struct{} {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+testToken)
	resp, err := testClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		t.Fatalf("GET %s = %d", url, resp.StatusCode)
	}
	br := bufio.NewReader(resp.Body)
	if _, err := br.ReadString('\n'); err != nil {
		resp.Body.Close()
		t.Fatalf("first SSE line %s: %v", url, err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, br)
	}()
	return done
}

func openRawTerminalWS(t *testing.T, baseURL, containerID string) <-chan struct{} {
	t.Helper()
	addr := strings.TrimPrefix(baseURL, "http://")
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	req := fmt.Sprintf("GET /api/v1/containers/%s/terminal?cols=80&rows=24 HTTP/1.1\r\n"+
		"Host: %s\r\n"+
		"Origin: %s\r\n"+
		"Authorization: Bearer %s\r\n"+
		"Connection: Upgrade\r\n"+
		"Upgrade: websocket\r\n"+
		"Sec-WebSocket-Version: 13\r\n"+
		"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n"+
		"Sec-WebSocket-Protocol: terminal.v1\r\n\r\n",
		containerID, addr, baseURL, testToken)
	if _, err := io.WriteString(conn, req); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(conn)
	status, err := br.ReadString('\n')
	if err != nil || !strings.Contains(status, "101") {
		t.Fatalf("terminal upgrade = %q, %v", status, err)
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line == "\r\n" {
			break
		}
	}
	var hdr [2]byte
	if _, err := io.ReadFull(br, hdr[:]); err != nil {
		t.Fatalf("terminal ready frame: %v", err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(io.Discard, br)
	}()
	return done
}

// inventoryDocker supplies the inventory capability used by the container UI.
type inventoryDocker struct {
	asDocker
	mu     sync.Mutex
	worlds map[execenv.Ref]execenv.Description
}

func (p *inventoryDocker) Ensure(ctx context.Context, key execenv.WorldKey, spec execenv.Spec) (execenv.Ref, error) {
	ref, err := p.asDocker.Ensure(ctx, execenv.WorldKey(fmt.Sprintf("%x", sha256.Sum256([]byte(key)))), spec)
	if err != nil {
		return ref, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.worlds[ref] = execenv.Description{Ref: ref, Owner: spec.Owner, Label: spec.Label, Key: key, State: "running", WorkDir: spec.Root}
	return ref, nil
}
func (p *inventoryDocker) Describe(_ context.Context, ref execenv.Ref) (execenv.Description, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for full, d := range p.worlds {
		if full.Provider == ref.Provider && strings.HasPrefix(full.Handle, ref.Handle) {
			return d, nil
		}
	}
	return execenv.Description{}, execenv.ErrNotFound
}
func (p *inventoryDocker) Owned(_ context.Context, owner kernel.OwnerID) ([]execenv.Description, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []execenv.Description
	for _, d := range p.worlds {
		if d.Owner == owner {
			out = append(out, d)
		}
	}
	return out, nil
}

func (p *inventoryDocker) AttachTerminal(ctx context.Context, ref execenv.Ref, spec execenv.TermSpec) (execenv.Terminal, error) {
	spec.Argv = []string{"sh"}
	return p.asDocker.AttachTerminal(ctx, ref, spec)
}
