package httpapi_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/app"
	machinesql "github.com/mochyai/mochy/internal/machine/data/sql"
	"github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/machine/httpapi"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/sqlite"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

type userFixture struct {
	svc *app.Service
	h   http.Handler
}

func newUserFixture(t *testing.T, cfg app.PairingConfig, hostOnly bool) *userFixture {
	t.Helper()
	svc := newService(t, cfg)
	h := http.NewServeMux()
	httpapi.RegisterUser(h, httpapi.UserConfig{
		Service:     svc,
		DownloadURL: "https://dl.example/mochy",
		HostOnly:    hostOnly,
		Log:         slog.New(slog.DiscardHandler),
	})
	return &userFixture{svc: svc, h: h}
}

func (f *userFixture) do(t *testing.T, method, path, owner string, body any, out any) int {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, r)
	if owner != "" {
		req = req.WithContext(identity.WithPrincipal(req.Context(), kernel.Principal{
			Owner: kernel.OwnerID(owner), Subject: owner + "-sub", DisplayName: owner,
		}))
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, req)
	if out != nil && w.Body.Len() > 0 {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatalf("%s %s: %s: %v", method, path, w.Body.Bytes(), err)
		}
	}
	return w.Code
}

func (f *userFixture) padded(method, path, body string, n int) int {
	req := httptest.NewRequest(method, path, strings.NewReader(strings.Repeat(" ", n-len(body))+body))
	req = req.WithContext(identity.WithPrincipal(req.Context(), kernel.Principal{
		Owner: "alice", Subject: "alice-sub", DisplayName: "alice",
	}))
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, req)
	return w.Code
}

func (f *userFixture) start(t *testing.T, hostname string) (app.StartedPairing, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sp, err := f.svc.StartPairing(context.Background(), domain.PublicKey(pub), domain.Metadata{
		Hostname: hostname, OS: "linux", Arch: "arm64", DaemonVersion: "0.7.0",
	}, "192.0.2.1")
	if err != nil {
		t.Fatal(err)
	}
	return sp, priv
}

func (f *userFixture) finalize(t *testing.T, sp app.StartedPairing, priv ed25519.PrivateKey) kernel.MachineID {
	t.Helper()
	sig := ed25519.Sign(priv, domain.PairSigningBytes(sp.ID, domain.PairActionFinalize))
	id, err := f.svc.FinalizePairing(context.Background(), sp.ID, sig)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

type userView struct {
	ID            string  `json:"id"`
	Name          string  `json:"name"`
	OS            string  `json:"os"`
	Arch          string  `json:"arch"`
	Hostname      string  `json:"hostname"`
	Fingerprint   string  `json:"fingerprint"`
	ClientVersion string  `json:"client_version"`
	Online        bool    `json:"online"`
	Models        bool    `json:"supports_model_requests"`
	CreatedAt     string  `json:"created_at"`
	LastSeenAt    *string `json:"last_seen_at"`
}

func TestUserPairingApproverUsesExternalEmail(t *testing.T) {
	f := newUserFixture(t, app.PairingConfig{}, false)
	for _, tc := range []struct{ email, want string }{
		{"alice@example.com", "alice@example.com"},
		{"", "alice"},
	} {
		sp, priv := f.start(t, "box")
		ctx := identity.WithPrincipal(t.Context(), kernel.Principal{
			Owner: "alice", Subject: "alice-sub", DisplayName: "alice",
		})
		ctx = identity.WithExternal(ctx, identity.External{
			Subject: "alice-sub", Profile: identity.ProfileClaims{Email: tc.email},
		})
		b, err := json.Marshal(map[string]string{"code": sp.Code.Display(), "name": "Work"})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/machines/pair/confirm", bytes.NewReader(b))
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("confirm = %d %s", w.Code, w.Body)
		}
		st, err := f.svc.PollPairing(context.Background(), sp.ID, ed25519.Sign(priv, domain.PairSigningBytes(sp.ID, domain.PairActionPoll)))
		if err != nil {
			t.Fatal(err)
		}
		if st.Approver != tc.want {
			t.Fatalf("approver %q, want %q", st.Approver, tc.want)
		}
	}
}

func TestUserPairingAndManagementRoundTrip(t *testing.T) {
	f := newUserFixture(t, app.PairingConfig{}, false)
	sp, priv := f.start(t, "box")
	var pv struct {
		Code, Hostname, OS, Arch, Fingerprint string
		ClientVersion                         string `json:"client_version"`
		ExpiresAt                             string `json:"expires_at"`
	}
	if code := f.do(t, http.MethodGet, "/machines/pair/"+strings.ToLower(sp.Code.Display()), "alice", nil, &pv); code != http.StatusOK ||
		pv.Code != sp.Code.Display() || pv.Hostname != "box" || pv.Arch != "arm64" || pv.ClientVersion != "0.7.0" ||
		!strings.HasPrefix(pv.Fingerprint, "SHA256:") || pv.ExpiresAt == "" {
		t.Fatalf("preview = %d %+v", code, pv)
	}
	var ok struct{ Status string }
	if code := f.do(t, http.MethodPost, "/machines/pair/confirm", "alice", map[string]string{
		"code": sp.Code.Display(), "name": "Work",
	}, &ok); code != http.StatusOK || ok.Status != "confirmed" {
		t.Fatalf("confirm = %d %+v", code, ok)
	}
	id := f.finalize(t, sp, priv)

	// Local host is excluded from /machines and cannot be renamed or revoked even when !HostOnly.
	hostID, err := f.svc.RegisterLocal(t.Context(), "alice", "install1", domain.Metadata{Hostname: "host-box", OS: "darwin"})
	if err != nil {
		t.Fatal(err)
	}
	var list struct{ Machines []userView }
	if code := f.do(t, http.MethodGet, "/machines", "alice", nil, &list); code != http.StatusOK || len(list.Machines) != 1 {
		t.Fatalf("list = %d %+v", code, list)
	}
	m := list.Machines[0]
	if m.ID != string(id) || m.Name != "Work" || m.Hostname != "box" || m.OS != "linux" || m.Arch != "arm64" ||
		m.ClientVersion != "0.7.0" || m.Online || m.Models || m.CreatedAt == "" || m.LastSeenAt != nil {
		t.Fatalf("machine = %+v", m)
	}
	if code := f.do(t, http.MethodPatch, "/machines/"+string(hostID), "alice", map[string]string{"name": "Nope"}, nil); code != http.StatusNotFound {
		t.Fatalf("rename local host = %d, want 404", code)
	}
	if code := f.do(t, http.MethodDelete, "/machines/"+string(hostID), "alice", nil, nil); code != http.StatusNotFound {
		t.Fatalf("revoke local host = %d, want 404", code)
	}

	var renamed userView
	if code := f.do(t, http.MethodPatch, "/machines/"+string(id), "alice", map[string]string{"name": " Laptop\u200b "}, &renamed); code != http.StatusOK || renamed.Name != "Laptop" {
		t.Fatalf("rename = %d %+v", code, renamed)
	}
	if code := f.do(t, http.MethodPatch, "/machines/"+string(id), "alice", map[string]string{"name": "\u200b"}, nil); code != http.StatusBadRequest {
		t.Fatalf("empty name = %d, want 400", code)
	}
	for _, method := range []string{http.MethodPatch, http.MethodDelete} {
		if code := f.do(t, method, "/machines/"+string(id), "mallory", map[string]string{"name": "x"}, nil); code != http.StatusNotFound {
			t.Fatalf("%s by another account = %d, want 404", method, code)
		}
	}
	if code := f.do(t, http.MethodDelete, "/machines/"+string(id), "alice", nil, nil); code != http.StatusNoContent {
		t.Fatalf("revoke = %d, want 204", code)
	}
	if code := f.do(t, http.MethodDelete, "/machines/"+string(id), "alice", nil, nil); code != http.StatusNotFound {
		t.Fatalf("double revoke = %d, want 404", code)
	}
	list.Machines = nil
	if code := f.do(t, http.MethodGet, "/machines", "alice", nil, &list); code != http.StatusOK || len(list.Machines) != 0 {
		t.Fatalf("revoked still listed: %d %+v", code, list)
	}
}

func TestUserListSortsByCreatedAtAndFallsBackToHostname(t *testing.T) {
	db, err := sqlite.Open(t.Context(), "sqlite:"+t.TempDir(), []store.Migrations{machinesql.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st := machinesql.New(db)
	clk := logicalclock.New(time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC))
	v := domain.ProtocolVersion{Major: 1}
	svc, err := app.New(app.Config{
		Tx: db, Bind: st.Bind, Reader: st, Wakeups: st, Sealer: testSealBox(t), Holds: db.Process(),
		Clock: clk, Supported: domain.Supported{Min: v, Max: v},
	})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	httpapi.RegisterUser(mux, httpapi.UserConfig{Service: svc, Log: slog.New(slog.DiscardHandler)})
	f := &userFixture{svc: svc, h: mux}

	pair := func(hostname, name string) kernel.MachineID {
		sp, priv := f.start(t, hostname)
		if code := f.do(t, http.MethodPost, "/machines/pair/confirm", "alice", map[string]string{
			"code": sp.Code.Display(), "name": name,
		}, nil); code != http.StatusOK {
			t.Fatalf("confirm %s = %d", hostname, code)
		}
		return f.finalize(t, sp, priv)
	}
	first := pair("alpha", "")
	clk.AdvanceTo(clk.Now().Add(time.Minute))
	second := pair("beta", "Second")

	var list struct{ Machines []userView }
	if code := f.do(t, http.MethodGet, "/machines", "alice", nil, &list); code != http.StatusOK || len(list.Machines) != 2 {
		t.Fatalf("list = %d %+v", code, list)
	}
	if list.Machines[0].ID != string(first) || list.Machines[0].Name != "alpha" ||
		list.Machines[1].ID != string(second) || list.Machines[1].Name != "Second" {
		t.Fatalf("order/fallback = %+v", list.Machines)
	}
}

func TestUserPairingByLinkMalformedAndLimits(t *testing.T) {
	f := newUserFixture(t, app.PairingConfig{MaxMachinesPerUser: 1}, false)
	sp, priv := f.start(t, "box")
	if code := f.do(t, http.MethodGet, "/machines/pair?token="+string(sp.Token), "alice", nil, nil); code != http.StatusOK {
		t.Fatalf("preview by token = %d", code)
	}
	if code := f.do(t, http.MethodPost, "/machines/pair/confirm", "alice", map[string]string{"token": string(sp.Token)}, nil); code != http.StatusOK {
		t.Fatalf("confirm by token = %d", code)
	}
	if code := f.do(t, http.MethodPost, "/machines/pair/confirm", "alice", map[string]string{"token": string(sp.Token)}, nil); code != http.StatusNotFound {
		t.Fatalf("reused token = %d, want 404", code)
	}
	f.finalize(t, sp, priv)

	next, _ := f.start(t, "box2")
	var e map[string]string
	if code := f.do(t, http.MethodPost, "/machines/pair/confirm", "alice", map[string]string{"code": string(next.Code)}, &e); code != http.StatusConflict ||
		e["error"] != "conflict" || e["message"] != "machine limit reached (1)" {
		t.Fatalf("limit = %d %v", code, e)
	}

	for _, path := range []string{"/machines/pair/ABCD%00EFG", "/machines/pair/ABCD-EFGU", "/machines/pair/ABCD-EFGH", "/machines/pair?token=zz"} {
		if code := f.do(t, http.MethodGet, path, "alice", nil, nil); code != http.StatusNotFound {
			t.Fatalf("%s = %d, want 404", path, code)
		}
	}
	for _, body := range []map[string]string{{}, {"code": "ABCD-EFGH", "token": strings.Repeat("a", 64)}} {
		e = nil
		if code := f.do(t, http.MethodPost, "/machines/pair/confirm", "bob", body, &e); code != http.StatusBadRequest ||
			e["error"] != "bad_request" || e["message"] != "invalid pairing request: give either a code or a token" {
			t.Fatalf("confirm %v = %d %v", body, code, e)
		}
	}
}

func TestUserInstallAuthHostOnlyAndBodyCap(t *testing.T) {
	f := newUserFixture(t, app.PairingConfig{}, false)
	var out map[string]string
	if code := f.do(t, http.MethodGet, "/machines/install", "alice", nil, &out); code != http.StatusOK || out["download_url"] != "https://dl.example/mochy" {
		t.Fatalf("install = %d %v", code, out)
	}
	for _, path := range []string{"/machines", "/machines/host", "/machines/install", "/machines/pair/ABCD-EFGH"} {
		if code := f.do(t, http.MethodGet, path, "", nil, nil); code != http.StatusUnauthorized {
			t.Fatalf("%s signed out = %d, want 401", path, code)
		}
	}

	// Body cap (16 KiB) and strict JSON rejection.
	const limit = 16 << 10
	sp, _ := f.start(t, "box")
	body := `{"code":"` + sp.Code.Display() + `"}`
	if code := f.padded(http.MethodPost, "/machines/pair/confirm", body, limit+1); code != http.StatusBadRequest {
		t.Fatalf("over cap = %d, want 400", code)
	}
	if code := f.do(t, http.MethodPost, "/machines/pair/confirm", "alice", map[string]any{"code": sp.Code.Display(), "extra": 1}, nil); code != http.StatusBadRequest {
		t.Fatalf("unknown field = %d, want 400", code)
	}
	if code := f.padded(http.MethodPost, "/machines/pair/confirm", body, limit); code != http.StatusOK {
		t.Fatalf("at cap = %d, want 200", code)
	}

	// HostOnly serves /machines and /machines/host only.
	hf := newUserFixture(t, app.PairingConfig{}, true)
	hostID, err := hf.svc.RegisterLocal(t.Context(), "alice", "install1", domain.Metadata{Hostname: "mac", OS: "darwin"})
	if err != nil {
		t.Fatal(err)
	}
	var hostResp struct {
		Pairing bool      `json:"pairing"`
		Host    *userView `json:"host"`
	}
	if code := hf.do(t, http.MethodGet, "/machines/host", "alice", nil, &hostResp); code != http.StatusOK || hostResp.Pairing || hostResp.Host == nil || hostResp.Host.ID != string(hostID) {
		t.Fatalf("host = %d %+v", code, hostResp)
	}
	for _, r := range []struct{ method, path string }{
		{http.MethodGet, "/machines/install"},
		{http.MethodGet, "/machines/pair"},
		{http.MethodGet, "/machines/pair/ABCD-EFGH"},
		{http.MethodPost, "/machines/pair/confirm"},
		{http.MethodPatch, "/machines/" + string(hostID)},
		{http.MethodDelete, "/machines/" + string(hostID)},
	} {
		if code := hf.do(t, r.method, r.path, "alice", map[string]string{"name": "x"}, nil); code != http.StatusNotFound && code != http.StatusMethodNotAllowed {
			t.Fatalf("hostOnly %s %s = %d, want 404/405", r.method, r.path, code)
		}
	}

	// Nil service mounts nothing.
	empty := http.NewServeMux()
	httpapi.RegisterUser(empty, httpapi.UserConfig{})
	w := httptest.NewRecorder()
	empty.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/machines", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("nil service = %d, want 404", w.Code)
	}
}
