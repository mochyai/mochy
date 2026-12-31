package ws_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/mochyai/mochy/internal/clientexec/app"
	clientsql "github.com/mochyai/mochy/internal/clientexec/data/sql"
	"github.com/mochyai/mochy/internal/clientexec/domain"
	"github.com/mochyai/mochy/internal/clientexec/ws"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/logicalclock"
	"github.com/mochyai/mochy/internal/kernel/sealbox"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

func TestWebSocketProtocolLeaseAndOriginCheck(t *testing.T) {
	matrix.One(t, []store.Migrations{clientsql.Migrations()}, func(t *testing.T, db store.DB) {
		box, err := sealbox.New(bytes.Repeat([]byte{0x22}, sealbox.KeySize))
		if err != nil {
			t.Fatal(err)
		}
		svc, err := app.New(app.Config{
			DB:     db,
			Store:  clientsql.New(db),
			Sealer: box,
			Clock:  wallclock.Clock{},
		})
		if err != nil {
			t.Fatal(err)
		}
		cfg := ws.Config{
			Service:        svc,
			AllowedOrigins: []string{"https://app.example.com"},
			Clock:          wallclock.Clock{},
		}
		mux := http.NewServeMux()
		ws.RegisterRest(mux, cfg)
		ws.RegisterStream(mux, cfg)

		owner := kernel.OwnerID("own_alice")
		withAuth := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := identity.WithPrincipal(r.Context(), kernel.Principal{Owner: owner})
			mux.ServeHTTP(w, r.WithContext(ctx))
		})
		srv := httptest.NewServer(withAuth)
		t.Cleanup(srv.Close)

		wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/client-executors/ws?client_instance_id=inst-1"

		// Disallowed origin must be rejected (403).
		_, resp, err := websocket.DefaultDialer.Dial(wsURL, http.Header{"Origin": {"https://evil.example.com"}})
		if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
			t.Fatalf("disallowed origin dial = err %v, resp %v, want 403", err, resp)
		}

		// Fail-closed: missing Origin + missing Sec-Fetch-Site must be rejected (403).
		_, resp, err = websocket.DefaultDialer.Dial(wsURL, http.Header{})
		if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
			t.Fatalf("missing origin & fetch-site dial = err %v, resp %v, want 403", err, resp)
		}

		// Fail-closed: missing Origin + cross-site/same-site must be rejected (403).
		for _, site := range []string{"cross-site", "same-site"} {
			_, resp, err = websocket.DefaultDialer.Dial(wsURL, http.Header{"Sec-Fetch-Site": {site}})
			if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
				t.Fatalf("Sec-Fetch-Site=%s dial = err %v, resp %v, want 403", site, err, resp)
			}
		}

		// Missing Origin + Sec-Fetch-Site: same-origin is permitted.
		sameOriginConn, _, err := websocket.DefaultDialer.Dial(wsURL, http.Header{"Sec-Fetch-Site": {"same-origin"}})
		if err != nil {
			t.Fatalf("same-origin dial: %v", err)
		}
		var soReady struct {
			Type string `json:"type"`
		}
		if err := sameOriginConn.ReadJSON(&soReady); err != nil || soReady.Type != "ready" {
			t.Fatalf("same-origin ready = %+v, err=%v", soReady, err)
		}
		_ = sameOriginConn.Close() // closing test websocket

		// Allowed origin connects and receives ready handshake.
		conn, _, err := websocket.DefaultDialer.Dial(wsURL, http.Header{"Origin": {"https://app.example.com"}})
		if err != nil {
			t.Fatalf("allowed origin dial: %v", err)
		}
		t.Cleanup(func() { _ = conn.Close() }) // closing test websocket

		var ready struct {
			Type             string `json:"type"`
			ExecutorID       string `json:"executor_id"`
			ClientInstanceID string `json:"client_instance_id"`
			MaxChunkBytes    int    `json:"max_chunk_bytes"`
		}
		if err := conn.ReadJSON(&ready); err != nil {
			t.Fatal(err)
		}
		if ready.Type != "ready" || ready.ExecutorID == "" || ready.ClientInstanceID != "inst-1" || ready.MaxChunkBytes != domain.MaxChunkBytes {
			t.Fatalf("unexpected ready: %+v", ready)
		}

		// Renew lease via REST endpoint.
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/client-executors/"+ready.ExecutorID+"/lease",
			strings.NewReader(`{"client_instance_id":"inst-1"}`))
		lresp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = lresp.Body.Close() // closing test response body
		if lresp.StatusCode != http.StatusNoContent {
			t.Fatalf("lease status = %d, want 204", lresp.StatusCode)
		}

		// Relay one POST call and emulate the browser's exact binary + JSON protocol.
		done := make(chan struct{})
		go func() {
			defer close(done)
			var execMsg struct {
				Type           string              `json:"type"`
				RequestID      string              `json:"request_id"`
				Method         string              `json:"method"`
				URL            string              `json:"url"`
				AllowedBaseURL string              `json:"allowed_base_url"`
				Headers        map[string][]string `json:"headers"`
			}
			if err := conn.ReadJSON(&execMsg); err != nil {
				t.Errorf("read execute_http: %v", err)
				return
			}
			if execMsg.Type != "execute_http" || execMsg.Method != "POST" {
				t.Errorf("unexpected execMsg: %+v", execMsg)
				return
			}
			mt, binFrame, err := conn.ReadMessage()
			if err != nil || mt != websocket.BinaryMessage || len(binFrame) < 17 || binFrame[0] != 1 {
				t.Errorf("read binary req body: mt=%d len=%d err=%v", mt, len(binFrame), err)
				return
			}
			gotBody := string(binFrame[17:])
			var endMsg map[string]string
			if err := conn.ReadJSON(&endMsg); err != nil || endMsg["type"] != "request_body_end" {
				t.Errorf("read request_body_end: %v %v", endMsg, err)
				return
			}
			if err := conn.WriteJSON(map[string]any{
				"type":       "http_response_start",
				"request_id": execMsg.RequestID,
				"status":     200,
				"headers":    map[string][]string{"Content-Type": {"application/json"}},
			}); err != nil {
				t.Errorf("write head: %v", err)
				return
			}
			uuidBytes, ok := domain.ParseUUID(execMsg.RequestID)
			if !ok {
				t.Errorf("invalid request uuid %q", execMsg.RequestID)
				return
			}
			payload := []byte("echo:" + gotBody)
			outFrame := make([]byte, 17+len(payload))
			outFrame[0] = 2
			copy(outFrame[1:17], uuidBytes[:])
			copy(outFrame[17:], payload)
			if err := conn.WriteMessage(websocket.BinaryMessage, outFrame); err != nil {
				t.Errorf("write binary resp: %v", err)
				return
			}
			if err := conn.WriteJSON(map[string]any{
				"type":       "http_response_end",
				"request_id": execMsg.RequestID,
			}); err != nil {
				t.Errorf("write end: %v", err)
				return
			}
		}()

		relayed, err := svc.Relay(t.Context(), owner, domain.CallSpec{
			Method:         http.MethodPost,
			URL:            "https://api.example.com/v1/chat/completions",
			AllowedBaseURL: "https://api.example.com/v1",
			Header:         http.Header{"Authorization": {"Bearer secret"}},
			Body:           []byte(`{"hi":1}`),
		})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		for ch, cerr := range relayed.Body {
			if cerr != nil {
				t.Fatal(cerr)
			}
			out.Write(ch)
		}
		<-done
		if relayed.Status != 200 || out.String() != `echo:{"hi":1}` {
			t.Fatalf("relayed = %d %q", relayed.Status, out.String())
		}

		// Revoke lease via DELETE.
		dreq, _ := http.NewRequestWithContext(t.Context(), http.MethodDelete, srv.URL+"/v1/client-executors/"+ready.ExecutorID,
			strings.NewReader(`{"client_instance_id":"inst-1"}`))
		dresp, err := http.DefaultClient.Do(dreq)
		if err != nil {
			t.Fatal(err)
		}
		_ = dresp.Body.Close() // closing test response body
		if dresp.StatusCode != http.StatusNoContent {
			t.Fatalf("revoke status = %d, want 204", dresp.StatusCode)
		}
		has, err := svc.HasActiveLease(t.Context(), owner)
		if err != nil || has {
			t.Fatalf("HasActiveLease after revoke = %v, %v", has, err)
		}

		if b, err := json.Marshal(ready); err != nil || len(b) == 0 {
			t.Fatal(err)
		}
	})
}

func TestWebSocketFailClosedEmptyAllowedOriginsAndRateLimits429(t *testing.T) {
	matrix.One(t, []store.Migrations{clientsql.Migrations()}, func(t *testing.T, db store.DB) {
		box, err := sealbox.New(bytes.Repeat([]byte{0x23}, sealbox.KeySize))
		if err != nil {
			t.Fatal(err)
		}
		clk := logicalclock.New(time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC))
		svc, err := app.New(app.Config{
			DB:     db,
			Store:  clientsql.New(db),
			Sealer: box,
			Clock:  clk,
			Limits: domain.RateLimits{
				ConnectsPerMinute: 1,
				LeasesPerMinute:   1,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		// Empty AllowedOrigins must still reject missing Origin + missing Sec-Fetch-Site AND any Origin!
		cfg := ws.Config{
			Service:        svc,
			AllowedOrigins: nil,
			Clock:          clk,
		}
		mux := http.NewServeMux()
		ws.RegisterRest(mux, cfg)
		ws.RegisterStream(mux, cfg)

		owner := kernel.OwnerID("own_rate")
		withAuth := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := identity.WithPrincipal(r.Context(), kernel.Principal{Owner: owner})
			mux.ServeHTTP(w, r.WithContext(ctx))
		})
		srv := httptest.NewServer(withAuth)
		t.Cleanup(srv.Close)

		wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/client-executors/ws?client_instance_id=inst-rate"

		// Missing Origin & missing Sec-Fetch-Site with empty AllowedOrigins -> 403.
		_, resp, err := websocket.DefaultDialer.Dial(wsURL, http.Header{})
		if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
			t.Fatalf("empty allowed + no headers = err %v, resp %v, want 403", err, resp)
		}
		// Any Origin with empty AllowedOrigins -> 403.
		_, resp, err = websocket.DefaultDialer.Dial(wsURL, http.Header{"Origin": {"https://app.example.com"}})
		if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
			t.Fatalf("empty allowed + origin = err %v, resp %v, want 403", err, resp)
		}

		// 1st connect via same-origin succeeds.
		conn, _, err := websocket.DefaultDialer.Dial(wsURL, http.Header{"Sec-Fetch-Site": {"same-origin"}})
		if err != nil {
			t.Fatalf("1st connect: %v", err)
		}
		t.Cleanup(func() { _ = conn.Close() }) // closing test websocket
		var ready struct {
			Type       string `json:"type"`
			ExecutorID string `json:"executor_id"`
		}
		if err := conn.ReadJSON(&ready); err != nil || ready.Type != "ready" {
			t.Fatalf("ready = %+v, err=%v", ready, err)
		}

		// 2nd connect within same minute returns 429 Too Many Requests.
		_, resp, err = websocket.DefaultDialer.Dial(wsURL, http.Header{"Sec-Fetch-Site": {"same-origin"}})
		if err == nil || resp == nil || resp.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("2nd connect = err %v, resp %v, want 429", err, resp)
		}

		// 1st lease renew -> 204, 2nd lease renew -> 429.
		postLease := func() int {
			req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/client-executors/"+ready.ExecutorID+"/lease",
				strings.NewReader(`{"client_instance_id":"inst-rate"}`))
			r, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = r.Body.Close() // closing test response body
			return r.StatusCode
		}
		if st := postLease(); st != http.StatusNoContent {
			t.Fatalf("1st lease status = %d, want 204", st)
		}
		if st := postLease(); st != http.StatusTooManyRequests {
			t.Fatalf("2nd lease status = %d, want 429", st)
		}

		// Advance clock past 1 minute -> lease renew allowed again (204).
		clk.AdvanceTo(clk.Now().Add(time.Minute + time.Second))
		if st := postLease(); st != http.StatusNoContent {
			t.Fatalf("lease after 1m status = %d, want 204", st)
		}
	})
}
