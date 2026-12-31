// Package app holds the machine context's use cases: registering the
// desktop's own host, holding daemon connections (Connect, KeepHolding,
// Disconnect), routing calls to the holding process and receiving their
// frames. It knows the daemon only through the Conn port, never the wire
// protocol (D-machine-app-11).
package app

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/store"
)

// Errors the data adapter maps store results onto.
var (
	ErrNotFound = errors.New("machine: not found")
	// ErrConflict: a unique key exists, or a version CAS failed.
	ErrConflict = errors.New("machine: conflict")
	// ErrLeaseLost is soft from CheckLease: the Tx stays usable.
	ErrLeaseLost = errors.New("machine: lease lost")
	// ErrConnClosed is returned by a Conn after Close, and for a call it did
	// not take: the frame did not go out, so the connection carries nothing
	// for that call and the caller may try it again.
	ErrConnClosed = errors.New("machine: connection closed")
	// ErrPairingsFull: as many pairings are open as the table holds.
	ErrPairingsFull = errors.New("machine: too many open pairings")
)

// Binder returns the Tx bound to tx; machine/data/sql's Store.Bind is one.
// Use cases open their own transactions through store.Transactor; on error
// everything rolls back and emitted topics are delivered only after commit.
type Binder func(tx store.Tx) Tx

// Tx is one transaction. Version arguments are the versions last read.
type Tx interface {
	Reader
	// CreateMachine stores m; an existing ID is ErrConflict.
	CreateMachine(m *domain.Machine) error
	// SaveMachine writes m at version; it never writes HoldingEnded.
	SaveMachine(m *domain.Machine, version int64) error
	// EndHolding records end as id's HoldingEnded unless a later holding's
	// end is recorded already; it takes no version, so it never conflicts
	// with a SaveMachine.
	EndHolding(id kernel.MachineID, end domain.HoldingEnd) error
	// CreatePairing deletes the pairings expired by now, then stores p
	// unless max are open (ErrPairingsFull); a code an open pairing holds is
	// ErrConflict. Starts are serialized, so the bound holds.
	CreatePairing(p *domain.Pairing, now time.Time, max int) error
	SavePairing(p *domain.Pairing, version int64) error
	DeletePairing(id domain.PairingID, version int64) error
	// LockOwner serializes the owner's machine creations and returns how
	// many paired machines o has that are not revoked.
	LockOwner(o kernel.OwnerID) (int, error)
	// CreateCall: an existing CallID is ErrConflict.
	CreateCall(c *domain.Call) error
	SaveCall(c *domain.Call, version int64) error
	// PurgeCalls deletes up to limit ended calls whose end and deadline
	// both lie at or before before, with their bodies, and returns how
	// many it deleted. An open call is never deleted.
	PurgeCalls(before time.Time, limit int) (int, error)
	// AppendChunks checks expectedSeq and the holder lease; chunks carry log
	// seqs. A failed fence poisons the Tx.
	AppendChunks(id domain.CallID, expectedSeq kernel.Seq, lease kernel.LeaseRef, chunks []domain.BodyChunk) error
	// AcquireLease takes key with Steal() for this process, whether its
	// holder lives or not; the connection Held key first and the key is not
	// renewed (D-r2-1).
	AcquireLease(key string) (kernel.LeaseRef, error)
	CheckLease(ref kernel.LeaseRef) error
	// CheckCaller verifies ref is still held at its generation and its holder
	// process is alive; a zero ref returns (true, nil).
	CheckCaller(ref kernel.LeaseRef) (bool, error)
	// ReleaseLease lets go of ref; a moved gen or a released key is
	// ErrLeaseLost and changes nothing.
	ReleaseLease(ref kernel.LeaseRef) error
	FenceLease(key string) error
	// Emit registers topic's Hint; a failure to register is kept and
	// returned by Err, so the Tx rolls back.
	Emit(topic string)
	Err() error
}

// Reader reads committed data, inside or outside a Tx. Outside a Tx each
// call is its own snapshot; Snapshot runs several on one.
type Reader interface {
	// Snapshot runs fn with a Reader whose calls all read one snapshot:
	// a commit between them is seen by all or none. Inside a Tx it is the
	// Tx's own.
	Snapshot(ctx context.Context, fn func(Reader) error) error
	// At returns a Reader bound to sn when sn is non-nil; otherwise the receiver.
	At(sn store.Snapshot) Reader
	GetPairing(ctx context.Context, id domain.PairingID) (*domain.Pairing, int64, error)
	// PairingByCode and PairingByToken find a pairing by what the web user
	// names it with.
	PairingByCode(ctx context.Context, c domain.PairingCode) (*domain.Pairing, int64, error)
	PairingByToken(ctx context.Context, d domain.TokenDigest) (*domain.Pairing, int64, error)
	GetMachine(ctx context.Context, id kernel.MachineID) (*domain.Machine, int64, error)
	ListMachines(ctx context.Context, o kernel.OwnerID) ([]*domain.Machine, error)
	// Holding reads id's holder key, with whether its holder process is
	// alive by the DB clock; a key never taken is the zero Holding.
	Holding(ctx context.Context, id kernel.MachineID) (domain.Holding, error)
	GetCall(ctx context.Context, id domain.CallID) (*domain.Call, int64, error)
	ListCalls(ctx context.Context, f CallFilter) ([]*domain.Call, error)
	// ReadBody returns chunks after the log seq in order; the cursor starts
	// at 0 and resuming from it neither skips nor repeats.
	ReadBody(ctx context.Context, id domain.CallID, after kernel.Seq, limit int) ([]domain.BodyChunk, error)
	// DeadCallers returns the subset of refs whose lease is missing, whose
	// generation moved, or whose holder process is no longer live.
	DeadCallers(ctx context.Context, refs []kernel.LeaseRef) (map[kernel.LeaseRef]bool, error)
	ListDue(ctx context.Context, now time.Time) (DueSet, error)
}

// CallFilter selects calls of one machine; zero States means all open ones.
type CallFilter struct {
	Machine kernel.MachineID
	States  []domain.CallState
}

// DueSet is what Sweep must look at: open calls past their deadline, and
// machines whose holding may have ended unrecorded or whose calls may wait
// for a Grace that ended. Machines may name some with nothing to do.
type DueSet struct {
	Calls    []domain.CallID
	Machines []kernel.MachineID
}

// Wakeups carry no facts and may merge or repeat: subscribe, then read.
// Holds is store.Process's Hold: a connection Holds its holder key for as
// long as it is open, and runs on the ctx Hold returns, which ends when the
// process stops itself.
type Holds interface {
	Hold(ctx context.Context, key string) (held context.Context, done func())
}

type Wakeups interface {
	Subscribe(ctx context.Context, topic string) (<-chan struct{}, func())
}

// Conn is one daemon connection. Frames arrive in send order with daemon
// seqs from 1 per call; the daemon enforces timeout, dedupes on CallID and
// resends unacked chunks after reconnecting.
type Conn interface {
	SendCall(ctx context.Context, id domain.CallID, op domain.Op, headers http.Header, epoch domain.Epoch, timeout time.Duration) error
	SendCancel(ctx context.Context, id domain.CallID) error
	Ack(ctx context.Context, id domain.CallID, seq kernel.Seq, drop bool) error
	// Close ends the connection; later calls return ErrConnClosed.
	Close(r CloseReason) error
}

// CloseReason tells the daemon whether to reconnect: it stops for good on
// Superseded (another connection of it took over), Revoked and Protocol,
// and reconnects on Reconnect (this process gives it up) and Unavailable
// (the server could not check it now).
type CloseReason uint8

const (
	CloseReconnect CloseReason = iota + 1
	CloseSuperseded
	CloseRevoked
	CloseProtocol
	CloseUnavailable
)

// Wakeup topics.
func MachineTopic(id kernel.MachineID) string { return "machine/" + string(id) }
func RevokedTopic(o kernel.OwnerID) string    { return "machine.revoked/" + string(o) }
func CallTopic(id domain.CallID) string       { return "machine.call/" + string(id) }
