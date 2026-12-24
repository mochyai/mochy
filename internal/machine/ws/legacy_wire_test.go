package ws_test

import (
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// The old client matches on the text of these two frames, so they are pinned
// as the bytes it receives, not as a struct this package decodes them into:
// a renamed or an extra key would pass the decode and still confuse it. Its
// challenge is "type" and a 32-byte "nonce" (base64 on the wire) and nothing
// else; whatever it answers, the one reply is a close with reason "protocol",
// after which it stops, keeps its key and tells its user to upgrade.
func TestLegacyClientSeesFixedFrames(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		kind  int
		reply []byte
	}{
		{"its auth frame", websocket.TextMessage, []byte(`{"type":"auth","machine_id":"m-1","sig":"eA==","hello":{"protocol_version":5}}`)},
		{"not json", websocket.TextMessage, []byte(`not json`)},
		{"binary", websocket.BinaryMessage, []byte{0, 1, 2, 3}},
		{"empty", websocket.TextMessage, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newServer(t)
			c := s.dial("/machine/v1/connect", nil)
			_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))

			_, raw, err := c.ReadMessage()
			if err != nil {
				t.Fatal(err)
			}
			var challenge map[string]json.RawMessage
			if err := json.Unmarshal(raw, &challenge); err != nil || len(challenge) != 2 {
				t.Fatalf("challenge %s: want exactly the keys type and nonce (%v)", raw, err)
			}
			var kind, nonce string
			if json.Unmarshal(challenge["type"], &kind) != nil || kind != "challenge" ||
				json.Unmarshal(challenge["nonce"], &nonce) != nil {
				t.Fatalf("challenge %s", raw)
			}
			if b, err := base64.StdEncoding.DecodeString(nonce); err != nil || len(b) != 32 {
				t.Fatalf("nonce %q is %d bytes (%v), want 32 in base64", nonce, len(b), err)
			}

			if err := c.WriteMessage(tc.kind, tc.reply); err != nil {
				t.Fatal(err)
			}
			_, raw, err = c.ReadMessage()
			if err != nil {
				t.Fatal(err)
			}
			var closing map[string]string
			if err := json.Unmarshal(raw, &closing); err != nil || len(closing) != 2 ||
				closing["type"] != "close" || closing["reason"] != "protocol" {
				t.Fatalf("reply %s, want the close with reason protocol and nothing else (%v)", raw, err)
			}
			if _, raw, err := c.ReadMessage(); err == nil {
				t.Fatalf("more after the close: %s", raw)
			}
		})
	}
}
