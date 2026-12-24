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
	"net/netip"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/machine/app"
	machinesql "github.com/mochyai/mochy/internal/machine/data/sql"
	"github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/machine/httpapi"
	"github.com/mochyai/mochy/internal/machine/proto"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/sqlite"
)

type plainSealer struct{}

func (plainSealer) Seal(domain.CallID, http.Header) (domain.SealedHeaders, error) { return nil, nil }
func (plainSealer) Open(domain.CallID, domain.SealedHeaders) (http.Header, error) { return nil, nil }

func newService(t *testing.T, cfg app.PairingConfig) *app.Service {
	t.Helper()
	db, err := sqlite.Open(t.Context(), "sqlite:"+t.TempDir(), []store.Migrations{machinesql.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st := machinesql.New(db)
	v := domain.ProtocolVersion{Major: 1}
	s, err := app.New(app.Config{Tx: db, Bind: st.Bind, Reader: st, Wakeups: st, Sealer: plainSealer{}, Holds: db.Process(),
		Clock: wallclock.Clock{}, Supported: domain.Supported{Min: v, Max: v}, Pairing: cfg})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func post(t *testing.T, h http.Handler, path, remote string, hdr http.Header, body any, out any) int {
	t.Helper()
	b, _ := json.Marshal(body)
	r := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(b))
	r.RemoteAddr = remote
	for k, v := range hdr {
		r.Header[k] = v
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if out != nil {
		raw, _ := io.ReadAll(w.Body)
		if err := json.Unmarshal(raw, out); err != nil {
			t.Fatalf("%s: body %s: %v", path, raw, err)
		}
	}
	return w.Code
}

// The daemon's three requests, end to end: start tells the code, the verify
// URL with the link token and the devices URL; poll is pending until the
// web user approves, then names the account; finalize creates the machine.
func TestPairingRoundTrip(t *testing.T) {
	svc := newService(t, app.PairingConfig{})
	h := httpapi.Handler(httpapi.Config{Service: svc, SiteURL: "https://mochy.example/", Log: slog.Default()})
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	var start proto.PairStartResponse
	if code := post(t, h, proto.PathPairStart, "192.0.2.1:1", nil, proto.PairStartRequest{PublicKey: pub, Hostname: "box",
		OS: "linux", Arch: "amd64", ClientVersion: "0.7.0"}, &start); code != http.StatusOK {
		t.Fatalf("start = %d", code)
	}
	token, ok := strings.CutPrefix(start.VerifyURL, "https://mochy.example"+httpapi.DevicesPath+"?pair=")
	if !ok || len(token) != 64 || start.DevicesURL != "https://mochy.example"+httpapi.DevicesPath ||
		len(start.Code) != 9 || start.Code[4] != '-' || start.ExpiresIn != 600 || len(start.PairID) != 32 {
		t.Fatalf("start %+v", start)
	}
	sig := func(action string) []byte {
		return ed25519.Sign(key, domain.PairSigningBytes(domain.PairingID(start.PairID), action))
	}
	var poll proto.PairPollResponse
	if code := post(t, h, proto.PathPairPoll, "192.0.2.1:1", nil, proto.PairSignedRequest{PairID: start.PairID, Sig: sig(domain.PairActionPoll)}, &poll); code != http.StatusOK || poll.Status != proto.PairPending {
		t.Fatalf("poll = %d %+v", code, poll)
	}
	var e map[string]string
	if code := post(t, h, proto.PathPairFinalize, "192.0.2.1:1", nil, proto.PairSignedRequest{PairID: start.PairID, Sig: sig(domain.PairActionFinalize)}, &e); code != http.StatusConflict || e["error"] != "pairing not confirmed yet" {
		t.Fatalf("early finalize = %d %v", code, e)
	}
	if err := svc.ApprovePairing(context.Background(), kernel.Principal{Owner: "alice"}, "alice@example.com", app.PairRef{Token: token}, "Work"); err != nil {
		t.Fatal(err)
	}
	post(t, h, proto.PathPairPoll, "192.0.2.1:1", nil, proto.PairSignedRequest{PairID: start.PairID, Sig: sig(domain.PairActionPoll)}, &poll)
	if poll.Status != proto.PairConfirmed || poll.AccountLabel != "alice@example.com" || poll.MachineName != "Work" || poll.ConfirmedVia != proto.PairViaLink {
		t.Fatalf("poll after approval %+v", poll)
	}
	var fin proto.PairFinalizeResponse
	if code := post(t, h, proto.PathPairFinalize, "192.0.2.1:1", nil, proto.PairSignedRequest{PairID: start.PairID, Sig: sig(domain.PairActionFinalize)}, &fin); code != http.StatusOK || fin.MachineID == "" {
		t.Fatalf("finalize = %d %+v", code, fin)
	}
	if code := post(t, h, proto.PathPairFinalize, "192.0.2.1:1", nil, proto.PairSignedRequest{PairID: start.PairID, Sig: sig(domain.PairActionFinalize)}, nil); code != http.StatusNotFound {
		t.Fatalf("second finalize = %d", code)
	}
}

// Without a site address the daemon gets no links; its user types the code.
func TestPairingStartLinksOnlyWithSiteURL(t *testing.T) {
	h := httpapi.Handler(httpapi.Config{Service: newService(t, app.PairingConfig{}), Log: slog.Default()})
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	var start proto.PairStartResponse
	post(t, h, proto.PathPairStart, "192.0.2.1:1", nil, proto.PairStartRequest{PublicKey: pub}, &start)
	if start.Code == "" || start.VerifyURL != "" || start.DevicesURL != "" {
		t.Fatalf("start %+v", start)
	}
}

// Port of TestAPI_PairingMalformedNamesNotFound (daemon side): a pair id
// of the wrong shape is 404 without a lookup; a malformed body is 400; an
// unknown field is refused.
func TestPairingMalformedNamesNotFound(t *testing.T) {
	h := httpapi.Handler(httpapi.Config{Service: newService(t, app.PairingConfig{}), Log: slog.Default()})
	valid := strings.Repeat("ab", 16)
	for _, id := range []string{valid[:31] + "\x00", strings.Repeat("zz", 16), strings.ToUpper(valid), valid + "ab", "", valid} {
		for _, path := range []string{proto.PathPairPoll, proto.PathPairFinalize} {
			if code := post(t, h, path, "192.0.2.1:1", nil, proto.PairSignedRequest{PairID: id, Sig: []byte("x")}, nil); code != http.StatusNotFound {
				t.Fatalf("%s %q = %d, want 404", path, id, code)
			}
		}
	}
	if code := post(t, h, proto.PathPairStart, "192.0.2.1:1", nil, map[string]any{"public_key": []byte("short")}, nil); code != http.StatusBadRequest {
		t.Fatalf("bad key = %d", code)
	}
	if code := post(t, h, proto.PathPairStart, "192.0.2.1:1", nil, map[string]any{"public_key": make([]byte, 32), "work_dir": "/"}, nil); code != http.StatusBadRequest {
		t.Fatalf("unknown field = %d", code)
	}
}

func mustCIDR(s string) netip.Prefix {
	return netip.MustParsePrefix(s)
}

// Forwarded headers are believed only from a trusted proxy.
func TestClientIPTrustsProxyHeaderOnlyFromTrustedPeers(t *testing.T) {
	peers := httpkit.TrustedProxies{mustCIDR("10.0.0.0/8"), mustCIDR("2001:db8::/32")}
	for _, tc := range []struct{ remote, header, want string }{
		{"10.1.2.3:443", "203.0.113.9", "203.0.113.9"},
		{"[2001:db8::1]:443", "203.0.113.9", "203.0.113.9"},
		{"10.1.2.3:443", "not an ip", "10.1.2.3"},
		{"10.1.2.3:443", "", "10.1.2.3"},
		{"198.51.100.4:443", "203.0.113.9", "198.51.100.4"},
		{"bogus", "203.0.113.9", "bogus"},
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = tc.remote
		if tc.header != "" {
			r.Header.Set("CF-Connecting-IP", tc.header)
		}
		if got := peers.ClientIP(r); got != tc.want {
			t.Errorf("ClientIP(%s, %q) = %q, want %q", tc.remote, tc.header, got, tc.want)
		}
	}
}

// X-Forwarded-For (peeled right-to-left across trusted hops) and X-Real-IP
// separate per-IP pairing budgets behind a trusted proxy.
func TestPairStartTrustedProxyForwardedHeadersSeparateBuckets(t *testing.T) {
	peers := httpkit.TrustedProxies{mustCIDR("10.0.0.0/8")}
	h := httpapi.Handler(httpapi.Config{Service: newService(t, app.PairingConfig{StartsPerIP: 1}), Peers: peers, Log: slog.Default()})
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	req := proto.PairStartRequest{PublicKey: pub}

	if code := post(t, h, proto.PathPairStart, "10.0.0.2:443", http.Header{"X-Forwarded-For": {"203.0.113.1, 10.0.0.1"}}, req, nil); code != http.StatusOK {
		t.Fatalf("first XFF client = %d, want 200", code)
	}
	if code := post(t, h, proto.PathPairStart, "10.0.0.2:443", http.Header{"X-Forwarded-For": {"203.0.113.2, 10.0.0.1"}}, req, nil); code != http.StatusOK {
		t.Fatalf("second XFF client = %d, want 200", code)
	}
	if code := post(t, h, proto.PathPairStart, "10.0.0.2:443", http.Header{"X-Forwarded-For": {"198.51.100.9, 203.0.113.1, 10.0.0.1"}}, req, nil); code != http.StatusTooManyRequests {
		t.Fatalf("repeated first XFF client with forged left hop = %d, want 429", code)
	}
	if code := post(t, h, proto.PathPairStart, "10.0.0.2:443", http.Header{"X-Real-Ip": {"203.0.113.3"}}, req, nil); code != http.StatusOK {
		t.Fatalf("X-Real-IP client = %d, want 200", code)
	}
}

// A forged header from an untrusted peer gets no fresh budget: every start
// counts against the peer's address.
func TestPairStartForgedProxyHeaderSharesBucket(t *testing.T) {
	h := httpapi.Handler(httpapi.Config{Service: newService(t, app.PairingConfig{StartsPerIP: 2}), Log: slog.Default()})
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	codes := make([]int, 3)
	for i := range codes {
		codes[i] = post(t, h, proto.PathPairStart, "198.51.100.4:1", http.Header{"Cf-Connecting-Ip": {"203.0.113." + string(rune('1'+i))}},
			proto.PairStartRequest{PublicKey: pub}, nil)
	}
	if codes[0] != http.StatusOK || codes[1] != http.StatusOK || codes[2] != http.StatusTooManyRequests {
		t.Fatalf("starts = %v, want the third limited", codes)
	}
}
