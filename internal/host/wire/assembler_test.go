package wire

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	egressdomain "github.com/mochyai/mochy/internal/egress/domain"
	"github.com/mochyai/mochy/internal/host/app"
	hostdomain "github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	machineapp "github.com/mochyai/mochy/internal/machine/app"
	"github.com/mochyai/mochy/internal/machine/app/localroot"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

const testToken = "t0ken"

// otherToken is a second user's, for the routes' owner checks.
const otherToken = "0ther"

// bearerIdentity accepts testToken as the single-user subject and
// otherToken as a second subject.
type bearerIdentity struct{}

func (bearerIdentity) ID() string           { return "local" }
func (bearerIdentity) Routes() http.Handler { return nil }
func (bearerIdentity) Authenticate(_ context.Context, r *http.Request) (identity.External, error) {
	switch r.Header.Get("Authorization") {
	case "Bearer " + testToken:
		return localExt, nil
	case "Bearer " + otherToken:
		return identity.External{Issuer: "single", Subject: "other"}, nil
	}
	return identity.External{}, identity.ErrRejected
}

var localExt = identity.External{Issuer: "single", Subject: "user"}

type installID string

func (i installID) InstallID() (string, error) { return string(i), nil }

// link records the local-machine calls and its Close.
type link struct {
	mu      sync.Mutex
	owner   kernel.OwnerID
	install string
	opens   int
	closes  int
}

func (l *link) open(_ context.Context, svc *machineapp.Service, owner kernel.OwnerID, install string, _ *localroot.Root) (io.Closer, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if svc == nil {
		return nil, errors.New("no machine service")
	}
	l.opens++
	l.owner, l.install = owner, install
	return l, nil
}

func (l *link) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closes++
	return nil
}

func catalog(local *identity.External) app.ProviderCatalog {
	return app.ProviderCatalog{Blob: testBlobKinds, Identity: map[hostdomain.IdentityKind]func(hostdomain.RawConfig, identity.BuiltinDeps) (app.IdentityProvider, error){
		hostdomain.IdentityLocal: func(hostdomain.RawConfig, identity.BuiltinDeps) (app.IdentityProvider, error) {
			return app.IdentityProvider{Provider: bearerIdentity{}, Local: local}, nil
		},
	}}
}

// readiness is a process readiness the test sets.
type readiness struct{ ready atomic.Bool }

func (r *readiness) get() app.Readiness {
	if r.ready.Load() {
		return app.Readiness{Ready: true, State: string(hostdomain.StateServing)}
	}
	return app.Readiness{State: string(hostdomain.StateDraining)}
}

func booting() app.Readiness { return app.Readiness{State: string(hostdomain.StateBooting)} }

func testPlan(t *testing.T, bin hostdomain.Binary, form hostdomain.Form, root string) hostdomain.DeploymentPlan {
	t.Helper()
	return timedPlan(t, bin, form, root, hostdomain.DefaultTimings())
}

func timedPlan(t *testing.T, bin hostdomain.Binary, form hostdomain.Form, root string, tm hostdomain.Timings) hostdomain.DeploymentPlan {
	t.Helper()
	plan, err := hostdomain.Plan(bin, hostdomain.RawConfig{Form: form, DSN: "sqlite:unused", BlobDir: t.TempDir(),
		Listen: "127.0.0.1:0", RootKey: kernel.NewSecret(root), Timings: tm})
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func do(t *testing.T, h http.Handler, method, path, body string, auth bool) int {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if auth {
		r.Header.Set("Authorization", "Bearer "+testToken)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code
}

func get(t *testing.T, url string) int {
	t.Helper()
	resp, err := testClient.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func stop(t *testing.T, rt app.Runtime) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := rt.Drain(ctx); err != nil {
		t.Errorf("Drain: %v", err)
	}
	if err := rt.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
}

func TestAssembleServer(t *testing.T) {
	t.Parallel()
	matrix.Run(t, Migrations(), func(t *testing.T, db store.DB) {
		ctx := t.Context()
		rks := &keyStore{}
		asm := New(catalog(nil), nil, rks, Options{})
		plan := testPlan(t, hostdomain.BinaryServer, hostdomain.FormSingle, "")
		proc := &readiness{}
		rt, err := asm.Assemble(ctx, plan, db, proc.get)
		if err != nil {
			t.Fatalf("Assemble: %v", err)
		}
		// Same inputs again: Assemble claims nothing, so a second stack on
		// the same store builds and reuses the stored root key.
		again, err := asm.Assemble(ctx, plan, db, booting)
		if err != nil {
			t.Fatalf("second Assemble: %v", err)
		}
		if rks.creates != 1 {
			t.Errorf("root key created %d times, want 1", rks.creates)
		}
		h := rt.Handler()
		for _, c := range []struct {
			name, method, path, body string
			auth                     bool
			want                     int
		}{
			{"capabilities", "GET", "/capabilities", "", false, http.StatusOK},
			{"api capabilities", "GET", "/api/capabilities", "", false, http.StatusOK},
			{"message needs auth", "POST", "/api/branches/b1/messages", "{}", false, http.StatusUnauthorized},
			{"message reaches run", "POST", "/api/branches/b1/messages", "not json", true, http.StatusBadRequest},
			{"messages GET reaches conversation", "GET", "/api/branches/b1/messages", "", true, http.StatusNotFound},
			{"message rejects DELETE", "DELETE", "/api/branches/b1/messages", "", true, http.StatusMethodNotAllowed},
			{"run query", "GET", "/api/runs/active", "", true, http.StatusOK},
			{"tools", "GET", "/api/tools", "", true, http.StatusOK},
			{"request formats", "GET", "/api/request-formats", "", true, http.StatusOK},
			{"agents reorder wired", "POST", "/api/agents/reorder", `{"ids":[]}`, true, http.StatusBadRequest},
			{"health is public", "GET", "/api/health", "", false, http.StatusOK},
			{"api needs auth", "GET", "/api/nope", "", false, http.StatusUnauthorized},
			{"api unknown path", "GET", "/api/nope", "", true, http.StatusNotFound},
			{"api preflight", "OPTIONS", "/api/trees", "", false, http.StatusNoContent},
			{"no frontend outside api", "GET", "/chat/abc", "", false, http.StatusNotFound},
		} {
			if got := do(t, h, c.method, c.path, c.body, c.auth); got != c.want {
				t.Errorf("%s: %s %s = %d, want %d", c.name, c.method, c.path, got, c.want)
			}
		}
		if err := rt.Start(ctx); err != nil {
			t.Fatalf("Start: %v", err)
		}
		proc.ready.Store(true)
		if got := get(t, "http://"+rt.Addr()+"/readyz"); got != http.StatusOK {
			t.Errorf("readyz of a serving process = %d", got)
		}
		if got := do(t, again.Handler(), "GET", "/readyz", "", false); got != http.StatusServiceUnavailable {
			t.Errorf("second stack of a booting process readyz = %d", got)
		}
		// The process turns not-ready when its drain begins, before the
		// runtime's Drain (the probe delay keeps serving).
		proc.ready.Store(false)
		if got := get(t, "http://"+rt.Addr()+"/readyz"); got != http.StatusServiceUnavailable {
			t.Errorf("readyz of a draining process = %d", got)
		}
		stop(t, rt)
		stop(t, again)
	})
}

func TestAssembleDesktop(t *testing.T) {
	t.Parallel()
	ext := localExt
	matrix.Run(t, Migrations(), func(t *testing.T, db store.DB) {
		plan := testPlan(t, hostdomain.BinaryDesktop, hostdomain.FormDesktop, "")
		l := &link{}
		for _, c := range []struct {
			name  string
			local *identity.External
			open  func(context.Context, *machineapp.Service, kernel.OwnerID, string, *localroot.Root) (io.Closer, error)
		}{
			{"no local machine", &ext, nil},
			{"identity without local subject", nil, l.open},
		} {
			_, err := New(catalog(c.local), installID("i1"), &keyStore{}, Options{LocalMachine: c.open}).
				Assemble(t.Context(), plan, db, booting)
			if !errors.Is(err, app.ErrProviderNotLinked) {
				t.Errorf("%s: err = %v, want ErrProviderNotLinked", c.name, err)
			}
		}
		rt, err := New(catalog(&ext), installID("i1"), &keyStore{}, Options{LocalMachine: l.open}).
			Assemble(t.Context(), plan, db, booting)
		if err != nil {
			t.Fatalf("Assemble: %v", err)
		}
		if rt.Capabilities().Pairing {
			t.Error("desktop with only its own host advertises pairing")
		}
		if l.opens != 0 {
			t.Fatal("Assemble opened the local machine link")
		}
		if err := rt.Start(t.Context()); err != nil {
			t.Fatalf("Start: %v", err)
		}
		if l.opens != 1 || l.owner == "" || l.install != "i1" {
			t.Errorf("link opened %d times with owner %q install %q", l.opens, l.owner, l.install)
		}
		stop(t, rt)
		if l.closes != 1 {
			t.Errorf("link closed %d times, want 1", l.closes)
		}
	})
}

// A drain that begins while the desktop's Connect step is opening the local
// machine cancels that step's ctx: Start fails with it before any listener
// or loop exists, and the runtime still drains and closes.
func TestDesktopStartInterruptedDuringConnect(t *testing.T) {
	t.Parallel()
	ext := localExt
	matrix.Run(t, Migrations(), func(t *testing.T, db store.DB) {
		plan := testPlan(t, hostdomain.BinaryDesktop, hostdomain.FormDesktop, "")
		ctx, drain := context.WithCancel(t.Context())
		defer drain()
		entered := make(chan struct{})
		open := func(ctx context.Context, _ *machineapp.Service, _ kernel.OwnerID, _ string, _ *localroot.Root) (io.Closer, error) {
			close(entered)
			<-ctx.Done()
			return nil, ctx.Err()
		}
		rt, err := New(catalog(&ext), installID("i1"), &keyStore{}, Options{LocalMachine: open}).Assemble(ctx, plan, db, booting)
		if err != nil {
			t.Fatalf("Assemble: %v", err)
		}
		started := make(chan error, 1)
		go func() { started <- rt.Start(ctx) }()
		<-entered
		drain()
		if err := <-started; !errors.Is(err, context.Canceled) {
			t.Fatalf("Start = %v, want the cancelled ctx", err)
		}
		if rt.Addr() != "" {
			t.Fatalf("listening on %s after an interrupted Start", rt.Addr())
		}
		stop(t, rt)
	})
}

// A Start that fails to listen after the local machine link opened leaves the
// link to the runtime's Drain, which closes it once.
func TestDesktopStartListenFailureClosesLink(t *testing.T) {
	t.Parallel()
	ext := localExt
	matrix.Run(t, Migrations(), func(t *testing.T, db store.DB) {
		taken, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer taken.Close()
		plan := testPlan(t, hostdomain.BinaryDesktop, hostdomain.FormDesktop, "")
		plan.Cfg.Listen = taken.Addr().String()
		l := &link{}
		rt, err := New(catalog(&ext), installID("i1"), &keyStore{}, Options{LocalMachine: l.open}).Assemble(t.Context(), plan, db, booting)
		if err != nil {
			t.Fatalf("Assemble: %v", err)
		}
		if err := rt.Start(t.Context()); err == nil || !strings.Contains(err.Error(), "address already in use") {
			t.Fatalf("Start = %v, want the listen failure", err)
		}
		if l.opens != 1 || l.closes != 0 {
			t.Fatalf("link opened %d, closed %d before Drain", l.opens, l.closes)
		}
		stop(t, rt)
		if l.closes != 1 {
			t.Fatalf("link closed %d times, want 1", l.closes)
		}
	})
}

// A sealed key the root key cannot open fails only its channel, not the
// start: the server comes up and the other channels still resolve (old
// internal/biz/chat_usecase.go:534 decrypt_failed; F:model#68).
func TestAssembleKeyringMismatchStillStarts(t *testing.T) {
	t.Parallel()
	matrix.Run(t, Migrations(), func(t *testing.T, db store.DB) {
		ctx := t.Context()
		owner := kernel.OwnerID("o1")
		for i, root := range []string{"root-a", "root-b"} {
			plan := testPlan(t, hostdomain.BinaryServer, hostdomain.FormSingle, root)
			s, err := buildStack(ctx, db, mustKeys(t, root), plan, catalogWith(nil), Options{}, "", nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.Model.ChannelOps.Create(ctx, modelapp.CreateChannelInput{
				Scope: modeldomain.OwnerScope(owner), Name: fmt.Sprintf("n%d", i), BaseURL: "https://api.example/v1",
				Format: modeldomain.FormatOpenAI, Location: modeldomain.Location{Kind: egressdomain.LocationServer},
				Key: modelapp.Key{Plain: kernel.NewSecret(fmt.Sprintf("sk-%d", i))}}); err != nil {
				t.Fatalf("create channel: %v", err)
			}
		}
		plan := testPlan(t, hostdomain.BinaryServer, hostdomain.FormSingle, "root-b")
		if _, err := New(catalog(nil), nil, &keyStore{}, Options{}).Assemble(ctx, plan, db, booting); err != nil {
			t.Fatalf("Assemble with one channel it cannot open: %v", err)
		}
		s, err := buildStack(ctx, db, mustKeys(t, "root-b"), plan, catalogWith(nil), Options{}, "", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		r, err := s.Model.Keyring.Run(ctx)
		if !errors.Is(err, modelapp.ErrKeyringMismatch) || r.Checked != 2 || len(r.Unreadable) != 1 {
			t.Fatalf("keyring report %+v, %v; want 1 of 2 unreadable", r, err)
		}
	})
}

func mustKeys(t *testing.T, root string) Keys {
	t.Helper()
	k, err := DeriveKeys(kernel.NewSecret(root))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// The End that closes an attempt, and so the last writes of a stopped run, is
// bounded by the old 30s write bound, not work's 10s default. The bound
// itself is host/domain's; this is the wire that carries it to work.
func TestWorkEndsWithTheOldWriteBound(t *testing.T) {
	t.Parallel()
	if got := workOptions().EndTimeout; got != hostdomain.WriteTimeout {
		t.Fatalf("work End timeout = %v, want %v", got, hostdomain.WriteTimeout)
	}
}
