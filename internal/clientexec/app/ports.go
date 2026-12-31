package app

import (
	"context"
	"iter"
	"log/slog"
	"net/http"
	"time"

	"github.com/mochyai/mochy/internal/clientexec/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/sealbox"
	"github.com/mochyai/mochy/internal/store"
)

// CancelResult reports the committed outcome of ConfirmCancel so timeout
// attribution can prove whether a call was canceled before dispatch.
type CancelResult struct {
	CanceledBeforeDispatch bool
	Dispatched             bool
	Ended                  bool
	Outcome                domain.CallOutcome
	ErrCode                string
	ErrMessage             string
	ExecutorID             domain.ExecutorID
}

// Store persists browser executor sessions and cross-replica relay state.
type Store interface {
	AttachSession(ctx context.Context, owner kernel.OwnerID, id domain.ExecutorID, instance domain.InstanceID, now, expiresAt time.Time, maxPerOwner int) (domain.Session, error)
	RenewSession(ctx context.Context, owner kernel.OwnerID, id domain.ExecutorID, instance domain.InstanceID, now, expiresAt time.Time) (bool, error)
	DetachSession(ctx context.Context, owner kernel.OwnerID, id domain.ExecutorID, holderRef kernel.LeaseRef, now time.Time) error
	RevokeSession(ctx context.Context, owner kernel.OwnerID, id domain.ExecutorID, instance domain.InstanceID, now time.Time) (bool, error)
	ActiveSessions(ctx context.Context, owner kernel.OwnerID, now time.Time) ([]domain.Session, error)
	VerifyLocalAdmit(ctx context.Context, owner kernel.OwnerID, id domain.ExecutorID, epoch int64, caller kernel.LeaseRef, now time.Time) (sessionLive bool, callerLive bool, err error)
	CheckHold(ctx context.Context, owner kernel.OwnerID, id domain.ExecutorID, epoch int64, now time.Time) (sessionLive bool, hasPending bool, err error)
	EnqueueCall(ctx context.Context, call domain.StoredCall, holderRef kernel.LeaseRef, now time.Time) error
	ClaimPendingCalls(ctx context.Context, id domain.ExecutorID, holderRef kernel.LeaseRef, limit int, now time.Time) ([]domain.StoredCall, error)
	CancelRequestedCalls(ctx context.Context, ids []domain.CallID) ([]domain.CallID, error)
	WriteResponseHead(ctx context.Context, id domain.CallID, holderRef kernel.LeaseRef, caller kernel.LeaseRef, status int, header http.Header, now time.Time) (callerLost bool, canceled bool, err error)
	AppendChunks(ctx context.Context, id domain.CallID, holderRef kernel.LeaseRef, caller kernel.LeaseRef, expectedSeq kernel.Seq, chunks [][]byte, now time.Time) (nextSeq kernel.Seq, callerLost bool, canceled bool, err error)
	FinishCall(ctx context.Context, id domain.CallID, holderRef kernel.LeaseRef, caller kernel.LeaseRef, expectedSeq kernel.Seq, finalChunks [][]byte, outcome domain.CallOutcome, errCode, errMsg string, now time.Time) (callerLost bool, canceled bool, err error)
	ConfirmCancel(ctx context.Context, id domain.CallID, now time.Time) (CancelResult, error)
	ReadCallPage(ctx context.Context, id domain.CallID, afterSeq kernel.Seq, limit int) (call domain.StoredCall, chunks []domain.ResponseChunk, holderLive bool, err error)
	SettleDeadHolderCall(ctx context.Context, id domain.CallID, now time.Time) (domain.StoredCall, error)
	SettleOverdueCall(ctx context.Context, id domain.CallID, now time.Time) (domain.StoredCall, error)
	PurgeExpired(ctx context.Context, now, callCutoff time.Time) error
	WatchExec(ctx context.Context, id domain.ExecutorID) (<-chan struct{}, func())
	WatchCall(ctx context.Context, id domain.CallID) (<-chan struct{}, func())
	WatchLiveness(ctx context.Context) (<-chan struct{}, func())
}

// LocalConn is one live browser WebSocket transport attached to this process.
type LocalConn interface {
	// SendCall transmits execute_http and any request body frames. attempted is
	// false only if sending failed before attempting to write the first frame.
	SendCall(ctx context.Context, callID domain.CallID, spec domain.CallSpec) (attempted bool, err error)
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
	DB             store.DB
	Store          Store
	Sealer         *sealbox.Box
	Clock          kernel.Clock
	MaxConcurrency int
	Limits         domain.RateLimits
	Log            *slog.Logger
}
