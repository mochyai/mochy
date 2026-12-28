// Package app coordinates browser-based HTTP relay sessions (client executors),
// combining a zero-DB local WebSocket fast path with an AEAD-sealed cross-replica
// store relay when the user's browser tab is connected to another server process.
package app

import (
	"context"
	"errors"
	"iter"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/clientexec/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/sealbox"
)

const (
	// remotePollInterval is the fallback wakeup cadence for cross-replica relay
	// in case a best-effort hint is dropped or coalesced.
	remotePollInterval = 5 * time.Second
	// maxLocalQueueBytes caps buffered unread bytes per local stream so a single
	// stalled consumer fails only its own call instead of blocking readLoop.
	maxLocalQueueBytes = 2 * domain.MaxRequestBodyBytes
)

// Store persists executor leases and cross-replica relay state.
type Store interface {
	RegisterLease(ctx context.Context, lease domain.Lease) error
	RenewLease(ctx context.Context, owner kernel.OwnerID, id domain.ExecutorID, instance domain.InstanceID, now, expiresAt time.Time) (bool, error)
	RevokeLease(ctx context.Context, owner kernel.OwnerID, id domain.ExecutorID, instance domain.InstanceID) (bool, error)
	ActiveLeases(ctx context.Context, owner kernel.OwnerID, now time.Time) ([]domain.Lease, error)
	EnqueueCall(ctx context.Context, call domain.StoredCall) error
	ClaimPendingCalls(ctx context.Context, id domain.ExecutorID, limit int, now time.Time) ([]domain.StoredCall, error)
	CanceledCalls(ctx context.Context, ids []domain.CallID) ([]domain.CallID, error)
	WriteResponseHead(ctx context.Context, id domain.CallID, status int, header http.Header, now time.Time) error
	AppendChunk(ctx context.Context, id domain.CallID, seq int64, data []byte) error
	FinishCall(ctx context.Context, id domain.CallID, execID domain.ExecutorID, state domain.CallState, errCode, errMsg string, now time.Time) error
	ReadCall(ctx context.Context, id domain.CallID, afterSeq int64) (domain.StoredCall, []domain.ResponseChunk, error)
	PurgeExpired(ctx context.Context, now, callCutoff time.Time) error
	WatchExec(ctx context.Context, id domain.ExecutorID) (<-chan struct{}, func())
	WatchCall(ctx context.Context, id domain.CallID) (<-chan struct{}, func())
}

// LocalConn is one live browser WebSocket transport attached to this process.
type LocalConn interface {
	SendCall(ctx context.Context, callID domain.CallID, spec domain.CallSpec) error
	CancelCall(callID domain.CallID)
	Close()
}

// Relayed is the streamed upstream response produced by a browser executor.
type Relayed struct {
	Status int
	Header http.Header
	Body   iter.Seq2[[]byte, error]
}

// Config configures a Service.
type Config struct {
	Store          Store
	Sealer         *sealbox.Box
	Clock          kernel.Clock
	Holder         string
	MaxConcurrency int
	Log            *slog.Logger
}

// Service manages browser executor leases and request relaying.
type Service struct {
	store   Store
	sealer  *sealbox.Box
	clock   kernel.Clock
	holder  string
	maxConc int
	log     *slog.Logger

	mu       sync.Mutex
	sessions map[domain.ExecutorID]*localSession
	byOwner  map[kernel.OwnerID][]domain.ExecutorID
}

// New builds a Service.
func New(cfg Config) (*Service, error) {
	if cfg.Store == nil || cfg.Sealer == nil || cfg.Clock == nil {
		return nil, errors.New("clientexec/app: Store, Sealer, and Clock are required")
	}
	maxConc := cfg.MaxConcurrency
	if maxConc <= 0 {
		maxConc = domain.MaxConcurrency
	}
	log := cfg.Log
	if log == nil {
		log = slog.Default()
	}
	return &Service{
		store:    cfg.Store,
		sealer:   cfg.Sealer,
		clock:    cfg.Clock,
		holder:   cfg.Holder,
		maxConc:  maxConc,
		log:      log,
		sessions: map[domain.ExecutorID]*localSession{},
		byOwner:  map[kernel.OwnerID][]domain.ExecutorID{},
	}, nil
}

// MaxConcurrency returns the per-connection concurrency limit advertised on ready.
func (s *Service) MaxConcurrency() int { return s.maxConc }

type localSession struct {
	id         domain.ExecutorID
	owner      kernel.OwnerID
	instanceID domain.InstanceID
	conn       LocalConn
	maxConc    int

	mu     sync.Mutex
	active map[domain.CallID]*callSink
	closed bool
}

// Attach registers a live browser executor WebSocket session and persists its
// initial 90-second lease. The caller must call Detach when the socket exits.
func (s *Service) Attach(ctx context.Context, owner kernel.OwnerID, instance domain.InstanceID, conn LocalConn) (domain.Lease, error) {
	if owner == "" || instance == "" || conn == nil {
		return domain.Lease{}, domain.ErrInvalidRequest
	}
	rawID, err := domain.NewUUID()
	if err != nil {
		return domain.Lease{}, err
	}
	now := s.clock.Now()
	lease := domain.Lease{
		ExecutorID: domain.ExecutorID(rawID),
		Owner:      owner,
		InstanceID: instance,
		Holder:     s.holder,
		ExpiresAt:  now.Add(domain.LeaseTTL),
		CreatedAt:  now,
	}
	if err := s.store.RegisterLease(ctx, lease); err != nil {
		return domain.Lease{}, err
	}
	sess := &localSession{
		id:         lease.ExecutorID,
		owner:      owner,
		instanceID: instance,
		conn:       conn,
		maxConc:    s.maxConc,
		active:     map[domain.CallID]*callSink{},
	}
	s.mu.Lock()
	s.sessions[lease.ExecutorID] = sess
	s.byOwner[owner] = append(s.byOwner[owner], lease.ExecutorID)
	s.mu.Unlock()
	return lease, nil
}

// Detach unregisters a local session, fails any in-flight calls on it, and
// removes its lease from the store.
func (s *Service) Detach(ctx context.Context, owner kernel.OwnerID, id domain.ExecutorID) {
	s.mu.Lock()
	sess, ok := s.sessions[id]
	if ok {
		delete(s.sessions, id)
		list := s.byOwner[owner]
		for i, eid := range list {
			if eid == id {
				list = append(list[:i], list[i+1:]...)
				break
			}
		}
		if len(list) == 0 {
			delete(s.byOwner, owner)
		} else {
			s.byOwner[owner] = list
		}
	}
	s.mu.Unlock()

	if ok {
		sess.mu.Lock()
		sess.closed = true
		active := make([]*callSink, 0, len(sess.active))
		for cid, sink := range sess.active {
			active = append(active, sink)
			delete(sess.active, cid)
		}
		sess.mu.Unlock()
		disconnectErr := &domain.RelayError{
			Code:         "executor_disconnected",
			Message:      "browser executor disconnected",
			Sent:         true,
			ExecutorLost: true,
		}
		for _, sink := range active {
			sink.deliverError(ctx, disconnectErr)
		}
	}

	if _, err := s.store.RevokeLease(ctx, owner, id, ""); err != nil {
		s.log.WarnContext(ctx, "clientexec: revoke lease on detach", "executor_id", id, "err", err)
	}
}

// PumpRemote listens for cross-replica pending calls and lease revocations for
// executor id until ctx ends.
func (s *Service) PumpRemote(ctx context.Context, owner kernel.OwnerID, id domain.ExecutorID) {
	wake, unsub := s.store.WatchExec(ctx, id)
	defer unsub()
	for {
		s.drainRemoteFor(ctx, owner, id)
		timer := s.clock.NewTimer(remotePollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-wake:
			timer.Stop()
		case <-timer.C():
		}
	}
}

func (s *Service) drainRemoteFor(ctx context.Context, owner kernel.OwnerID, id domain.ExecutorID) {
	s.mu.Lock()
	sess := s.sessions[id]
	s.mu.Unlock()
	if sess == nil {
		return
	}
	// Check if lease was revoked remotely; if gone, close the socket.
	leases, err := s.store.ActiveLeases(ctx, owner, s.clock.Now())
	if err == nil {
		found := false
		for _, l := range leases {
			if l.ExecutorID == id {
				found = true
				break
			}
		}
		if !found {
			sess.conn.Close()
			return
		}
	}

	sess.mu.Lock()
	closed := sess.closed
	var activeRemote []domain.CallID
	for cid, sink := range sess.active {
		if sink.remote {
			activeRemote = append(activeRemote, cid)
		}
	}
	sess.mu.Unlock()
	if closed {
		return
	}
	if len(activeRemote) > 0 {
		canceled, cerr := s.store.CanceledCalls(ctx, activeRemote)
		if cerr != nil {
			s.log.WarnContext(ctx, "clientexec: check canceled calls", "executor_id", id, "err", cerr)
		} else {
			for _, cid := range canceled {
				if sink := s.takeCall(id, cid); sink != nil {
					sink.finishDone()
					sess.conn.CancelCall(cid)
				}
			}
		}
	}

	sess.mu.Lock()
	avail := sess.maxConc - len(sess.active)
	closed = sess.closed
	sess.mu.Unlock()
	if closed || avail <= 0 {
		return
	}

	calls, err := s.store.ClaimPendingCalls(ctx, id, avail, s.clock.Now())
	if err != nil {
		s.log.WarnContext(ctx, "clientexec: claim pending calls", "executor_id", id, "err", err)
		return
	}
	for _, stored := range calls {
		hdr, err := s.sealer.Open(string(stored.ID), []byte(stored.SealedHeaders))
		if err != nil {
			if ferr := s.store.FinishCall(ctx, stored.ID, id, domain.CallFailed, "decrypt_failed", "failed to open request headers", s.clock.Now()); ferr != nil {
				s.log.WarnContext(ctx, "clientexec: finish unseal error", "call_id", stored.ID, "err", ferr)
			}
			continue
		}
		callCtx, cancel := context.WithCancel(ctx)
		sink := &callSink{
			remote:  true,
			callID:  stored.ID,
			execID:  id,
			svc:     s,
			callCtx: callCtx,
			cancel:  cancel,
		}
		sess.mu.Lock()
		if sess.closed || len(sess.active) >= sess.maxConc {
			sess.mu.Unlock()
			cancel()
			if ferr := s.store.FinishCall(ctx, stored.ID, id, domain.CallFailed, "executor_busy", "browser executor busy", s.clock.Now()); ferr != nil {
				s.log.WarnContext(ctx, "clientexec: finish busy remote call", "call_id", stored.ID, "err", ferr)
			}
			continue
		}
		sess.active[stored.ID] = sink
		sess.mu.Unlock()

		spec := domain.CallSpec{
			Method:         stored.Method,
			URL:            stored.URL,
			AllowedBaseURL: stored.AllowedBaseURL,
			Header:         hdr,
			Body:           stored.Body,
			Timeout:        time.Duration(stored.TimeoutMs) * time.Millisecond,
		}
		if err := sess.conn.SendCall(callCtx, stored.ID, spec); err != nil {
			s.removeCall(sess, stored.ID)
			sink.deliverError(ctx, &domain.RelayError{
				Code:         "executor_disconnected",
				Message:      err.Error(),
				Sent:         false,
				ExecutorLost: true,
			})
		}
	}
}

// RenewLease extends an active browser executor lease by LeaseTTL.
func (s *Service) RenewLease(ctx context.Context, owner kernel.OwnerID, id domain.ExecutorID, instance domain.InstanceID) error {
	if owner == "" || id == "" || instance == "" {
		return domain.ErrInvalidRequest
	}
	now := s.clock.Now()
	ok, err := s.store.RenewLease(ctx, owner, id, instance, now, now.Add(domain.LeaseTTL))
	if err != nil {
		return err
	}
	if !ok {
		return domain.ErrExecutorNotFound
	}
	return nil
}

// Revoke deletes the lease and closes the local WebSocket if held on this replica.
func (s *Service) Revoke(ctx context.Context, owner kernel.OwnerID, id domain.ExecutorID, instance domain.InstanceID) error {
	if owner == "" || id == "" || instance == "" {
		return domain.ErrInvalidRequest
	}
	if _, err := s.store.RevokeLease(ctx, owner, id, instance); err != nil {
		return err
	}
	s.mu.Lock()
	sess := s.sessions[id]
	s.mu.Unlock()
	if sess != nil && sess.owner == owner && sess.instanceID == instance {
		sess.conn.Close()
	}
	return nil
}

// HasActiveLease reports whether owner has at least one unexpired executor
// lease in durable storage.
func (s *Service) HasActiveLease(ctx context.Context, owner kernel.OwnerID) (bool, error) {
	if owner == "" {
		return false, nil
	}
	leases, err := s.store.ActiveLeases(ctx, owner, s.clock.Now())
	if err != nil {
		return false, err
	}
	return len(leases) > 0, nil
}

// OnResponseHead delivers an incoming http_response_start frame from the browser.
func (s *Service) OnResponseHead(execID domain.ExecutorID, callID domain.CallID, head domain.ResponseHead) {
	if sink := s.lookupCall(execID, callID); sink != nil {
		sink.deliverHead(head)
	}
}

// OnResponseChunk delivers an incoming binary response chunk from the browser.
func (s *Service) OnResponseChunk(execID domain.ExecutorID, callID domain.CallID, data []byte) {
	if sink := s.lookupCall(execID, callID); sink != nil {
		sink.deliverChunk(data)
	}
}

// OnResponseEnd marks the response stream complete for callID.
func (s *Service) OnResponseEnd(execID domain.ExecutorID, callID domain.CallID) {
	if sink := s.takeCall(execID, callID); sink != nil {
		sink.deliverEnd()
	}
}

// OnCallError delivers a browser-reported error for callID.
func (s *Service) OnCallError(execID domain.ExecutorID, callID domain.CallID, code, message string) {
	if sink := s.takeCall(execID, callID); sink != nil {
		sink.deliverError(sink.callCtx, classifyBrowserError(code, message))
	}
}

func classifyBrowserError(code, message string) *domain.RelayError {
	re := &domain.RelayError{Code: code, Message: message}
	switch code {
	case "executor_busy":
		re.Busy = true
	case "invalid_request", "chunk_too_large", "request_body_too_large":
		re.Sent = false
	case "request_timeout":
		re.Sent = true
		re.Timeout = true
	default:
		re.Sent = true
	}
	return re
}

func (s *Service) lookupCall(execID domain.ExecutorID, callID domain.CallID) *callSink {
	s.mu.Lock()
	sess := s.sessions[execID]
	s.mu.Unlock()
	if sess == nil {
		return nil
	}
	sess.mu.Lock()
	sink := sess.active[callID]
	sess.mu.Unlock()
	return sink
}

func (s *Service) takeCall(execID domain.ExecutorID, callID domain.CallID) *callSink {
	s.mu.Lock()
	sess := s.sessions[execID]
	s.mu.Unlock()
	if sess == nil {
		return nil
	}
	sess.mu.Lock()
	sink := sess.active[callID]
	delete(sess.active, callID)
	sess.mu.Unlock()
	return sink
}

func (s *Service) removeCall(sess *localSession, callID domain.CallID) {
	sess.mu.Lock()
	delete(sess.active, callID)
	sess.mu.Unlock()
}

// PurgeExpired removes expired leases and aged completed calls.
func (s *Service) PurgeExpired(ctx context.Context) error {
	now := s.clock.Now()
	return s.store.PurgeExpired(ctx, now, now.Add(-15*time.Minute))
}
