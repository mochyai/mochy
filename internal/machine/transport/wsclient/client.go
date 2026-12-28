package wsclient

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/netdeadline"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/machine/hostexec"
	"github.com/mochyai/mochy/internal/machine/proto"
)

// Errors that stop the reconnect loop for good: reconnecting cannot help.
var (
	// ErrRevoked reports that the server no longer accepts this machine's key.
	ErrRevoked = errors.New("machine revoked or unknown to server")
	// ErrReplaced reports that another instance connected with the same key.
	ErrReplaced = errors.New("machine connection replaced by another instance")
	// ErrProtocol reports that the server and client share no supported protocol version.
	ErrProtocol = errors.New("server does not support this client protocol version")
)

// State describes the outbound machine connection lifecycle.
type State string

const (
	StateConnecting   State = "connecting"
	StateConnected    State = "connected"
	StateReconnecting State = "reconnecting"
	StateStopped      State = "stopped"
)

const (
	defaultMinBackoff       = time.Second
	defaultMaxBackoff       = 30 * time.Second
	defaultHandshakeTimeout = 15 * time.Second
	defaultReadTimeout      = 45 * time.Second
	defaultWriteTimeout     = 30 * time.Second
	defaultStopBudget       = 10 * time.Second
	healthySessionDuration  = time.Minute
)

// Timings configures reconnect backoff and session timeouts. Zero fields fall
// back to defaults.
type Timings struct {
	MinBackoff       time.Duration
	MaxBackoff       time.Duration
	HandshakeTimeout time.Duration
	ReadTimeout      time.Duration
	WriteTimeout     time.Duration
	StopBudget       time.Duration
}

func (t Timings) withDefaults() Timings {
	if t.MinBackoff <= 0 {
		t.MinBackoff = defaultMinBackoff
	}
	if t.MaxBackoff <= 0 {
		t.MaxBackoff = defaultMaxBackoff
	}
	if t.MaxBackoff < t.MinBackoff {
		t.MaxBackoff = t.MinBackoff
	}
	if t.HandshakeTimeout <= 0 {
		t.HandshakeTimeout = defaultHandshakeTimeout
	}
	if t.ReadTimeout <= 0 {
		t.ReadTimeout = defaultReadTimeout
	}
	if t.WriteTimeout <= 0 {
		t.WriteTimeout = defaultWriteTimeout
	}
	if t.StopBudget <= 0 {
		t.StopBudget = defaultStopBudget
	}
	return t
}

// Config configures one outbound machine session loop.
type Config struct {
	Server        string
	MachineID     string
	Key           ed25519.PrivateKey
	Exec          *hostexec.Executor
	WorkDir       string
	Hostname      string
	ClientVersion string
	Logger        *slog.Logger
	Clock         kernel.Clock
	Dialer        *websocket.Dialer
	OnState       func(State, error)
	Timings       Timings
}

type runner struct {
	server        string
	machineID     string
	key           ed25519.PrivateKey
	exec          *hostexec.Executor
	workDir       string
	hostname      string
	clientVersion string
	logger        *slog.Logger
	clock         kernel.Clock
	dialer        *websocket.Dialer
	onState       func(State, error)
	timings       Timings

	stopOnce sync.Once
	stopped  chan struct{}
}

// Run keeps a machine WebSocket connection open, reconnecting with jittered
// exponential backoff, until ctx ends or the server closes for a reason
// reconnecting cannot fix (ErrRevoked, ErrReplaced, ErrProtocol). Either way
// every running command is shut down before Run returns.
func Run(ctx context.Context, cfg Config) (retErr error) {
	if cfg.Exec == nil {
		return errors.New("wsclient: executor required")
	}
	if cfg.MachineID == "" {
		return errors.New("wsclient: machine id required")
	}
	if len(cfg.Key) != ed25519.PrivateKeySize {
		return errors.New("wsclient: ed25519 private key required")
	}
	server, err := NormalizeServer(cfg.Server)
	if err != nil {
		return err
	}
	timings := cfg.Timings.withDefaults()
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	clk := cfg.Clock
	if clk == nil {
		clk = wallclock.Clock{}
	}
	dialer := cfg.Dialer
	if dialer == nil {
		dialer = &websocket.Dialer{HandshakeTimeout: timings.HandshakeTimeout, Proxy: http.ProxyFromEnvironment}
	}
	hostname := cfg.Hostname
	if hostname == "" {
		hostname, _ = os.Hostname() // best-effort display metadata; empty hostname is accepted
	}
	r := &runner{
		server:        server,
		machineID:     cfg.MachineID,
		key:           cfg.Key,
		exec:          cfg.Exec,
		workDir:       cfg.WorkDir,
		hostname:      hostname,
		clientVersion: cfg.ClientVersion,
		logger:        logger,
		clock:         clk,
		dialer:        dialer,
		onState:       cfg.OnState,
		timings:       timings,
		stopped:       make(chan struct{}),
	}
	defer func() {
		sctx, cancel := context.WithTimeout(context.Background(), r.timings.StopBudget)
		defer cancel()
		r.stop(sctx)
		r.notify(StateStopped, retErr)
	}()

	r.notify(StateConnecting, nil)
	backoff := r.timings.MinBackoff
	for {
		start := r.clock.Now()
		err := r.session(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, ErrRevoked) || errors.Is(err, ErrReplaced) || errors.Is(err, ErrProtocol) {
			return err
		}
		if r.clock.Now().Sub(start) > healthySessionDuration {
			backoff = r.timings.MinBackoff
		}
		wait := jitter(backoff)
		r.notify(StateReconnecting, err)
		r.logger.Warn("disconnected; reconnecting", "in", wait.Round(time.Millisecond), "err", err)
		if err := kernel.Pause(ctx, r.clock, wait); err != nil {
			return err
		}
		backoff = min(backoff*2, r.timings.MaxBackoff)
	}
}

func (r *runner) notify(state State, err error) {
	if r.onState != nil {
		r.onState(state, err)
	}
}

// stop stops every command and cancels every call, then waits within ctx for
// the attached connection to take their ends; later calls wait for the first.
func (r *runner) stop(ctx context.Context) {
	r.stopOnce.Do(func() {
		if n := r.exec.Active(); n > 0 {
			r.logger.Info("stopping active commands", "active", n)
		}
		r.exec.Shutdown(ctx)
		close(r.stopped)
	})
	<-r.stopped
}

// jitter spreads reconnects over [d/2, d] so clients dropped together by a
// server restart do not all come back in the same instant.
func jitter(d time.Duration) time.Duration {
	return d/2 + rand.N(d/2+1)
}

// closeError maps a close code to what the client does next.
func closeError(code proto.CloseCode) error {
	switch code {
	case proto.CloseRevoked:
		return ErrRevoked
	case proto.CloseReplaced:
		return ErrReplaced
	case proto.CloseProtocol:
		return ErrProtocol
	}
	return fmt.Errorf("server closed the connection: %s", code)
}

func (r *runner) session(ctx context.Context) error {
	ws, _, err := r.dialer.DialContext(ctx, WSURL(r.server, proto.PathConnect), nil)
	if err != nil {
		return err
	}
	defer ws.Close()
	ws.SetReadLimit(proto.MinMessageBytes) // until the server says its limit
	w, err := r.handshake(ws)
	if err != nil {
		return err
	}
	r.notify(StateConnected, nil)
	r.logger.Info("connected", "server", r.server)
	ws.SetPingHandler(func(data string) error {
		_ = netdeadline.SetReadTimeout(ws, r.timings.ReadTimeout) // best-effort read deadline refresh on ping
		return netdeadline.WriteControlTimeout(ws, websocket.PongMessage, []byte(data), r.timings.WriteTimeout)
	})
	out := newOutbox(ws, r.clock, r.timings.WriteTimeout)
	defer out.close()
	r.exec.Attach(w.Epoch, w.Version, out.chunk)
	defer r.exec.Detach(w.Epoch)

	ended := make(chan struct{})
	defer close(ended)
	go func() {
		select {
		case <-ctx.Done():
			sctx, cancel := context.WithTimeout(context.Background(), r.timings.StopBudget)
			r.stop(sctx) // the stopped commands report back first
			cancel()
			out.push(proto.Message{Type: proto.TypeClose, Close: &proto.Close{Code: proto.CloseReconnect, Reason: "client stopped"}})
			out.flush(time.Second)
			_ = ws.Close()
		case <-ended:
		}
	}()
	for {
		m, err := r.readMessage(ws, r.timings.ReadTimeout)
		if err != nil {
			return err
		}
		switch m.Type {
		case proto.TypeCall:
			r.exec.Call(*m.Call)
		case proto.TypeCancel:
			r.exec.Cancel(m.Cancel.ID)
		case proto.TypeAck:
			r.exec.Ack(w.Epoch, *m.Ack)
		case proto.TypeClose:
			return closeError(m.Close.Code)
		default:
			return fmt.Errorf("unexpected message %q", m.Type)
		}
	}
}

func (r *runner) handshake(ws *websocket.Conn) (proto.Welcome, error) {
	m, err := r.readMessage(ws, r.timings.HandshakeTimeout)
	switch {
	case errors.Is(err, proto.ErrMalformed), errors.Is(err, proto.ErrVersion):
		return proto.Welcome{}, fmt.Errorf("%w: %v", ErrProtocol, err)
	case err != nil:
		return proto.Welcome{}, fmt.Errorf("read challenge: %w", err)
	case m.Type == proto.TypeClose:
		return proto.Welcome{}, closeError(m.Close.Code)
	case m.Type != proto.TypeChallenge || len(m.Challenge.Nonce) < 16:
		return proto.Welcome{}, errors.New("server sent no challenge")
	}
	ch := m.Challenge
	v, err := domain.Negotiate(domain.ProtocolVersion(proto.Current),
		domain.Supported{Min: domain.ProtocolVersion(ch.Min), Max: domain.ProtocolVersion(ch.Max)})
	if err != nil {
		return proto.Welcome{}, ErrProtocol
	}
	hello := proto.Hello{
		MachineID: r.machineID,
		Version:   proto.Version(v),
		Capabilities: proto.Capabilities{
			Exec: true, FS: true, Process: true, HTTPRelay: true, Preview: true,
			OS: runtime.GOOS, Arch: runtime.GOARCH,
		},
		Meta: proto.Meta{
			Hostname:      r.hostname,
			OS:            runtime.GOOS,
			Arch:          runtime.GOARCH,
			DaemonVersion: r.clientVersion,
			WorkDir:       filepath.ToSlash(r.workDir),
			Shell:         r.exec.Shell(),
		},
		Open: r.exec.Open(),
		Sig:  ed25519.Sign(r.key, domain.HelloSigningBytes(ch.Nonce, kernel.MachineID(r.machineID), v)),
	}
	if err := writeMessage(ws, r.timings.WriteTimeout, proto.Message{Type: proto.TypeHello, Hello: &hello}); err != nil {
		return proto.Welcome{}, err
	}
	m, err = r.readMessage(ws, r.timings.HandshakeTimeout)
	switch {
	case err != nil:
		return proto.Welcome{}, fmt.Errorf("read handshake reply: %w", err)
	case m.Type == proto.TypeClose:
		return proto.Welcome{}, closeError(m.Close.Code)
	case m.Type != proto.TypeWelcome:
		return proto.Welcome{}, errors.New("unexpected handshake reply")
	case m.Welcome.MaxMessageBytes < proto.MinMessageBytes:
		// Also refuses 0: there is no "unlimited".
		return proto.Welcome{}, fmt.Errorf("server announced a %d byte message limit, below the %d byte minimum; the server is misconfigured",
			m.Welcome.MaxMessageBytes, proto.MinMessageBytes)
	}
	ws.SetReadLimit(m.Welcome.MaxMessageBytes)
	return *m.Welcome, nil
}

func (r *runner) readMessage(ws *websocket.Conn, timeout time.Duration) (proto.Message, error) {
	_ = netdeadline.SetReadTimeout(ws, timeout) // best-effort read deadline
	typ, data, err := ws.ReadMessage()
	if err != nil {
		return proto.Message{}, err
	}
	if typ != websocket.TextMessage {
		return proto.Message{}, fmt.Errorf("%w: binary message", proto.ErrMalformed)
	}
	return proto.Unmarshal(data)
}

func writeMessage(ws *websocket.Conn, timeout time.Duration, m proto.Message) error {
	b, err := proto.Marshal(m)
	if err != nil {
		return err
	}
	_ = netdeadline.SetWriteTimeout(ws, timeout) // best-effort write deadline
	return ws.WriteMessage(websocket.TextMessage, b)
}
