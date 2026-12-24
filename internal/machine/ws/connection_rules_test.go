package ws_test

import (
	"bytes"
	"crypto/ed25519"
	"testing"

	"github.com/gorilla/websocket"
	"github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/machine/proto"
)

func TestHelloSignatureNotReplayable(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	id, key := s.pair()
	first := s.dial(proto.PathConnect, nil)
	challenge := read(t, first)
	signed := proto.Message{Type: proto.TypeHello, Hello: &proto.Hello{
		MachineID: string(id), Version: proto.Current,
		Sig: ed25519.Sign(key, domain.HelloSigningBytes(challenge.Challenge.Nonce, id, domain.ProtocolVersion(proto.Current))),
	}}
	write(t, first, signed)
	if m := read(t, first); m.Type != proto.TypeWelcome {
		t.Fatalf("first hello: %+v", m)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "first connection released", func() bool { return !online(t, s, id) })
	second := s.dial(proto.PathConnect, nil)
	fresh := read(t, second)
	if bytes.Equal(fresh.Challenge.Nonce, challenge.Challenge.Nonce) {
		t.Fatal("challenge reused")
	}
	write(t, second, signed)
	wantClose(t, read(t, second), proto.CloseRevoked)
	if online(t, s, id) {
		t.Fatal("replayed signature made the machine online")
	}
}

func TestReconnectDBErrorKeepsLiveConnection(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	id, key := s.pair()
	old := s.dial(proto.PathConnect, nil)
	welcome := hello(t, old, id, key, proto.Current)
	if welcome.Type != proto.TypeWelcome {
		t.Fatal(welcome)
	}
	s.down.Store(true)
	wantClose(t, hello(t, s.dial(proto.PathConnect, nil), id, key, proto.Current), proto.CloseUnavailable)
	s.down.Store(false)
	if epoch := s.svc.Connections().Held()[id]; epoch != domain.Epoch(welcome.Welcome.Epoch) {
		t.Fatalf("live connection replaced: %d", epoch)
	}
	write(t, old, proto.Message{Type: proto.TypeChunk, Chunk: &proto.Chunk{ID: "unknown", Epoch: welcome.Welcome.Epoch, Seq: 1}})
	if m := read(t, old); m.Type != proto.TypeAck || !m.Ack.Drop {
		t.Fatalf("old connection unusable: %+v", m)
	}
}

func TestBadFrameAfterWelcomeClosesProtocol(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		kind int
		body string
	}{
		{"binary", websocket.BinaryMessage, "invalid"},
		{"unknown", websocket.TextMessage, `{"v":{"major":1},"t":"not-a-frame"}`},
		{"payload-mismatch", websocket.TextMessage, `{"v":{"major":1},"t":"chunk","ack":{"id":"wrong"}}`},
		// Well formed, but a type only the server sends, or one that belongs
		// to the handshake: the daemon is out of step.
		{"ack from the daemon", websocket.TextMessage, `{"v":{"major":1},"t":"ack","ack":{"id":"c","seq":1}}`},
		{"second hello", websocket.TextMessage, `{"v":{"major":1},"t":"hello","hello":{"machine_id":"m"}}`},
		{"call from the daemon", websocket.TextMessage, `{"v":{"major":1},"t":"call","call":{"id":"c","kind":"exec.run","epoch":1,"timeout_ms":1000}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newServer(t)
			id, key := s.pair()
			c := s.dial(proto.PathConnect, nil)
			if m := hello(t, c, id, key, proto.Current); m.Type != proto.TypeWelcome {
				t.Fatal(m)
			}
			if err := c.WriteMessage(tc.kind, []byte(tc.body)); err != nil {
				t.Fatal(err)
			}
			wantClose(t, read(t, c), proto.CloseProtocol)
			eventually(t, "protocol connection released", func() bool { return !online(t, s, id) })
			if m := hello(t, s.dial(proto.PathConnect, nil), id, key, proto.Current); m.Type != proto.TypeWelcome {
				t.Fatalf("key no longer usable: %+v", m)
			}
		})
	}
}
