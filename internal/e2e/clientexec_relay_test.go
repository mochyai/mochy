//go:build e2e

package e2e

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	clientdomain "github.com/mochyai/mochy/internal/clientexec/domain"
	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

const (
	browserTestOrigin = "http://localhost:5173"

	wsOpContinuation byte = 0x0
	wsOpText         byte = 0x1
	wsOpBinary       byte = 0x2
	wsOpClose        byte = 0x8
	wsOpPing         byte = 0x9
	wsOpPong         byte = 0xa
)

// stdWSConn is a minimal stdlib RFC 6455 client connection so internal/e2e
// stays free of third-party WebSocket imports (archtest rule 3).
type stdWSConn struct {
	conn    net.Conn
	br      *bufio.Reader
	writeMu sync.Mutex
}

func dialStdWS(rawURL string, hdr http.Header) (*stdWSConn, int, []byte, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, 0, nil, err
	}
	conn, err := net.DialTimeout("tcp", u.Host, 5*time.Second)
	if err != nil {
		return nil, 0, nil, err
	}
	var keyRaw [16]byte
	if _, err := io.ReadFull(rand.Reader, keyRaw[:]); err != nil {
		_ = conn.Close()
		return nil, 0, nil, err
	}
	var req strings.Builder
	fmt.Fprintf(&req, "GET %s HTTP/1.1\r\n", u.RequestURI())
	fmt.Fprintf(&req, "Host: %s\r\n", u.Host)
	req.WriteString("Upgrade: websocket\r\n")
	req.WriteString("Connection: Upgrade\r\n")
	fmt.Fprintf(&req, "Sec-WebSocket-Key: %s\r\n", base64.StdEncoding.EncodeToString(keyRaw[:]))
	req.WriteString("Sec-WebSocket-Version: 13\r\n")
	for k, vs := range hdr {
		for _, v := range vs {
			fmt.Fprintf(&req, "%s: %s\r\n", k, v)
		}
	}
	req.WriteString("\r\n")
	if _, err := conn.Write([]byte(req.String())); err != nil {
		_ = conn.Close()
		return nil, 0, nil, err
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		_ = conn.Close()
		return nil, 0, nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		_ = conn.Close()
		return nil, resp.StatusCode, body, fmt.Errorf("ws upgrade status %d", resp.StatusCode)
	}
	return &stdWSConn{conn: conn, br: br}, resp.StatusCode, nil, nil
}

func (c *stdWSConn) Close() error { return c.conn.Close() }

func (c *stdWSConn) writeFrame(opcode byte, payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	var mask [4]byte
	if _, err := io.ReadFull(rand.Reader, mask[:]); err != nil {
		return err
	}
	var hdr [14]byte
	hdr[0] = 0x80 | opcode
	n := len(payload)
	off := 2
	switch {
	case n < 126:
		hdr[1] = 0x80 | byte(n)
	case n <= 65535:
		hdr[1] = 0x80 | 126
		binary.BigEndian.PutUint16(hdr[2:4], uint16(n))
		off = 4
	default:
		hdr[1] = 0x80 | 127
		binary.BigEndian.PutUint64(hdr[2:10], uint64(n))
		off = 10
	}
	copy(hdr[off:off+4], mask[:])
	off += 4
	buf := make([]byte, off+n)
	copy(buf[:off], hdr[:off])
	for i := range n {
		buf[off+i] = payload[i] ^ mask[i%4]
	}
	_, err := c.conn.Write(buf)
	return err
}

func (c *stdWSConn) writeJSON(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.writeFrame(wsOpText, data)
}

func (c *stdWSConn) readMessage() (byte, []byte, error) {
	var (
		msgOp byte
		buf   bytes.Buffer
	)
	for {
		var hdr [2]byte
		if _, err := io.ReadFull(c.br, hdr[:]); err != nil {
			return 0, nil, err
		}
		fin := hdr[0]&0x80 != 0
		op := hdr[0] & 0x0f
		masked := hdr[1]&0x80 != 0
		length := uint64(hdr[1] & 0x7f)
		switch length {
		case 126:
			var ext [2]byte
			if _, err := io.ReadFull(c.br, ext[:]); err != nil {
				return 0, nil, err
			}
			length = uint64(binary.BigEndian.Uint16(ext[:]))
		case 127:
			var ext [8]byte
			if _, err := io.ReadFull(c.br, ext[:]); err != nil {
				return 0, nil, err
			}
			length = binary.BigEndian.Uint64(ext[:])
		}
		var mask [4]byte
		if masked {
			if _, err := io.ReadFull(c.br, mask[:]); err != nil {
				return 0, nil, err
			}
		}
		payload := make([]byte, length)
		if _, err := io.ReadFull(c.br, payload); err != nil {
			return 0, nil, err
		}
		if masked {
			for i := range payload {
				payload[i] ^= mask[i%4]
			}
		}
		switch op {
		case wsOpPing:
			_ = c.writeFrame(wsOpPong, payload)
			continue
		case wsOpPong:
			continue
		case wsOpClose:
			return 0, nil, io.EOF
		case wsOpText, wsOpBinary:
			msgOp = op
			buf.Reset()
			_, _ = buf.Write(payload)
		case wsOpContinuation:
			_, _ = buf.Write(payload)
		default:
			return 0, nil, errors.New("unexpected ws opcode")
		}
		if fin {
			return msgOp, buf.Bytes(), nil
		}
	}
}

// clientExecConfig enables the browser direct-send executor on loopback for
// real-binary multi-instance e2e tests.
func clientExecConfig(t *testing.T) []string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "deploy.json")
	cfg := fmt.Sprintf(
		`{"server":{"base_url":"http://127.0.0.1"},"client_executor":{"enabled":true,"allow_unauthenticated_loopback":true,"allowed_origins":[%q]}}`,
		browserTestOrigin,
	)
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	return []string{"--deploy-config", path}
}

// browserAgent creates a browser-location channel, catalog model, and chat
// agent targeting url.
func browserAgent(s *proc, url string) string {
	var ch struct {
		ID string `json:"id"`
	}
	s.call(http.MethodPost, "/api/channels", map[string]any{
		"name":     "browser-direct",
		"base_url": url,
		"format":   "openai",
		"location": map[string]any{"kind": "browser"},
		"key":      map[string]any{"plain": "sk-browser"},
	}, http.StatusCreated, &ch)
	var m struct {
		ID      string `json:"id"`
		Version int    `json:"version"`
	}
	s.call(http.MethodPost, "/api/catalog", map[string]any{
		"name": "BrowserDirect",
		"capabilities": map[string]any{
			"in": []string{"text"}, "out": []string{"text"},
			"context_window": 128000, "max_output": 8192,
		},
	}, http.StatusCreated, &m)
	s.call(http.MethodPost, "/api/catalog/"+m.ID+"/bind", map[string]any{
		"version": m.Version, "channel": ch.ID, "upstream": upstreamModel,
	}, http.StatusOK, nil)
	var a struct {
		ID string `json:"id"`
	}
	s.call(http.MethodPost, "/api/agents", map[string]any{
		"id": "browser-agent",
		"spec": map[string]any{
			"name":         "browser-agent",
			"instructions": "You are a test agent.",
			"model":        m.ID,
			"mode":         "chat",
			"tool_groups":  []string{},
			"skills":       []string{},
		},
	}, http.StatusCreated, &a)
	return a.ID
}

// fakeBrowserTab speaks the real browser executor WebSocket protocol against a
// running server binary, executing received HTTP calls against upstream and
// recording any cancel frames delivered by the server.
type fakeBrowserTab struct {
	t          *testing.T
	conn       *stdWSConn
	executorID string
	instanceID string
	closed     chan struct{}

	mu      sync.Mutex
	pending map[string]*pendingBrowserReq
	running map[string]context.CancelFunc
	started []string
	cancels map[string]bool
	wg      sync.WaitGroup
}

type pendingBrowserReq struct {
	id      string
	method  string
	url     string
	headers map[string][]string
	body    bytes.Buffer
}

func connectBrowserTab(t *testing.T, p *proc, instanceID string) *fakeBrowserTab {
	t.Helper()
	wsURL := "ws://" + strings.TrimPrefix(p.base, "http://") + "/api/v1/client-executors/ws?client_instance_id=" + instanceID
	hdr := http.Header{
		"Authorization": {"Bearer " + p.token},
		"Origin":        {browserTestOrigin},
	}
	conn, _, body, err := dialStdWS(wsURL, hdr)
	if err != nil {
		t.Fatalf("dial browser executor ws on %s: %v (%s)", p.name, err, string(body))
	}
	op, data, err := conn.readMessage()
	if err != nil || op != wsOpText {
		_ = conn.Close()
		t.Fatalf("read ready on %s: op=%d err=%v", p.name, op, err)
	}
	var ready struct {
		Type       string `json:"type"`
		ExecutorID string `json:"executor_id"`
	}
	if err := json.Unmarshal(data, &ready); err != nil || ready.Type != "ready" || ready.ExecutorID == "" {
		_ = conn.Close()
		t.Fatalf("unexpected ready message on %s: %q err=%v", p.name, string(data), err)
	}
	tab := &fakeBrowserTab{
		t:          t,
		conn:       conn,
		executorID: ready.ExecutorID,
		instanceID: instanceID,
		closed:     make(chan struct{}),
		pending:    map[string]*pendingBrowserReq{},
		running:    map[string]context.CancelFunc{},
		cancels:    map[string]bool{},
	}
	t.Cleanup(func() { tab.close() })
	go tab.readLoop()
	return tab
}

func (b *fakeBrowserTab) close() {
	_ = b.conn.Close()
	<-b.closed
	b.wg.Wait()
}

func (b *fakeBrowserTab) firstStarted() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.started) == 0 {
		return ""
	}
	return b.started[0]
}

func (b *fakeBrowserTab) wasCanceled(reqID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cancels[reqID]
}

func (b *fakeBrowserTab) readLoop() {
	defer func() {
		b.mu.Lock()
		for _, cancel := range b.running {
			cancel()
		}
		b.mu.Unlock()
		close(b.closed)
	}()
	for {
		op, data, err := b.conn.readMessage()
		if err != nil {
			return
		}
		switch op {
		case wsOpText:
			var msg struct {
				Type      string              `json:"type"`
				RequestID string              `json:"request_id"`
				Method    string              `json:"method"`
				URL       string              `json:"url"`
				Headers   map[string][]string `json:"headers"`
			}
			if err := json.Unmarshal(data, &msg); err != nil {
				continue
			}
			switch msg.Type {
			case "ping":
				_ = b.conn.writeJSON(map[string]string{"type": "pong"})
			case "execute_http":
				req := &pendingBrowserReq{
					id:      msg.RequestID,
					method:  msg.Method,
					url:     msg.URL,
					headers: msg.Headers,
				}
				b.mu.Lock()
				b.started = append(b.started, msg.RequestID)
				if msg.Method == http.MethodGet || msg.Method == http.MethodHead {
					b.startFetchLocked(req)
				} else {
					b.pending[msg.RequestID] = req
				}
				b.mu.Unlock()
			case "request_body_end":
				b.mu.Lock()
				req := b.pending[msg.RequestID]
				delete(b.pending, msg.RequestID)
				if req != nil {
					b.startFetchLocked(req)
				}
				b.mu.Unlock()
			case "cancel":
				b.mu.Lock()
				b.cancels[msg.RequestID] = true
				delete(b.pending, msg.RequestID)
				cancel := b.running[msg.RequestID]
				b.mu.Unlock()
				if cancel != nil {
					cancel()
				}
			}
		case wsOpBinary:
			if len(data) < 17 || data[0] != 1 {
				continue
			}
			var raw [16]byte
			copy(raw[:], data[1:17])
			reqID := clientdomain.FormatUUID(raw)
			b.mu.Lock()
			if req := b.pending[reqID]; req != nil {
				_, _ = req.body.Write(data[17:])
			}
			b.mu.Unlock()
		}
	}
}

func (b *fakeBrowserTab) startFetchLocked(req *pendingBrowserReq) {
	ctx, cancel := context.WithCancel(context.Background())
	b.running[req.id] = cancel
	b.wg.Add(1)
	go func() {
		defer b.wg.Done()
		defer func() {
			cancel()
			b.mu.Lock()
			delete(b.running, req.id)
			b.mu.Unlock()
		}()
		httpReq, err := http.NewRequestWithContext(ctx, req.method, req.url, bytes.NewReader(req.body.Bytes()))
		if err != nil {
			_ = b.conn.writeJSON(map[string]string{"type": "error", "request_id": req.id, "code": "invalid_request", "message": err.Error()})
			return
		}
		for k, vals := range req.headers {
			for _, v := range vals {
				httpReq.Header.Add(k, v)
			}
		}
		resp, err := http.DefaultClient.Do(httpReq)
		if err != nil {
			code := "fetch_failed"
			if ctx.Err() != nil {
				code = "aborted"
			}
			_ = b.conn.writeJSON(map[string]string{"type": "error", "request_id": req.id, "code": code, "message": err.Error()})
			return
		}
		defer resp.Body.Close()
		if err := b.conn.writeJSON(map[string]any{
			"type":       "http_response_start",
			"request_id": req.id,
			"status":     resp.StatusCode,
			"headers":    resp.Header,
		}); err != nil {
			return
		}
		idBytes, ok := clientdomain.ParseUUID(req.id)
		if !ok {
			return
		}
		buf := make([]byte, 4096)
		for {
			n, rerr := resp.Body.Read(buf)
			if n > 0 {
				frame := make([]byte, 17+n)
				frame[0] = 2
				copy(frame[1:17], idBytes[:])
				copy(frame[17:], buf[:n])
				if err := b.conn.writeFrame(wsOpBinary, frame); err != nil {
					return
				}
			}
			if rerr == io.EOF {
				_ = b.conn.writeJSON(map[string]string{"type": "http_response_end", "request_id": req.id})
				return
			}
			if rerr != nil {
				code := "stream_failed"
				if ctx.Err() != nil {
					code = "aborted"
				}
				_ = b.conn.writeJSON(map[string]string{"type": "error", "request_id": req.id, "code": code, "message": rerr.Error()})
				return
			}
		}
	}()
}

// Two real server replicas sharing PostgreSQL: a browser executor tab connects
// to replica A while a chat run executes on replica B and streams cleanly
// across PG. Then replica A receives SIGTERM mid-stream: its Drain immediately
// closes the tab WebSocket and unblocks replica B's in-flight request, and a
// reconnected tab on replica B serves the next turn.
func TestBrowserExecutorMultiInstanceRelayAndDrain(t *testing.T) {
	t.Parallel()
	dsn, dir := pgEngine.dsn(t), t.TempDir()
	flags := append(clientExecConfig(t), "--lease-ttl", "5s", "--drain-grace", "3s", "--drain-probe-delay", "0s")
	gate := fakeoai.NewGate()
	t.Cleanup(gate.Release)
	up := fakeoai.New(t,
		fakeoai.Reply{
			Content: []string{"from ", "replica ", "A"},
			Usage:   &fakeoai.Usage{PromptTokens: 6, CompletionTokens: 3, TotalTokens: 9},
		},
		held(gate, "mid-", "drain-", "reply"),
		fakeoai.Text("after drain on B"),
	)

	a := startServer(t, "A", dsn, filepath.Join(dir, "a"), flags...)
	b := startServer(t, "B", dsn, filepath.Join(dir, "b"), flags...)
	agent := browserAgent(a, up.URL())

	tabA := connectBrowserTab(t, a, "tab-a")

	// Pause A briefly so B deterministically claims the run attempt, then
	// resume A immediately so A relays the cross-replica call to tabA.
	a.signal(syscall.SIGSTOP)
	adm := b.newTree(agent, "hello across replicas")
	st := b.follow(adm, "")
	st.until(t, func(e event) bool { return e.Type == "RUN_STARTED" })
	a.signal(syscall.SIGCONT)

	es := st.toEnd(t)
	if end := es[len(es)-1]; end.Type != "RUN_FINISHED" || text(es) != "from replica A" {
		t.Fatalf("cross-replica reply = %q after %s", text(es), types(es))
	}
	reqs := up.Requests()
	if len(reqs) != 1 || reqs[0].Header.Get("Authorization") != "Bearer sk-browser" {
		t.Fatalf("upstream got %d requests, auth=%q", len(reqs), reqs[0].Header.Get("Authorization"))
	}

	// Start a second turn on B whose response blocks on gate while relayed via
	// tabA on A, then SIGTERM A to verify Drain closes tabA and unblocks B.
	a.signal(syscall.SIGSTOP)
	adm2 := b.send(adm.Branch, agent, "drain mid stream")
	st2 := b.follow(adm2, "")
	st2.until(t, func(e event) bool { return e.Type == "RUN_STARTED" })
	a.signal(syscall.SIGCONT)
	reached(t, gate)

	a.terminate()
	closeTimer := time.NewTimer(bootTimeout)
	defer closeTimer.Stop()
	select {
	case <-tabA.closed:
	case <-closeTimer.C:
		t.Fatalf("tabA WebSocket was not closed by replica A drain\n%s", a.logs())
	}

	// Replica B's in-flight request must unblock immediately without waiting
	// for gate and enter retry; once the browser tab reconnects to B, the
	// retried turn streams cleanly to completion.
	st2.untilBy(t, time.Now().Add(10*time.Second), func(e event) bool {
		return e.Type == "CUSTOM" && e.Name == "run_retry"
	})
	_ = connectBrowserTab(t, b, "tab-b")
	es2 := st2.toEnd(t)
	if end := es2[len(es2)-1]; end.Type != "RUN_FINISHED" || text(es2) != "after drain on B" {
		t.Fatalf("reply after drain reconnect on B = %q after %s", text(es2), types(es2))
	}
}

// A run admitted on replica B relays an upstream request through a browser tab
// held by replica A. When B is cut off from PostgreSQL and loses its lease, A
// detects the dead caller, cancels the orphaned browser request on the tab
// while upstream is still blocked, takes over the run, and completes it.
func TestBrowserExecutorCallerTakeoverCancelsOrphan(t *testing.T) {
	t.Parallel()
	dsn, dir := pgEngine.dsn(t), t.TempDir()
	flags := append(clientExecConfig(t), "--lease-ttl", "2s")
	link := linkPG(t, dsn)
	gate := fakeoai.NewGate()
	t.Cleanup(gate.Release)
	up := fakeoai.New(t,
		held(gate, "stale ", "from ", "B"),
		fakeoai.Text("fresh after takeover"),
	)

	a := startServer(t, "A", dsn, filepath.Join(dir, "a"), flags...)
	b := startServer(t, "B", link.dsn, filepath.Join(dir, "b"), flags...)
	agent := browserAgent(a, up.URL())

	tabA := connectBrowserTab(t, a, "tab-takeover")

	// Let B claim the attempt while A holds the browser tab.
	a.signal(syscall.SIGSTOP)
	adm := b.newTree(agent, "takeover test")
	stB := b.follow(adm, "")
	stB.until(t, func(e event) bool { return e.Type == "RUN_STARTED" })
	a.signal(syscall.SIGCONT)
	reached(t, gate)

	orphanID := tabA.firstStarted()
	if orphanID == "" {
		t.Fatalf("expected browser tab to have started the orphaned request")
	}

	// Cut B off from PG: B's process lease expires, A cancels the orphaned
	// browser stream and takes over the run.
	link.proxy.offline()
	testkit.Eventually(t, "browser tab receives cancel for orphaned request", bootTimeout, func() bool {
		return tabA.wasCanceled(orphanID)
	})
	after := a.follow(adm, "").toEnd(t)
	if end := after[len(after)-1]; end.Type != "RUN_FINISHED" || text(after) != "fresh after takeover" {
		t.Fatalf("A takeover stream ended with %s, text %q", end.Raw, text(after))
	}
	if got := texts(a.history(adm.Branch)); got != "takeover test|fresh after takeover" {
		t.Fatalf("history after takeover = %q, want %q", got, "takeover test|fresh after takeover")
	}
}
