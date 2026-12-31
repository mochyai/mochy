//go:build darwin || linux || windows

package ws_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/machine/app"
	machinesql "github.com/mochyai/mochy/internal/machine/data/sql"
	"github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/machine/hostexec"
	"github.com/mochyai/mochy/internal/machine/proto"
	"github.com/mochyai/mochy/internal/machine/ws"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/sqlite"
	"github.com/mochyai/mochy/internal/testkit"
)

type wsRelayEnv struct {
	svc        *app.Service
	owner      kernel.OwnerID
	machine    kernel.MachineID
	negotiated proto.Version

	mu     sync.Mutex
	chunks []proto.Chunk
	acks   []proto.Ack
}

func (e *wsRelayEnv) recordChunk(ch proto.Chunk) {
	e.mu.Lock()
	e.chunks = append(e.chunks, ch)
	e.mu.Unlock()
}

func (e *wsRelayEnv) recordAck(a proto.Ack) {
	e.mu.Lock()
	e.acks = append(e.acks, a)
	e.mu.Unlock()
}

func (e *wsRelayEnv) snapshotChunks() []proto.Chunk {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]proto.Chunk(nil), e.chunks...)
}

func (e *wsRelayEnv) snapshotAcks() []proto.Ack {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]proto.Ack(nil), e.acks...)
}

func startWSRelayEnv(t *testing.T, serverMax, daemonVer proto.Version) *wsRelayEnv {
	t.Helper()
	db, err := sqlite.Open(t.Context(), "sqlite:"+t.TempDir(), []store.Migrations{machinesql.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx, cancel := context.WithCancel(context.Background())

	st := machinesql.New(db)
	svc, err := app.New(app.Config{
		Tx:        db,
		Bind:      st.Bind,
		Reader:    st,
		Wakeups:   st,
		Sealer:    testSealBox(t),
		Holds:     db.Process(),
		Clock:     wallclock.Clock{},
		Supported: domain.SupportedThrough(domain.ProtocolVersion(serverMax)),
	})
	if err != nil {
		cancel()
		t.Fatal(err)
	}

	owner := kernel.OwnerID("o-relay")
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	sp, err := svc.StartPairing(ctx, domain.PublicKey(pub), domain.Metadata{Hostname: "relay-box"}, "ip")
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if err := svc.ApprovePairing(ctx, kernel.Principal{Owner: owner, Subject: "sub"}, "a", app.PairRef{Code: string(sp.Code)}, "relay-box"); err != nil {
		cancel()
		t.Fatal(err)
	}
	id, err := svc.FinalizePairing(ctx, sp.ID, ed25519.Sign(priv, domain.PairSigningBytes(sp.ID, domain.PairActionFinalize)))
	if err != nil {
		cancel()
		t.Fatal(err)
	}

	h := ws.Handler(ws.Config{Service: svc, Clock: wallclock.Clock{}, MaxMessageBytes: 16 << 20, Log: slog.Default()})
	var handlers sync.WaitGroup
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handlers.Add(1)
		defer handlers.Done()
		h.ServeHTTP(w, r)
	}))

	x, err := hostexec.New(hostexec.Config{Dir: t.TempDir(), BootID: "boot-ws-relay", Shell: wsTestShell(), Clock: wallclock.Clock{}})
	if err != nil {
		srv.Close()
		cancel()
		t.Fatal(err)
	}

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + proto.PathConnect
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		x.Close()
		srv.Close()
		cancel()
		t.Fatal(err)
	}

	_, chBytes, err := conn.ReadMessage()
	if err != nil {
		conn.Close()
		x.Close()
		srv.Close()
		cancel()
		t.Fatal(err)
	}
	chMsg, err := proto.Unmarshal(chBytes)
	if err != nil || chMsg.Type != proto.TypeChallenge {
		conn.Close()
		x.Close()
		srv.Close()
		cancel()
		t.Fatalf("challenge = %+v %v", chMsg, err)
	}
	neg, err := domain.Negotiate(domain.ProtocolVersion(daemonVer),
		domain.Supported{Min: domain.ProtocolVersion(chMsg.Challenge.Min), Max: domain.ProtocolVersion(chMsg.Challenge.Max)})
	if err != nil {
		conn.Close()
		x.Close()
		srv.Close()
		cancel()
		t.Fatal(err)
	}
	helloBytes, err := proto.Marshal(proto.Message{
		Type: proto.TypeHello,
		Hello: &proto.Hello{
			MachineID:    string(id),
			Version:      proto.Version(neg),
			Capabilities: proto.Capabilities{HTTPRelay: true, OS: runtime.GOOS, Arch: runtime.GOARCH},
			Sig:          ed25519.Sign(priv, domain.HelloSigningBytes(chMsg.Challenge.Nonce, id, neg)),
		},
	})
	if err != nil {
		conn.Close()
		x.Close()
		srv.Close()
		cancel()
		t.Fatal(err)
	}
	if err := conn.WriteMessage(websocket.TextMessage, helloBytes); err != nil {
		conn.Close()
		x.Close()
		srv.Close()
		cancel()
		t.Fatal(err)
	}
	_, wBytes, err := conn.ReadMessage()
	if err != nil {
		conn.Close()
		x.Close()
		srv.Close()
		cancel()
		t.Fatal(err)
	}
	wMsg, err := proto.Unmarshal(wBytes)
	if err != nil || wMsg.Type != proto.TypeWelcome {
		conn.Close()
		x.Close()
		srv.Close()
		cancel()
		t.Fatalf("welcome = %+v %v", wMsg, err)
	}
	conn.SetReadLimit(wMsg.Welcome.MaxMessageBytes)

	env := &wsRelayEnv{svc: svc, owner: owner, machine: id, negotiated: wMsg.Welcome.Version}
	outbox := make(chan proto.Message, 256)
	writeDone := make(chan struct{})
	go func() {
		defer close(writeDone)
		for {
			select {
			case <-ctx.Done():
				return
			case m, ok := <-outbox:
				if !ok {
					return
				}
				b, err := proto.Marshal(m)
				if err != nil {
					return
				}
				_ = conn.SetWriteDeadline(time.Now().Add(30 * time.Second))
				if err := conn.WriteMessage(websocket.TextMessage, b); err != nil {
					return
				}
			}
		}
	}()
	x.Attach(wMsg.Welcome.Epoch, wMsg.Welcome.Version, func(ch proto.Chunk) {
		env.recordChunk(ch)
		select {
		case outbox <- proto.Message{Type: proto.TypeChunk, Chunk: &ch}:
		case <-ctx.Done():
		}
	})
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			m, err := proto.Unmarshal(data)
			if err != nil {
				return
			}
			switch m.Type {
			case proto.TypeCall:
				x.Call(*m.Call)
			case proto.TypeCancel:
				x.Cancel(m.Cancel.ID)
			case proto.TypeAck:
				env.recordAck(*m.Ack)
				x.Ack(wMsg.Welcome.Epoch, *m.Ack)
			case proto.TypeClose:
				return
			}
		}
	}()

	t.Cleanup(func() {
		cancel()
		_ = conn.Close()
		<-readDone
		<-writeDone
		x.Close()
		srv.Close()
		handlers.Wait()
	})
	return env
}

func TestWSRelayProto14NegotiationEmitsWroteProgressBeforeHead(t *testing.T) {
	t.Parallel()
	bodyRead := make(chan struct{})
	releaseHead := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseHead) }) }
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		close(bodyRead)
		<-releaseHead
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "stream-ok")
	}))
	// Register up.Close before release so LIFO t.Cleanup unblocks the handler before closing the server.
	t.Cleanup(up.Close)
	t.Cleanup(release)

	env := startWSRelayEnv(t, proto.Current, proto.Current)
	if env.negotiated != proto.Current {
		t.Fatalf("negotiated version = %+v, want %+v", env.negotiated, proto.Current)
	}

	type relayOut struct {
		rel *app.Relayed
		err error
	}
	done := make(chan relayOut, 1)
	go func() {
		rel, err := env.svc.Relay(t.Context(), app.RelayCall{
			Owner:    env.owner,
			Machine:  env.machine,
			Request:  domain.RelayRequest{Method: http.MethodPost, URL: up.URL + "/v1", Body: []byte(`{"prompt":"hi"}`)},
			Header:   http.Header{"Content-Type": {"application/json"}},
			Deadline: time.Now().Add(30 * time.Second),
		})
		done <- relayOut{rel: rel, err: err}
	}()

	select {
	case <-bodyRead:
	case <-time.After(testkit.Patience):
		t.Fatal("upstream never read request body")
	}

	// Empty progress chunk (Seq 1) must be emitted and acked while upstream is still holding the head.
	testkit.Eventually(t, "empty progress chunk acked before head", testkit.Patience, func() bool {
		acks := env.snapshotAcks()
		return len(acks) >= 1 && acks[0].Seq >= 1
	})
	preHead := env.snapshotChunks()
	if len(preHead) != 1 || preHead[0].Seq != 1 || len(preHead[0].Data) != 0 || preHead[0].End != nil {
		t.Fatalf("pre-head chunks = %+v, want single empty progress chunk at seq 1", preHead)
	}

	release()
	out := <-done
	if out.err != nil {
		t.Fatalf("Relay: %v", out.err)
	}
	if out.rel.Status != http.StatusOK {
		t.Fatalf("status = %d, want 200", out.rel.Status)
	}
	var gotBody bytes.Buffer
	for chunk, err := range out.rel.Body {
		if err != nil {
			t.Fatalf("body: %v", err)
		}
		gotBody.Write(chunk)
	}
	if gotBody.String() != "stream-ok" {
		t.Fatalf("body = %q, want %q", gotBody.String(), "stream-ok")
	}

	all := env.snapshotChunks()
	if len(all) < 3 {
		t.Fatalf("expected progress + head + body chunks, got %+v", all)
	}
	var head domain.RelayHead
	if err := json.Unmarshal(all[1].Data, &head); err != nil {
		t.Fatalf("unmarshal RelayHead at seq 2: %v", err)
	}
	if head.Status != 200 || head.ConnMs == nil || head.WroteMs == nil || head.HeadMs == nil {
		t.Fatalf("RelayHead diagnostics missing: %+v", head)
	}
}

func TestWSRelayProto13NegotiationOmitsProgressChunk(t *testing.T) {
	t.Parallel()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		_, _ = io.WriteString(w, "v13-stream")
	}))
	t.Cleanup(up.Close)

	env := startWSRelayEnv(t, proto.Version{Major: 1, Minor: 3}, proto.Current)
	if env.negotiated != (proto.Version{Major: 1, Minor: 3}) {
		t.Fatalf("negotiated version = %+v, want 1.3", env.negotiated)
	}

	rel, err := env.svc.Relay(t.Context(), app.RelayCall{
		Owner:    env.owner,
		Machine:  env.machine,
		Request:  domain.RelayRequest{Method: http.MethodPost, URL: up.URL + "/v1", Body: []byte(`{}`)},
		Header:   http.Header{"Content-Type": {"application/json"}},
		Deadline: time.Now().Add(30 * time.Second),
	})
	if err != nil {
		t.Fatalf("Relay: %v", err)
	}
	var gotBody bytes.Buffer
	for chunk, berr := range rel.Body {
		if berr != nil {
			t.Fatalf("body: %v", berr)
		}
		gotBody.Write(chunk)
	}
	if rel.Status != 200 || gotBody.String() != "v13-stream" {
		t.Fatalf("status=%d body=%q", rel.Status, gotBody.String())
	}
	chunks := env.snapshotChunks()
	if len(chunks) == 0 || len(chunks[0].Data) == 0 {
		t.Fatalf("1.3 relay chunk 0 = %+v, want RelayHead directly", chunks)
	}
	for _, ch := range chunks {
		if len(ch.Data) == 0 && ch.End == nil {
			t.Fatalf("1.3 relay emitted unexpected empty progress chunk: %+v", chunks)
		}
	}
}

func TestWSRelayProto14Early413HasNoLateProgressChunk(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	serverDone := make(chan struct{})
	t.Cleanup(func() { close(serverDone) })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		br := bufio.NewReader(conn)
		for {
			line, err := br.ReadString('\n')
			if err != nil || line == "\r\n" {
				break
			}
		}
		_, _ = io.WriteString(conn, "HTTP/1.1 413 Request Entity Too Large\r\nContent-Length: 9\r\nConnection: close\r\n\r\ntoo large")
		if tc, ok := conn.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
		<-serverDone
	}()

	env := startWSRelayEnv(t, proto.Current, proto.Current)
	rel, err := env.svc.Relay(t.Context(), app.RelayCall{
		Owner:    env.owner,
		Machine:  env.machine,
		Request:  domain.RelayRequest{Method: http.MethodPost, URL: "http://" + ln.Addr().String() + "/v1", Body: bytes.Repeat([]byte("z"), 8<<20)},
		Header:   http.Header{"Content-Type": {"application/octet-stream"}},
		Deadline: time.Now().Add(30 * time.Second),
	})
	if err != nil {
		t.Fatalf("Relay early 413: %v", err)
	}
	if rel.Status != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413", rel.Status)
	}
	var gotBody bytes.Buffer
	for chunk, berr := range rel.Body {
		if berr != nil {
			t.Fatalf("body: %v", berr)
		}
		gotBody.Write(chunk)
	}
	if gotBody.String() != "too large" {
		t.Fatalf("body = %q, want %q", gotBody.String(), "too large")
	}
	for _, ch := range env.snapshotChunks() {
		if len(ch.Data) == 0 && ch.End == nil {
			t.Fatalf("early 413 emitted unexpected empty progress chunk: %+v", ch)
		}
	}
}
