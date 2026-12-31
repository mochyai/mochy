// Package app coordinates browser-based HTTP relay sessions (client executors),
// combining a zero-write local WebSocket fast path with an AEAD-sealed
// cross-replica store relay backed by the shared relay core.
package app

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/clientexec/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/sealbox"
	relayapp "github.com/mochyai/mochy/internal/relay/app"
	"github.com/mochyai/mochy/internal/store"
)

const (
	// holdResyncInterval is the fallback wakeup cadence for holder loops to
	// claim pending calls, forward cancels, and abort calls whose caller died.
	holdResyncInterval = 5 * time.Second
	// remoteStreamResync bounds wait time on a remote call if a hint is lost.
	remoteStreamResync = 5 * time.Second
	// cleanupTimeout bounds detached post-cancel / post-disconnect DB writes.
	cleanupTimeout = 5 * time.Second
	// maxLocalQueueBytes caps buffered unread bytes per local stream so a single
	// stalled consumer fails only its own call instead of blocking readLoop.
	maxLocalQueueBytes = 2 * domain.MaxRequestBodyBytes

	coalescerWindow   = 15 * time.Millisecond
	coalescerMaxItems = 64
	coalescerMaxBytes = 64 << 10
)

// Service manages browser executor leases and request relaying.
type Service struct {
	db      store.DB
	store   Store
	sealer  *sealbox.Box
	clock   kernel.Clock
	maxConc int
	limits  *ownerLimits
	log     *slog.Logger
	table   *relayapp.Table[domain.ExecutorID, *localSession]
}

// New builds a Service.
func New(cfg Config) (*Service, error) {
	if cfg.DB == nil || cfg.Store == nil || cfg.Sealer == nil || cfg.Clock == nil {
		return nil, errors.New("clientexec/app: DB, Store, Sealer, and Clock are required")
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
		db:      cfg.DB,
		store:   cfg.Store,
		sealer:  cfg.Sealer,
		clock:   cfg.Clock,
		maxConc: maxConc,
		limits:  newOwnerLimits(cfg.Clock, cfg.Limits),
		log:     log,
		table:   relayapp.NewTable[domain.ExecutorID, *localSession](),
	}, nil
}

// MaxConcurrency returns the per-connection concurrency limit advertised on ready.
func (s *Service) MaxConcurrency() int { return s.maxConc }

// CanConnect reports whether a new WebSocket connection for owner may proceed
// before upgrading the HTTP connection.
func (s *Service) CanConnect(owner kernel.OwnerID) error {
	if s.table.Draining() {
		return domain.ErrDraining
	}
	if !s.limits.peekConnect(owner) {
		return domain.ErrRateLimited
	}
	return nil
}

type localSession struct {
	id         domain.ExecutorID
	owner      kernel.OwnerID
	instanceID domain.InstanceID
	epoch      int64
	createdAt  time.Time
	conn       LocalConn
	maxConc    int

	detachOnce sync.Once
	mu         sync.Mutex
	active     map[domain.CallID]*callSink
	closed     bool
}

func (ls *localSession) leaseRef() kernel.LeaseRef {
	return kernel.LeaseRef{Key: domain.LeaseKey(ls.id), Gen: ls.epoch}
}

// Attach registers a live browser executor WebSocket session, acquires its
// fenced store.Lease, and persists its initial 90-second session row.
// The caller must call Detach when the socket exits.
func (s *Service) Attach(ctx context.Context, owner kernel.OwnerID, instance domain.InstanceID, conn LocalConn) (domain.Session, error) {
	if owner == "" || instance == "" || conn == nil {
		return domain.Session{}, domain.ErrInvalidRequest
	}
	if s.table.Draining() {
		return domain.Session{}, domain.ErrDraining
	}
	if !s.limits.allowConnect(owner) {
		return domain.Session{}, domain.ErrRateLimited
	}
	if s.db.Process() == nil || !s.db.Process().Alive() {
		return domain.Session{}, store.ErrProcessStopped
	}
	rawID, err := domain.NewUUID()
	if err != nil {
		return domain.Session{}, err
	}
	execID := domain.ExecutorID(rawID)
	now := s.clock.Now()

	held, done := s.db.Process().Hold(ctx, domain.LeaseKey(execID))
	sess, err := s.store.AttachSession(
		ctx, owner, execID, instance, now, now.Add(domain.LeaseTTL), s.limits.cfg.EffectiveMaxSessionsPerOwner(),
	)
	if err != nil {
		done()
		return domain.Session{}, err
	}

	wake, unsub := s.store.WatchExec(held, execID)
	release := func() {
		unsub()
		done()
	}
	ls := &localSession{
		id:         execID,
		owner:      owner,
		instanceID: instance,
		epoch:      sess.Epoch,
		createdAt:  sess.CreatedAt,
		conn:       conn,
		maxConc:    s.maxConc,
		active:     map[domain.CallID]*callSink{},
	}
	installed, _, _, draining := s.table.PutIfOpen(execID, sess.Epoch, ls, held, wake, release)
	if draining || !installed {
		cleanCtx, cleanCancel := relayapp.DetachedContext(ctx, s.clock, cleanupTimeout)
		defer cleanCancel()
		if derr := s.store.DetachSession(cleanCtx, owner, execID, sess.LeaseRef(), s.clock.Now()); derr != nil {
			s.log.WarnContext(cleanCtx, "clientexec: detach session during drain", "executor_id", execID, "err", derr)
		}
		if draining {
			return domain.Session{}, domain.ErrDraining
		}
		return domain.Session{}, domain.ErrExecutorClosed
	}
	return sess, nil
}

// Detach unregisters a local session, settles and fails any in-flight calls on
// it, releases its store.Lease, and removes its session row.
func (s *Service) Detach(ctx context.Context, owner kernel.OwnerID, id domain.ExecutorID) {
	ls, _, ok := s.table.Get(id)
	if !ok || ls == nil {
		return
	}
	if owner != "" && ls.owner != owner {
		return
	}
	s.detachLocalSession(ctx, ls)
}

func (s *Service) detachLocalSession(ctx context.Context, ls *localSession) error {
	var detachErr error
	ls.detachOnce.Do(func() {
		ls.mu.Lock()
		ls.closed = true
		active := make([]*callSink, 0, len(ls.active))
		for cid, sink := range ls.active {
			active = append(active, sink)
			delete(ls.active, cid)
		}
		ls.mu.Unlock()

		disconnectErr := &domain.RelayError{
			Code:         "executor_disconnected",
			Message:      "browser executor disconnected",
			Sent:         true,
			ExecutorLost: true,
		}
		for _, sink := range active {
			if sink.remote {
				sink.abortRemote()
			} else {
				sink.deliverLocalError(disconnectErr)
			}
		}

		cleanCtx, cleanCancel := relayapp.DetachedContext(ctx, s.clock, cleanupTimeout)
		defer cleanCancel()
		if err := s.store.DetachSession(cleanCtx, ls.owner, ls.id, ls.leaseRef(), s.clock.Now()); err != nil {
			detachErr = err
			s.log.WarnContext(cleanCtx, "clientexec: detach session", "executor_id", ls.id, "err", err)
		}
		s.table.Drop(ls.id, ls.epoch)
		ls.conn.Close()
	})
	return detachErr
}

// Drain stops accepting new WebSocket sessions, detaches and settles all
// currently held sessions, and closes every held browser WebSocket.
func (s *Service) Drain(ctx context.Context) error {
	s.table.StartDrain()
	entries := s.table.All()
	var errs []error
	for _, entry := range entries {
		if entry.Conn != nil {
			if err := s.detachLocalSession(ctx, entry.Conn); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// PumpRemote drives the hold loop for executor id until ctx ends or the hold
// is lost: claiming pending remote calls, forwarding cancellations, aborting
// calls whose caller lease died, and closing the socket on remote revocation.
func (s *Service) PumpRemote(ctx context.Context, owner kernel.OwnerID, id domain.ExecutorID) {
	ls, epoch, ok := s.table.Get(id)
	if !ok || ls == nil || ls.owner != owner {
		return
	}
	// Run an immediate tick so calls queued right after Attach are claimed
	// without waiting for the first resync interval.
	if err := s.holdTick(ctx, ls); err != nil {
		if errors.Is(err, store.ErrLeaseLost) {
			ls.conn.Close()
			return
		}
		if ctx.Err() == nil {
			s.log.WarnContext(ctx, "clientexec: initial hold tick", "executor_id", id, "err", err)
		}
	}
	lost, err := s.table.RunHoldLoop(ctx, s.clock, id, epoch, holdResyncInterval, func(tickCtx context.Context) error {
		return s.holdTick(tickCtx, ls)
	})
	if lost || errors.Is(err, store.ErrLeaseLost) {
		ls.conn.Close()
	}
}

func (s *Service) holdTick(ctx context.Context, ls *localSession) error {
	ls.mu.Lock()
	closed := ls.closed
	ls.mu.Unlock()
	if closed {
		return store.ErrLeaseLost
	}

	sessionLive, hasPending, err := s.store.CheckHold(ctx, ls.owner, ls.id, ls.epoch, s.clock.Now())
	if err != nil {
		if ctx.Err() == nil {
			s.log.WarnContext(ctx, "clientexec: verify session liveness", "executor_id", ls.id, "err", err)
		}
		return nil
	}
	if !sessionLive {
		ls.conn.Close()
		return store.ErrLeaseLost
	}

	// Check caller liveness for all active local and remote calls (including
	// silent TTFT waits before any response frame arrives).
	ls.mu.Lock()
	var (
		callerRefs   []kernel.LeaseRef
		seenCallers  map[kernel.LeaseRef]bool
		activeRemote []domain.CallID
	)
	for cid, sink := range ls.active {
		if sink.remote {
			activeRemote = append(activeRemote, cid)
		}
		if sink.caller.Key != "" {
			if seenCallers == nil {
				seenCallers = map[kernel.LeaseRef]bool{}
			}
			if !seenCallers[sink.caller] {
				seenCallers[sink.caller] = true
				callerRefs = append(callerRefs, sink.caller)
			}
		}
	}
	ls.mu.Unlock()

	if len(callerRefs) > 0 {
		dead, derr := relayapp.DeadCallers(ctx, s.db, callerRefs)
		if derr != nil {
			s.log.WarnContext(ctx, "clientexec: check dead callers", "executor_id", ls.id, "err", derr)
		} else if len(dead) > 0 {
			s.abortDeadCallerCalls(ctx, ls, dead)
		}
	}

	if len(activeRemote) > 0 {
		canceled, cerr := s.store.CancelRequestedCalls(ctx, activeRemote)
		if cerr != nil {
			s.log.WarnContext(ctx, "clientexec: check canceled calls", "executor_id", ls.id, "err", cerr)
		} else {
			for _, cid := range canceled {
				if sink := s.takeCall(ls.id, cid); sink != nil {
					sink.abortRemote()
					ls.conn.CancelCall(cid)
					if _, _, ferr := s.store.FinishCall(ctx, cid, ls.leaseRef(), kernel.LeaseRef{}, 0, nil, domain.OutcomeCancelled, "canceled", "call canceled", s.clock.Now()); ferr != nil && !errors.Is(ferr, store.ErrLeaseLost) {
						s.log.WarnContext(ctx, "clientexec: finish canceled remote call", "call_id", cid, "err", ferr)
					}
				}
			}
		}
	}

	if !hasPending {
		return nil
	}

	ls.mu.Lock()
	avail := ls.maxConc - len(ls.active)
	closed = ls.closed
	ls.mu.Unlock()
	if closed || avail <= 0 {
		return nil
	}

	calls, err := s.store.ClaimPendingCalls(ctx, ls.id, ls.leaseRef(), avail, s.clock.Now())
	if err != nil {
		if errors.Is(err, store.ErrLeaseLost) {
			ls.conn.Close()
			return err
		}
		if ctx.Err() == nil {
			s.log.WarnContext(ctx, "clientexec: claim pending calls", "executor_id", ls.id, "err", err)
		}
		return nil
	}
	for _, stored := range calls {
		s.dispatchClaimedCall(ctx, ls, stored)
	}
	return nil
}

func (s *Service) abortDeadCallerCalls(ctx context.Context, ls *localSession, dead map[kernel.LeaseRef]bool) {
	ls.mu.Lock()
	var victims []*callSink
	for cid, sink := range ls.active {
		if sink.caller.Key != "" && dead[sink.caller] {
			victims = append(victims, sink)
			delete(ls.active, cid)
		}
	}
	ls.mu.Unlock()

	for _, sink := range victims {
		ls.conn.CancelCall(sink.callID)
		if sink.remote {
			sink.abortRemote()
			if _, _, ferr := s.store.FinishCall(ctx, sink.callID, ls.leaseRef(), kernel.LeaseRef{}, 0, nil, domain.OutcomeCallerLost, "caller_lost", "caller lease lost", s.clock.Now()); ferr != nil && !errors.Is(ferr, store.ErrLeaseLost) {
				s.log.WarnContext(ctx, "clientexec: finish caller-lost remote call", "call_id", sink.callID, "err", ferr)
			}
		} else {
			sink.deliverLocalError(&domain.RelayError{
				Code:       "caller_lost",
				Message:    "caller lease lost",
				Sent:       true,
				CallerLost: true,
			})
		}
	}
}

func (s *Service) dispatchClaimedCall(ctx context.Context, ls *localSession, stored domain.StoredCall) {
	now := s.clock.Now()
	timeout := stored.Deadline.Sub(now)
	if timeout <= 0 {
		if _, _, ferr := s.store.FinishCall(ctx, stored.ID, ls.leaseRef(), kernel.LeaseRef{}, 0, nil, domain.OutcomeTimedOut, "request_timeout", "call expired before send", now); ferr != nil && !errors.Is(ferr, store.ErrLeaseLost) {
			s.log.WarnContext(ctx, "clientexec: finish expired remote call", "call_id", stored.ID, "err", ferr)
		}
		return
	}
	hdr, err := s.sealer.Open(string(stored.ID), []byte(stored.SealedHeaders))
	if err != nil {
		if _, _, ferr := s.store.FinishCall(ctx, stored.ID, ls.leaseRef(), kernel.LeaseRef{}, 0, nil, domain.OutcomeFailed, "decrypt_failed", "failed to open request headers", s.clock.Now()); ferr != nil && !errors.Is(ferr, store.ErrLeaseLost) {
			s.log.WarnContext(ctx, "clientexec: finish unseal error", "call_id", stored.ID, "err", ferr)
		}
		return
	}
	callCtx, cancel := context.WithCancel(ctx)
	sink := newRemoteSink(s, ls, stored.ID, stored.Caller, callCtx, cancel)

	ls.mu.Lock()
	if ls.closed || len(ls.active) >= ls.maxConc {
		ls.mu.Unlock()
		sink.abortRemote()
		if _, _, ferr := s.store.FinishCall(ctx, stored.ID, ls.leaseRef(), kernel.LeaseRef{}, 0, nil, domain.OutcomeFailed, "executor_busy", "browser executor busy", s.clock.Now()); ferr != nil && !errors.Is(ferr, store.ErrLeaseLost) {
			s.log.WarnContext(ctx, "clientexec: finish busy remote call", "call_id", stored.ID, "err", ferr)
		}
		return
	}
	ls.active[stored.ID] = sink
	ls.mu.Unlock()

	timeout = stored.Deadline.Sub(s.clock.Now())
	if timeout <= 0 {
		s.removeCall(ls, stored.ID)
		sink.abortRemote()
		if _, _, ferr := s.store.FinishCall(ctx, stored.ID, ls.leaseRef(), kernel.LeaseRef{}, 0, nil, domain.OutcomeTimedOut, "request_timeout", "call expired before send", s.clock.Now()); ferr != nil && !errors.Is(ferr, store.ErrLeaseLost) {
			s.log.WarnContext(ctx, "clientexec: finish expired remote call", "call_id", stored.ID, "err", ferr)
		}
		return
	}
	spec := domain.CallSpec{
		Method:         stored.Method,
		URL:            stored.URL,
		AllowedBaseURL: stored.BoundURL,
		Header:         hdr,
		Body:           stored.ReqBody,
		Timeout:        timeout,
		Caller:         stored.Caller,
	}
	if _, err := ls.conn.SendCall(callCtx, stored.ID, spec); err != nil {
		s.removeCall(ls, stored.ID)
		sink.abortRemote()
		if _, _, ferr := s.store.FinishCall(ctx, stored.ID, ls.leaseRef(), kernel.LeaseRef{}, 0, nil, domain.OutcomeExecutorLost, "executor_disconnected", err.Error(), s.clock.Now()); ferr != nil && !errors.Is(ferr, store.ErrLeaseLost) {
			s.log.WarnContext(ctx, "clientexec: finish failed send remote call", "call_id", stored.ID, "err", ferr)
		}
	}
}

// RenewLease extends an active browser executor lease by LeaseTTL.
func (s *Service) RenewLease(ctx context.Context, owner kernel.OwnerID, id domain.ExecutorID, instance domain.InstanceID) error {
	if owner == "" || id == "" || instance == "" {
		return domain.ErrInvalidRequest
	}
	if !s.limits.allowLease(owner) {
		return domain.ErrRateLimited
	}
	now := s.clock.Now()
	ok, err := s.store.RenewSession(ctx, owner, id, instance, now, now.Add(domain.LeaseTTL))
	if err != nil {
		return err
	}
	if !ok {
		return domain.ErrExecutorNotFound
	}
	return nil
}

// Revoke deletes the session, settles its open calls, releases its lease, and
// closes the local WebSocket if held on this replica.
func (s *Service) Revoke(ctx context.Context, owner kernel.OwnerID, id domain.ExecutorID, instance domain.InstanceID) error {
	if owner == "" || id == "" || instance == "" {
		return domain.ErrInvalidRequest
	}
	cleanCtx, cleanCancel := relayapp.DetachedContext(ctx, s.clock, cleanupTimeout)
	defer cleanCancel()
	if _, err := s.store.RevokeSession(cleanCtx, owner, id, instance, s.clock.Now()); err != nil {
		return err
	}
	if ls, _, ok := s.table.Get(id); ok && ls != nil && ls.owner == owner && ls.instanceID == instance {
		ls.conn.Close()
	}
	return nil
}

// HasActiveLease reports whether owner has at least one live, unexpired
// executor session in durable storage.
func (s *Service) HasActiveLease(ctx context.Context, owner kernel.OwnerID) (bool, error) {
	if owner == "" {
		return false, nil
	}
	sessions, err := s.store.ActiveSessions(ctx, owner, s.clock.Now())
	if err != nil {
		return false, err
	}
	return len(sessions) > 0, nil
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
		sink.deliverBrowserError(code, message)
	}
}

func classifyBrowserError(code, message string, dispatched bool) *domain.RelayError {
	re := &domain.RelayError{Code: code, Message: message, Sent: dispatched}
	switch code {
	case "executor_busy":
		re.Busy = true
	case "invalid_request", "chunk_too_large", "request_body_too_large":
		// Keep Sent monotonic: never downgrade to false once dispatched.
	case "caller_lost":
		re.CallerLost = true
	case "executor_disconnected":
		re.ExecutorLost = true
	case "request_timeout":
		re.Timeout = true
	default:
		re.Sent = true
	}
	return re
}

func (s *Service) localSessionsFor(owner kernel.OwnerID) []*localSession {
	entries := s.table.All()
	var out []*localSession
	for _, entry := range entries {
		if entry.Conn != nil && entry.Conn.owner == owner {
			out = append(out, entry.Conn)
		}
	}
	slices.SortFunc(out, func(a, b *localSession) int {
		return cmp.Compare(b.createdAt.UnixNano(), a.createdAt.UnixNano())
	})
	return out
}

func (s *Service) lookupCall(execID domain.ExecutorID, callID domain.CallID) *callSink {
	ls, _, ok := s.table.Get(execID)
	if !ok || ls == nil {
		return nil
	}
	ls.mu.Lock()
	sink := ls.active[callID]
	ls.mu.Unlock()
	return sink
}

func (s *Service) takeCall(execID domain.ExecutorID, callID domain.CallID) *callSink {
	ls, _, ok := s.table.Get(execID)
	if !ok || ls == nil {
		return nil
	}
	ls.mu.Lock()
	sink := ls.active[callID]
	delete(ls.active, callID)
	ls.mu.Unlock()
	return sink
}

func (s *Service) removeCall(ls *localSession, callID domain.CallID) {
	ls.mu.Lock()
	delete(ls.active, callID)
	ls.mu.Unlock()
}

// PurgeExpired settles overdue/dead-holder open calls, removes aged terminal
// calls and bodies, cleans up expired/dead sessions, and forgets their leases.
func (s *Service) PurgeExpired(ctx context.Context) error {
	now := s.clock.Now()
	return s.store.PurgeExpired(ctx, now, now.Add(-domain.CallRetention))
}
