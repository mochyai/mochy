// Package app holds the model use cases: channel, catalog and policy
// administration, route preview, and Bind, which turns a CallSpec into a
// chat model with a failover config. It declares the ports its data
// adapters and the host implement.
package control

import (
	"context"
	"errors"
	"iter"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
)

var (
	// ErrNotFound: no row of the requested scope; also returned for rows
	// the caller may not see.
	ErrNotFound = errors.New("model: not found")
	// ErrConflict: a version CAS or create-if-absent lost.
	ErrConflict = errors.New("model: version conflict")

	// Credential failures. Providers return only these or ctx.Err().
	ErrCredentialNotFound      = errors.New("model: credential not found")
	ErrCredentialUndecryptable = errors.New("model: credential undecryptable")
	ErrUnsupportedRef          = errors.New("model: unsupported credential reference")
	ErrKeyringMismatch         = errors.New("model: keyring does not cover stored credentials")
	// ErrKeyRelease: a candidate's key would leave from a location other than
	// the one its channel allows; the key is never sent.
	ErrKeyRelease = errors.New("model: key may not leave from this location")
)

// CredentialSource resolves a channel key once per operation (one model
// call attempt or one Probe). The Binding is the AEAD
// associated data; a mismatch fails to decrypt. Providers are stateless,
// safe for concurrent use and never cache plaintext. An unknown ref.Kind is
// ErrUnsupportedRef.
type CredentialSource interface {
	Resolve(ctx context.Context, b domain.Binding, ref domain.CredentialRef) (kernel.Secret, error)
}

// CredentialSealer returns a sealed ref carrying its KeyID, sealed with the
// HKDF-SHA256 channel-cred subkey.
type CredentialSealer interface {
	Seal(ctx context.Context, b domain.Binding, plaintext kernel.Secret) (domain.CredentialRef, error)
}

// Failure classifies an upstream or transport failure.
type Failure struct {
	Class   domain.FailureClass
	Status  int
	Message string
}

// Capabilities describes a model's declared/effective capabilities for API views.
type Capabilities struct {
	Key, Name                                     string
	In, Out                                       []domain.Modality
	ContextWindow, MaxOutput, CompactionThreshold int
	Thinking                                      struct {
		Levels  []kernel.ThinkingLevel
		Default kernel.ThinkingLevel
	}
	SupportsTools bool
	Image         *domain.ImageCapabilities
	Instructions  string
}

// ChannelRepo: Get returns only rows whose scope equals scope, else
// ErrNotFound. GetVisible returns Owner(owner) or System rows. Save inserts
// at version 0 and otherwise compares the version (ErrConflict), storing
// version+1 and calling MarkSaved; a Deleted channel's row is deleted by
// version, removing the bindings and channel order rows that name it.
// A client key the owner already uses is ErrConflict. SealedKeys serves CheckKeyring, one short read per batch.
type ChannelRepo interface {
	Get(ctx context.Context, scope domain.Scope, id domain.ChannelID) (*domain.Channel, error)
	GetVisible(ctx context.Context, owner kernel.OwnerID, id domain.ChannelID) (*domain.Channel, error)
	List(ctx context.Context, scope domain.Scope) ([]*domain.Channel, error)
	SealedKeys(ctx context.Context) iter.Seq2[SealedKey, error]
	Save(ctx context.Context, c *domain.Channel) error
	SetBalanceAdapter(ctx context.Context, scope domain.Scope, id domain.ChannelID, version int, adapter string) error
}

type SealedKey struct {
	Binding domain.Binding
	Ref     domain.CredentialRef
}

// CatalogRepo has ChannelRepo's scope and Save semantics; bindings are
// saved as a whole list in index order, and a new model goes after the
// owner's others. Delete succeeds when the row is
// absent and returns ErrConflict on a version mismatch.
type CatalogRepo interface {
	Get(ctx context.Context, scope domain.Scope, id domain.ModelID) (*domain.CatalogModel, error)
	GetByKey(ctx context.Context, scope domain.Scope, key string) (*domain.CatalogModel, error)
	GetVisible(ctx context.Context, owner kernel.OwnerID, id domain.ModelID) (*domain.CatalogModel, error)
	Save(ctx context.Context, m *domain.CatalogModel) error
	Delete(ctx context.Context, scope domain.Scope, id domain.ModelID, version int) error
}

// RouteSource reads one consistent snapshot in one store read. Missing
// channels are left out of Channels; Route is nil when branch is zero or
// nothing is recorded for it. Failures are the owner's spent channels by
// HealthKey with when they failed, unfiltered. A model the owner may not
// see is ErrNotFound.
type RouteSource interface {
	Load(ctx context.Context, owner kernel.OwnerID, model domain.ModelID, branch kernel.BranchID) (RouteInputs, error)
}

// RouteInputs: Order is the owner's global channel order, Manual the
// owner's manual_channel_switch, RoutingPolicy the owner's effective default
// routing policy, and Failures the active channel failures visible to the
// owner keyed by (Scope, HealthKey).
type RouteInputs struct {
	Model         *domain.CatalogModel
	Order         []domain.ChannelID
	Channels      map[domain.ChannelID]*domain.Channel
	Route         *domain.RouteState
	Manual        bool
	RoutingPolicy domain.RoutingPolicy
	Failures      domain.HealthMap
}

// RouteRepo stores the branch chains and channel health. Route reads a
// branch's chain (nil when none) with the owner's manual switch; SaveRoute
// writes it over whatever is there. An attempt writes under its lease,
// fenced: once a newer attempt took the branch's writer key the write
// returns store.ErrLeaseLost and changes nothing, since the old attempt
// may still be failing a call it started before it slept. A nil lease
// writes unfenced, for a continue recording its start before any attempt
// exists. ForgetBranchesIn deletes the chains of branches that are gone,
// in the caller's Tx. MarkFailed records that a channel in scope spent its
// retries at at, once per (scope, channel), keeping the later time when one is
// recorded; MarkServed forgets a failure recorded at or before at, the time
// the channel served. User-owned channels record health under
// OwnerScope(owner) (isolated per owner), while system channels and aggregate
// sources record shared upstream faults under SystemScope() (shared across
// owners and processes). So a write that arrives late, from any run, neither
// shortens nor clears a later failure's SuspectWindow. Channel health is
// scoped to the channel, not the branch, so it is not fenced.
//
// PublishSwitch sends a switch-now to every process of the store, this
// one included, as a committed Hint: it may be lost, repeated or late.
// Switches receives them until ctx ends; it subscribes before it returns.
type RouteRepo interface {
	Route(ctx context.Context, owner kernel.OwnerID, branch kernel.BranchID) (*domain.RouteState, bool, error)
	RouteIn(ctx context.Context, tx store.Tx, owner kernel.OwnerID, branch kernel.BranchID) (*domain.RouteState, bool, error)
	SaveRoute(ctx context.Context, owner kernel.OwnerID, branch kernel.BranchID, s domain.RouteState,
		lease *kernel.LeaseRef) error
	SaveRouteIn(ctx context.Context, tx store.Tx, owner kernel.OwnerID, branch kernel.BranchID, s domain.RouteState) error
	ForgetBranchesIn(ctx context.Context, tx store.Tx, bs []kernel.BranchID) error
	MarkFailed(ctx context.Context, scope domain.Scope, key string, at time.Time) error
	MarkServed(ctx context.Context, scope domain.Scope, key string, at time.Time) error
	PublishSwitch(ctx context.Context, s SwitchHint) error
	Switches(ctx context.Context) <-chan SwitchHint
}

// SwitchHint is a switch-now for the call on Branch held by another
// process: From is the channel the user saw the call on ("" for any), To
// the channel to switch to ("" for the next). Channels go by id, not by
// client key, so the Hint carries ids only and stays bounded.
type SwitchHint struct {
	Owner    kernel.OwnerID
	Branch   kernel.BranchID
	From, To domain.ChannelID
}

// ListingQuery reads Owner(owner) and System entries, read committed, no
// key. Keys maps catalog model ids, whoever's, to their client keys; an id
// with no row is left out.
type ListingQuery interface {
	Models(ctx context.Context, owner kernel.OwnerID) ([]ModelEntry, error)
	Keys(ctx context.Context, ids []domain.ModelID) (map[domain.ModelID]string, error)
}

// ModelEntry is one listing row. Available reflects static conditions only:
// at least one enabled bound channel. Models are listed by position, the
// order a catalog reorder sets.
type ModelEntry struct {
	ID                  domain.ModelID
	Key                 string
	Scope               domain.Scope
	Name                string
	Description         string
	ContextWindow       int
	MaxOutput           int
	CompactionThreshold int
	CompactionMode      domain.CompactionMode
	ReferenceModel      string
	Instructions        string
	Bindings            []domain.ModelBinding
	Priority            domain.Priority
	Caps                domain.Capabilities
	UserCreated         bool
	Version             int
	Available           bool
}

// Personal reports whether the owner created or bound this catalog model.
func (e ModelEntry) Personal() bool { return e.UserCreated || len(e.Bindings) > 0 }
