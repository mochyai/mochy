package ws_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/sealbox"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/machine/app"
	machinesql "github.com/mochyai/mochy/internal/machine/data/sql"
	"github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/machine/proto"
	"github.com/mochyai/mochy/internal/machine/ws"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/sqlite"
	"github.com/mochyai/mochy/internal/testkit"
)

func testSealBox(t *testing.T) *sealbox.Box {
	t.Helper()
	b, err := sealbox.New(bytes.Repeat([]byte{0x5a}, sealbox.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// failing is a Transactor whose transactions fail while down is set, as a
// database that went away.
type failing struct {
	store.DB
	down *atomic.Bool
}

var errDBDown = errors.New("connection refused")

func (f failing) InTx(ctx context.Context, fn func(context.Context, store.Tx) error, opts ...store.TxOption) error {
	if f.down.Load() {
		return errDBDown
	}
	return f.DB.InTx(ctx, fn, opts...)
}

type server struct {
	t    *testing.T
	svc  *app.Service
	url  string
	down atomic.Bool
	// firstDone closes when the first handler to return returns.
	firstDone chan struct{}
}

var alice = kernel.Principal{Owner: "alice", Subject: "alice-sub"}

func newServer(t *testing.T) *server { return startServer(t, nil) }

// startServer serves the daemon WebSocket; wrapFirst, when set, wraps the
// first connection accepted. Teardown runs in reverse order: the clients
// dial opened close, the server stops and waits for every handler (Close
// does not wait for hijacked connections), then the database closes, so
// no handler outlives it.
func startServer(t *testing.T, wrapFirst func(net.Conn) net.Conn) *server {
	t.Helper()
	db, err := sqlite.Open(t.Context(), "sqlite:"+t.TempDir(), []store.Migrations{machinesql.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	s := &server{t: t, firstDone: make(chan struct{})}
	st := machinesql.New(db)
	v := domain.ProtocolVersion{Major: proto.Current.Major, Minor: proto.Current.Minor}
	s.svc, err = app.New(app.Config{Tx: failing{db, &s.down}, Bind: st.Bind, Reader: st, Wakeups: st, Sealer: testSealBox(t),
		Holds: db.Process(), Clock: wallclock.Clock{}, Supported: domain.Supported{Min: v, Max: v}})
	if err != nil {
		t.Fatal(err)
	}
	h := ws.Handler(ws.Config{Service: s.svc, Clock: wallclock.Clock{}, MaxMessageBytes: proto.MinMessageBytes, Log: slog.Default()})
	var (
		handlers sync.WaitGroup
		first    sync.Once
	)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handlers.Add(1)
		defer handlers.Done()
		defer first.Do(func() { close(s.firstDone) })
		h.ServeHTTP(w, r)
	}))
	if wrapFirst != nil {
		srv.Listener = &welcomeFaultListener{Listener: srv.Listener, wrap: wrapFirst}
	}
	srv.Start()
	// Close returns once every connection is closed or hijacked, so every
	// Add has happened before the Wait.
	t.Cleanup(func() { srv.Close(); handlers.Wait() })
	s.url = "ws" + strings.TrimPrefix(srv.URL, "http")
	return s
}

// pair pairs a fresh key for alice and returns the machine and its key.
func (s *server) pair() (kernel.MachineID, ed25519.PrivateKey) {
	s.t.Helper()
	ctx := context.Background()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	sp, err := s.svc.StartPairing(ctx, domain.PublicKey(pub), domain.Metadata{Hostname: "box"}, "ip")
	if err != nil {
		s.t.Fatal(err)
	}
	if err := s.svc.ApprovePairing(ctx, alice, "a", app.PairRef{Code: string(sp.Code)}, ""); err != nil {
		s.t.Fatal(err)
	}
	id, err := s.svc.FinalizePairing(ctx, sp.ID, ed25519.Sign(priv, domain.PairSigningBytes(sp.ID, domain.PairActionFinalize)))
	if err != nil {
		s.t.Fatal(err)
	}
	return id, priv
}

func (s *server) dial(path string, h http.Header) *websocket.Conn {
	s.t.Helper()
	c, _, err := websocket.DefaultDialer.Dial(s.url+path, h)
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { _ = c.Close() })
	return c
}

func read(t *testing.T, c *websocket.Conn) proto.Message {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, b, err := c.ReadMessage()
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	m, err := proto.Unmarshal(b)
	if err != nil {
		t.Fatalf("unmarshal %s: %v", b, err)
	}
	return m
}

func write(t *testing.T, c *websocket.Conn, m proto.Message) {
	t.Helper()
	b, err := proto.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.WriteMessage(websocket.TextMessage, b); err != nil {
		t.Fatal(err)
	}
}

// hello answers the challenge on c as machine id signing with key, and
// returns the server's reply.
func hello(t *testing.T, c *websocket.Conn, id kernel.MachineID, key ed25519.PrivateKey, v proto.Version) proto.Message {
	t.Helper()
	ch := read(t, c)
	if ch.Type != proto.TypeChallenge {
		t.Fatalf("first message %+v", ch)
	}
	sig := ed25519.Sign(key, domain.HelloSigningBytes(ch.Challenge.Nonce, id, domain.ProtocolVersion(v)))
	write(t, c, proto.Message{Type: proto.TypeHello, Hello: &proto.Hello{MachineID: string(id), Version: v,
		Capabilities: proto.Capabilities{Exec: true}, Sig: sig}})
	return read(t, c)
}

func wantClose(t *testing.T, m proto.Message, code proto.CloseCode) {
	t.Helper()
	if m.Type != proto.TypeClose || m.Close == nil || m.Close.Code != code {
		if m.Close != nil {
			t.Fatalf("got close %q, want close %q", m.Close.Code, code)
		}
		t.Fatalf("got %+v, want close %q", m, code)
	}
}

func online(t *testing.T, s *server, id kernel.MachineID) bool {
	st, err := s.svc.GetStatus(context.Background(), "alice", id)
	if err != nil {
		t.Fatal(err)
	}
	return st.Presence == domain.PresenceOnline
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	testkit.Eventually(t, what, testkit.Patience, ok)
}

// Identity and owner come from the stored row matching the verified key;
// the welcome carries the epoch and the full message limit.
func TestConnectValidKeyIsWelcomed(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	id, key := s.pair()
	m := hello(t, s.dial(proto.PathConnect, nil), id, key, proto.Current)
	if m.Type != proto.TypeWelcome || m.Welcome.Epoch <= 0 || m.Welcome.MaxMessageBytes != proto.MinMessageBytes {
		t.Fatalf("reply %+v", m)
	}
	eventually(t, "online", func() bool { return online(t, s, id) })
}

// A bad signature, a key for another machine, or a machine that does not
// exist is revoked; nothing comes online.
func TestConnectRejectsBadSignatureAndUnknownMachine(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	id, key := s.pair()
	other, otherKey := s.pair()
	_, stranger, _ := ed25519.GenerateKey(rand.Reader)
	for name, tc := range map[string]struct {
		id  kernel.MachineID
		key ed25519.PrivateKey
	}{"bad signature": {id, stranger}, "spoofed machine id": {other, key}, "unknown machine": {"m0000", otherKey}} {
		wantClose(t, hello(t, s.dial(proto.PathConnect, nil), tc.id, tc.key, proto.Current), proto.CloseRevoked)
		if online(t, s, id) || online(t, s, other) {
			t.Fatalf("%s: a machine came online", name)
		}
	}
}

// A database that fails while a daemon connects is unavailable, never
// revoked: the daemon keeps its key and reconnects; once the database is
// back the same key is welcomed, and nothing was revoked.
func TestConnectDBErrorIsUnavailableNotRevoked(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	id, key := s.pair()
	s.down.Store(true)
	wantClose(t, hello(t, s.dial(proto.PathConnect, nil), id, key, proto.Current), proto.CloseUnavailable)
	s.down.Store(false)
	if m := hello(t, s.dial(proto.PathConnect, nil), id, key, proto.Current); m.Type != proto.TypeWelcome {
		t.Fatalf("after recovery %+v", m)
	}
	if st, _ := s.svc.GetStatus(context.Background(), "alice", id); st.Presence == domain.PresenceRevoked {
		t.Fatal("a database error revoked the machine")
	}
}

// A version the server does not speak is a protocol close, not revoked, so
// the daemon keeps its key and tells its user to upgrade; garbage too.
func TestConnectProtocolMismatchIsProtocol(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	id, key := s.pair()
	wantClose(t, hello(t, s.dial(proto.PathConnect, nil), id, key, proto.Version{Major: 1, Minor: proto.Current.Minor + 1}), proto.CloseProtocol)
	c := s.dial(proto.PathConnect, nil)
	read(t, c)
	if err := c.WriteMessage(websocket.TextMessage, []byte(`{"v":{"major":2},"t":"hello","hello":{"machine_id":"x"}}`)); err != nil {
		t.Fatal(err)
	}
	wantClose(t, read(t, c), proto.CloseProtocol)
	c = s.dial(proto.PathConnect, nil)
	read(t, c)
	if err := c.WriteMessage(websocket.TextMessage, []byte(`not json`)); err != nil {
		t.Fatal(err)
	}
	wantClose(t, read(t, c), proto.CloseProtocol)
}

// Before the key is verified a message may be 64 KiB: a larger one drops
// the connection. After, the configured limit applies.
func TestConnectHandshakeLimitThenFullLimit(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	id, key := s.pair()
	c := s.dial(proto.PathConnect, nil)
	read(t, c)
	big := `{"v":{"major":1},"t":"hello","hello":{"machine_id":"` + string(id) + `","meta":{"hostname":"` + strings.Repeat("x", proto.HandshakeBytes) + `"}}}`
	_ = c.WriteMessage(websocket.TextMessage, []byte(big))
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		if _, b, err := c.ReadMessage(); err != nil {
			break
		} else if m, _ := proto.Unmarshal(b); m.Type == proto.TypeWelcome {
			t.Fatal("an oversized pre-auth hello was welcomed")
		}
	}
	if online(t, s, id) {
		t.Fatal("online after an oversized hello")
	}
	c = s.dial(proto.PathConnect, nil)
	if m := hello(t, c, id, key, proto.Current); m.Type != proto.TypeWelcome {
		t.Fatalf("%+v", m)
	}
	// A frame above 64 KiB but under the limit is read: an unknown call's
	// chunk is dropped with an ack, the connection stays.
	write(t, c, proto.Message{Type: proto.TypeChunk, Chunk: &proto.Chunk{ID: "nosuch", Epoch: 1, Seq: 1,
		Data: []byte(strings.Repeat("y", 4*proto.HandshakeBytes)), End: &proto.End{Outcome: proto.OutcomeCompleted}}})
	if m := read(t, c); m.Type != proto.TypeAck || !m.Ack.Drop || m.Ack.ID != "nosuch" {
		t.Fatalf("reply to a large post-auth frame %+v", m)
	}
}

// A browser's request is refused before the upgrade with a JSON error envelope.
func TestConnectRejectsBrowserOrigin(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	_, resp, err := websocket.DefaultDialer.Dial(s.url+proto.PathConnect, http.Header{"Origin": {"https://evil.example"}})
	if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("browser dial = %v %v", resp, err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("Content-Type = %q, want application/json", ct)
	}
	var body struct {
		Error string `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || body.Error == "" {
		t.Fatalf("invalid JSON error body: %+v err=%v", body, err)
	}
}

// Rate-limited upgrade attempts return 429 with Content-Type: application/json.
func TestConnectRateLimitReturnsJSONEnvelope(t *testing.T) {
	t.Parallel()
	db, err := sqlite.Open(t.Context(), "sqlite:"+t.TempDir(), []store.Migrations{machinesql.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st := machinesql.New(db)
	v := domain.ProtocolVersion{Major: proto.Current.Major, Minor: proto.Current.Minor}
	svc, err := app.New(app.Config{Tx: db, Bind: st.Bind, Reader: st, Wakeups: st, Sealer: testSealBox(t),
		Holds: db.Process(), Clock: wallclock.Clock{}, Supported: domain.Supported{Min: v, Max: v}})
	if err != nil {
		t.Fatal(err)
	}
	h := ws.Handler(ws.Config{Service: svc, Clock: wallclock.Clock{}, ConnectsPerMinute: 1, Log: slog.Default()})
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	// First attempt consumes the single token (non-WS GET fails upgrade, still consumes limiter).
	resp1, err := http.Get(srv.URL + proto.PathConnect)
	if err != nil {
		t.Fatal(err)
	}
	resp1.Body.Close()

	resp2, err := http.Get(srv.URL + proto.PathConnect)
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", resp2.StatusCode)
	}
	if ct := resp2.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("Content-Type = %q, want application/json", ct)
	}
	var body struct {
		Error string `json:"error"`
	}
	if err := json.NewDecoder(resp2.Body).Decode(&body); err != nil || body.Error == "" {
		t.Fatalf("invalid JSON error body: %+v err=%v", body, err)
	}
}

// A newer connection of the machine takes over; the old one is closed
// replaced, so its daemon stops instead of taking it back.
func TestConnectNewConnectionReplacesOld(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	id, key := s.pair()
	old := s.dial(proto.PathConnect, nil)
	if m := hello(t, old, id, key, proto.Current); m.Type != proto.TypeWelcome {
		t.Fatal(m)
	}
	if m := hello(t, s.dial(proto.PathConnect, nil), id, key, proto.Current); m.Type != proto.TypeWelcome {
		t.Fatal(m)
	}
	wantClose(t, read(t, old), proto.CloseReplaced)
	eventually(t, "online on the new one", func() bool { return online(t, s, id) })
}

// Revoking closes the live connection revoked; the key is refused after.
func TestRevokeClosesRevoked(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	id, key := s.pair()
	c := s.dial(proto.PathConnect, nil)
	if m := hello(t, c, id, key, proto.Current); m.Type != proto.TypeWelcome {
		t.Fatal(m)
	}
	eventually(t, "online", func() bool { return online(t, s, id) })
	if err := s.svc.RevokeMachine(context.Background(), alice, id); err != nil {
		t.Fatal(err)
	}
	wantClose(t, read(t, c), proto.CloseRevoked)
	wantClose(t, hello(t, s.dial(proto.PathConnect, nil), id, key, proto.Current), proto.CloseRevoked)
}

// The old client's path speaks its protocol just enough to tell it to
// upgrade: its challenge, then close with reason "protocol", whatever it
// answered. The old client then stops and keeps its key.
func TestLegacyClientIsToldToUpgrade(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	c := s.dial("/machine/v1/connect", nil)
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	var ch struct {
		Type  string `json:"type"`
		Nonce []byte `json:"nonce"`
	}
	if err := c.ReadJSON(&ch); err != nil || ch.Type != "challenge" || len(ch.Nonce) < 16 {
		t.Fatalf("challenge %+v %v", ch, err)
	}
	if err := c.WriteJSON(map[string]any{"type": "auth", "machine_id": "m-1", "sig": []byte("x"),
		"hello": map[string]any{"protocol_version": 5}}); err != nil {
		t.Fatal(err)
	}
	var cl struct{ Type, Reason string }
	if err := c.ReadJSON(&cl); err != nil || cl.Type != "close" || cl.Reason != "protocol" {
		t.Fatalf("reply %+v %v", cl, err)
	}
	var raw json.RawMessage
	if err := c.ReadJSON(&raw); err == nil {
		t.Fatalf("more after the close: %s", raw)
	}
}

type welcomeFaultListener struct {
	net.Listener
	first sync.Once
	wrap  func(net.Conn) net.Conn
}

func (l *welcomeFaultListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	l.first.Do(func() { c = l.wrap(c) })
	return c, nil
}

type welcomeFailConn struct {
	net.Conn
	writes int
	block  bool
	at     chan struct{}
	cut    chan struct{}
	once   sync.Once
}

func (c *welcomeFailConn) Write(b []byte) (int, error) {
	c.writes++
	// Write 1 is the HTTP 101 upgrade, Write 2 is the Challenge, Write 3 is Welcome.
	if c.writes >= 3 {
		if c.block {
			if c.writes == 3 {
				close(c.at)
			}
			<-c.cut
		}
		return 0, errors.New("welcome write failed")
	}
	return c.Conn.Write(b)
}

func (c *welcomeFailConn) SetWriteDeadline(t time.Time) error {
	if c.block && !t.IsZero() && !t.After(time.Now()) {
		c.once.Do(func() { close(c.cut) })
	}
	return c.Conn.SetWriteDeadline(t)
}

func sendSignedHello(t *testing.T, c *websocket.Conn, id kernel.MachineID, key ed25519.PrivateKey) {
	t.Helper()
	ch := read(t, c)
	if ch.Type != proto.TypeChallenge {
		t.Fatalf("first message %+v", ch)
	}
	sig := ed25519.Sign(key, domain.HelloSigningBytes(ch.Challenge.Nonce, id, domain.ProtocolVersion(proto.Current)))
	write(t, c, proto.Message{Type: proto.TypeHello, Hello: &proto.Hello{MachineID: string(id), Version: proto.Current,
		Capabilities: proto.Capabilities{Exec: true}, Sig: sig}})
}

// A failure to write Welcome after Connect admitted the machine still
// disconnects that epoch, releasing its holding and leaving the machine free
// to reconnect.
func TestWelcomeFailureReleasesHolding(t *testing.T) {
	t.Parallel()
	s := startServer(t, func(c net.Conn) net.Conn { return &welcomeFailConn{Conn: c} })
	id, key := s.pair()

	c1 := s.dial(proto.PathConnect, nil)
	sendSignedHello(t, c1, id, key)
	_ = c1.Close()
	<-s.firstDone

	if online(t, s, id) {
		t.Fatalf("machine stayed Online after Welcome write failed; held=%v", s.svc.Connections().Held())
	}
	if held := s.svc.Connections().Held(); len(held) != 0 {
		t.Fatalf("Connections().Held() = %v, want empty", held)
	}

	c2 := s.dial(proto.PathConnect, nil)
	m := hello(t, c2, id, key, proto.Current)
	if m.Type != proto.TypeWelcome || m.Welcome.Epoch <= 0 {
		t.Fatalf("reconnect reply %+v", m)
	}
	if !online(t, s, id) || s.svc.Connections().Held()[id] != domain.Epoch(m.Welcome.Epoch) {
		t.Fatalf("reconnect did not hold epoch %d: held=%v", m.Welcome.Epoch, s.svc.Connections().Held())
	}
}

// When a newer connection supersedes an epoch stalled in Welcome, the stalled
// handler's deferred Disconnect leaves the newer epoch intact.
func TestWelcomeFailureDoesNotDropNewerEpoch(t *testing.T) {
	t.Parallel()
	atWelcome := make(chan struct{})
	s := startServer(t, func(c net.Conn) net.Conn {
		return &welcomeFailConn{Conn: c, block: true, at: atWelcome, cut: make(chan struct{})}
	})
	id, key := s.pair()

	c1 := s.dial(proto.PathConnect, nil)
	sendSignedHello(t, c1, id, key)
	<-atWelcome

	c2 := s.dial(proto.PathConnect, nil)
	m2 := hello(t, c2, id, key, proto.Current)
	if m2.Type != proto.TypeWelcome || m2.Welcome.Epoch <= 1 {
		t.Fatalf("second connection reply %+v", m2)
	}
	_ = c1.Close()
	<-s.firstDone

	if !online(t, s, id) {
		t.Fatal("newer epoch went offline after stale Welcome disconnect")
	}
	if got := s.svc.Connections().Held()[id]; got != domain.Epoch(m2.Welcome.Epoch) {
		t.Fatalf("Held()[%s] = %d, want %d", id, got, m2.Welcome.Epoch)
	}
}
