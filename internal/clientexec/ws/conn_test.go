package ws

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/mochyai/mochy/internal/clientexec/domain"
)

func dialTestWSPair(t *testing.T) (serverConn *wsConn, clientConn *websocket.Conn) {
	t.Helper()
	gotSrv := make(chan *websocket.Conn, 1)
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		gotSrv <- c
	}))
	t.Cleanup(srv.Close)

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	cc, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cc.Close() }) // closing test client websocket

	sc := <-gotSrv
	wc := newWSConn(sc, slog.Default())
	t.Cleanup(wc.Close)
	return wc, cc
}

func TestWSConnReadyGateAndPreWriteCancel(t *testing.T) {
	t.Run("CancelBeforeReadyDoesNotWriteFrame", func(t *testing.T) {
		wc, _ := dialTestWSPair(t)
		callID := domain.CallID("11111111-1111-4111-8111-111111111111")

		done := make(chan struct {
			attempted bool
			err       error
		}, 1)
		go func() {
			att, err := wc.SendCall(t.Context(), callID, domain.CallSpec{
				Method: http.MethodGet, URL: "https://api.example.com/v1", AllowedBaseURL: "https://api.example.com/v1",
			})
			done <- struct {
				attempted bool
				err       error
			}{att, err}
		}()

		// Wait until SendCall has registered in inFlight.
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			wc.stateMu.Lock()
			_, ok := wc.inFlight[callID]
			wc.stateMu.Unlock()
			if ok {
				break
			}
			select {
			case <-t.Context().Done():
				t.Fatal(t.Context().Err())
			case <-time.After(5 * time.Millisecond):
			}
		}

		// Cancel while still gated on ready, then markReady: SendCall must abort with attempted=false.
		wc.CancelCall(callID)
		wc.markReady()

		res := <-done
		if res.attempted || res.err != context.Canceled {
			t.Fatalf("SendCall canceled before ready = attempted=%v err=%v; want false, context.Canceled", res.attempted, res.err)
		}
	})

	t.Run("SendCallWaitsForReadyThenOrdersExecuteBeforeCancel", func(t *testing.T) {
		wc, cc := dialTestWSPair(t)
		callID := domain.CallID("22222222-2222-4222-8222-222222222222")

		// Start SendCall before ready is written.
		sendDone := make(chan error, 1)
		go func() {
			att, err := wc.SendCall(t.Context(), callID, domain.CallSpec{
				Method: http.MethodGet, URL: "https://api.example.com/v1", AllowedBaseURL: "https://api.example.com/v1",
			})
			if !att || err != nil {
				sendDone <- err
				return
			}
			sendDone <- nil
		}()

		// Write ready first, then open the gate.
		if err := wc.writeJSON(readyMessage{Type: "ready", ExecutorID: "e1", ClientInstanceID: "i1"}); err != nil {
			t.Fatal(err)
		}
		wc.markReady()
		if err := <-sendDone; err != nil {
			t.Fatalf("SendCall after ready: %v", err)
		}
		wc.CancelCall(callID)

		// Client must observe frames strictly in order: ready -> execute_http -> cancel.
		wantTypes := []string{"ready", "execute_http", "cancel"}
		for i, want := range wantTypes {
			var msg map[string]any
			if err := cc.ReadJSON(&msg); err != nil {
				t.Fatalf("frame %d read: %v", i, err)
			}
			if msg["type"] != want {
				t.Fatalf("frame %d type = %v, want %q", i, msg["type"], want)
			}
		}
	})
}
