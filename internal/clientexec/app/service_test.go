package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/clientexec/app"
	"github.com/mochyai/mochy/internal/clientexec/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/logicalclock"
)

type plainSealer struct{}

func (plainSealer) Seal(_ domain.CallID, h http.Header) (domain.SealedHeaders, error) {
	return json.Marshal(h)
}

func (plainSealer) Open(_ domain.CallID, s domain.SealedHeaders) (http.Header, error) {
	var h http.Header
	return h, json.Unmarshal(s, &h)
}

type memStore struct {
	mu     sync.Mutex
	leases map[domain.ExecutorID]domain.Lease
	calls  map[domain.CallID]domain.StoredCall
	chunks map[domain.CallID][]domain.ResponseChunk
	subs   map[string][]chan struct{}
}

func newMemStore() *memStore {
	return &memStore{
		leases: map[domain.ExecutorID]domain.Lease{},
		calls:  map[domain.CallID]domain.StoredCall{},
		chunks: map[domain.CallID][]domain.ResponseChunk{},
		subs:   map[string][]chan struct{}{},
	}
}

func (m *memStore) notifyLocked(topic string) {
	for _, ch := range m.subs[topic] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (m *memStore) RegisterLease(_ context.Context, lease domain.Lease) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.leases[lease.ExecutorID] = lease
	return nil
}

func (m *memStore) RenewLease(_ context.Context, owner kernel.OwnerID, id domain.ExecutorID, instance domain.InstanceID, now, expiresAt time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.leases[id]
	if !ok || l.Owner != owner || l.InstanceID != instance || !l.ExpiresAt.After(now) {
		return false, nil
	}
	l.ExpiresAt = expiresAt
	m.leases[id] = l
	return true, nil
}

func (m *memStore) RevokeLease(_ context.Context, owner kernel.OwnerID, id domain.ExecutorID, instance domain.InstanceID) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.leases[id]
	if !ok || l.Owner != owner || (instance != "" && l.InstanceID != instance) {
		return false, nil
	}
	delete(m.leases, id)
	m.notifyLocked("clientexec/exec/" + string(id))
	return true, nil
}

func (m *memStore) ActiveLeases(_ context.Context, owner kernel.OwnerID, now time.Time) ([]domain.Lease, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []domain.Lease
	for _, l := range m.leases {
		if l.Owner == owner && l.ExpiresAt.After(now) {
			out = append(out, l)
		}
	}
	return out, nil
}

func (m *memStore) EnqueueCall(_ context.Context, call domain.StoredCall) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls[call.ID] = call
	m.notifyLocked("clientexec/exec/" + string(call.ExecutorID))
	return nil
}

func (m *memStore) ClaimPendingCalls(_ context.Context, id domain.ExecutorID, limit int, now time.Time) ([]domain.StoredCall, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []domain.StoredCall
	for cid, c := range m.calls {
		if c.ExecutorID == id && c.State == domain.CallPending {
			c.State = domain.CallDispatched
			c.UpdatedAt = now
			m.calls[cid] = c
			out = append(out, c)
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func (m *memStore) WriteResponseHead(_ context.Context, id domain.CallID, status int, header http.Header, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.calls[id]
	c.State = domain.CallStreaming
	c.StatusCode = status
	c.RespHeader = header.Clone()
	c.UpdatedAt = now
	m.calls[id] = c
	m.notifyLocked("clientexec/call/" + string(id))
	return nil
}

func (m *memStore) AppendChunk(_ context.Context, id domain.CallID, seq int64, data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.chunks[id] = append(m.chunks[id], domain.ResponseChunk{Seq: seq, Data: append([]byte(nil), data...)})
	m.notifyLocked("clientexec/call/" + string(id))
	return nil
}

func (m *memStore) FinishCall(_ context.Context, id domain.CallID, execID domain.ExecutorID, state domain.CallState, errCode, errMsg string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.calls[id]
	if c.State.Terminal() {
		return nil
	}
	c.State = state
	c.ErrCode = errCode
	c.ErrMessage = errMsg
	c.UpdatedAt = now
	m.calls[id] = c
	m.notifyLocked("clientexec/call/" + string(id))
	if state == domain.CallCanceled && execID != "" {
		m.notifyLocked("clientexec/exec/" + string(execID))
	}
	return nil
}

func (m *memStore) ReadCall(_ context.Context, id domain.CallID, afterSeq int64) (domain.StoredCall, []domain.ResponseChunk, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.calls[id]
	if !ok {
		return domain.StoredCall{}, nil, domain.ErrInvalidRequest
	}
	var out []domain.ResponseChunk
	for _, ch := range m.chunks[id] {
		if ch.Seq > afterSeq {
			out = append(out, ch)
		}
	}
	return c, out, nil
}

func (m *memStore) PurgeExpired(_ context.Context, now, callCutoff time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, l := range m.leases {
		if !l.ExpiresAt.After(now) {
			delete(m.leases, id)
		}
	}
	for id, c := range m.calls {
		if c.UpdatedAt.Before(callCutoff) {
			delete(m.calls, id)
			delete(m.chunks, id)
		}
	}
	return nil
}

func (m *memStore) WatchExec(_ context.Context, id domain.ExecutorID) (<-chan struct{}, func()) {
	return m.watch("clientexec/exec/" + string(id))
}

func (m *memStore) WatchCall(_ context.Context, id domain.CallID) (<-chan struct{}, func()) {
	return m.watch("clientexec/call/" + string(id))
}

func (m *memStore) watch(topic string) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	m.mu.Lock()
	m.subs[topic] = append(m.subs[topic], ch)
	m.mu.Unlock()
	return ch, func() {}
}

type fakeConn struct {
	onSend   func(callID domain.CallID, spec domain.CallSpec) error
	canceled chan domain.CallID
	closed   chan struct{}
	once     sync.Once
}

func newFakeConn(onSend func(callID domain.CallID, spec domain.CallSpec) error) *fakeConn {
	return &fakeConn{
		onSend:   onSend,
		canceled: make(chan domain.CallID, 4),
		closed:   make(chan struct{}),
	}
}

func (c *fakeConn) SendCall(_ context.Context, callID domain.CallID, spec domain.CallSpec) error {
	return c.onSend(callID, spec)
}
func (c *fakeConn) CancelCall(callID domain.CallID) { c.canceled <- callID }
func (c *fakeConn) Close()                          { c.once.Do(func() { close(c.closed) }) }

func TestLocalFastPathAndCrossReplicaRelay(t *testing.T) {
	t.Parallel()
	st := newMemStore()
	clk := logicalclock.New(time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC))

	// Two services sharing one store represent two cloud replicas.
	svcA, err := app.New(app.Config{Store: st, Sealer: plainSealer{}, Clock: clk, Holder: "replica-a"})
	if err != nil {
		t.Fatal(err)
	}
	svcB, err := app.New(app.Config{Store: st, Sealer: plainSealer{}, Clock: clk, Holder: "replica-b"})
	if err != nil {
		t.Fatal(err)
	}

	owner := kernel.OwnerID("owner-1")
	var execID domain.ExecutorID
	conn := newFakeConn(func(callID domain.CallID, spec domain.CallSpec) error {
		go func() {
			svcA.OnResponseHead(execID, callID, domain.ResponseHead{
				Status: http.StatusOK,
				Header: http.Header{"X-Echo": {spec.Header.Get("Authorization")}},
			})
			svcA.OnResponseChunk(execID, callID, []byte("hello "))
			svcA.OnResponseChunk(execID, callID, []byte("browser"))
			svcA.OnResponseEnd(execID, callID)
		}()
		return nil
	})
	lease, err := svcA.Attach(t.Context(), owner, "tab-1", conn)
	if err != nil {
		t.Fatal(err)
	}
	execID = lease.ExecutorID
	defer svcA.Detach(t.Context(), owner, execID)

	// 1. Local fast path on svcA.
	relayed, err := svcA.Relay(t.Context(), owner, domain.CallSpec{
		Method:         http.MethodPost,
		URL:            "https://api.example.com/v1/chat",
		AllowedBaseURL: "https://api.example.com/v1",
		Header:         http.Header{"Authorization": {"Bearer local-key"}},
		Body:           []byte(`{"prompt":"hi"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	var got bytes.Buffer
	for chunk, cerr := range relayed.Body {
		if cerr != nil {
			t.Fatal(cerr)
		}
		got.Write(chunk)
	}
	if relayed.Status != http.StatusOK || relayed.Header.Get("X-Echo") != "Bearer local-key" || got.String() != "hello browser" {
		t.Fatalf("local relay = %d %v %q", relayed.Status, relayed.Header, got.String())
	}

	// 2. Cross-replica relay: caller hits svcB while WS is attached to svcA.
	pumpCtx, cancelPump := context.WithCancel(t.Context())
	defer cancelPump()
	go svcA.PumpRemote(pumpCtx, owner, execID)

	remoteRes, err := svcB.Relay(t.Context(), owner, domain.CallSpec{
		Method:         http.MethodPost,
		URL:            "https://api.example.com/v1/chat",
		AllowedBaseURL: "https://api.example.com/v1",
		Header:         http.Header{"Authorization": {"Bearer remote-key"}},
		Body:           []byte(`{"prompt":"cross"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	got.Reset()
	for chunk, cerr := range remoteRes.Body {
		if cerr != nil {
			t.Fatal(cerr)
		}
		got.Write(chunk)
	}
	if remoteRes.Status != http.StatusOK || remoteRes.Header.Get("X-Echo") != "Bearer remote-key" || got.String() != "hello browser" {
		t.Fatalf("remote relay = %d %v %q", remoteRes.Status, remoteRes.Header, got.String())
	}

	// 3. No active executor returns NoExecutor RelayError.
	_, err = svcB.Relay(t.Context(), "other-owner", domain.CallSpec{
		Method: http.MethodGet, URL: "https://api.example.com/v1/models", AllowedBaseURL: "https://api.example.com/v1",
	})
	var re *domain.RelayError
	if !errors.As(err, &re) || !re.NoExecutor {
		t.Fatalf("missing executor err = %v, want RelayError{NoExecutor: true}", err)
	}
}
